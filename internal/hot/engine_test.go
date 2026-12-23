//go:build !windows

package hot_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/dex/dextest"
	"github.com/Azedevco/kun/internal/hot"
	"github.com/Azedevco/kun/internal/hot/hottest"
	"github.com/Azedevco/kun/internal/project"
)

func TestMain(m *testing.M) { hottest.Main(m, nil) }

type fixture struct {
	*hottest.World
	t *testing.T
	e *hot.Engine
}

func setup(t *testing.T) *fixture {
	w := hottest.New(t)
	p, err := project.Load(w.Root)
	if err != nil {
		t.Fatal(err)
	}
	g := &hot.Gradle{Root: w.Root, Env: []string{"ANDROID_SERIAL=" + hottest.Serial}}
	e := &hot.Engine{
		ADB:     adb.Client{Path: filepath.Join(w.SDK, "platform-tools/adb"), Serial: hottest.Serial},
		Project: p, Module: p.Apps[0], Gradle: g, AppID: p.Apps[0].AppID,
		Compiler: &hot.GradleCompiler{Gradle: g, Project: p, Module: p.Apps[0], D8: project.FindD8(w.SDK), Work: filepath.Join(w.Dir, "work")},
		Log:      func(s string) { t.Log(s) },
		Phase:    func(string) {},
	}
	return &fixture{w, t, e}
}

func (f *fixture) do(mode hot.Mode, auto bool, want string) hot.Result {
	f.t.Helper()
	reports := 0
	f.e.Report = func(hot.Result) { reports++ }
	r := f.e.Do(context.Background(), hot.Request{Mode: mode, Auto: auto, Since: time.Now()})
	if r.Outcome != want || reports != 1 {
		f.t.Fatalf("outcome %s, want %s (%d reports): %+v", r.Outcome, want, reports, r)
	}
	return r
}

// device is the code of a class after the last swap.
func (f *fixture) device(sig string) (code string) {
	f.VM.Lock(func() {
		if b := f.VM.Code[sig]; b != nil {
			code = dextest.Parse(b)[sig]
		}
	})
	return
}

func TestSwapAndUndo(t *testing.T) {
	f := setup(t)
	if r := f.do(hot.Apply, true, hot.NotInstalled); r.OK {
		t.Error("ok without an install")
	}
	f.Code("Other.kt", "class Lcom/x/Other; 1")
	f.do(hot.Install, false, hot.Installed)
	if f.e.AppID != hottest.AppID {
		t.Error("applicationId from the APK metadata:", f.e.AppID)
	}
	f.do(hot.Apply, true, hot.NoChange)

	f.Code("Main.kt", "class Lcom/x/Main; 2")
	r := f.do(hot.Apply, true, hot.Swapped)
	if f.device("Lcom/x/Main;") != "2" || !slices.Equal(r.Classes, []string{"Main"}) || r.Note != "" || r.Timings.SaveToLive == 0 {
		t.Errorf("%+v", r)
	}
	f.do(hot.Apply, true, hot.NoChange) // saved again without a change

	// back to the installed code: the process still runs "2"
	f.Code("Main.kt", "class Lcom/x/Main; 1")
	f.do(hot.Apply, true, hot.Swapped)
	if f.device("Lcom/x/Main;") != "1" {
		t.Error("undo was not swapped in")
	}

	// a restarted process runs the APK's code: everything since the install is due again
	f.Code("Main.kt", "class Lcom/x/Main; 3")
	f.do(hot.Apply, true, hot.Swapped)
	f.Process("4242")
	f.do(hot.Apply, true, hot.Swapped)
	f.Code("Main.kt", "class Lcom/x/Main; 1")
	f.do(hot.Apply, true, hot.Swapped)
	f.Process("4243")
	f.do(hot.Apply, true, hot.NoChange)

	if n := f.Count("gradle.log", "installDebug"); n != 1 {
		t.Errorf("%d installs", n)
	}
	for _, l := range strings.Split(f.Get("adb.log"), "\n") {
		if !strings.HasPrefix(l, "-s "+hottest.Serial+" ") {
			t.Errorf("adb without a device: %s", l)
		}
	}
	if n := f.Count("adb.log", "forward"); n != 0 {
		t.Error("a forwarded port stays when kun is killed")
	}
}

func TestReinstalls(t *testing.T) {
	f := setup(t)
	f.Write("phone/app.properties", "endpoint=1")
	f.Write("keys/server.json", "1")
	f.Write("gradle/extra.gradle.kts", `val f = file("$rootDir/keys/server.json")`)
	f.do(hot.Install, false, hot.Installed)
	for _, c := range []struct {
		name, reason string
		change       func()
	}{
		{"new class in a file", "new class Main$$Lambda0", func() {
			f.Code("Main.kt", "class Lcom/x/Main; 2\nclass Lcom/x/Main$$Lambda0; 1")
		}},
		{"new file", "new class file", func() { f.Code("New.kt", "class Lcom/x/New; 1") }},
		{"class not loaded yet", "New is not loaded", func() { f.Code("New.kt", "class Lcom/x/New; 2") }},
		{"resource", "phone/src/main/res/values/s.xml changed", func() { f.Write("phone/src/main/res/values/s.xml", "<b/>") }},
		{"manifest", "AndroidManifest.xml changed", func() { f.Write("phone/src/main/AndroidManifest.xml", "<manifest/>") }},
		{"catalog", "gradle/libs.versions.toml changed", func() { f.Write("gradle/libs.versions.toml", "x") }},
		{"file read by a script", "phone/app.properties changed", func() { f.Write("phone/app.properties", "endpoint=2") }},
		{"file named in a script", "keys/server.json changed", func() { f.Write("keys/server.json", "2") }},
		{"applied script", "gradle/extra.gradle.kts changed", func() { f.Write("gradle/extra.gradle.kts", "// 2") }},
		{"refused by ART", "method added", func() {
			f.VM.Lock(func() { f.VM.Refuse = 63 })
			f.Code("Main.kt", "class Lcom/x/Main; 5\nclass Lcom/x/Main$$Lambda0; 1")
		}},
	} {
		c.change()
		if r := f.do(hot.Apply, true, hot.Installed); !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: reason %q", c.name, r.Reason)
		}
		f.do(hot.Apply, true, hot.NoChange)
	}
}

