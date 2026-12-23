package hot

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/jdwp"
)

// link is the debugger connection to one process of the app. It stays open between pushes.
// There is no adb process and no forwarded port behind it: the adb server connects its
// socket to the process directly, so when kun ends, however that happens, the process
// sees the end of the connection, drops the breakpoints and resumes its threads.
type link struct {
	process process
	app     *jdwp.App
	shell   net.Conn // a running sh on the device: starting one for each push takes longer
	adb     adb.Client
	appID   string

	mu       sync.Mutex
	activity string // the argument of dumpsys that names the visible activity
}

// process identifies a process for longer than its pid does: that can come again, for
// example after the device was restarted.
type process struct{ pid, start string }

func (l *link) alive() bool { return l != nil && l.app.J.Alive() }

func (l *link) close() {
	if l == nil {
		return
	}
	l.app.J.Close()
	l.shell.Close()
}

// service opens a stream to a service of the device's adbd ("jdwp:123", "shell:ls").
func service(ctx context.Context, c adb.Client, name string) (net.Conn, error) {
	conn, err := dialServer(ctx)
	if err != nil {
		// the server ended (adb kill-server, another version of adb): any adb command starts it
		_ = c.Cmd(ctx, "start-server").Run()
		if conn, err = dialServer(ctx); err != nil {
			return nil, fmt.Errorf("adb server: %w", err)
		}
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	for _, req := range []string{"host:transport:" + c.Serial, name} {
		if err := ask(conn, req); err != nil {
			conn.Close()
			return nil, err
		}
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func dialServer(ctx context.Context) (net.Conn, error) {
	host, port := os.Getenv("ANDROID_ADB_SERVER_ADDRESS"), os.Getenv("ANDROID_ADB_SERVER_PORT")
	if host == "" {
		host = "127.0.0.1"
	}
	if port == "" {
		port = "5037"
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
}

func ask(conn net.Conn, req string) error {
	if _, err := fmt.Fprintf(conn, "%04x%s", len(req), req); err != nil {
		return err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return fmt.Errorf("adb %s: %w", req, err)
	}
	if string(head) == "OKAY" {
		return nil
	}
	text := "refused"
	if _, err := io.ReadFull(conn, head); err == nil {
		if n, err := strconv.ParseUint(string(head), 16, 16); err == nil {
			b := make([]byte, n)
			_, _ = io.ReadFull(conn, b)
			text = string(b)
		}
	}
	return fmt.Errorf("adb %s: %s", req, text)
}

// shellOutput runs a short command without starting adb.
func shellOutput(ctx context.Context, c adb.Client, cmd string) (string, error) {
	conn, err := service(ctx, c, "shell:"+cmd)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	b, err := io.ReadAll(conn)
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\r", "")), err
}

// findProcess is the app's main process; pid is "" if it does not run.
func findProcess(ctx context.Context, c adb.Client, appID string) (process, error) {
	out, err := shellOutput(ctx, c, "p=$(pidof "+appID+") || exit 0; set -- $p; echo $1; cat /proc/$1/stat /proc/sys/kernel/random/boot_id 2>/dev/null")
	if err != nil {
		return process{}, err
	}
	pid, rest, _ := strings.Cut(out, "\n")
	if _, err := strconv.Atoi(pid); err != nil {
		return process{}, nil
	}
	p := process{pid: pid}
	if _, s, ok := strings.Cut(rest, ") "); ok {
		stat, boot, _ := strings.Cut(s, "\n")
		if f := strings.Fields(stat); len(f) > 19 { // field 22, counted after the name
			p.start = f[19] + " " + boot
		}
	}
	return p, nil
}

func connect(ctx context.Context, c adb.Client, appID string, p process) (*link, error) {
	conn, err := service(ctx, c, "jdwp:"+p.pid)
	if err != nil {
		return nil, err
	}
	j, err := jdwp.New(conn)
	if err != nil {
		return nil, err
	}
	app, err := jdwp.Attach(j)
	if err != nil {
		j.Close()
		return nil, err
	}
	l := &link{process: p, app: app, adb: c, appID: appID}
	if l.shell, err = service(ctx, c, "exec:sh"); err != nil {
		j.Close()
		return nil, err
	}
	guard.Go(func() { _, _ = io.Copy(io.Discard, l.shell) })
	l.look(ctx)
	return l, nil
}

// look finds out which activity is visible. The application id alone also matches the
// activities of other apps (the same one with an applicationIdSuffix, for example), and
// dumpsys waits 5 seconds for each one that is frozen in the background.
func (l *link) look(ctx context.Context) {
	out, err := shellOutput(ctx, l.adb, "dumpsys activity activities | grep ResumedActivity")
	what := l.appID
	if comp := adb.ResumedActivity(out, l.appID); err == nil && comp != "" {
		what = "'" + strings.ReplaceAll(comp, "'", `'\''`) + "'"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.activity = what
}

// wake makes the main thread handle a message, see jdwp.App.Park.
func (l *link) wake(ctx context.Context) func(int) {
	return func(attempt int) {
		if attempt > 0 { // another activity is visible by now, or the shell ended
			l.look(ctx)
			if s, err := service(ctx, l.adb, "exec:sh"); err == nil {
				l.shell.Close()
				l.shell = s
				guard.Go(func() { _, _ = io.Copy(io.Discard, s) })
			}
		}
		l.mu.Lock()
		what := l.activity
		l.mu.Unlock()
		// in the background: dumpsys waits for the thread that is about to be stopped
		_ = l.shell.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = fmt.Fprintf(l.shell, "dumpsys activity %s >/dev/null 2>&1 &\n", what)
	}
}

// ---- pushes ----------------------------------------------------------------------------

// push is new code for the running process and what to do with it.
type push struct {
	classes []Class
	statics []static
	// how the screen shows it: everything composed anew, or the groups with these keys
	// anew and with refresh all composables run again
	all     bool
	keys    []int32
	refresh bool

	raw       bool          // nobody compared it with what runs
	note      string        // what the process will not show of it
	reinstall string        // it is not possible, and why
	same      []string      // descriptors of classes that need not be pushed
	lines     []Class       // classes with the same code on other lines
	sent      bool          // set by apply: the process may have the new classes
	half      bool          // set by apply: the process has the new classes, but not the statics
	done      func(ok bool) // the process runs it now; false: nobody knows what it runs
}

// What happened to `remember` state.
const (
	RememberKept   = "kept"
	RememberPartly = "partly" // reset in the parts of the screen that changed
	RememberReset  = "reset"
)

func (p *push) remember() string {
	switch {
	case p.all:
		return RememberReset
	case len(p.keys) > 0 && !p.refresh:
		return RememberPartly
	}
	return RememberKept
}

// apply sends a push. code reports whether the process runs the new code; err is why it
// does not, or why the screen does not show it.
func (l *link) apply(ctx context.Context, p *push, render bool, t *Timings) (code bool, err error) {
	a := l.app
	t0 := time.Now()
	classes := append(slices.Clone(p.classes), p.lines...)
	render = render && (p.all || p.refresh || len(p.keys) > 0)
	ids := make([]uint64, len(classes))
	missing, neighbour := false, uint64(0)
	for i, c := range classes {
		if ids[i], err = a.Class(c.Sig); err != nil {
			return false, err
		}
		if ids[i] == 0 {
			missing = true
		} else {
			neighbour = ids[i]
		}
	}
	composeErr := error(nil)
	if render {
		if composeErr = a.Compose(); errors.Is(composeErr, jdwp.ErrLost) {
			return false, composeErr
		}
	}
	// The thread is stopped before the code is replaced: the app never runs half of it.
	parked := false
	if render && composeErr == nil || missing || len(p.statics) > 0 {
		err := a.Park(l.wake(ctx))
		switch {
		case err == nil:
			parked = true
			defer a.Resume()
		case errors.Is(err, jdwp.ErrLost):
			return false, err
		case len(p.statics) > 0:
			return false, err
		case composeErr == nil:
			composeErr = err
		}
	}
	if missing {
		// A class that is not loaded would come from the APK later, with the old code.
		if neighbour == 0 {
			neighbour = l.anyClass()
		}
		for i, c := range classes {
			if ids[i] != 0 {
				continue
			}
			if parked && neighbour != 0 {
				_ = a.Load(strings.ReplaceAll(strings.Trim(c.Sig, "L;"), "/", "."), neighbour)
				ids[i], _ = a.Class(c.Sig)
			}
			if ids[i] == 0 {
				return false, notLoaded(ShortName(c.Sig))
			}
		}
	}
	if len(classes) > 0 {
		defs := make([]jdwp.ClassDef, len(classes))
		for i, c := range classes {
			defs[i] = jdwp.ClassDef{ID: ids[i], Dex: c.Dex}
		}
		p.sent = true
		err = a.J.Redefine(defs)
		t.Swap = ms(time.Since(t0))
		if err != nil {
			return false, err
		}
	}
	for _, s := range p.statics {
		p.sent = true
		if err := s.set(a); err != nil {
			p.half = true
			return false, fmt.Errorf("%s: %w", s.Field, err)
		}
	}
	if !render {
		return true, nil
	}
	if composeErr != nil {
		return true, composeErr
	}
	t0 = time.Now()
	if p.all {
		err = a.Rebuild()
	} else {
		keys := p.keys
		if len(keys) == 0 && p.refresh {
			keys = []int32{0} // of no group: clears an error that a former composition ended with
		}
		if err = a.Invalidate(keys); err == nil && p.refresh {
			if err = a.Refresh(); err != nil && !errors.Is(err, jdwp.ErrLost) {
				p.all, p.refresh = true, false // an unknown version of Compose
				err = a.Rebuild()
			}
		}
	}
	t.Recompose = ms(time.Since(t0))
	return true, err
}

type notLoaded string

func (n notLoaded) Error() string { return string(n) + " is not loaded yet" }

// anyClass is a loaded class of the app itself.
func (l *link) anyClass() uint64 {
	l.mu.Lock()
	what := strings.Trim(l.activity, "'")
	l.mu.Unlock()
	if pkg, cls, ok := strings.Cut(what, "/"); ok {
		if strings.HasPrefix(cls, ".") {
			cls = pkg + cls
		}
		id, _ := l.app.Class("L" + strings.ReplaceAll(cls, ".", "/") + ";")
		return id
	}
	return 0
}

// set gives a static field the value that its class would compute from the new literal.
func (s static) set(a *jdwp.App) error {
	cls, err := a.Class("L" + s.Owner + ";")
	if err != nil || cls == 0 || !a.Initialized(cls) {
		return err // computed by the new code when it is loaded
	}
	v, err := s.value(a)
	if err != nil {
		return err
	}
	for _, c := range s.Calls {
		id, err := a.Class("L" + c.Owner + ";")
		if err != nil {
			return err
		}
		if id == 0 {
			return notLoaded(c.Owner)
		}
		if v, err = a.CallStatic(id, c.Name, c.Desc, v); err != nil {
			return err
		}
	}
	return a.SetStatic(cls, s.Field, v)
}

func (s static) value(a *jdwp.App) (jdwp.Value, error) {
	switch s.Kind {
	case 'S':
		return a.String(s.Value)
	case 'I', 'J':
		n, err := strconv.ParseInt(s.Value, 10, 64)
		if s.Kind == 'I' {
			n = int64(binary.BigEndian.Uint32(binary.BigEndian.AppendUint32(nil, uint32(n))))
			if len(s.Calls) == 0 && s.Desc != "I" { // Z, B, S, C
				return jdwp.Value{Tag: s.Desc[0], V: uint64(n)}, err
			}
		}
		return jdwp.Value{Tag: s.Kind, V: uint64(n)}, err
	}
	return floatValue(s.Kind, s.Value)
}
