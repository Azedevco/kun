//go:build !windows

package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Azedevco/kun/internal/mirror"
	"github.com/Azedevco/kun/internal/project"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/hot"
	"github.com/Azedevco/kun/internal/hot/hottest"
)

func TestMain(m *testing.M) { hottest.Main(m, ownTools) }

var ownTools = map[string]func(){}

type msg map[string]any

type client1 struct {
	t     *testing.T
	w     *hottest.World
	in    *os.File // the session's stdin
	msgs  chan msg
	exit  chan int
	ended bool
}

// run starts a JSON session in this process, as an editor plugin would.
func run(t *testing.T, w *hottest.World) *client1 {
	inR, inW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	c := &client1{t: t, w: w, in: inW, msgs: make(chan msg, 10000), exit: make(chan int, 1)}
	t.Setenv("PATH", "/usr/bin:/bin") // no scrcpy from the developer's machine
	go func() {
		code := Run(context.Background(), Options{Version: "test", Dir: w.Root, JSON: true, In: inR, Out: outW})
		outW.Close()
		c.exit <- code
	}()
	go func() {
		defer close(c.msgs)
		sc := newScanner(outR)
		for sc.Scan() {
			var m msg
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil || m["v"] != float64(ProtocolVersion) || m["time"] == nil {
				t.Errorf("bad line %s", sc.Text())
			}
			c.msgs <- m
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		if !c.ended {
			<-c.exit
		}
	})
	return c
}

func (c *client1) next(event string) msg {
	c.t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case m, ok := <-c.msgs:
			if !ok {
				c.t.Fatalf("ended while waiting for %s", event)
			}
			if m["event"] == event {
				return m
			}
		case <-timeout:
			c.t.Fatalf("no %s", event)
		}
	}
}

func (c *client1) outcome(want string) msg {
	c.t.Helper()
	m := c.next("result")
	if m["outcome"] != want {
		c.t.Fatalf("outcome %v, want %s: %v", m["outcome"], want, m)
	}
	return m
}

func (c *client1) state(want string) {
	c.t.Helper()
	for c.next("state")["state"] != want {
	}
}

func (c *client1) send(s string) { fmt.Fprintln(c.in, s) }

func (c *client1) wait() int {
	c.t.Helper()
	select {
	case code := <-c.exit:
		c.ended = true
		return code
	case <-time.After(15 * time.Second):
		c.t.Fatal("did not exit")
		return -1
	}
}

func TestEditorSession(t *testing.T) {
	w := hottest.New(t)
	c := run(t, w)
	hello := <-c.msgs
	if p, _ := hello["project"].(map[string]any); hello["event"] != "hello" || p["root"] != w.Root || p["module"] != ":phone" {
		t.Fatalf("%v", hello)
	}
	if m := c.next("mirror"); m["state"] != "failed" {
		t.Errorf("missing scrcpy: %v", m)
	}
	c.outcome(hot.Installed)
	c.state(StateWatching)

	w.Code("Main.kt", "class Lcom/x/Main; 2")
	if f := c.next("saved")["files"].([]any); len(f) != 1 || filepath.Base(f[0].(string)) != "Main.kt" {
		t.Error(f)
	}
	r := c.outcome(hot.Swapped)
	if r["auto"] != true || r["timings"].(map[string]any)["save_to_live_ms"].(float64) <= 0 {
		t.Error(r)
	}

	src := w.Code("Main.kt", "oops")
	d := c.next("diagnostics")["diagnostics"].([]any)
	if len(d) != 1 || d[0].(map[string]any)["file"] != src {
		t.Error(d)
	}
	if r := c.outcome(hot.CompileError); r["errors"] != 1.0 {
		t.Error(r)
	}
	w.Code("Main.kt", "class Lcom/x/Main; 3")
	if d := c.next("diagnostics")["diagnostics"].([]any); len(d) != 0 {
		t.Error("a good build must clear the list", d)
	}
	c.outcome(hot.Swapped)

	c.send(`{"cmd":"apply","id":"x1"}`)
	if m := c.next("reply"); m["id"] != "x1" || m["ok"] != true || m["result"].(map[string]any)["outcome"] != hot.NoChange {
		t.Error(m)
	}
	c.send(`{"cmd":"dance","id":2}`)
	if m := c.next("reply"); m["ok"] != false || m["error"] == nil {
		t.Error(m)
	}
	c.send(`nonsense`)
	if m := c.next("reply"); m["ok"] != false {
		t.Error(m)
	}
	c.send(`{"cmd":"logcat","on":true}`)
	for {
		if m := c.next("log"); m["source"] == "logcat" {
			if !strings.Contains(m["text"].(string), "hello from --pid="+w.Get("pid")) {
				t.Error(m)
			}
			break
		}
	}
	c.in.Close()
	if code := c.wait(); code != 0 {
		t.Error("exit", code)
	}
	c.next("bye")
}

