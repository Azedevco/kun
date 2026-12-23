// Package e2e drives the real binary against a real device:
//
//	KUN_E2E_DEVICE=emulator-5554 KUN_E2E_WRAPPER=/path/to/any/gradle/project \
//	    go test ./e2e -v -timeout 15m
//
// The sample apps from testdata/ are copied to a temporary directory; the Gradle wrapper is
// taken from KUN_E2E_WRAPPER. Skipped without these variables. The apps
// dev.kun.sample and dev.kun.kmp are installed on that device and removed at the
// end.
package e2e

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

type event struct {
	V       int    `json:"v"`
	Event   string `json:"event"`
	State   string `json:"state"`
	Text    string `json:"text"`
	Source  string `json:"source"`
	Action  string `json:"action"`
	Outcome string `json:"outcome"`
	OK      bool   `json:"ok"`
	Reason  string `json:"reason"`
	Note    string `json:"note"`

	Compiler string `json:"compiler"`
	Fallback string `json:"fallback"`

	Remember string `json:"remember"`
	Verify   string `json:"verify"`
	Skipped  []struct{ Compiler, Reason string }

	Classes []string
	Timings map[string]int64 `json:"timings"`

	Diagnostics []struct {
		File, Severity, Message string
		Line, Col               int
	} `json:"diagnostics"`
	raw string
}

type harness struct {
	t      *testing.T
	serial string
	appID  string
	dir    string
	bin    string
	env    []string
	events chan event
	state  string      // the last one read
	log    chan string // lines of the app's log, live
	cmd    *exec.Cmd   // the session
	ready  chan bool   // closed when its fast compiler is ready
}

func (h *harness) adb(args ...string) string {
	out, _ := exec.Command("adb", append([]string{"-s", h.serial}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out))
}

func (h *harness) wait(what string, d time.Duration, f func(event) bool) event {
	h.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case e, ok := <-h.events:
			if !ok {
				h.t.Fatalf("session ended while waiting for %s", what)
			}
			if e.V != 1 {
				h.t.Fatalf("no protocol version: %s", e.raw)
			}
			if e.Event == "error" {
				h.t.Fatalf("error: %s", e.Text)
			}
			if e.Event == "state" {
				h.state = e.State
			}
			if f(e) {
				return e
			}
		case <-deadline:
			h.t.Fatalf("timeout waiting for %s", what)
		}
	}
}

func (h *harness) result() event {
	h.t.Helper()
	return h.wait("a result", 4*time.Minute, func(e event) bool { return e.Event == "result" })
}

func (h *harness) idle() {
	h.t.Helper()
	if h.state == "watching" { // a literal edit does not change it
		return
	}
	h.wait("idle", 2*time.Minute, func(e event) bool { return e.Event == "state" && e.State == "watching" })
}

