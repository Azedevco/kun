package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

func actionsFor(t *testing.T, src, code string, extra ...string) (*analysis.File, []CodeAction, []Diagnostic) {
	t.Helper()
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	for i, e := range extra {
		s.ws.Update(text.New("file:///x"+string(rune('a'+i))+".kt", 1, e), true)
	}
	f := s.ws.Update(text.New("file:///app.kt", 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == code {
			ds = append(ds, d)
		}
	}
	if len(ds) == 0 {
		return f, nil, nil
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: ds[0].Range}
	p.Context.Diagnostics = ds
	return f, s.codeAction(p), ds
}

const screenDecl = "package app\nsealed interface Screen {\n    data object Home : Screen\n    data class Reader(val t: String) : Screen\n}\n"

func TestWhenAddIsQuickFix(t *testing.T) {
	src := "package app\n\nfun f(currentScreen: Screen): Int {\n    return when (currentScreen) {\n        Screen.Home -> 1\n        Screen.Reader -> 2\n    }\n}\n"
	f, acts, ds := actionsFor(t, src, "NO_COMPANION_OBJECT", screenDecl)
	if len(ds) != 1 {
		t.Fatalf("diagnostics: %+v", ds)
	}
	a, ok := findAction(acts, "Add 'is'")
	if !ok {
		t.Fatalf("actions: %+v", acts)
	}
	want := "package app\n\nfun f(currentScreen: Screen): Int {\n    return when (currentScreen) {\n        Screen.Home -> 1\n        is Screen.Reader -> 2\n    }\n}\n"
	if got := applyEdits(t, f, a); got != want {
		t.Errorf("got:\n%s", got)
	}
}

func TestWhenNoDiagnosticForCorrectBranches(t *testing.T) {
	src := "package app\n\nfun f(currentScreen: Screen): Int {\n    return when (currentScreen) {\n        Screen.Home -> 1\n        is Screen.Reader -> 2\n    }\n}\n"
	if _, _, ds := actionsFor(t, src, "NO_COMPANION_OBJECT", screenDecl); len(ds) != 0 {
		t.Errorf("unexpected %+v", ds)
	}
}

func TestNamedArgColonQuickFix(t *testing.T) {
	for src, want := range map[string]string{
		"package app\n\nfun g(a: Int, b: Int) {}\nfun f() { g(1, b: 2) }\n":  "package app\n\nfun g(a: Int, b: Int) {}\nfun f() { g(1, b = 2) }\n",
		"package app\n\nfun g(a: Int, b: Int) {}\nfun f() { g(1, b : 2) }\n": "package app\n\nfun g(a: Int, b: Int) {}\nfun f() { g(1, b = 2) }\n",
		"package app\n\nfun g(a: Int, b: Int) {}\nfun f() { g(1, b:2) }\n":   "package app\n\nfun g(a: Int, b: Int) {}\nfun f() { g(1, b =2) }\n",
	} {
		f, acts, ds := actionsFor(t, src, "SYNTAX_NAMED_ARG_COLON")
		if len(ds) != 1 {
			t.Fatalf("%q: diagnostics %+v", src, ds)
		}
		a, ok := findAction(acts, "Use '=' for named argument")
		if !ok {
			t.Fatalf("actions: %+v", acts)
		}
		if got := applyEdits(t, f, a); got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	}
	if _, _, ds := actionsFor(t, "package app\n\nfun g(cb: (x: Int) -> Unit) {}\nval f: (x: Int) -> Unit = {}\n", "SYNTAX_NAMED_ARG_COLON"); len(ds) != 0 {
		t.Errorf("function types: %+v", ds)
	}
}
