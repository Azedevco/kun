// Package helper talks to a small JVM that keeps the project's Kotlin compiler and D8 warm
// (java/KunHelper.java). Starting either of them costs seconds, using them again
// costs a fraction of that.
package helper

import (
	"bufio"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/proc"
)

//go:embed helper.jar
var jar []byte

// IdleTimeout is how long the JVM waits for work before it frees its memory.
const IdleTimeout = 30 * time.Minute

var idle = IdleTimeout // shorter in tests

// The heap is bounded; running out of it only means that Gradle takes over. Half of it is
// young generation because one compilation allocates about 250 MB of short-lived objects:
// with less room they are collected (and partly promoted) in the middle of it, which took a
// quarter of the time.
var jvmFlags = []string{
	"-Xlog:disable", "-Xlog:all=warning:stderr", // stdout is for replies only
	"-Xms600m", "-Xmx800m", "-Xmn400m", "-Xss4m", "-XX:+UseSerialGC", "-XX:+ExitOnOutOfMemoryError",
	"-XX:-UsePerfData", "-Dfile.encoding=UTF-8",
}

// ErrDied means that the JVM ended (crash, out of memory, idle timeout): start a new one.
var ErrDied = errors.New("the compiler process ended")

// ErrStopped as the cause of a cancellation means that only this call is unwanted: the JVM is
// needed again, so the call ends when the JVM is done with it.
var ErrStopped = errors.New("stopped")

// Error is an exception inside the helper; the JVM lives on.
type Error struct{ Trace string }

func (e *Error) Error() string {
	l, _, _ := strings.Cut(e.Trace, "\n")
	return l
}

// Client is one running JVM. Calls may overlap: they run side by side, except that
// compilations wait for each other.
type Client struct {
	cmd    *exec.Cmd
	cancel context.CancelFunc
	in     io.WriteCloser
	done   chan struct{} // closed when the process ended

	write   sync.Mutex
	mu      sync.Mutex
	number  uint32
	waiting map[uint32]chan [][]byte // nil when the replies have ended
}

// Start starts the JVM with the given jars. dir is where the helper's own jar is written.
// small: there will be no compilations.
func Start(java, dir string, classpath []string, small bool, log func(string)) (*Client, error) {
	sum := sha256.Sum256(jar)
	own := filepath.Join(dir, fmt.Sprintf("helper-%x.jar", sum[:6]))
	if b, err := os.ReadFile(own); err != nil || sha256.Sum256(b) != sum {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		tmp := own + "." + strconv.Itoa(os.Getpid())
		if err := os.WriteFile(tmp, jar, 0o644); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, own); err != nil {
			return nil, err
		}
	}
	cp := strings.Join(append([]string{own}, classpath...), string(filepath.ListSeparator))
	flags := slices.Clone(jvmFlags)
	if small {
		flags = append(flags, "-Xms64m", "-Xmn64m", "-Xmx300m") // the last one counts
	}
	args := append(flags, "-cp", cp, "KunHelper", strconv.FormatInt(idle.Milliseconds(), 10))
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{cmd: proc.Command(ctx, java, args...), cancel: cancel, done: make(chan struct{}), waiting: map[uint32]chan [][]byte{}}
	in, err := c.cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	// an os.Pipe of our own: Wait closes the one of StdoutPipe under a reader's feet
	r, w, err := os.Pipe()
	if err != nil {
		cancel()
		return nil, err
	}
	c.in = in
	c.cmd.Stdout = w
	c.cmd.Stderr = &lines{f: log}
	err = c.cmd.Start()
	w.Close()
	if err != nil {
		r.Close()
		cancel()
		return nil, err
	}
	go func() {
		_ = c.cmd.Wait()
		close(c.done)
	}()
	go func() {
		defer r.Close()
		c.read(bufio.NewReaderSize(r, 1<<16))
		cancel() // the stream is closed or out of step
	}()
	return c, nil
}

// lines passes complete lines on.
type lines struct {
	f   func(string)
	buf []byte
}

func (l *lines) Write(b []byte) (int, error) {
	l.buf = append(l.buf, b...)
	for {
		line, rest, ok := strings.Cut(string(l.buf), "\n")
		if !ok {
			return len(b), nil
		}
		if l.f != nil {
			l.f(line)
		}
		l.buf = []byte(rest)
	}
}

// PID of the JVM.
func (c *Client) PID() int { return c.cmd.Process.Pid }

// Alive reports whether the JVM still runs.
func (c *Client) Alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// Crashed reports whether the JVM ended by itself other than by the idle timeout.
func (c *Client) Crashed() bool { return !c.Alive() && c.cmd.ProcessState.ExitCode() != 0 }

// Close stops the JVM. Also ends a call that is still running.
func (c *Client) Close() {
	c.cancel()
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
	}
}

