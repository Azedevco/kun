//go:build !windows

package hot_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/hot"
)

// Other always has a constant: to change it is work for Gradle, to remove it for a reinstall.
const constA = "\nconst A 1"

// literalFixture has an app with the literals "a" (Main) and "x" (Other), ready for edits.
func literalFixture(t *testing.T) *fastFixture {
	f := setupFast(t, compose, "")
	f.Code("Main.kt", src+`"a"`)
	f.Code("Other.kt", other+`"x"`+constA)
	f.do(hot.Install, false, hot.Installed)
	f.c.Ready(context.Background())
	f.e.Report = func(hot.Result) {}
	t.Cleanup(f.e.Close)
	return f
}

func (f *fastFixture) try() (hot.Result, bool, bool) {
	return f.e.TryLiteral(context.Background(), hot.Request{Mode: hot.Apply, Auto: true, Since: time.Now()})
}

// literal applies an edit the fast way.
func (f *fastFixture) literal(classes ...string) hot.Result {
	f.t.Helper()
	r, done, _ := f.try()
	if !done || r.Compiler != hot.Literal || r.Outcome != hot.Swapped || r.Verify != "pending" || r.Note != "" || !slices.Equal(r.Classes, classes) {
		f.t.Fatalf("done %v: %+v", done, r)
	}
	f.running()
	return r
}

// slower expects that the literal path refuses.
func (f *fastFixture) slower(why string) {
	f.t.Helper()
	r, done, same := f.try()
	if done || same || len(r.Skipped) != 1 || !strings.Contains(r.Skipped[0].Reason, why) {
		f.t.Fatalf("done %v, same %v, want %q: %+v", done, same, why, r)
	}
	f.running()
}

// running: the app is never left stopped, or with a breakpoint.
func (f *fastFixture) running() {
	f.t.Helper()
	f.VM.Lock(func() {
		if f.VM.Suspended || f.VM.Breakpoint {
			f.t.Fatal("the app is stopped")
		}
	})
}

func (f *fastFixture) check(outcome string) *hot.Verified {
	f.t.Helper()
	v := f.e.Check(context.Background())
	if v == nil && outcome != "" || v != nil && v.Outcome != outcome {
		f.t.Fatalf("want %q: %+v", outcome, v)
	}
	f.running()
	return v
}

func TestLiteralEdits(t *testing.T) {
	f := literalFixture(t)
	builds := f.Count("gradle.log", ":phone:")
	if _, done, same := f.try(); done || !same {
		t.Fatal("nothing changed")
	}
	f.Code("Main.kt", src+`"b"`)
	if r := f.literal("Main"); r.Remember != hot.RememberPartly || r.Timings.SaveToLive > 2000 {
		t.Errorf("%+v", r)
	}
	f.shows(mainSig, `"b"`)
	if _, done, same := f.try(); done || !same {
		t.Fatal("already applied")
	}

	// on top of each other, two files at once, and back to every earlier text
	f.Code("Other.kt", other+`"y"`+constA)
	f.literal("Other")
	f.Code("Main.kt", src+`"c"`)
	f.Code("Other.kt", other+`"z"`+constA)
	f.literal("Main", "Other")
	f.shows(mainSig, `"c"`)
	f.shows("Lcom/x/Other;", `"z"`)
	f.Code("Main.kt", src+`"b"`)
	f.literal("Main")
	f.Code("Main.kt", src+`"a"`)
	f.Code("Other.kt", other+`"x"`+constA)
	f.literal("Main", "Other")
	f.shows(mainSig, `"a"`)
	f.shows("Lcom/x/Other;", `"x"`)

	f.VM.Lock(func() {
		if f.VM.Sessions != 1 || !slices.Equal(f.VM.Calls[:2], []string{"invalidate 1", "invalidate 2"}) || slices.Contains(f.VM.Calls, "save") {
			t.Error(f.VM.Sessions, f.VM.Calls)
		}
	})
	f.check(hot.Confirmed)
	f.check("") // there is nothing to say twice
	f.do(hot.Apply, true, hot.NoChange)
	if n := f.Count("gradle.log", ":phone:"); n != builds {
		t.Error("Gradle ran")
	}
}