func TestOneMoreApply(t *testing.T) {
	w := hottest.New(t)
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)
	before := w.Count("gradle.log", "dexBuilderDebug")
	w.Set("slow", "1200ms")
	w.Code("Main.kt", "class Lcom/x/Main; 2")
	c.state(StateCompiling)
	time.Sleep(200 * time.Millisecond)
	for i := range 5 {
		w.Code("Main.kt", fmt.Sprintf("class Lcom/x/Main; %d", 10+i))
		time.Sleep(120 * time.Millisecond) // longer than the debounce: separate saves
	}
	c.outcome(hot.Swapped)
	c.next("result")
	c.state(StateWatching)
	time.Sleep(300 * time.Millisecond)
	if n := w.Count("gradle.log", "dexBuilderDebug") - before; n != 2 {
		t.Errorf("%d builds, want 2", n)
	}
}

func TestControlSocket(t *testing.T) {
	w := hottest.New(t)
	ctx := context.Background()
	if _, _, err := Call(ctx, w.Root, "status"); !errors.Is(err, ErrNoSession) {
		t.Fatal(err)
	}
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)

	if _, _, err := listen(w.Root); !errors.Is(err, ErrRunning) {
		t.Error("second session:", err)
	}
	_, r, err := Call(ctx, w.Root, "status")
	if err != nil || r.Status.State != StateWatching || r.Status.Device != hottest.Serial || r.Status.Project.AppID != hottest.AppID {
		t.Fatalf("%+v %v", r, err)
	}
	_, r, err = Call(ctx, w.Root, "restart")
	if err != nil || !r.OK || r.Result.Outcome != hot.Restarted {
		t.Fatalf("%+v %v", r, err)
	}

	// a client that subscribes gets the events, one that only writes still gets its reply
	path, _ := socketPath(w.Root)
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(conn, "{\"cmd\":\"subscribe\"}\n{\"cmd\":\"reinstall\",\"id\":7}\n")
	conn.(*net.UnixConn).CloseWrite()
	conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	var events []string
	for sc := bufio.NewScanner(conn); sc.Scan(); {
		var m msg
		json.Unmarshal(sc.Bytes(), &m)
		events = append(events, m["event"].(string))
	}
	if s := strings.Join(events, " "); !strings.HasPrefix(s, "reply ") || !strings.Contains(s, " result reply") {
		t.Error(s)
	}

	if _, r, err := Call(ctx, w.Root, "quit"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	if c.wait() != 0 {
		t.Error("exit code")
	}
	if _, unlock, err := listen(w.Root); err != nil {
		t.Error("still locked:", err)
	} else {
		unlock()
	}
}

func TestDeviceAway(t *testing.T) {
	w := hottest.New(t)
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)
	w.Online(false)
	for c.next("device")["status"] != "lost" {
	}
	c.send(`{"cmd":"apply","id":1}`)
	if m := c.next("reply"); m["ok"] != false || !strings.Contains(m["error"].(string), "not connected") {
		t.Error(m)
	}
	w.Code("Main.kt", "class Lcom/x/Main; 2")
	c.next("saved")
	w.Online(true)
	c.outcome(hot.Swapped)
}

func TestFirstBuildFails(t *testing.T) {
	w := hottest.New(t)
	w.Code("Main.kt", "oops")
	c := run(t, w)
	c.outcome(hot.CompileError)
	c.state(StateWatching)
	w.Code("Main.kt", "class Lcom/x/Main; 1")
	c.outcome(hot.Installed)
}

func TestDeviceChoice(t *testing.T) {
	for list, want := range map[string]string{
		"A1 device model:One\nB2 device model:Two": "--device: A1 (One), B2 (Two)",
		"A1 unauthorized":                          "accept the USB debugging question",
		"A1 offline":                               "A1 is offline",
	} {
		w := hottest.New(t)
		w.Set("devices", list)
		c := run(t, w)
		if m := c.next("error"); !strings.Contains(m["text"].(string), want) {
			t.Errorf("%q: %v", list, m)
		}
		if c.wait() != 1 {
			t.Error("exit code")
		}
	}
}

