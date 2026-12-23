//go:build !windows

package mirror

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake makes a scrcpy whose behaviour is a shell script; $D is the test's directory.
func fake(t *testing.T, script string) (*Mirror, string, func(want string)) {
	d := t.TempDir()
	p := filepath.Join(d, "scrcpy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nD='"+d+"'\necho \"$@\" >> $D/runs\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	states := make(chan string, 50)
	m := &Mirror{Path: p, Serial: "S1", Title: "My App", Extra: []string{"--max-size=99"}, OnState: func(s, _ string) { states <- s }}
	t.Cleanup(m.Stop)
	return m, d, func(want string) {
		t.Helper()
		select {
		case s := <-states:
			if s != want {
				t.Fatalf("state %s, want %s", s, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no state, want %s", want)
		}
	}
}

func runs(d string) int {
	b, _ := os.ReadFile(filepath.Join(d, "runs"))
	return strings.Count(string(b), "\n")
}

func TestStartStop(t *testing.T) {
	// reads stdin: must get EOF at once, not the terminal
	m, d, state := fake(t, `cat; trap 'touch $D/clean; exit 0' TERM; echo "INFO: Texture: 1x1"; while :; do sleep 0.05; done`)
	m.DeviceReady(true)
	m.Start()
	state(Starting)
	state(On)
	m.Stop()
	state(Off)
	if _, err := os.Stat(filepath.Join(d, "clean")); err != nil {
		t.Error("scrcpy could not clean up")
	}
	b, _ := os.ReadFile(filepath.Join(d, "runs"))
	if a := string(b); !strings.HasPrefix(a, "--serial=S1 --window-title=My App ") || !strings.HasSuffix(a, " --max-size=99\n") {
		t.Error(a)
	}
	m.Start()
	state(Starting)
}

func TestClosedByUser(t *testing.T) {
	m, d, state := fake(t, "exit 0")
	m.DeviceReady(true)
	m.Start()
	state(Starting)
	state(Off)
	m.DeviceReady(false)
	m.DeviceReady(true) // a reconnect must not bring back what the user closed
	time.Sleep(200 * time.Millisecond)
	if m.Wanted() || runs(d) != 1 {
		t.Error("restarted after the user closed the window", runs(d))
	}
}

func TestReconnect(t *testing.T) {
	m, d, state := fake(t, `[ -e $D/again ] && { echo "INFO: Texture: 1x1"; exec sleep 60; }; touch $D/again; sleep 0.2; exit 2`)
	m.DeviceReady(true)
	m.Start()
	state(Starting)
	m.DeviceReady(false) // unplugged
	state(Waiting)
	time.Sleep(300 * time.Millisecond)
	if runs(d) != 1 {
		t.Error("started without a device")
	}
	m.DeviceReady(true)
	state(Starting)
	state(On)
}

func TestFailure(t *testing.T) {
	m, _, state := fake(t, "echo 'ERROR: Could not open display'; exit 1")
	var detail string
	on := m.OnState
	m.OnState = func(s, d string) { detail = d; on(s, d) }
	m.DeviceReady(true)
	m.Start()
	state(Starting)
	state(Failed)
	if detail != "ERROR: Could not open display" {
		t.Error(detail)
	}
	missing := &Mirror{}
	missing.DeviceReady(true)
	missing.Start()
	if missing.State() != Failed || missing.Wanted() {
		t.Error("a missing scrcpy must only be reported")
	}
}
