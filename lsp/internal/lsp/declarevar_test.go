package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

func TestDeclareVarQuickFix(t *testing.T) {
	src := `package app

fun f(s: String) {
    text = s.trim()
}
`
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	f := s.ws.Update(text.New("file:///app.kt", 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNRESOLVED_REFERENCE" {
			ds = append(ds, d)
		}
	}
	if len(ds) != 1 {
		t.Fatalf("want one UNRESOLVED_REFERENCE, got %+v", ds)
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: ds[0].Range}
	p.Context.Diagnostics = ds
	a, ok := findAction(s.codeAction(p), "Declare 'var text'")
	if !ok {
		t.Fatalf("no declare-var action")
	}
	want := `package app

fun f(s: String) {
    var text = s.trim()
}
`
	if got := applyEdits(t, f, a); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// a plain unresolved read is not an assignment: no action
	f2 := s.ws.Update(text.New("file:///b.kt", 1, "package app\nfun g() {\n    println(zzz)\n}\n"), true)
	for _, d := range s.diagnostics(f2) {
		if d.Code == "UNRESOLVED_REFERENCE" {
			p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f2.URI}, Range: d.Range}
			p.Context.Diagnostics = []Diagnostic{d}
			if _, ok := findAction(s.codeAction(p), "Declare 'var zzz'"); ok {
				t.Errorf("declare-var offered for a read")
			}
		}
	}
}
