package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/applog"
)

// fakes sets up a project whose gradlew prints the file "gradle.out" and exits with the
// number in "gradle.code", and an SDK whose adb answers like a device.
func fakes(t *testing.T) (proj string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fakes are shell scripts")
	}
	proj = resolved(t.TempDir())
	put(t, filepath.Join(proj, "settings.gradle.kts"), "rootProject.name = \"Demo\"\ninclude(\":app\")\ninclude(\":lib\")\ninclude(\":odd\")\n")
	put(t, filepath.Join(proj, "app/build.gradle.kts"), "plugins { id(\"com.android.application\") }\nandroid {\n  defaultConfig {\n    applicationId = \"dev.demo\"\n  }\n}\n")
	put(t, filepath.Join(proj, "lib/build.gradle.kts"), "plugins {\n    kotlin(\"jvm\")\n}\n")
	put(t, filepath.Join(proj, "odd/build.gradle.kts"), "plugins { id(\"my.convention\") }\n")
	put(t, filepath.Join(proj, "gradlew"), `#!/bin/sh
cd "$(dirname "$0")"
echo "$@" > gradle.args
echo "$ANDROID_SERIAL" > gradle.serial
cat gradle.out 2>/dev/null
exit $(cat gradle.code 2>/dev/null || echo 0)
`)
	sdk := t.TempDir()
	put(t, filepath.Join(sdk, "platform-tools/adb"), `#!/bin/sh
echo "$@" >> "`+sdk+`/adb.log"
case "$*" in
"devices -l") cat "`+sdk+`/devices" ;;
*"emu avd name") printf 'Pixel_Fake\r\nOK\r\n' ;;
*"emu kill") printf 'List of devices attached\n' > "`+sdk+`/devices" ;;
*resolve-activity*) echo "dev.demo/.MainActivity" ;;
*"getprop ro.build.version.sdk") echo 34 ;;
*"getprop sys.boot_completed") echo 1 ;;
*"am start"*) echo "Status: ok" ;;
*"pidof dev.demo") [ ! -e "`+sdk+`/crashed" ] && echo 4321 ;;
*"list packages -U"*) echo "package:dev.demo.other uid:10001"; echo "package:dev.demo uid:10002" ;;
*"logcat -d"*"--uid=10002"*) cat "`+sdk+`/log" ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	put(t, filepath.Join(sdk, "devices"), "List of devices attached\nemulator-5599 device product:x model:Fake_Phone transport_id:1\n")
	t.Setenv("ANDROID_HOME", sdk)
	t.Setenv("ANDROID_SERIAL", "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("ANDROID_AVD_HOME", t.TempDir())
	return proj
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestBuildErrors(t *testing.T) {
	proj := fakes(t)
	src := filepath.Join(proj, "app/src/main/java/A.kt")
	put(t, filepath.Join(proj, "gradle.code"), "1")
	put(t, filepath.Join(proj, "gradle.out"), `> Task :app:compileDebugKotlin FAILED
w: file://`+src+`:2:1 Unused.
e: file://`+src+`:3:9 Unresolved reference 'x'.
e: file://`+src+`:4:2 None of the following candidates is applicable:
fun f(a: Int)

FAILURE: Build failed with an exception.

* What went wrong:
Execution failed for task ':app:compileDebugKotlin'.
> Compilation error. See log for more details

* Try:
> Run with --stacktrace option to get the stack trace.
BUILD FAILED in 1s
`)
	code, out, errOut := kun(t, proj, "build", "--", "--info")
	if code != 1 || errOut != "kun: 2 errors\n" || !strings.HasPrefix(out, "app/src/main/java/A.kt:3:9: error: Unresolved reference 'x'.\napp/src/main/java/A.kt:4:2: error: None") || strings.Contains(out, "What went wrong") || strings.Contains(out, "Unused") {
		t.Errorf("%d\n%s\n%s", code, out, errOut)
	}
	if got := read(t, filepath.Join(proj, "gradle.args")); got != ":app:assembleDebug --info --console=plain" {
		t.Errorf("gradle %s", got)
	}
	a := askJSON(t, proj, 1, "build", "--release")
	if len(a.Diagnostics) != 3 || a.Diagnostics[0].File != src || a.Diagnostics[0].Line != 3 || a.Diagnostics[0].Col != 9 || a.Diagnostics[2].Severity != "warning" {
		t.Errorf("%+v", a)
	}
	if got := read(t, filepath.Join(proj, "gradle.args")); !strings.HasPrefix(got, ":app:assembleRelease ") {
		t.Errorf("gradle %s", got)
	}
	// --verbose shows everything, but never on the stdout of --json
	_, out, _ = kun(t, proj, "build", "--verbose")
	if !strings.Contains(out, "BUILD FAILED") {
		t.Error("no raw output")
	}
	_, out, errOut = kun(t, proj, "build", "--verbose", "--json")
	if strings.Count(out, "\n") != 1 || !strings.Contains(errOut, "BUILD FAILED") {
		t.Errorf("%s\n%s", out, errOut)
	}

	// not a compile error: Gradle's own words, and what to do
	put(t, filepath.Join(proj, "gradle.out"), "FAILURE: Build failed with an exception.\n\n* What went wrong:\nExecution failed for task ':app:installDebug'.\n> INSTALL_FAILED_UPDATE_INCOMPATIBLE: signatures do not match\n\n* Try:\n> x\n")
	code, _, errOut = kun(t, proj, "install")
	if code != 1 || !strings.Contains(errOut, "UPDATE_INCOMPATIBLE") || !strings.Contains(errOut, "fix: ") || !strings.Contains(errOut, "adb uninstall dev.demo") {
		t.Errorf("%d %s", code, errOut)
	}
}

func TestBuildAndRun(t *testing.T) {
	proj := fakes(t)
	apk := filepath.Join(proj, "app/build/outputs/apk/debug/app-debug.apk")
	put(t, apk, "0123")
	put(t, filepath.Join(filepath.Dir(apk), "output-metadata.json"), `{"applicationId":"dev.demo","variantName":"debug","elements":[{"outputFile":"app-debug.apk"}]}`)
	if a := askJSON(t, proj, 0, "build"); len(a.APKs) != 1 || a.APKs[0].Path != apk || a.APKs[0].Bytes != 4 || a.Diagnostics == nil {
		t.Errorf("%+v", a)
	}
	if a := askJSON(t, filepath.Join(proj, "app"), 0, "run"); a.Device != "emulator-5599" || a.AppID != "dev.demo" {
		t.Errorf("%+v", a)
	}
	if got := read(t, filepath.Join(proj, "gradle.args")) + " " + read(t, filepath.Join(proj, "gradle.serial")); got != ":app:installDebug --console=plain emulator-5599" {
		t.Errorf("gradle %s", got)
	}
	if log := read(t, filepath.Join(os.Getenv("ANDROID_HOME"), "adb.log")); !strings.Contains(log, "-s emulator-5599 shell am start") {
		t.Error(log)
	}
	code, out, _ := kun(t, proj, "run")
	if code != 0 || !strings.Contains(out, "installed dev.demo on Fake Phone (emulator-5599)") || !strings.HasSuffix(out, "started dev.demo\n") {
		t.Errorf("%d %s", code, out)
	}
	put(t, filepath.Join(os.Getenv("ANDROID_HOME"), "crashed"), "")
	if a := askJSON(t, proj, 1, "run"); !strings.Contains(a.Error, "crashed") {
		t.Errorf("%+v", a)
	}
	askJSON(t, proj, 0, "clean")

	askJSON(t, proj, exitUsage, "build", "--module", "nope")
	askJSON(t, proj, exitSetup, "run", "--device", "nope")
	put(t, filepath.Join(os.Getenv("ANDROID_HOME"), "devices"), "List of devices attached\na device model:A\nb device model:B\n")
	if a := askJSON(t, proj, exitUsage, "run"); !strings.Contains(a.Error, "--device: A (a), B (b)") {
		t.Errorf("%+v", a)
	}
	put(t, filepath.Join(os.Getenv("ANDROID_HOME"), "devices"), "List of devices attached\na unauthorized\n")
	if a := askJSON(t, proj, exitSetup, "run"); !strings.Contains(a.Error, "not authorized") {
		t.Errorf("%+v", a)
	}
}

func TestTests(t *testing.T) {
	proj := fakes(t)
	if a := askJSON(t, proj, 0, "test"); a.Tests.Total != 0 || a.Tests.Failures == nil {
		t.Errorf("%+v", a)
	}
	put(t, filepath.Join(proj, "app/src/test/java/ATest.kt"), "package dev.demo\n")
	src := filepath.Join(proj, "lib/src/test/kotlin/BTest.kt")
	put(t, src, "package dev.lib\n")
	put(t, filepath.Join(proj, "app/build/test-results/testDebugUnitTest/TEST-a.xml"), `<testsuite><testcase name="stale" classname="dev.demo.ATest"><failure message="old"/></testcase></testsuite>`)
	put(t, filepath.Join(proj, "lib/build/test-results/test/TEST-b.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<testsuite name="dev.lib.BTest" tests="4">
  <testcase name="good()" classname="dev.lib.BTest" time="0.1"/>
  <testcase name="later" classname="dev.lib.BTest"><skipped/></testcase>
  <testcase name="adds two numbers()" classname="dev.lib.BTest"><failure message="expected:&lt;1&gt; but was:&lt;2&gt;" type="x">x: expected:&lt;1&gt; but was:&lt;2&gt;
	at org.junit.Assert.fail(Assert.java:89)
	at dev.lib.BTest.adds two numbers(BTest.kt:7)
	at java.base/java.lang.reflect.Method.invoke(Method.java:569)
</failure></testcase>
</testsuite>`)
	put(t, filepath.Join(proj, "gradle.code"), "1")
	put(t, filepath.Join(proj, "gradle.out"), "> Task :app:testDebugUnitTest NO-SOURCE\n> Task :lib:test\n\nBTest > adds two numbers() FAILED\n\n> Task :lib:test FAILED\n\n* What went wrong:\nExecution failed for task ':lib:test'.\n> There were failing tests.\n\n* Try:\n")
	a := askJSON(t, proj, 1, "test")
	if a.Tests.Total != 3 || a.Tests.Failed != 1 || a.Tests.Skipped != 1 || a.Tests.Passed != 1 || a.Error != "3 tests, 1 failed, 1 skipped" {
		t.Fatalf("%+v", a)
	}
	if f := a.Tests.Failures[0]; f.File != src || f.Line != 7 || f.Name != "adds two numbers" || f.Class != "dev.lib.BTest" {
		t.Errorf("%+v", f)
	}
	code, out, _ := kun(t, proj, "test")
	if code != 1 || !strings.Contains(out, "lib/src/test/kotlin/BTest.kt:7:1: error: dev.lib.BTest.adds two numbers: expected:<1> but was:<2>") {
		t.Errorf("%d %s", code, out)
	}
	if got := read(t, filepath.Join(proj, "gradle.args")); got != "--continue :app:testDebugUnitTest :lib:test --console=plain" {
		t.Errorf("gradle %s", got)
	}

	// a filter that matches nothing is a failure
	put(t, filepath.Join(proj, "gradle.code"), "0")
	put(t, filepath.Join(proj, "gradle.out"), "")
	if a := askJSON(t, proj, 1, "test", "Nope"); !strings.Contains(a.Error, "no test matches") {
		t.Errorf("%+v", a)
	}
	if got := read(t, filepath.Join(proj, "gradle.args")); !strings.Contains(got, ":app:testDebugUnitTest --tests *Nope* :lib:test --tests *Nope*") {
		t.Errorf("gradle %s", got)
	}
	// a module nobody understands is named, not skipped in silence
	put(t, filepath.Join(proj, "odd/src/test/kotlin/C.kt"), "")
	if a := askJSON(t, proj, 0, "test"); len(a.NotTested) != 1 || a.NotTested[0] != ":odd" {
		t.Errorf("%+v", a)
	}
}

