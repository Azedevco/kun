package server

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(args []string, stdin string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Main("kls", args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestMainFlags(t *testing.T) {
	if code, out, _ := run([]string{"--version"}, ""); code != 0 || out != "kls "+Version+" (Kotlin language "+KotlinVersion+")\n" {
		t.Errorf("--version: %d %q", code, out)
	}
	if code, out, errOut := run([]string{"-h"}, ""); code != 0 || out != "" || !strings.HasPrefix(errOut, "Usage of kls:\n") {
		t.Errorf("-h: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := run([]string{"--nope"}, ""); code != 2 || out != "" || !strings.Contains(errOut, "-nope") {
		t.Errorf("--nope: %d %q %q", code, out, errOut)
	}
	if code, _, _ := run([]string{"--log", filepath.Join(t.TempDir(), "no", "dir.log")}, ""); code != 2 {
		t.Errorf("unwritable log file: %d", code)
	}
}

func TestMainServes(t *testing.T) {
	session := func(msgs ...string) string {
		var b strings.Builder
		for _, m := range msgs {
			fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n%s", len(m), m)
		}
		return b.String()
	}
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`
	exit := `{"jsonrpc":"2.0","method":"exit"}`
	code, out, _ := run(nil, session(initialize, `{"jsonrpc":"2.0","id":2,"method":"shutdown"}`, exit))
	if code != 0 || !strings.HasPrefix(out, "Content-Length: ") || !strings.Contains(out, `"capabilities"`) {
		t.Errorf("session: %d %q", code, out)
	}
	if code, _, _ := run(nil, session(initialize, exit)); code != 1 {
		t.Errorf("exit without shutdown: %d", code)
	}
}

func TestFormatAndCheck(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "A.kt")
	src := "fun f() {\nval x = 1\n}\n"
	if got := Format(file, src); got != "fun f() {\n    val x = 1\n}\n" {
		t.Errorf("default indentation: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, ".editorconfig"), []byte("root = true\n[*.kt]\nindent_size = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Format(file, src); got != "fun f() {\n  val x = 1\n}\n" {
		t.Errorf(".editorconfig indentation: %q", got)
	}

	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := Check([]string{dir}, nil)
	want := Diagnostic{Path: file, Line: 2, Column: 5, Severity: "warning", Code: "UNUSED_VARIABLE", Message: "Variable 'x' is never used"}
	if err != nil || len(ds) != 1 || ds[0] != want {
		t.Errorf("check: %+v, %v", ds, err)
	}
	if _, err := Check([]string{filepath.Join(dir, "missing")}, nil); err == nil {
		t.Error("no error for a missing path")
	}
}