// Call sends one request and waits for the reply's fields. Cancelling ctx kills the JVM:
// neither the compiler nor D8 can be interrupted in the middle. See ErrStopped.
func (c *Client) Call(ctx context.Context, fields ...string) ([][]byte, error) {
	if !c.Alive() {
		return nil, ErrDied
	}
	stop := context.AfterFunc(ctx, func() {
		if !errors.Is(context.Cause(ctx), ErrStopped) {
			c.cancel()
		}
	})
	defer stop()
	ch := make(chan [][]byte, 1)
	c.mu.Lock()
	if c.waiting == nil {
		c.mu.Unlock()
		return nil, ErrDied
	}
	c.number++
	n := c.number
	c.waiting[n] = ch
	c.mu.Unlock()

	size := 8
	for _, f := range fields {
		size += 4 + len(f)
	}
	msg := make([]byte, 0, size)
	msg = binary.BigEndian.AppendUint32(msg, n)
	msg = binary.BigEndian.AppendUint32(msg, uint32(len(fields)))
	for _, f := range fields {
		msg = binary.BigEndian.AppendUint32(msg, uint32(len(f)))
		msg = append(msg, f...)
	}
	c.write.Lock()
	_, _ = c.in.Write(msg) // an error ends the replies as well
	c.write.Unlock()

	out, ok := <-ch
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !ok || len(out) == 0 {
		c.Close()
		return nil, ErrDied
	}
	if string(out[0]) != "ok" {
		trace := ""
		if len(out) > 1 {
			trace = string(out[1])
		}
		return nil, &Error{trace}
	}
	return out[1:], nil
}

// read hands out replies until the stream ends.
func (c *Client) read(in *bufio.Reader) {
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, ch := range c.waiting {
			close(ch)
		}
		c.waiting = nil
	}()
	var n [4]byte
	num := func() (uint32, error) {
		_, err := io.ReadFull(in, n[:])
		return binary.BigEndian.Uint32(n[:]), err
	}
	for {
		id, err := num()
		if err != nil {
			return
		}
		count, err := num()
		if err != nil || count > 1<<24 {
			return
		}
		var out [][]byte
		for range count {
			l, err := num()
			if err != nil || l > 1<<30 {
				return
			}
			b := make([]byte, l)
			if _, err := io.ReadFull(in, b); err != nil {
				return
			}
			out = append(out, b)
		}
		c.mu.Lock()
		ch := c.waiting[id]
		delete(c.waiting, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- out
		}
	}
}

// Compile runs the Kotlin compiler with command line arguments. text is what it printed, in
// the format of the Gradle plugin; code is "OK", "COMPILATION_ERROR", "INTERNAL_ERROR"…
func (c *Client) Compile(ctx context.Context, args []string) (code, text string, err error) {
	r, err := c.Call(ctx, append([]string{"compile"}, args...)...)
	if err != nil {
		return "", "", err
	}
	if len(r) != 2 {
		return "", "", errors.New("bad reply")
	}
	return string(r[0]), string(r[1]), nil
}

// DexOptions are the parameters of AGP's dexBuilder task.
type DexOptions struct {
	MinAPI        int      `json:"minApi"`
	Debuggable    bool     `json:"debuggable"`
	Desugaring    bool     `json:"desugaring"`
	APIModeling   bool     `json:"apiModeling"`
	NoOpGlobals   bool     `json:"noOpGlobals"`
	Bootclasspath []string `json:"bootclasspath"`
	Classpath     []string `json:"classpath"`
	LibConfig     []string `json:"libConfig"`
	// Merged: the classes are compared with a merged dex file, not with dex archives.
	Merged bool `json:"-"`
}

// fields are the options as the helper reads them.
func (o DexOptions) fields() []string {
	var flags []string
	for _, f := range []struct {
		on   bool
		name string
	}{{o.Debuggable, "debuggable"}, {o.Desugaring, "desugaring"}, {o.APIModeling, "apiModeling"}, {o.NoOpGlobals, "noOpGlobals"}, {o.Merged, "merged"}} {
		if f.on {
			flags = append(flags, f.name)
		}
	}
	out := []string{strconv.Itoa(o.MinAPI)}
	for _, l := range [][]string{flags, o.Bootclasspath, o.Classpath, o.LibConfig} {
		out = append(append(out, strconv.Itoa(len(l))), l...)
	}
	return out
}

// Dex compiles class files the way AGP does. archives has what AGP would write (a class
// together with its synthetic classes in one dex file) by the class's descriptor, classes
// every class in a dex file of its own.
func (c *Client) Dex(ctx context.Context, o DexOptions, files []string) (archives, classes map[string][]byte, err error) {
	r, err := c.Call(ctx, append(append([]string{"dex"}, o.fields()...), files...)...)
	if err != nil {
		return nil, nil, err
	}
	if archives, r, err = pairs(r); err != nil {
		return nil, nil, err
	}
	classes, _, err = pairs(r)
	return archives, classes, err
}

// Split separates the classes of dex files, like `d8 --debug --intermediate --file-per-class`.
func (c *Client) Split(ctx context.Context, minAPI int, files []string) (map[string][]byte, error) {
	r, err := c.Call(ctx, append([]string{"split", strconv.Itoa(minAPI)}, files...)...)
	if err != nil {
		return nil, err
	}
	m, _, err := pairs(r)
	return m, err
}

func pairs(r [][]byte) (map[string][]byte, [][]byte, error) {
	bad := errors.New("bad reply")
	if len(r) == 0 {
		return nil, nil, bad
	}
	n, err := strconv.Atoi(string(r[0]))
	if err != nil || n < 0 || len(r) < 1+2*n {
		return nil, nil, bad
	}
	m := make(map[string][]byte, n)
	for i := range n {
		m[string(r[1+2*i])] = r[2+2*i]
	}
	return m, r[1+2*n:], nil
}