// What the engine believes about the device stays right whoever compiles next.
func TestLiteralThenOthers(t *testing.T) {
	f := literalFixture(t)
	both := func(main, other string) {
		t.Helper()
		f.shows(mainSig, main)
		f.shows("Lcom/x/Other;", other)
	}
	f.VM.Lock(func() { f.VM.Code[mainSig], f.VM.Code["Lcom/x/Other;"] = nil, nil })

	// not verified yet, then an edit that only a compiler can do
	f.Code("Main.kt", src+`"b"`)
	f.literal("Main")
	f.Code("Other.kt", other+"1"+constA)
	f.slower("more than literals changed")
	r := f.do(hot.Apply, true, hot.Swapped)
	f.by(r, "fast", "")
	if r.Skipped[0].Compiler != hot.Literal || !slices.Equal(r.Classes, []string{"Other"}) {
		t.Errorf("%+v", r) // Main is what the compiler makes: not pushed again
	}
	both(`"b"`, "1")
	f.check("")

	// literal, then Gradle
	f.Code("Main.kt", src+`"c"`)
	f.literal("Main")
	f.Code("Other.kt", other+"2\nconst A 5")
	f.by(f.do(hot.Apply, true, hot.Swapped), "gradle", "Other changed")
	both(`"c"`, "2")

	// literal back to the installed text, then a compiler that sees no difference to the APK
	f.Code("Main.kt", src+`"a"`)
	f.literal("Main")
	f.Code("Other.kt", other+"3\nconst A 5")
	f.do(hot.Apply, true, hot.Swapped)
	both(`"a"`, "3")
	f.do(hot.Apply, true, hot.NoChange)

	// a compile error leaves the literal edit, and the next literal edit waits for the fix
	f.Code("Main.kt", src+`"d"`)
	f.literal("Main")
	f.Code("Other.kt", "oops")
	f.slower("more than literals")
	f.do(hot.Apply, true, hot.CompileError)
	both(`"d"`, "3")
	f.Code("Other.kt", other+"3\nconst A 5")
	if _, _, same := f.try(); !same {
		t.Error("undone")
	}
	f.Code("Main.kt", src+`"e"`)
	f.literal("Main")

	// a reinstall: everything is the APK's
	f.Write("phone/src/main/res/values/s.xml", "<b/>")
	f.slower("s.xml changed")
	f.do(hot.Apply, true, hot.Installed)
	f.check("")
	f.do(hot.Apply, true, hot.NoChange)
	f.Code("Main.kt", src+`"f"`)
	f.literal("Main")
	f.check(hot.Confirmed)
	both(`"f"`, "3")
}

func TestLiteralIsWrong(t *testing.T) {
	f := literalFixture(t)
	f.Set("java.do", "wrong")
	f.Code("Main.kt", src+`"b"`)
	f.literal("Main")
	v := f.check(hot.Corrected)
	if !slices.Equal(v.Classes, []string{"Main"}) || v.Reason == "" || v.Remember != hot.RememberPartly {
		t.Errorf("%+v", v)
	}
	f.check("")
	f.do(hot.Apply, true, hot.NoChange)

	// it cannot even be compiled
	f.Set("java.do", "")
	f.Code("Main.kt", src+`"c"`)
	f.slower("not found") // in the corrected class
	f.do(hot.Apply, true, hot.Swapped)
	f.Code("Main.kt", src+`"d"`)
	f.literal("Main")
	f.Code("Main.kt", src+"\"d\"\nsyntax error")
	if v := f.check(hot.CompileError); len(v.Diagnostics) != 1 || v.Errors != 1 {
		t.Errorf("%+v", v)
	}
	f.shows(mainSig, `"d"`)
}

// Everything that can happen to the process and the connection between two edits.
func TestLiteralReconnects(t *testing.T) {
	f := literalFixture(t)
	f.Code("Main.kt", src+`"b"`)
	f.literal("Main")
	forget := func() { f.VM.Lock(func() { clear(f.VM.Code) }) }

	// a new process runs the APK's code: all edits since are due
	forget()
	f.Process("4242")
	f.Code("Other.kt", other+`"y"`+constA)
	f.literal("Main", "Other")
	f.shows(mainSig, `"b"`)
	f.shows("Lcom/x/Other;", `"y"`)

	// only the connection was lost (adb kill-server, a cable)
	f.VM.Kick()
	f.Code("Main.kt", src+`"c"`)
	if r, done, _ := f.try(); !done {
		// it was lost in the middle of the push: only a compiled version is certain
		if !strings.Contains(r.Skipped[0].Reason, "connection was lost") {
			t.Fatalf("%+v", r)
		}
		f.do(hot.Apply, true, hot.Swapped)
	}
	f.shows(mainSig, `"c"`)
	f.running()

	// the process ends, and is started again by an apply
	f.Process("")
	f.Code("Main.kt", src+`"d"`)
	f.slower("not running")
	f.do(hot.Apply, true, hot.NotRunning)
	f.Process("4243")
	forget()
	f.literal("Main", "Other")
	f.shows(mainSig, `"d"`)

	// another debugger has the process
	f.e.Close()
	other := f.VM.Attach(t)
	f.Code("Main.kt", src+`"e"`)
	f.slower("another debugger")
	if r := f.do(hot.Apply, true, hot.Failed); !strings.Contains(r.Reason, "another debugger") {
		t.Errorf("%+v", r)
	}
	other.Close()
	time.Sleep(50 * time.Millisecond)
	f.literal("Main")
	f.shows(mainSig, `"e"`)

	// the main thread does not come: the code is there, the screen is not
	f.VM.Lock(func() { f.VM.Deaf = true })
	f.Code("Main.kt", src+`"f"`)
	r, done, _ := f.try()
	if !done || !strings.Contains(r.Note, "did not wake up") {
		t.Errorf("%+v", r)
	}
	f.running()
	f.VM.Lock(func() { f.VM.Deaf = false })

	// the VM refuses it: the slower ways get it, and what runs is still known
	f.VM.Lock(func() { f.VM.Refuse = 112 })
	f.Code("Main.kt", src+`"g"`)
	f.slower("not accepted")
	f.VM.Lock(func() { f.VM.Refuse = 0 })
	f.do(hot.Apply, true, hot.Swapped)
	f.shows(mainSig, `"g"`)
	f.check(hot.Confirmed)
}