// Somebody else installed the app: what kun knows about the device is worth nothing.
func TestForeignInstall(t *testing.T) {
	f := setup(t)
	f.Set("apk", "one")
	f.do(hot.Install, false, hot.Installed)
	f.Code("Main.kt", "class Lcom/x/Main; 2")
	f.do(hot.Apply, true, hot.Swapped)
	f.Process("4242") // only restarted
	f.do(hot.Apply, true, hot.Swapped)
	f.Set("apk", "two") // has "2" in it, which kun cannot know
	f.Process("4243")
	f.Code("Main.kt", "class Lcom/x/Main; 1") // as in kun's own APK
	if r := f.do(hot.Apply, true, hot.Installed); !strings.Contains(r.Reason, "not installed by this session") {
		t.Errorf("%+v", r)
	}
	f.do(hot.Apply, true, hot.NoChange)
}

func TestFailures(t *testing.T) {
	f := setup(t)
	f.do(hot.Install, false, hot.Installed)
	pid := f.Get("pid")

	src := f.Code("Main.kt", "class Lcom/x/Main; 2\nsyntax error")
	r := f.do(hot.Apply, true, hot.CompileError)
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].File != src || r.Diagnostics[0].Line != 2 || r.OK {
		t.Errorf("%+v", r)
	}
	// also when the change needs an install
	f.Write("phone/src/main/res/values/s.xml", "<c/>")
	f.do(hot.Apply, true, hot.CompileError)
	if f.Get("pid") != pid {
		t.Error("the app was touched")
	}
	f.Write("phone/src/main/res/values/s.xml", "<a/>")
	f.Code("Main.kt", "class Lcom/x/Main; 3")
	f.do(hot.Apply, true, hot.Swapped)

	// an unexpected VM error: an automatic apply only reports it, an explicit one installs
	f.VM.Lock(func() { f.VM.Refuse = 112 })
	f.Code("Main.kt", "class Lcom/x/Main; 4")
	f.do(hot.Apply, true, hot.Failed)
	f.do(hot.Apply, false, hot.Installed)
	f.VM.Lock(func() { f.VM.Refuse = 0 })

	// an app that is not running is only started on request
	f.Process("")
	f.Code("Main.kt", "class Lcom/x/Main; 5")
	f.do(hot.Apply, true, hot.NotRunning)
	f.do(hot.Apply, false, hot.Installed)
	if f.Get("pid") == "" {
		t.Error("not started")
	}
}

func TestNotes(t *testing.T) {
	f := setup(t)
	f.VM.Lock(func() { f.VM.Compose = false })
	f.do(hot.Install, false, hot.Installed)
	f.Code("Main.kt", "class Lcom/x/Main; 2")
	if r := f.do(hot.Apply, true, hot.Swapped); !strings.Contains(r.Note, "not a Compose app") {
		t.Errorf("%+v", r)
	}
	f.do(hot.Restart, false, hot.Restarted)
	if f.Count("adb.log", "0x04000000") != 1 {
		t.Error("activity not restarted")
	}
}

func TestCancel(t *testing.T) {
	f := setup(t)
	f.Set("slow", "20s")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	f.e.Report = func(hot.Result) {}
	t0 := time.Now()
	if r := f.e.Do(ctx, hot.Request{Mode: hot.Install}); r.Outcome != hot.Cancelled || time.Since(t0) > 5*time.Second {
		t.Errorf("%v %+v", time.Since(t0), r)
	}
}

func TestAffects(t *testing.T) {
	p := &project.Project{Root: "/p", Modules: []project.Module{{Path: "phone", Dir: "phone"}, {Path: "tv", Dir: "tv"}, {Path: "shared", Dir: "shared"}}}
	p.Apps = p.Modules[:2]
	for path, want := range map[string]bool{
		"phone/src/main/java/A.kt":          true,
		"phone/src/debug/java/A.kt":         true,
		"phone/src/test/java/A.kt":          false,
		"phone/src/androidTest/java/A.kt":   false,
		"tv/src/main/java/A.kt":             false,
		"shared/src/commonMain/kotlin/A.kt": true,
		"shared/src/androidMain/res/a.xml":  true,
		"shared/src/iosMain/kotlin/A.kt":    false,
		"shared/src/jvmMain/kotlin/A.kt":    false,
		"buildSrc/src/main/kotlin/P.kt":     true,
		"settings.gradle.kts":               true,
	} {
		if got := hot.Affects(p, p.Apps[0], "/p/"+path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}