func TestPrompt(t *testing.T) {
	keys := make(chan byte, 100)
	for _, b := range []byte("9\nx\n2\n") {
		keys <- b
	}
	if i, err := prompt(context.Background(), io.Discard, keys, "?", []string{"a", "b"}); i != 1 || err != nil {
		t.Error(i, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := prompt(ctx, io.Discard, keys, "?", []string{"a", "b"}); err == nil {
		t.Error("cancelled")
	}
}

func TestLiteralSession(t *testing.T) {
	w := hottest.New(t)
	w.Fast("kotlin-compose-compiler-plugin-embeddable-2.2.10.jar", "")
	jdk := filepath.Join(w.Dir, "jdk")
	os.MkdirAll(filepath.Join(jdk, "bin"), 0o755)
	os.Symlink(w.Java(), filepath.Join(jdk, "bin", "java"))
	t.Setenv("JAVA_HOME", jdk)
	const src = "package com.x\nclass Lcom/x/Main; "
	w.Code("Main.kt", src+`"a"`)
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)

	// until the class is checked, slower ways do it
	code := byte('b')
	save := func() msg {
		t.Helper()
		w.Code("Main.kt", src+`"`+string(code)+`"`)
		code++
		if f := c.next("saved")["files"].([]any); len(f) != 1 {
			t.Error(f)
		}
		r := c.outcome(hot.Swapped)
		return r
	}
	r := save()
	for n := 0; r["compiler"] != hot.Literal; n++ {
		if n == 20 {
			t.Fatal(r)
		}
		time.Sleep(100 * time.Millisecond)
		r = save()
	}
	if r["verify"] != "pending" || r["timings"].(map[string]any)["save_to_live_ms"].(float64) > 1000 {
		t.Error(r)
	}
	// each save: one saved event, one result, and one verdict when it gets quiet
	for range 3 {
		time.Sleep(100 * time.Millisecond)
		if r := save(); r["compiler"] != hot.Literal {
			t.Error(r)
		}
	}
	counts := map[any]int{}
	for deadline := time.After(1500 * time.Millisecond); deadline != nil; {
		select {
		case m := <-c.msgs:
			counts[m["event"]]++
			if m["event"] == "verified" && m["outcome"] != hot.Confirmed {
				t.Error(m)
			}
		case <-deadline:
			deadline = nil
		}
	}
	if counts["verified"] != 1 || counts["result"] != 0 || counts["saved"] != 0 {
		t.Error(counts)
	}

	// a literal and more in one save: one result
	w.Code("Main.kt", src+"9")
	c.next("saved")
	if r := c.outcome(hot.Swapped); r["compiler"] != "fast" || r["skipped"].([]any)[0].(map[string]any)["compiler"] != hot.Literal {
		t.Error(r)
	}
	// an error and its fix by a literal edit
	w.Code("Main.kt", src+`"x"`)
	c.outcome(hot.Swapped)
	w.Code("Main.kt", "oops")
	c.outcome(hot.CompileError)
	w.Code("Main.kt", src+`"y"`)
	if d := c.next("diagnostics")["diagnostics"].([]any); len(d) != 0 {
		t.Error(d)
	}
	if r := c.outcome(hot.Swapped); r["compiler"] != hot.Literal {
		t.Error(r)
	}
	c.next("verified")
}

// While the user is still asked for a device, other terminals must not hang.
func TestCommandsBeforeDevice(t *testing.T) {
	w := hottest.New(t)
	w.Set("devices", "A1 device model:One\nB2 device model:Two")
	t.Setenv("PATH", "/usr/bin:/bin")
	s := &Session{opt: Options{Dir: w.Root}, posts: make(chan func(), 64), started: make(chan struct{}), mirror: &mirror.Mirror{}}
	ctx, quit := context.WithCancel(t.Context())
	s.quit = quit
	var err error
	if s.project, err = project.Load(w.Root); err != nil {
		t.Fatal(err)
	}
	s.module = s.project.Apps[0]
	l, unlock, err := listen(w.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	go s.serve(ctx, l)
	call, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, r, err := Call(call, w.Root, "status"); err != nil || !r.OK || r.Status.Device != "" {
		t.Fatal(r, err)
	}
	if _, r, err := Call(call, w.Root, "apply"); err != nil || r.OK || !strings.Contains(r.Error, "starting") {
		t.Fatal(r, err)
	}
	if _, r, err := Call(call, w.Root, "quit"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	select {
	case <-ctx.Done():
	case <-call.Done():
		t.Fatal("quit did not end the session")
	}
}

func TestLongCachePath(t *testing.T) {
	w := hottest.New(t)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), strings.Repeat("long/", 30)))
	t.Setenv("HOME", filepath.Join(t.TempDir(), strings.Repeat("long/", 30)))
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)
	if _, r, err := Call(t.Context(), w.Root, "status"); err != nil || !r.OK {
		t.Fatal(r, err)
	}
	path, _ := socketPath(w.Root)
	if len(path) > maxSocketPath {
		t.Error(path)
	}
	t.Cleanup(func() { os.Remove(path); os.Remove(path + ".lock") })
}

