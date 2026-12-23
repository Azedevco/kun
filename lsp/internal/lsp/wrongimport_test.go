package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

func wrongImportActions_(t *testing.T, src string) (*analysis.File, []CodeAction) {
	t.Helper()
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	s.ws.Update(text.New("file:///p1.kt", 1, "package p1\nclass Dialog(context: Int)\n"), true)
	s.ws.Update(text.New("file:///p2.kt", 1, "package p2\nfun Dialog(onDismissRequest: () -> Unit, confirmButton: () -> Unit) {}\n"), true)
	f := s.ws.Update(text.New("file:///app.kt", 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "NAMED_PARAMETER_NOT_FOUND" {
			ds = append(ds, d)
		}
	}
	if len(ds) != 1 {
		t.Fatalf("want one diagnostic, got %+v", ds)
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: ds[0].Range}
	p.Context.Diagnostics = ds
	return f, s.codeAction(p)
}

func TestWrongImportReplaceImport(t *testing.T) {
	src := "package app\n\nimport a.b.C\nimport p1.Dialog\nimport z.Z\n\nfun u() { Dialog(onDismissRequest = {}, confirmButton = {}) }\n"
	f, acts := wrongImportActions_(t, src)
	a, ok := findAction(acts, "Replace import with 'p2.Dialog'")
	if !ok {
		t.Fatalf("actions: %+v", acts)
	}
	want := "package app\n\nimport a.b.C\nimport p2.Dialog\nimport z.Z\n\nfun u() { Dialog(onDismissRequest = {}, confirmButton = {}) }\n"
	if got := applyEdits(t, f, a); got != want {
		t.Errorf("got:\n%s", got)
	}
	// replacing keeps the list sorted when the new import belongs elsewhere
	src = "package app\n\nimport p1.Dialog\nimport q.Q\nimport z.Z\n\nfun u() { Dialog(onDismissRequest = {}, confirmButton = {}) }\n"
	f, acts = wrongImportActions_(t, src)
	a, _ = findAction(acts, "Replace import with 'p2.Dialog'")
	want = "package app\n\nimport p2.Dialog\nimport q.Q\nimport z.Z\n\nfun u() { Dialog(onDismissRequest = {}, confirmButton = {}) }\n"
	if got := applyEdits(t, f, a); got != want {
		t.Errorf("got:\n%s", got)
	}
}
