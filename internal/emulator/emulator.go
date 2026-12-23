// Package emulator starts and stops Android emulators and remembers which ones kun started.
package emulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/proc"
)

// Instance is a running emulator.
type Instance struct {
	AVD    string `json:"avd"`
	Serial string `json:"serial"`
	PID    int    `json:"pid,omitempty"` // only of those that kun started
}

// Manager knows where the tools are.
type Manager struct {
	ADB string
	Bin string // the SDK's emulator, needed by Start only
	Dir string // where the records of started emulators are kept
}

// DefaultDir is the directory for Manager.Dir.
func DefaultDir() (string, error) {
	c, err := os.UserCacheDir()
	return filepath.Join(c, "kun", "emulators"), err
}

// Running lists the emulators that adb knows. The AVD name of one that still boots is "".
func (m *Manager) Running(ctx context.Context) ([]Instance, error) {
	list, err := adb.Devices(ctx, m.ADB)
	if err != nil {
		return nil, err
	}
	var out []Instance
	for _, d := range list {
		if !d.Emulator() {
			continue
		}
		i := Instance{Serial: d.Serial}
		nctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		// "name\r\nOK"
		if s, err := (adb.Client{Path: m.ADB, Serial: d.Serial}).Output(nctx, "emu", "avd", "name"); err == nil {
			name, _, _ := strings.Cut(s, "\n")
			i.AVD = strings.TrimSpace(name)
		}
		cancel()
		if o, err := m.record(i.Serial); err == nil && o.AVD == i.AVD && proc.Alive(o.PID) {
			i.PID = o.PID
		}
		out = append(out, i)
	}
	return out, nil
}

func (m *Manager) file(serial string) string { return filepath.Join(m.Dir, serial+".json") }

func (m *Manager) record(serial string) (i Instance, err error) {
	b, err := os.ReadFile(m.file(serial))
	if err == nil {
		err = json.Unmarshal(b, &i)
	}
	return i, err
}

// Start boots an AVD and waits until Android runs. The emulator outlives this process.
func (m *Manager) Start(ctx context.Context, avd string, headless bool) (Instance, error) {
	if m.Bin == "" {
		return Instance{}, errors.New("the emulator is not installed: sdkmanager \"emulator\"")
	}
	list, err := adb.Devices(ctx, m.ADB)
	if err != nil {
		return Instance{}, err
	}
	port := freePort(list)
	if port == 0 {
		return Instance{}, errors.New("no free emulator port")
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return Instance{}, err
	}
	i := Instance{AVD: avd, Serial: "emulator-" + strconv.Itoa(port)}
	args := []string{"-avd", avd, "-port", strconv.Itoa(port), "-no-boot-anim"}
	if headless {
		args = append(args, "-no-window", "-no-audio", "-gpu", "auto")
	}
	// a file, not a pipe: the emulator keeps writing after we are gone
	log, err := os.Create(filepath.Join(m.Dir, i.Serial+".log"))
	if err != nil {
		return i, err
	}
	defer log.Close()
	c := exec.Command(m.Bin, args...)
	proc.Detach(c)
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		return i, fmt.Errorf("the emulator did not start: %w", err)
	}
	i.PID = c.Process.Pid
	died := make(chan error, 1)
	go func() { died <- c.Wait() }()
	b, _ := json.Marshal(i)
	if err := os.WriteFile(m.file(i.Serial), b, 0o600); err != nil {
		_ = proc.Terminate(c)
		return i, err
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	booted := make(chan error, 1)
	go func() { booted <- adb.Client{Path: m.ADB, Serial: i.Serial}.WaitBoot(wctx) }()
	select {
	case err := <-died:
		_ = os.Remove(m.file(i.Serial))
		return i, fmt.Errorf("the emulator stopped: %s", reason(log.Name(), err))
	case err := <-booted:
		if err != nil { // timeout or Ctrl+C
			_ = proc.Terminate(c)
			_ = os.Remove(m.file(i.Serial))
		}
		return i, err
	}
}

func reason(log string, err error) string {
	why := "it exited"
	if err != nil {
		why = err.Error()
	}
	out, _ := os.ReadFile(log)
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "ERROR") || strings.Contains(l, "FATAL") || strings.Contains(l, "PANIC") {
			why = strings.TrimSpace(l)
		}
	}
	return why
}

// Stop asks an emulator to save its state and exit, and waits for that.
func (m *Manager) Stop(ctx context.Context, i Instance) error {
	c := adb.Client{Path: m.ADB, Serial: i.Serial}
	if _, err := c.Output(ctx, "emu", "kill"); err != nil {
		return err
	}
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		list, err := adb.Devices(ctx, m.ADB)
		if err == nil && !slices.ContainsFunc(list, func(d adb.Device) bool { return d.Serial == i.Serial }) {
			_ = os.Remove(m.file(i.Serial))
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("%s was asked to stop but is still running", i.Serial)
}

// freePort is an even console port with a free adb port next to it.
func freePort(list []adb.Device) int {
	for p := 5554; p <= 5680; p += 2 {
		used := slices.ContainsFunc(list, func(d adb.Device) bool { return d.Serial == "emulator-"+strconv.Itoa(p) })
		if !used && canBind(p) && canBind(p+1) {
			return p
		}
	}
	return 0
}

func canBind(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}