// screen waits until text is on the device's screen.
func (h *harness) screen(text string) {
	h.t.Helper()
	var dump string
	for i := 0; i < 8; i++ {
		dump = h.adb("exec-out", "uiautomator", "dump", "/dev/tty")
		if strings.Contains(dump, `text="`+text+`"`) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	h.t.Fatalf("%q is not on the screen: %s", text, regexp.MustCompile(`text="[^"]+"`).FindAllString(dump, -1))
}

// seen waits for the app's log line that proves that the new code ran.
func (h *harness) seen(text string, since time.Time) time.Duration {
	h.t.Helper()
	deadline := time.After(3 * time.Minute)
	for {
		select {
		case l := <-h.log:
			if strings.Contains(l, "shows "+text) {
				return time.Since(since)
			}
		case <-deadline:
			h.t.Fatalf("%q never logged", text)
		}
	}
}

func replace(t *testing.T, path, old, new string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%q is not in %s", old, path)
	}
	return strings.Replace(string(b), old, new, 1)
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The ways editors save.
var saves = map[string]func(t *testing.T, path, s string){
	"in place": write,
	"write and rename": func(t *testing.T, path, s string) {
		write(t, path+".tmp", s)
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	},
	"vim backup": func(t *testing.T, path, s string) {
		probe := filepath.Join(filepath.Dir(path), "4913")
		write(t, probe, "")
		os.Remove(probe)
		if err := os.Rename(path, path+"~"); err != nil {
			t.Fatal(err)
		}
		write(t, path, s)
		os.Remove(path + "~")
	},
}

func start(t *testing.T, sample, appID string) *harness {
	serial, wrapper := os.Getenv("KUN_E2E_DEVICE"), os.Getenv("KUN_E2E_WRAPPER")
	if serial == "" || wrapper == "" {
		t.Skip("set KUN_E2E_DEVICE and KUN_E2E_WRAPPER")
	}
	h := &harness{t: t, serial: serial, appID: appID, dir: t.TempDir(), log: make(chan string, 10000)}
	h.bin = filepath.Join(t.TempDir(), "kun")
	build := []string{"build", "-race", "-o", h.bin, "../cmd/kun"}
	if os.Getenv("KUN_E2E_RELEASE") != "" { // for measurements
		build = slices.Delete(build, 1, 2)
	}
	if out, err := exec.Command("go", build...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := os.CopyFS(h.dir, os.DirFS("../testdata/"+sample)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"gradlew", "gradle/wrapper/gradle-wrapper.jar", "gradle/wrapper/gradle-wrapper.properties"} {
		b, err := os.ReadFile(filepath.Join(wrapper, f))
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Dir(filepath.Join(h.dir, f)), 0o755)
		if err := os.WriteFile(filepath.Join(h.dir, f), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// short: the path of a unix socket has a limit of about 100 bytes
	cache, err := os.MkdirTemp("", "kh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(cache) })
	h.env = append(os.Environ(), "XDG_CACHE_HOME="+cache)

	lc := exec.Command("adb", "-s", serial, "logcat", "-T", "1", "-v", "brief", "-s", "KunSample", "System.out")
	pipe, _ := lc.StdoutPipe()
	if err := lc.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		for sc := bufio.NewScanner(pipe); sc.Scan(); {
			h.log <- sc.Text()
		}
	}()
	t.Cleanup(func() { lc.Process.Kill(); lc.Wait(); h.adb("uninstall", appID) })
	return h
}

// run starts a session. It ends when stdin is closed.
func (h *harness) run(args ...string) (io.WriteCloser, <-chan error) {
	t := h.t
	c := exec.Command(h.bin, append([]string{"--json", "--no-mirror", "--device", h.serial}, append(args, h.dir)...)...)
	c.Env = h.env
	stdin, _ := c.StdinPipe()
	stdout, _ := c.StdoutPipe()
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	events, ready := make(chan event, 10000), make(chan bool)
	h.cmd, h.events, h.ready = c, events, ready
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(nil, 1<<24)
		for sc.Scan() {
			var e event
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
				t.Errorf("not JSON: %s", sc.Text())
			}
			e.raw = sc.Text()
			if e.Event == "log" && (e.Source == "compiler" || e.Source == "hot") && testing.Verbose() {
				t.Logf("%s: %s", e.Source, e.Text)
			}
			if e.Event == "log" && strings.HasPrefix(e.Text, "fast compiler ready") {
				close(ready)
			}
			events <- e
		}
		close(events)
		io.Copy(io.Discard, stdout)
		exited <- c.Wait()
	}()
	t.Cleanup(func() { stdin.Close(); c.Process.Kill() })
	return stdin, exited
}

func TestHotReload(t *testing.T) {
	h := start(t, "sample", "dev.kun.sample")
	src := filepath.Join(h.dir, "app/src/main/java/dev/kun/sample/MainActivity.kt")
	strs := filepath.Join(h.dir, "app/src/main/res/values/strings.xml")

	stdin, exited := h.run()

	expect := func(r event, outcome string) event {
		t.Helper()
		if r.Outcome != outcome {
			t.Fatalf("outcome %q, want %q: %s", r.Outcome, outcome, r.raw)
		}
		return r
	}
	r := expect(h.result(), "installed")
	t.Logf("install: %v", r.Timings)
	h.seen("title one", time.Now())
	h.screen("title one")
	h.idle()
	pid := h.adb("shell", "pidof", h.appID)
	samePID := func() {
		t.Helper()
		if p := h.adb("shell", "pidof", h.appID); p != pid || p == "" {
			t.Fatalf("process changed: %s -> %s", pid, p)
		}
	}
	// edit saves a change and returns its result and the time until the new code ran
	edit := func(how, old, new, shows string) (event, time.Duration) {
		t.Helper()
		s := replace(t, src, old, new)
		at := time.Now()
		saves[how](t, src, s)
		r := h.result()
		if shows == "" {
			return r, 0
		}
		return r, h.seen(shows, at)
	}

	for _, e := range []struct{ how, old, new string }{
		{"in place", "title one", "title two"},
		{"write and rename", "title two", "title three"},
		{"vim backup", "title three", "title four"},
		// back to what the APK contains: the process still runs "four"
		{"in place", "title four", "title one"},
	} {
		r, d := edit(e.how, e.old, e.new, e.new)
		expect(r, "swapped")
		if r.Note != "" {
			t.Errorf("not re-rendered: %s", r.Note)
		}
		t.Logf("%-17s save to new code %d ms, reported %v", e.how, d.Milliseconds(), r.Timings)
		h.screen(e.new)
		samePID()
		h.idle()
	}

	// a compile error leaves the app alone, points at the place, and the fix is applied
	r, _ = edit("in place", `"title one"`, `nonsense("title one")`, "")
	expect(r, "compile_error")
	h.idle()
	samePID()
	h.screen("title one")
	out, err := h.cli("apply")
	want := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(real(src)) + `:44:16: error: .*nonsense`)
	if err == nil || !want.MatchString(out) {
		t.Fatalf("kun apply: %v\n%s", err, out)
	}
	h.result() // that of the command
	h.idle()
	r, _ = edit("in place", `nonsense("title one")`, `"title five"`, "title five")
	expect(r, "swapped")
	samePID()
	h.idle()

	// saves during an apply are merged into exactly one more job, unless they are literal
	// edits and the first job is done
	six := func(s string) string { return replace(t, src, `"title five"`, `listOf("`+s+`").first()`) }
	texts := []string{six("title six"), six("title six 0"), six("title six 1"), six("title six 2"), six("title six 3")}
	write(t, src, texts[0])
	h.wait("compiling", time.Minute, func(e event) bool { return e.Event == "state" && e.State == "compiling" })
	for _, s := range texts[1:] {
		time.Sleep(150 * time.Millisecond)
		write(t, src, s)
	}
	h.seen("title six 3", time.Now())
	h.screen("title six 3")
	jobs := 0
	for len(h.events) > 0 {
		h.wait("nothing", time.Second, func(e event) bool {
			if e.Event == "result" && e.Compiler != "literal" {
				jobs++
			}
			return true
		})
	}
	if jobs == 0 || jobs > 2 {
		t.Fatalf("%d jobs", jobs)
	}
	h.idle()
	samePID()
	r, _ = edit("in place", `listOf("title six 3").first()`, `"title six 3"`, "title six 3")
	expect(r, "swapped")
	h.idle()

	// restart keeps the process and its swapped code
	if out, err := h.cli("restart"); err != nil {
		t.Fatalf("restart: %v\n%s", err, out)
	}
	h.result()
	h.idle()
	samePID()
	h.screen("title six 3")

	// what ART cannot swap is installed
	for _, e := range []struct{ what, old, new, shows, reason string }{
		{"new method", "fun title(): String {\n    val text = \"title six 3\"", "fun extra() = \"title seven\"\n\nfun title(): String {\n    val text = extra()", "title seven", "structural change"},
		{"new lambda and class", "val text = extra()", "val text = listOf(8).map { n -> Runnable { println(n) }; \"title eight\" }.first()", "title eight", "structural change"},
	} {
		r, d := edit("in place", e.old, e.new, e.shows)
		expect(r, "installed")
		if !strings.Contains(r.Reason, e.reason) {
			t.Errorf("%s: reason %q", e.what, r.Reason)
		}
		t.Logf("%s: reinstalled because of %q, save to new code %d ms, %v", e.what, r.Reason, d.Milliseconds(), r.Timings)
		h.screen(e.shows)
		h.idle()
	}
	write(t, strs, replace(t, strs, "subtitle one", "subtitle two"))
	r = expect(h.result(), "installed")
	if !strings.Contains(r.Reason, "strings.xml") {
		t.Errorf("reason %q", r.Reason)
	}
	h.screen("subtitle two")
	h.idle()

	// a second session for the same project is refused
	if out, err := h.cli("dev"); err == nil || !strings.Contains(out, "already running") {
		t.Errorf("second session: %v\n%s", err, out)
	}

	stdin.Close() // the editor is gone
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("exit: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("still running after stdin was closed")
	}
	if f := h.adb("forward", "--list"); strings.Contains(f, h.serial+" tcp") && strings.Contains(f, "jdwp") {
		t.Errorf("left a forward behind: %s", f)
	}
}

func real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func (h *harness) cli(cmd string) (string, error) {
	c := exec.Command(h.bin, cmd, h.dir)
	c.Env = h.env
	out, err := c.CombinedOutput()
	return string(out), err
}