func TestLogs(t *testing.T) {
	proj := fakes(t)
	src := filepath.Join(proj, "app/src/main/java/Main.kt")
	put(t, src, "package dev.demo\n")
	put(t, filepath.Join(os.Getenv("ANDROID_HOME"), "log"), `--------- beginning of main
12-23 01:02:03.456  1234  1250 D Tag     : hello: world
12-23 01:02:04.000  1234  1234 E AndroidRuntime: java.lang.IllegalStateException: boom
12-23 01:02:04.000  1234  1234 E AndroidRuntime: 	at dev.demo.MainKt.f(Main.kt:12)
12-23 01:02:04.000  1234  1234 E AndroidRuntime: 	at android.app.Activity.x(Activity.java:1)
`)
	code, out, errOut := kun(t, proj, "logs", "--no-follow", "--lines", "3")
	want := "01:02:04.000 E AndroidRuntime: java.lang.IllegalStateException: boom\n" +
		"01:02:04.000 E AndroidRuntime: \tat dev.demo.MainKt.f(app/src/main/java/Main.kt:12)\n" +
		"01:02:04.000 E AndroidRuntime: \tat android.app.Activity.x(Activity.java:1)\n"
	if code != 0 || out != want {
		t.Errorf("%d %s %s", code, out, errOut)
	}
	_, out, _ = kun(t, proj, "logs", "--no-follow", "--json", "--level", "d")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], `"event":"app_log","time":"12-23 01:02:03.456","pid":1234,"level":"D","tag":"Tag","text":"hello: world","file":"","line":0`) || !strings.Contains(lines[2], `"file":"`+src+`","line":12`) {
		t.Errorf("%s", out)
	}
	if s := logLine(applog.Line{Time: "1 2", Level: "E", Tag: "T", Text: "at a.B.c(B.kt:1)"}, "x/B.kt", 1, true); !strings.Contains(s, "\x1b[31mE\x1b[0m") || !strings.HasSuffix(s, "\x1b[1m(x/B.kt:1)\x1b[0m") {
		t.Errorf("%q", s)
	}
}

