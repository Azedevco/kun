//go:build !windows

package hot_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/hot"
)

const (
	compose = "kotlin-compose-compiler-plugin-embeddable-2.2.10.jar"
	mainSig = "Lcom/x/Main;"
	src     = "package com.x\nclass Lcom/x/Main; "
	other   = "package com.x\nclass Lcom/x/Other; "
)

type fastFixture struct {
	*fixture
	c  *hot.FastCompiler
	mu sync.Mutex
	// what was logged
	text string
}

func setupFast(t *testing.T, plugin, task string) *fastFixture {
	f := &fastFixture{fixture: setup(t)}
	f.Fast(plugin, task)
	f.Code("Main.kt", src+"1")
	f.Code("Other.kt", other+"1\nconst A 1")
	f.VM.Loaded["Lcom/x/Other;"] = 12
	add := func(s string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.text += s + "\n"
	}
	f.c = &hot.FastCompiler{G: f.e.Compiler.(*hot.GradleCompiler), Java: f.Java(), Cache: filepath.Join(f.Dir, "cache"), Wait: true, Log: add, Debug: add}
	f.e.Compiler = f.c
	t.Cleanup(func() {
		f.c.Close()
		if t.Failed() {
			t.Log(f.logged())
		}
	})
	return f
}

func (f *fastFixture) logged() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

// by checks which compiler made the last result and why.
func (f *fastFixture) by(r hot.Result, compiler, why string) {
	f.t.Helper()
	if r.Compiler != compiler || !strings.Contains(r.Fallback, why) || (why == "") != (r.Fallback == "") {
		f.t.Errorf("compiled by %s (%s), want %s (%s)", r.Compiler, r.Fallback, compiler, why)
	}
}

func (f *fastFixture) shows(sig, want string) {
	f.t.Helper()
	if got := f.device(sig); got != want {
		f.t.Errorf("%s runs %q, want %q", sig, got, want)
	}
}

func TestFastAndGradleAlternate(t *testing.T) {
	f := setupFast(t, compose, "")
	f.do(hot.Install, false, hot.Installed)
	builds := f.Count("gradle.log", ":phone:")
	f.do(hot.Apply, true, hot.NoChange)

	f.Code("Main.kt", src+"2")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.shows(mainSig, "2")
	if n := f.Count("gradle.log", ":phone:"); n != builds {
		t.Errorf("Gradle ran %d times", n-builds)
	}

	// a constant: Gradle, which also compiles what it has not seen
	f.Code("Other.kt", other+"2\nconst A 2")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "a declaration of Other changed")
	f.shows(mainSig, "2")
	f.shows("Lcom/x/Other;", "2")

	// what the fast compiler undoes after Gradle built it, and the other way round
	f.Code("Main.kt", src+"1")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.shows(mainSig, "1")
	f.Code("Main.kt", src+"3")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.Code("Main.kt", src+"1")
	f.Code("Other.kt", other+"2\nconst A 3")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "Other changed")
	f.shows(mainSig, "1")
	f.shows("Lcom/x/Other;", "2")
	f.by(f.do(hot.Apply, true, hot.NoChange), "fast", "")

	// a new process gets everything that differs from the APK, whoever compiled it
	f.Code("Main.kt", src+"4")
	f.do(hot.Apply, true, hot.Swapped)
	f.Process("4242")
	f.VM.Lock(func() { clear(f.VM.Code) })
	f.do(hot.Apply, true, hot.Swapped)
	f.shows(mainSig, "4")
	f.shows("Lcom/x/Other;", "2")

	// after a reinstall all that is the baseline
	f.Write("phone/src/main/res/values/s.xml", "<b/>")
	f.do(hot.Apply, true, hot.Installed)
	f.do(hot.Apply, true, hot.NoChange)
	f.Code("Main.kt", src+"5")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	if f.Count("java.log", "start") != 1 {
		t.Error("more than one JVM")
	}
	if f.Count("d8.log", "") > 1 { // Count("") counts the empty line of a missing file
		t.Error("d8 was started")
	}
}

