// Package mirror shows the device screen with the user's own scrcpy in its own window.
package mirror

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/proc"
)

// States.
const (
	Off      = "off"
	Starting = "starting"
	On       = "on"
	Waiting  = "waiting" // on, but the device is away; comes back with it
	Failed   = "failed"
)

// Find is the user's scrcpy, "" if it is not installed.
func Find() string {
	p, _ := exec.LookPath("scrcpy")
	return p
}

// Mirror runs scrcpy for one device.
type Mirror struct {
	Path   string
	Serial string
	Title  string
	ADB    string   // scrcpy must use the same adb as we do, or the two kill each other's server
	Extra  []string // the user's --scrcpy-args; last, so that they win
	// OnState is called on every change, never concurrently.
	OnState func(state, detail string)
	Output  func(line string)

	mu     sync.Mutex
	state  string
	want   bool // the user wants the mirror
	ready  bool // the device is there
	cancel context.CancelFunc
	done   chan struct{} // of the running process; nil if none
	gen    int
}

// Args are the scrcpy arguments: a debug screen wants the newest frame, not sound or full
// resolution.
func (m *Mirror) Args() []string {
	a := []string{"--serial=" + m.Serial, "--window-title=" + m.Title, "--no-audio", "--max-size=1280", "--max-fps=60"}
	return append(a, m.Extra...)
}

func (m *Mirror) set(state, detail string) {
	if m.state == state && detail == "" {
		return
	}
	m.state = state
	if m.OnState != nil {
		m.OnState(state, detail)
	}
}

// State is the current state.
func (m *Mirror) State() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state == "" {
		return Off
	}
	return m.state
}

// Wanted reports whether the mirror is switched on.
func (m *Mirror) Wanted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.want
}

// Start switches the mirror on.
func (m *Mirror) Start() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.want = true
	if m.Path == "" {
		m.want = false
		m.set(Failed, "scrcpy is not installed (https://github.com/Genymobile/scrcpy)")
		return
	}
	m.launch()
}

// DeviceReady tells whether the device is connected; the mirror follows it.
func (m *Mirror) DeviceReady(ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready == ok {
		return
	}
	m.ready = ok
	if ok {
		m.launch()
	}
}

// launch starts scrcpy if it should run and does not. Called with mu held.
func (m *Mirror) launch() {
	if !m.want || m.done != nil {
		return
	}
	if !m.ready {
		m.set(Waiting, "")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.cancel, m.done = cancel, done
	m.gen++
	gen := m.gen
	m.set(Starting, "")
	// proc.Command: own process group and no stdin, so the terminal stays ours
	c := proc.Command(ctx, m.Path, m.Args()...)
	if m.ADB != "" {
		c.Env = append(os.Environ(), "ADB="+m.ADB)
	}
	guard.Go(func() {
		defer close(done)
		// "on" when scrcpy reports its renderer or the frame size, or simply survives a while
		alive := time.AfterFunc(5*time.Second, func() { m.shown(gen) })
		var last string
		code, err := proc.Lines(c, func(l string) {
			if m.Output != nil {
				m.Output(l)
			}
			if strings.Contains(l, "ERROR") {
				last = l
			}
			if strings.Contains(l, "Texture:") || strings.Contains(l, "Renderer:") {
				m.shown(gen)
			}
		})
		alive.Stop()
		stopped := ctx.Err() != nil
		cancel()
		if last == "" && err != nil {
			last = err.Error()
		}
		m.exited(gen, code, stopped, last)
	})
}

func (m *Mirror) shown(gen int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gen == gen && m.done != nil && m.state == Starting {
		m.set(On, "")
	}
}

// exited sorts out why scrcpy ended. Its exit codes: 0 = window closed, 1 = could not
// start, 2 = the device disconnected while running.
func (m *Mirror) exited(gen, code int, stopped bool, last string) {
	if code != 0 && code != 2 && !stopped {
		// a start failure because the device is just going away: adb tells us a moment later
		time.Sleep(700 * time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gen != gen {
		return
	}
	m.done, m.cancel = nil, nil
	switch {
	case stopped:
		m.set(Off, "")
		if m.want { // switched on again while the old one was stopping
			m.launch()
		}
	case code == 0:
		m.want = false
		m.set(Off, "window closed")
	case code == 2 || !m.ready:
		m.set(Waiting, "")
		if m.ready && m.want {
			// adb still lists it (or it is already back): try again in a moment
			time.AfterFunc(time.Second, func() {
				m.mu.Lock()
				defer m.mu.Unlock()
				m.launch()
			})
		}
	default:
		m.want = false
		m.set(Failed, last)
	}
}

// Stop switches the mirror off and waits (briefly) until scrcpy has cleaned up the device.
func (m *Mirror) Stop() {
	m.mu.Lock()
	m.want = false
	cancel, done := m.cancel, m.done
	if done == nil {
		m.set(Off, "")
	}
	m.mu.Unlock()
	if done == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
	}
}