func TestCancelAndAuto(t *testing.T) {
	w := hottest.New(t)
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)
	c.send(`{"cmd":"cancel","id":1}`)
	if r := c.next("reply"); r["ok"] != false {
		t.Error(r)
	}

	w.Set("slow", "20s")
	w.Code("Main.kt", "class Lcom/x/Main; 2")
	c.state(StateCompiling)
	c.send(`{"cmd":"apply","id":2}`) // waits
	c.send(`{"cmd":"cancel","id":3}`)
	got := map[string]any{}
	for range 2 {
		r := c.next("reply")
		got[fmt.Sprint(r["id"])] = r
	}
	if r := got["2"].(msg); r["ok"] != false || r["result"].(map[string]any)["outcome"] != hot.Cancelled {
		t.Error(r)
	}
	if r := got["3"].(msg); r["ok"] != true {
		t.Error(r)
	}
	c.outcome(hot.Cancelled)
	c.state(StateWatching)

	// nothing is lost, and the session goes on
	w.Set("slow", "")
	c.send(`{"cmd":"apply","auto":true,"id":4}`)
	if r := c.outcome(hot.Swapped); r["auto"] != true {
		t.Error(r)
	}
	c.state(StateWatching)

	// a cancelled install: nobody knows what the device has
	w.Set("slow", "20s")
	c.send(`{"cmd":"reinstall","id":5}`)
	c.state(StateInstalling)
	c.send(`{"cmd":"cancel","id":6}`)
	c.outcome(hot.Cancelled)
	c.state(StateWatching)
	w.Set("slow", "")
	c.send(`{"cmd":"apply","id":7}`)
	c.outcome(hot.Installed)
	c.state(StateWatching)

	// an editor's save does not start the app again
	w.Process("")
	w.Code("Main.kt", "class Lcom/x/Main; 3")
	c.outcome(hot.NotRunning)
	c.state(StateWatching)
	c.send(`{"cmd":"apply","auto":true,"id":8}`)
	c.outcome(hot.NotRunning)
}

// However an editor writes the file: one save is one `saved` and one result.
func TestOneSaveOneEvent(t *testing.T) {
	w := hottest.New(t)
	c := run(t, w)
	c.outcome(hot.Installed)
	c.state(StateWatching)
	path := w.Code("Main.kt", "class Lcom/x/Main; start")
	c.outcome(hot.Swapped)
	c.state(StateWatching)
	writes := map[string]func(text string){
		"in place": func(s string) { os.WriteFile(path, []byte(s), 0o644) },
		"rename": func(s string) {
			os.WriteFile(path+"~", []byte(s), 0o644)
			os.Rename(path+"~", path)
		},
		"backup": func(s string) { // vim's way
			os.Rename(path, path+"~")
			os.WriteFile(path, []byte(s), 0o644)
			os.Remove(path + "~")
		},
		"slowly": func(s string) {
			f, _ := os.Create(path)
			f.WriteString(s[:5])
			time.Sleep(5 * time.Millisecond)
			f.WriteString(s[5:])
			f.Close()
		},
	}
	for how, write := range writes {
		for i, text := range []string{"class Lcom/x/Main; 1" + how, "oops, an error", "class Lcom/x/Main; 2" + how} {
			write(text)
			counts := map[any]int{}
			// until it has been quiet after the result
			for deadline := time.After(10 * time.Second); deadline != nil; {
				select {
				case m := <-c.msgs:
					counts[m["event"]]++
					if m["event"] == "result" {
						deadline = time.After(500 * time.Millisecond)
					}
				case <-deadline:
					deadline = nil
				}
			}
			if counts["saved"] != 1 || counts["result"] != 1 {
				t.Errorf("%s, save %d: %v", how, i, counts)
			}
		}
	}
}
