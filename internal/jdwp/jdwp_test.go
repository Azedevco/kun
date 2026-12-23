package jdwp_test

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/jdwp"
	"github.com/Azedevco/kun/internal/jdwp/jdwptest"
)

func open(t *testing.T, s *jdwptest.Server) *jdwp.Conn {
	t.Helper()
	j, err := jdwp.Open(fmt.Sprintf("127.0.0.1:%d", s.Port))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func attach(t *testing.T, s *jdwptest.Server) *jdwp.App {
	t.Helper()
	a, err := jdwp.Attach(open(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRedefine(t *testing.T) {
	s := jdwptest.New(t)
	s.Loaded["Lcom/x/A;"], s.Loaded["Lcom/x/B;"] = 101, 102
	j := open(t, s)
	a, err := j.Class("Lcom/x/A;")
	if err != nil || a != 101 {
		t.Fatal(a, err)
	}
	b, _ := j.Class("Lcom/x/B;")
	if id, err := j.Class("Lcom/x/Gone;"); id != 0 || err != nil {
		t.Fatal("a class that is not loaded is id 0, no error:", id, err)
	}
	big := strings.Repeat("dex", 50000)
	if err := j.Redefine([]jdwp.ClassDef{{ID: a, Dex: []byte("one")}, {ID: b, Dex: []byte(big)}}); err != nil {
		t.Fatal(err)
	}
	j.Close()
	s.Lock(func() {
		if string(s.Code["Lcom/x/A;"]) != "one" || string(s.Code["Lcom/x/B;"]) != big || s.Disposed != 1 {
			t.Error("wrong code or no dispose")
		}
	})
}

func TestRefusal(t *testing.T) {
	s := jdwptest.New(t)
	j := open(t, s)
	defer j.Close()
	for code, structural := range map[uint16]bool{60: true, 63: true, 71: true, 99: false, 112: false} {
		s.Lock(func() { s.Refuse = code })
		err := j.Redefine(nil)
		var je *jdwp.Error
		if !errors.As(err, &je) || je.Code != code || je.Structural() != structural {
			t.Errorf("%d: %v", code, err)
		}
	}
}

// One connection serves all pushes; the thread runs again after each.
func TestCompose(t *testing.T) {
	s := jdwptest.New(t)
	a := attach(t, s)
	wake := func(int) { s.Wake() }
	if err := a.Compose(); !errors.Is(err, jdwp.ErrNotCompose) {
		t.Fatal(err)
	}
	s.Lock(func() { s.Compose, s.Compositions = true, 2 })
	do := func(want string, f func() error) {
		t.Helper()
		s.Lock(func() { s.Calls = nil })
		if err := a.Compose(); err != nil {
			t.Fatal(err)
		}
		if err := a.Park(wake); err != nil {
			t.Fatal(err)
		}
		err := f()
		a.Resume()
		s.Lock(func() {
			if got := strings.Join(s.Calls, ", "); got != want || err != nil {
				t.Errorf("%s, want %s (%v)", got, want, err)
			}
			if s.Suspended || s.Breakpoint {
				t.Error("the app is not running")
			}
		})
	}
	for range 2 {
		do("save, load", a.Rebuild)
		do("invalidate 5, invalidate -7", func() error { return a.Invalidate([]int32{5, -7}) })
		do("refresh, refresh", a.Refresh)
	}
	do("convert", func() error {
		v, err := a.CallStatic(0x7020, "convert", "(J)J", jdwp.Value{Tag: 'J', V: 41})
		if err != nil {
			return err
		}
		return a.SetStatic(0x7020, "x", v)
	})
	s.Lock(func() {
		if s.Statics["28704 1"] != "000000000000002a" {
			t.Error(s.Statics)
		}
		s.Throws = true
	})
	if err := a.Park(wake); err != nil {
		t.Fatal(err)
	}
	if err := a.Rebuild(); err == nil || !strings.Contains(err.Error(), "java.lang.IllegalStateException") {
		t.Error(err)
	}
	a.Resume()
	s.Lock(func() {
		if s.Suspended || s.Sessions != 1 {
			t.Error(s.Suspended, s.Sessions)
		}
	})
}

// The main thread wakes only on the second attempt, or never, or too late.
func TestDeafMainThread(t *testing.T) {
	s := jdwptest.New(t)
	a := attach(t, s)
	n := 0
	if err := a.Park(func(i int) {
		if n++; i == 1 {
			s.Wake()
		}
	}); err != nil || n != 2 {
		t.Fatal(err, n)
	}
	a.Resume()
	s.Lock(func() { s.Deaf = true })
	if err := a.Park(func(int) { s.Wake() }); err == nil || !strings.Contains(err.Error(), "did not wake up") {
		t.Error(err)
	}
	s.Lock(func() {
		if s.Breakpoint || s.Suspended {
			t.Error("a breakpoint stayed")
		}
	})
	if !a.J.Alive() {
		t.Error("the connection is still good")
	}
}

func TestLost(t *testing.T) {
	s := jdwptest.New(t)
	a := attach(t, s)
	if err := a.Park(func(int) { s.Wake() }); err != nil {
		t.Fatal(err)
	}
	s.Kick()
	select {
	case <-a.J.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("not noticed")
	}
	if err := a.J.Redefine(nil); !errors.Is(err, jdwp.ErrLost) {
		t.Error(err)
	}
	a.Resume()
	a.J.Close()
	// ART goes on without us, and takes the next debugger
	b := attach(t, s)
	if err := b.Park(func(int) { s.Kick() }); err == nil {
		t.Error("parked in a dead process")
	}
	s.Lock(func() {
		if s.Suspended {
			t.Error("suspended")
		}
	})
}

func TestOneDebugger(t *testing.T) {
	s := jdwptest.New(t)
	first := open(t, s)
	addr := fmt.Sprintf("127.0.0.1:%d", s.Port)
	if _, err := jdwp.Open(addr); err == nil || !strings.Contains(err.Error(), "another debugger") {
		t.Error(err)
	}
	first.Close()
	time.Sleep(50 * time.Millisecond)
	open(t, s).Close()
}

func TestNotDebuggable(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close() // what adb does when the process has no debugger thread
		}
	}()
	if _, err := jdwp.Open(l.Addr().String()); err == nil || !strings.Contains(err.Error(), "debugger") {
		t.Error(err)
	}
}
