package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/create"
)

func TestSplitArgs(t *testing.T) {
	got, err := splitArgs(`--always-on-top  --window-title='My "App"' --x="a b"\ c ""`)
	if err != nil || !slices.Equal(got, []string{"--always-on-top", `--window-title=My "App"`, "--x=a b c", ""}) {
		t.Errorf("%q %v", got, err)
	}
	if _, err := splitArgs(`"open`); err == nil {
		t.Error("open quote accepted")
	}
}

// kun runs a command in this process, in dir, with nothing to read on stdin.
func kun(t *testing.T, dir string, args ...string) (code int, out, errOut string) {
	t.Helper()
	t.Chdir(dir)
	open := func(n string) *os.File {
		f, err := os.Create(filepath.Join(t.TempDir(), n))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	in, o, e := open("in"), open("out"), open("err")
	defer in.Close()
	defer o.Close()
	defer e.Close()
	code = run(args, in, o, e)
	a, _ := os.ReadFile(o.Name())
	b, _ := os.ReadFile(e.Name())
	return code, string(a), string(b)
}

type answer struct {
	V       int    `json:"v"`
	Command string `json:"command"`
	OK      bool   `json:"ok"`
	Exit    int    `json:"exit"`
	Error   string `json:"error"`

	Diagnostics []struct {
		File, Severity, Message, Code string
		Line, Col                     int
	} `json:"diagnostics"`
	APKs []struct {
		Path, Variant string
		Bytes         int64
	} `json:"apks"`
	Tests struct {
		Total, Passed, Failed, Skipped int
		Failures                       []struct {
			Class, Name, Message, File string
			Line                       int
		}
	} `json:"tests"`
	NotTested []string `json:"not_tested"`
	Device    string   `json:"device"`
	AppID     string   `json:"app_id"`
	Dir       string   `json:"dir"`
	Files     []string `json:"files"`
	Changed   []string `json:"changed"`
	Commands  []struct {
		Name, Example string
		Options       []struct{ Name string }
	} `json:"commands"`
	Checks    []finding `json:"checks"`
	Emulators []struct {
		Name, Serial string
		Running      bool
		ByKun        bool `json:"started_by_kun"`
	} `json:"emulators"`
	Stopped []string `json:"stopped"`
	Serial  string   `json:"serial"`
}

// askJSON runs a command with --json and checks what all answers have in common.
func askJSON(t *testing.T, dir string, want int, args ...string) answer {
	t.Helper()
	code, out, errOut := kun(t, dir, append([]string{"--json"}, args...)...)
	var a answer
	if err := json.Unmarshal([]byte(out), &a); err != nil || strings.Count(out, "\n") != 1 {
		t.Fatalf("kun %q: not one line of JSON: %v\n%s", args, err, out)
	}
	if code != want || a.Exit != code || a.OK != (code == 0) || a.V != 1 || (a.Error == "") != a.OK {
		t.Fatalf("kun %q: code %d, want %d: %s", args, code, want, out)
	}
	if errOut != "" {
		t.Errorf("kun %q --json wrote to stderr: %s", args, errOut)
	}
	return a
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestParse(t *testing.T) {
	proj := t.TempDir()
	put(t, filepath.Join(proj, "settings.gradle.kts"), "")
	sub := filepath.Join(proj, "sub")
	os.Mkdir(sub, 0o755)
	empty := t.TempDir()
	for _, c := range []struct {
		dir   string
		line  string
		cmd   string
		args  []string
		extra []string
		check func(options) bool
	}{
		{dir: proj, line: "", cmd: "dev"},
		{dir: empty, line: "", cmd: "help"},
		{dir: empty, line: "--json", cmd: "help"},
		{dir: proj, line: "--json --no-mirror --device x sub", cmd: "dev", args: []string{"sub"}, check: func(o options) bool { return o.JSON && o.NoMirror && o.Device == "x" && o.Compiler == "auto" }},
		{dir: proj, line: "sub --no-watch", cmd: "dev", args: []string{"sub"}, check: func(o options) bool { return o.NoWatch }},
		{dir: proj, line: "--device build apply", cmd: "apply", check: func(o options) bool { return o.Device == "build" }},
		{dir: proj, line: "--device=build run sub", cmd: "run", args: []string{"sub"}},
		{dir: proj, line: "build sub --release -- --info -Pa=b", cmd: "build", args: []string{"sub"}, extra: []string{"--info", "-Pa=b"}, check: func(o options) bool { return o.Release }},
		{dir: proj, line: "test --module lib Foo.bar --", cmd: "test", args: []string{"Foo.bar"}, check: func(o options) bool { return o.Module == "lib" }},
		{dir: empty, line: "--version", cmd: "version"},
		{dir: empty, line: "--help", cmd: "help"},
		{dir: proj, line: "-h", cmd: "help"},
		{dir: empty, line: "build --help", cmd: "help", args: []string{"build"}},
		{dir: empty, line: "help build", cmd: "help", args: []string{"build"}},
		{dir: empty, line: "logs", cmd: "logs", check: func(o options) bool { return o.Lines == 50 && o.Level == "V" }},
		{dir: empty, line: "fmt a b --check c", cmd: "fmt", args: []string{"a", "b", "c"}, check: func(o options) bool { return o.Check }},
	} {
		t.Chdir(c.dir)
		var x cli
		if err := x.parse(strings.Fields(c.line)); err != nil {
			t.Errorf("%q: %v", c.line, err)
			continue
		}
		if x.cmd.name != c.cmd || !slices.Equal(x.args, c.args) || !slices.Equal(x.extra, c.extra) || c.check != nil && !c.check(x.opt) {
			t.Errorf("%q: %s %q %q %+v", c.line, x.cmd.name, x.args, x.extra, x.opt)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for line, want := range map[string]string{
		"nonsense":                    "neither a command nor a directory",
		"build --nope":                "unknown option --nope",
		"build --module":              "needs a value: --module",
		"build a b":                   `unexpected argument "b"`,
		"version x":                   "unexpected argument",
		"apply -- x":                  "takes no arguments after --",
		"dev --compiler magic":        "--compiler is",
		"dev --scrcpy-args '":         "unfinished quote",
		"new --template flutter":      "--template is",
		"new a/b":                     "invalid character",
		"new A --package x":           "two segments",
		"new A --min-sdk 14":          "from 23 to 36",
		"new A --no-shared-ui":        "is for --template kmp",
		"help nope":                   "no command",
		"completion tcsh":             "bash|zsh|fish",
		"emulator restart":            "list|start",
		"emulator list --headless":    "--headless is for",
		"logs --level X":              "--level is",
		"logs --lines many":           "invalid value",
		"fmt no/such/file":            "no such file",
		"check no/such/file":          "no such file",
		"emulator list more and more": "unexpected argument",
		"--json lsp":                  "first argument",
	} {
		args := strings.Fields(line)
		code, out, errOut := kun(t, t.TempDir(), args...)
		if strings.HasPrefix(line, "--json") {
			errOut, out = out, ""
		}
		if code != exitUsage || !strings.Contains(errOut, want) || out != "" {
			t.Errorf("%q: %d %q %q, want %q", line, code, out, errOut, want)
		}
		if a := askJSON(t, t.TempDir(), exitUsage, args...); line != "nonsense" && a.Command == "" {
			t.Errorf("%q: no command in the answer", line)
		}
	}
}

func TestOutsideAProject(t *testing.T) {
	dir := t.TempDir()
	for _, cmd := range []string{"run", "build", "install", "test", "clean", "logs", "apply", "restart", "reinstall", "status", "quit", "check"} {
		if a := askJSON(t, dir, exitSetup, cmd); !strings.Contains(a.Error, "no Gradle project") || a.Command != cmd {
			t.Errorf("%s: %+v", cmd, a)
		}
	}
	put(t, filepath.Join(dir, "settings.gradle"), "")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	askJSON(t, dir, exitNoSession, "status")
}

func TestHelpIsComplete(t *testing.T) {
	a := askJSON(t, t.TempDir(), 0, "help")
	if len(a.Commands) != len(table) {
		t.Errorf("%d commands", len(a.Commands))
	}
	_, all, _ := kun(t, t.TempDir())
	groups := map[string]bool{"work": true, "session": true, "code": true, "setup": true}
	for _, c := range table {
		if !groups[c.group] || !strings.Contains(all, "\n  "+c.name+" ") {
			t.Errorf("%s is not in the overview", c.name)
		}
		if !strings.HasPrefix(c.example, "kun "+c.name) {
			t.Errorf("%s: example %q", c.name, c.example)
		}
		code, out, _ := kun(t, t.TempDir(), "help", c.name)
		if code != 0 || !strings.Contains(out, "Usage: kun "+c.name) || !strings.Contains(out, "Example:\n  kun ") {
			t.Errorf("%s: %s", c.name, out)
		}
		for _, l := range strings.Split(out, "\n") {
			if len(l) > 100 {
				t.Errorf("%s: long line %q", c.name, l)
			}
		}
		// the example is a valid command line
		words, err := splitArgs(strings.TrimSuffix(c.example, " | source"))
		if err != nil {
			t.Fatal(err)
		}
		var x cli
		if err := x.parse(words[1:]); err != nil && c.name != "lsp" {
			t.Errorf("%s: %v", c.example, err)
		}
	}
	if strings.Contains(all, "\x1b") {
		t.Error("colours in a file")
	}
}

func TestDocumented(t *testing.T) {
	b, err := os.ReadFile("../../docs/CLI.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range table {
		if !strings.Contains(string(b), "`"+c.name) {
			t.Errorf("docs/CLI.md does not mention %s", c.name)
		}
		for _, f := range c.flags {
			if !strings.Contains(string(b), "--"+f.name) {
				t.Errorf("docs/CLI.md does not mention --%s of %s", f.name, c.name)
			}
		}
	}
}

func TestNew(t *testing.T) {
	sdk := t.TempDir()
	t.Setenv("ANDROID_HOME", sdk)
	dir := t.TempDir()
	a := askJSON(t, dir, 0, "new", "My App", "--template", "kmp", "--no-shared-ui", "--min-sdk", "26")
	if filepath.Base(a.Dir) != "MyApp" || a.Command != "new" || !slices.Contains(a.Files, "gradlew.bat") {
		t.Errorf("%+v", a)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "MyApp", "androidApp", "build.gradle.kts"))
	if s := string(b); !strings.Contains(s, "com.example.myapp") || !strings.Contains(s, "minSdk = 26") || strings.Contains(s, "compose") {
		t.Error(s)
	}
	b, _ = os.ReadFile(filepath.Join(dir, "MyApp", "local.properties"))
	if !strings.Contains(string(b), "sdk.dir="+sdk) {
		t.Error(string(b))
	}
	if a := askJSON(t, dir, exitUsage, "new", "My App"); !strings.Contains(a.Error, "not empty") {
		t.Errorf("%+v", a)
	}
	// the current, empty folder, and its name
	here := filepath.Join(t.TempDir(), "Shop")
	os.Mkdir(here, 0o755)
	code, out, errOut := kun(t, here, "new", "--dir", ".")
	if code != 0 || !strings.Contains(out, "created Shop") || strings.Contains(out, "cd ") || !strings.Contains(out, "MainActivity.kt") {
		t.Errorf("%d %s%s", code, out, errOut)
	}
}

func TestNewInteractive(t *testing.T) {
	t.Chdir(t.TempDir())
	var out strings.Builder
	// a wrong name, a name, a wrong and a right number, defaults, a wrong and a right SDK
	in := strings.NewReader("a/b\nMy Shop\n9\n4\n\n\n\n5\n30\nrest")
	o, err := newOptions(options{}, map[string]bool{}, nil, true, in, &out)
	if err != nil {
		t.Fatal(err)
	}
	if o.Name != "My Shop" || o.Template != create.KMP || !o.SharedUI || o.Package != "com.example.myshop" || filepath.Base(o.Dir) != "MyShop" || o.MinSDK != 30 {
		t.Errorf("%+v", o)
	}
	for _, s := range []string{"invalid character", "a number from 1 to 4", "from 23 to 36", "Package [com.example.myshop]"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("%q not in\n%s", s, out.String())
		}
	}
	if in.Len() != len("rest") {
		t.Error("read more than the answers")
	}
	// what the options say is not asked; the end of the input cancels
	out.Reset()
	opt := options{Template: "views", Package: "a.b"}
	_, err = newOptions(opt, map[string]bool{"template": true, "package": true}, []string{"X"}, true, strings.NewReader("\n"), &out)
	if err == nil || err.Error() != "cancelled" || strings.Contains(out.String(), "Template") || strings.Contains(out.String(), "Package") {
		t.Errorf("%v %s", err, out.String())
	}
}

func TestFmtAndCheck(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "src", "A.kt")
	const text = "package a\n\nfun main() {\nprintln(\"x\")\n}\n"
	put(t, bad, text)
	put(t, filepath.Join(dir, "build", "B.kt"), text)
	put(t, filepath.Join(dir, ".hidden", "B.kt"), text)
	put(t, filepath.Join(dir, "x.txt"), text)
	if a := askJSON(t, dir, exitFail, "fmt", "--check"); len(a.Changed) != 1 || resolved(a.Changed[0]) != resolved(bad) {
		t.Errorf("%+v", a)
	}
	if b, _ := os.ReadFile(bad); string(b) != text {
		t.Error("--check wrote")
	}
	code, out, _ := kun(t, dir, "fmt")
	if code != 0 || !strings.HasPrefix(out, filepath.Join("src", "A.kt")+"\n") {
		t.Errorf("%d %s", code, out)
	}
	if b, _ := os.ReadFile(bad); !strings.Contains(string(b), "\n    println") {
		t.Errorf("%s", b)
	}
	askJSON(t, dir, 0, "fmt", "--check")
	if b, _ := os.ReadFile(filepath.Join(dir, "build", "B.kt")); string(b) != text {
		t.Error("build/ was formatted")
	}

	askJSON(t, dir, 0, "check", "src")
	put(t, bad, "package a\n\nfun main() {\n    val x = )\n}\n")
	a := askJSON(t, dir, exitFail, "check", "src")
	found := false
	for _, d := range a.Diagnostics {
		found = found || d.Severity == "error" && d.Line == 4 && d.Code == "SYNTAX" && resolved(d.File) == resolved(bad)
	}
	if !found {
		t.Errorf("%+v", a)
	}
}

func TestCompletion(t *testing.T) {
	for shell, check := range map[string][]string{"bash": {"-n"}, "zsh": {"-n"}, "fish": {"--no-execute"}} {
		code, out, _ := kun(t, t.TempDir(), "completion", shell)
		if code != 0 {
			t.Fatal(shell)
		}
		for _, c := range table {
			if !strings.Contains(out, c.name) {
				t.Errorf("%s: no %s", shell, c.name)
			}
		}
		bin, err := exec.LookPath(shell)
		if err != nil {
			t.Logf("%s is not installed: syntax not checked", shell)
			continue
		}
		f := filepath.Join(t.TempDir(), "script")
		put(t, f, out)
		if b, err := exec.Command(bin, append(check, f)...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", shell, err, b)
		}
		if shell == "bash" {
			for line, want := range map[string]string{"kun bui": "build", "kun build --rel": "--release", "kun new --template km": "kmp", "kun emulator st": "start stop"} {
				b, err := exec.Command(bin, "-c", `. "$1"; COMP_WORDS=($2); COMP_CWORD=$((${#COMP_WORDS[@]}-1)); _kun; echo "${COMPREPLY[*]}"`, "x", f, line).CombinedOutput()
				if got := strings.TrimSpace(string(b)); err != nil || got != want {
					t.Errorf("%q: %q %v", line, got, err)
				}
			}
		}
		if shell == "fish" {
			for line, want := range map[string]string{"kun bui": "build\t", "kun build --rel": "--release\t", "kun new --template km": "kmp"} {
				b, err := exec.Command(bin, "--no-config", "-c", `source $argv[1]; complete -C $argv[2]`, f, line).CombinedOutput()
				if err != nil || !strings.HasPrefix(string(b), want) {
					t.Errorf("%q: %q %v", line, b, err)
				}
			}
		}
	}
}

func TestLSPOwnsStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	bin := filepath.Join(t.TempDir(), "kun")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	msg := func(s string) string { return "Content-Length: " + itoa(len(s)) + "\r\n\r\n" + s }
	c := exec.Command(bin, "lsp")
	c.Stdin = strings.NewReader(msg(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`) + msg(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`) + msg(`{"jsonrpc":"2.0","method":"exit"}`))
	out, err := c.Output()
	if err != nil || !strings.HasPrefix(string(out), "Content-Length: ") || !strings.Contains(string(out), `"capabilities"`) {
		t.Errorf("%v %.200s", err, out)
	}
	out, err = exec.Command(bin, "lsp", "--version").Output()
	if err != nil || !strings.HasPrefix(string(out), "kun lsp ") {
		t.Errorf("%v %s", err, out)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