func TestFastFallbacks(t *testing.T) {
	f := setupFast(t, compose, "")
	f.do(hot.Install, false, hot.Installed)
	for _, c := range []struct {
		name, text, outcome, by, why, reason string
	}{
		{"Main.kt", src + "2\nmethod extra", hot.Installed, "gradle", "", "method added: Main.extra"},
		{"Main.kt", src + "2\nmethod extra\nclass Lcom/x/Main$1; 1", hot.Installed, "gradle", "", "new class Main$1"},
		{"Main.kt", src + "2b\nmethod extra", hot.Swapped, "gradle", "the class Main$1 was removed", ""},
		{"Main.kt", src + "3\nmethod extra\nnote n", hot.Swapped, "gradle", "a declaration of Main changed", ""},
		{"Main.kt", src + "4\nmethod extra\nnote n\ninline fun x()", hot.Swapped, "gradle", "declares inline functions", ""},
		{"Main.kt", src + "5\nmethod extra\nnote n\n// private inline fun x()", hot.Swapped, "fast", "", ""},
		{"Main.kt", src + "6\nmethod extra\nnote n\n// JvmMultifileClass", hot.Swapped, "gradle", "multi-file class", ""},
		{"Main.kt", src + "7\nmethod extra\nnote n\n// expect fun", hot.Swapped, "gradle", "expect declarations", ""},
		{"Main.kt", src + "8\nmethod extra\nnote n", hot.Swapped, "fast", "", ""},
		{"J.java", "x", hot.NoChange, "gradle", "J.java is Java", ""},
		{"New.kt", "package com.x\nclass Lcom/x/New; 1", hot.Installed, "gradle", "New.kt is new", "new class file"},
	} {
		f.Code(c.name, c.text)
		r := f.do(hot.Apply, true, c.outcome)
		if !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%q: reason %q", c.text, r.Reason)
		}
		f.by(r, c.by, c.why)
		if c.outcome == hot.Installed {
			f.do(hot.Apply, true, hot.NoChange)
		}
	}
	// a file that is new since the model was made takes part from its install on
	f.VM.Loaded["Lcom/x/New;"] = 13
	f.Code("New.kt", "package com.x\nclass Lcom/x/New; 2")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.shows("Lcom/x/New;", "2")
	if err := os.Remove(filepath.Join(f.Root, "phone/src/main/java/New.kt")); err != nil {
		t.Fatal(err)
	}
	// the process gets the installed version back
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "New.kt was deleted")
	f.shows("Lcom/x/New;", "1")
}

func TestFastErrors(t *testing.T) {
	f := setupFast(t, compose, "")
	f.do(hot.Install, false, hot.Installed)
	path := f.Code("Main.kt", src+"2\nsyntax error")
	r := f.do(hot.Apply, true, hot.CompileError)
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].File != path || r.Diagnostics[0].Line != 3 || r.Compiler != "fast" {
		t.Errorf("%+v", r)
	}
	f.Code("Main.kt", src+"3")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.shows(mainSig, "3")

	// the compiler's own failures are Gradle's turn, and the JVM comes back
	f.Set("java.do", "throw")
	f.Code("Main.kt", src+"4")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "crashed: java.lang.IllegalStateException: boo")
	f.Set("java.do", "internal")
	f.Code("Main.kt", src+"5")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "INTERNAL_ERROR")
	f.Set("java.do", "crash")
	f.Code("Main.kt", src+"6")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "crashed (the compiler process ended)")
	f.shows(mainSig, "6")
	f.Code("Main.kt", src+"7")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.shows(mainSig, "7")
	if n := f.Count("java.log", "start"); n != 2 {
		t.Errorf("%d JVMs", n)
	}
	for i := range 3 { // it keeps crashing: off
		f.Set("java.do", "crash")
		f.Code("Main.kt", src+"c"+string(rune('0'+i)))
		f.do(hot.Apply, true, hot.Swapped)
	}
	f.Code("Main.kt", src+"8")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "its JVM ended 3 times")
	f.shows(mainSig, "8")
}