// Without a debugger's detach (kun was killed) the app runs on.
func TestKilledWhileParked(t *testing.T) {
	f := literalFixture(t)
	f.Code("Main.kt", src+`"b"`)
	f.literal("Main")
	f.VM.Lock(func() { f.VM.Suspended, f.VM.Breakpoint = true, true })
	f.VM.Kick()
	time.Sleep(50 * time.Millisecond)
	f.running()
}

// A literal edit does not wait for a build, and a build that it overtook is not applied.
func TestLiteralDuringBuild(t *testing.T) {
	f := literalFixture(t)
	f.Set("slow", "1500ms")
	f.Code("Other.kt", other+"\"x\"\nconst A 2")
	done := make(chan hot.Result, 1)
	go func() {
		done <- f.e.Do(context.Background(), hot.Request{Mode: hot.Apply, Auto: true})
	}()
	for f.Count("gradle.log", "dexBuilderDebug") < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	f.Code("Other.kt", other+`"x"`+constA)
	f.Code("Main.kt", src+`"b"`)
	f.literal("Main")
	select {
	case <-done:
		t.Fatal("the literal edit waited")
	default:
	}
	f.Set("slow", "")
	if r := <-done; r.Outcome != hot.NoChange { // compiled again: the first result was too old
		t.Errorf("%+v", r)
	}
	f.shows(mainSig, `"b"`)
	f.do(hot.Apply, true, hot.NoChange)
}

// TestUndoneDuringBuild: Gradle reads a version that is gone when it is done, and the source
// is what it was when it started.
func TestUndoneDuringBuild(t *testing.T) {
	f := literalFixture(t)
	f.Set("slow", "400ms")
	f.Set("hold", "400ms")
	f.Code("Other.kt", other+"\"x\"\nconst A 2")
	done := make(chan hot.Result, 1)
	go func() {
		done <- f.e.Do(context.Background(), hot.Request{Mode: hot.Apply, Auto: true})
	}()
	for f.Count("gradle.log", "dexBuilderDebug") < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	f.Code("Main.kt", src+`"b"`)
	time.Sleep(600 * time.Millisecond)
	f.Code("Main.kt", src+`"a"`)
	if r := <-done; r.Outcome != hot.Swapped {
		t.Fatalf("%+v", r)
	}
	f.shows(mainSig, `"b"`)
	f.Set("slow", "")
	f.Set("hold", "")
	f.slower("not certain")
	f.do(hot.Apply, true, hot.Swapped)
	f.shows(mainSig, `"a"`)
}

// Stop while a literal is patched: nothing changes, and the JVM stays.
func TestLiteralStopped(t *testing.T) {
	f := literalFixture(t)
	starts := f.Count("java.log", "start")
	f.Code("Main.kt", src+`"b"`)
	f.Set("java.do", "slow")
	ctx, cancel := context.WithCancelCause(t.Context())
	time.AfterFunc(200*time.Millisecond, func() { cancel(hot.ErrStopped) })
	if r := f.e.Do(ctx, hot.Request{Mode: hot.Apply}); r.Outcome != hot.Cancelled {
		t.Fatalf("%+v", r)
	}
	f.running()
	f.literal("Main")
	f.shows(mainSig, `"b"`)
	if n := f.Count("java.log", "start"); n != starts {
		t.Errorf("%d new JVMs", n-starts)
	}
}
