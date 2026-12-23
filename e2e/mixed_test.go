package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Literal edits, saves that the fast compiler applies and saves that only Gradle can, in turns: the screen
// always shows the sources, whoever compiled what.
func TestMixedCompilers(t *testing.T) {
	for _, p := range []struct{ name, appID, pkg, title string }{
		{"sample", "dev.kun.sample", "dev.kun.sample", "app/src/main/java/dev/kun/sample/MainActivity.kt"},
		{"kmp", "dev.kun.kmp", "dev.kun.kmp", "shared/src/commonMain/kotlin/dev/kun/kmp/App.kt"},
	} {
		t.Run(p.name, func(t *testing.T) {
			h := start(t, p.name, p.appID)
			mixed(t, h, filepath.Join(h.dir, p.title), p.pkg)
		})
	}
}

func mixed(t *testing.T, h *harness, src, pkg string) {
	// PREFIX is compiled into title(), which is in another file
	labels := filepath.Join(filepath.Dir(src), "Labels.kt")
	label := func(prefix, body string) string {
		return "package " + pkg + "\n\nconst val PREFIX = \"" + prefix + "\"\n\nfun label(): String {\n    return \"" + body + "\"\n}\n"
	}
	// the text next to PREFIX is no literal edit: the compiler joins them
	orig := replace(t, src, `"title one"`, `PREFIX + " title one " + label()`)
	title := func(s string) string { return strings.Replace(orig, "title one", s, 1) }
	// body is a change that is more than another text, however often it is trimmed so far
	trim := ""
	body := func(s string) string {
		trim += ".trim()"
		return title(`" + "` + s + `"` + trim + ` + "`)
	}
	write(t, src, orig)
	write(t, labels, label("A", "x"))

	stdin, exited := h.run("--compiler", "fast")
	if r := h.result(); r.Outcome != "installed" {
		t.Fatal(r.raw)
	}
	h.screen("A title one x")
	h.idle()
	pid := h.adb("shell", "pidof", h.appID)

	// save writes files (path, text, …) and checks the job and the screen
	save := func(name, outcome, compiler, why, shows string, files ...string) event {
		t.Helper()
		at := time.Now()
		for i := 0; i < len(files); i += 2 {
			write(t, files[i], files[i+1])
		}
		r := h.result()
		if r.Outcome != outcome || r.Compiler != compiler || !strings.Contains(r.Fallback, why) || (why == "") != (r.Fallback == "") || r.Note != "" {
			t.Fatalf("%s: want %s by %s (%s): %s", name, outcome, compiler, why, r.raw)
		}
		if outcome != "compile_error" {
			t.Logf("%-32s %-9s %-6s %5d ms  %v  %s%s", name, r.Outcome, r.Compiler, h.seen(shows, at).Milliseconds(), r.Timings, r.Fallback, r.Reason)
		}
		h.screen(shows)
		h.idle()
		p := h.adb("shell", "pidof", h.appID)
		if (p == pid) == (outcome == "installed") {
			t.Fatalf("%s: process %s, was %s", name, p, pid)
		}
		pid = p
		return r
	}

	save("body", "swapped", "fast", "", "A title two x", src, body("title two"))
	save("constant used by the other file", "swapped", "gradle", "declaration of LabelsKt", "B title two x", labels, label("B", "x"))
	save("back to the installed body", "swapped", "fast", "", "B title one x", src, orig)
	save("text of the other file", "swapped", "literal", "", "B title one y", labels, label("B", "y"))
	save("both files", "swapped", "fast", "", "B title three z", src, title("title three"), labels, label("B", "z"))
	save("constant and body together", "swapped", "gradle", "declaration of LabelsKt", "A title four z", src, title("title four"), labels, label("A", "z"))

	r := save("compile error", "compile_error", "fast", "", "A title four z", src, title(`" + nonsense + "`))
	if r.Diagnostics != nil {
		t.Errorf("diagnostics in the result event: %s", r.raw)
	}
	out, err := h.cli("apply")
	if want := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(real(src)) + `:\d+:\d+: error: .*nonsense`); err == nil || !want.MatchString(out) {
		t.Errorf("kun apply: %v\n%s", err, out)
	}
	h.result() // that of the command
	h.idle()
	save("fixed", "swapped", "fast", "", "A title five z", src, body("title five"))

	// the compiler's JVM dies: Gradle or a new JVM does the next one, and it goes on fast
	helpers := h.helpers()
	if len(helpers) != 1 {
		t.Fatalf("compiler processes: %v", helpers)
	}
	exec.Command("kill", "-9", helpers[0]).Run()
	at := time.Now()
	write(t, src, title("title six"))
	r = h.result()
	h.seen("A title six z", at)
	t.Logf("after a killed JVM: %s", r.raw)
	h.idle()
	save("after the restart", "swapped", "fast", "", "A title seven z", src, body("title seven"))

	method := strings.Replace(body("title eight"), "fun title()", "fun extra() = 1\n\nfun title()", 1)
	save("new method", "installed", "gradle", "", "A title eight z", src, method)
	save("body after the reinstall", "swapped", "fast", "", "A title nine z", src, strings.Replace(method, `"title eight".trim()`, `"title nine"`, 1))
	save("constant after that", "swapped", "gradle", "declaration of LabelsKt", "C title nine z", labels, label("C", "z"))

	// a new process starts with the installed code and gets both kinds of changes
	h.adb("shell", "am", "force-stop", h.appID)
	h.adb("shell", "monkey", "-p", h.appID, "-c", "android.intent.category.LAUNCHER", "1")
	h.screen("A title eight z")
	if out, err := h.cli("apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	h.screen("C title nine z")

	stdin.Close()
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatal("still running after stdin was closed")
	}
	if l := h.helpers(); len(l) > 0 {
		t.Errorf("left behind: %v", l)
	}
}

// helpers are the compiler JVMs of this test's session (found by its cache directory).
func (h *harness) helpers() []string {
	var cache string
	for _, e := range h.env {
		if v, ok := strings.CutPrefix(e, "XDG_CACHE_HOME="); ok {
			cache = v
		}
	}
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	dirs = slices.DeleteFunc(dirs, func(d string) bool {
		b, _ := os.ReadFile(filepath.Join(d, "cmdline"))
		return !strings.Contains(string(b), cache) || !strings.Contains(string(b), "KunHelper")
	})
	for i, d := range dirs {
		dirs[i] = filepath.Base(d)
	}
	return dirs
}