func TestEmulators(t *testing.T) {
	proj := fakes(t)
	sdk := os.Getenv("ANDROID_HOME")
	put(t, filepath.Join(os.Getenv("ANDROID_AVD_HOME"), "Pixel_Fake.ini"), "")
	put(t, filepath.Join(os.Getenv("ANDROID_AVD_HOME"), "Other.ini"), "")
	a := askJSON(t, proj, 0, "emulator")
	if len(a.Emulators) != 2 || a.Emulators[0].Running || !a.Emulators[1].Running || a.Emulators[1].Serial != "emulator-5599" || a.Emulators[1].ByKun {
		t.Errorf("%+v", a.Emulators)
	}
	// not ours: only by name
	if a := askJSON(t, proj, 0, "emulator", "stop"); len(a.Stopped) != 0 {
		t.Errorf("%+v", a)
	}
	askJSON(t, proj, 1, "emulator", "stop", "Other")
	askJSON(t, proj, 2, "emulator", "start")
	askJSON(t, proj, 2, "emulator", "start", "Nope")
	if a := askJSON(t, proj, 0, "emulator", "start", "Pixel_Fake"); a.Serial != "emulator-5599" {
		t.Errorf("%+v", a)
	}
	if a := askJSON(t, proj, 0, "emulator", "stop", "Pixel_Fake"); len(a.Stopped) != 1 {
		t.Errorf("%+v", a)
	}

	// one that dies says why
	put(t, filepath.Join(sdk, "emulator/emulator"), "#!/bin/sh\necho 'ERROR | no KVM'\nexit 1\n")
	os.WriteFile(filepath.Join(sdk, "platform-tools/adb"), []byte("#!/bin/sh\ncase \"$*\" in 'devices -l') cat '"+sdk+"/devices' ;; *) exit 1 ;; esac\n"), 0o755)
	if a := askJSON(t, proj, 1, "emulator", "start", "Other"); !strings.Contains(a.Error, "no KVM") {
		t.Errorf("%+v", a)
	}

	// one that kun started is stopped without a name; it outlives the command
	adb := `#!/bin/sh
s=$(ls "` + sdk + `/run" 2>/dev/null)
case "$*" in
"devices -l") echo "List of devices attached"; [ -n "$s" ] && echo "$s device model:Fake" ;;
*"emu avd name") printf 'Other\r\nOK\r\n' ;;
*"getprop sys.boot_completed") [ -n "$s" ] && echo 1 ;;
*"emu kill") kill $(cat "` + sdk + `/run/$s"); rm "` + sdk + `/run/$s" ;;
esac
exit 0
`
	put(t, filepath.Join(sdk, "platform-tools/adb"), adb)
	put(t, filepath.Join(sdk, "emulator/emulator"), "#!/bin/sh\necho \"$@\" > '"+sdk+"/emu.args'\nmkdir -p '"+sdk+"/run'\necho $$ > '"+sdk+"/run/emulator-'$4\nexec sleep 60\n")
	a = askJSON(t, proj, 0, "emulator", "start", "Other", "--headless")
	if args := read(t, filepath.Join(sdk, "emu.args")); !strings.HasPrefix(args, "-avd Other -port ") || !strings.Contains(args, "-no-window") {
		t.Error(args)
	}
	if l := askJSON(t, proj, 0, "emulator", "list"); !l.Emulators[0].ByKun {
		t.Errorf("%+v", l.Emulators)
	}
	if s := askJSON(t, proj, 0, "emulator", "stop"); len(s.Stopped) != 1 || s.Stopped[0] != a.Serial {
		t.Errorf("%+v", s)
	}
}

func TestDoctor(t *testing.T) {
	proj := fakes(t)
	a := askJSON(t, proj, 1, "doctor")
	status := map[string]finding{}
	for _, c := range a.Checks {
		status[c.Name] = c
		if c.Status != "ok" && c.Fix == "" {
			t.Errorf("no fix for %+v", c)
		}
	}
	for name, want := range map[string]string{"adb": "fail", "build-tools": "fail", "sdk": "ok", "device": "ok", "project": "ok", "module": "ok"} {
		if status[name].Status != want {
			t.Errorf("%s: %+v", name, status[name])
		}
	}
	if distroOf("NAME=x\nID=manjaro\nID_LIKE=\"arch\"\n") != "arch" || distroOf("ID=linuxmint\nID_LIKE=\"ubuntu debian\"") != "debian" || distroOf("") != "" {
		t.Error("distroOf")
	}
	for tool := range fixes {
		for _, h := range []system{{"linux", "arch"}, {"linux", "debian"}, {"linux", "fedora"}, {"linux", ""}, {"darwin", ""}, {"windows", ""}} {
			if h.fix(tool) == "" {
				t.Errorf("%s on %v", tool, h)
			}
		}
	}
}