func TestFastIsOff(t *testing.T) {
	for _, c := range []struct{ name, plugin, task, do, why string }{
		{"KSP", compose, "KspAATask", "", "no module can use it"},
		{"kapt", compose, "KaptWithoutKotlincTask", "", "no module can use it"},
		{"plugin", "metro-compiler-1.0.jar", "", "", "no module can use it"},
		{"rewritten classes", compose, "TransformClassesWithAsmTask", "", "no module can use it"},
		{"no answer", "", "", "", "did not tell the compiler arguments"},
		{"other bytes", compose, "", "differ", "differs from Gradle's"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupFast(t, c.plugin, c.task)
			f.Set("java.do", c.do)
			f.do(hot.Install, false, hot.Installed)
			f.Code("Main.kt", src+"2")
			f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", c.why)
			f.shows(mainSig, "2")
		})
	}
}

// A save while the install's build runs may be in the APK or not.
func TestFastSaveDuringInstall(t *testing.T) {
	f := setupFast(t, compose, "")
	f.Set("slow", "400ms")
	go func() {
		time.Sleep(200 * time.Millisecond)
		f.Code("Main.kt", src+"2")
	}()
	f.do(hot.Install, false, hot.Installed)
	f.Set("slow", "")
	// this build had it; the next one is asked all the same
	f.by(f.do(hot.Apply, true, hot.NoChange), "gradle", "the previous change")
	f.Code("Main.kt", src+"1")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	f.shows(mainSig, "1")
}

func TestFastModelCache(t *testing.T) {
	f := setupFast(t, compose, "")
	f.do(hot.Install, false, hot.Installed)
	f.do(hot.Install, false, hot.Installed)
	if n := f.Count("gradle.log", "kunModel"); n != 1 {
		t.Errorf("asked %d times", n)
	}
	f.Write("gradle.properties", "a=b")
	f.do(hot.Apply, true, hot.Installed)
	if n := f.Count("gradle.log", "kunModel"); n != 2 {
		t.Errorf("asked %d times after a change of the build", n)
	}
	f.Code("Main.kt", src+"2")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
}

// Without Wait nobody waits for the JVM.
func TestFastAutoWhileWarming(t *testing.T) {
	f := setupFast(t, compose, "")
	f.c.Wait = false
	f.do(hot.Install, false, hot.Installed)
	for i := range 100 {
		f.Code("Main.kt", src+"n"+string(rune('0'+i%10)))
		r := f.do(hot.Apply, true, hot.Swapped)
		if r.Compiler == "fast" {
			f.shows(mainSig, "n"+string(rune('0'+i%10)))
			return
		}
		f.by(r, "gradle", "warming up")
	}
	t.Error("never ready")
}

func TestFastClose(t *testing.T) {
	f := setupFast(t, compose, "")
	f.do(hot.Install, false, hot.Installed)
	done := make(chan struct{})
	go func() { f.c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hangs")
	}
	if r := f.e.Do(context.Background(), hot.Request{Mode: hot.Apply}); r.Compiler == "fast" && r.Outcome == hot.Swapped {
		t.Errorf("%+v", r)
	}
}

// Stopping a job keeps the warm JVM; the end of the session does not wait for it.
func TestFastStopped(t *testing.T) {
	f := setupFast(t, compose, "")
	f.do(hot.Install, false, hot.Installed)
	f.Code("Main.kt", src+"2")
	f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
	starts := f.Count("java.log", "start")
	for i, cause := range []error{hot.ErrStopped, nil} {
		f.Set("java.do", "slow")
		f.Code("Main.kt", src+"3")
		ctx, cancel := context.WithCancelCause(t.Context())
		time.AfterFunc(200*time.Millisecond, func() { cancel(cause) })
		t0 := time.Now()
		if r := f.e.Do(ctx, hot.Request{Mode: hot.Apply}); r.Outcome != hot.Cancelled {
			t.Fatalf("%+v", r)
		}
		f.shows(mainSig, "2")
		if took := time.Since(t0); cause == nil && took > 600*time.Millisecond {
			t.Error("waited", took)
		}
		if i == 0 {
			f.by(f.do(hot.Apply, true, hot.Swapped), "fast", "")
			f.shows(mainSig, "3")
			if n := f.Count("java.log", "start"); n != starts {
				t.Errorf("%d new JVMs", n-starts)
			}
			f.Code("Main.kt", src+"2")
			f.do(hot.Apply, true, hot.Swapped)
		}
	}
}
