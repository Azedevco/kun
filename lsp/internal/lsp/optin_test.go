package lsp

import (
	"io"
	"log"
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

const optInLibSrc = `package lib

@RequiresOptIn(message = "Tooling is experimental.")
annotation class ExperimentalTool

@ExperimentalTool
fun risky() {}
`

// applyEdits applies the single-file edits of a code action to src.
func applyEdits(t *testing.T, f *analysis.File, a CodeAction) string {
	t.Helper()
	edits := a.Edit.Changes[f.URI]
	type e struct {
		start, end int
		text       string
	}
	var es []e
	for _, x := range edits {
		es = append(es, e{f.Doc.Offset(x.Range.Start), f.Doc.Offset(x.Range.End), x.NewText})
	}
	sort.SliceStable(es, func(i, j int) bool { return es[i].start > es[j].start })
	src := f.Doc.Text
	for _, x := range es {
		src = src[:x.start] + x.text + src[x.end:]
	}
	return src
}

func optInActionsFor(t *testing.T, src string) (*analysis.File, []Diagnostic, []CodeAction) {
	t.Helper()
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	s.optInKnown = true
	s.ws.Update(text.New("file:///lib.kt", 1, optInLibSrc), true)
	f := s.ws.Update(text.New("file:///app.kt", 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "OPT_IN_USAGE_ERROR" {
			ds = append(ds, d)
		}
	}
	if len(ds) != 1 {
		t.Fatalf("want one OPT_IN_USAGE_ERROR, got %+v", ds)
	}
	if ds[0].Severity != SevError || ds[0].Message != "Tooling is experimental." {
		t.Errorf("diagnostic: %+v", ds[0])
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: ds[0].Range}
	p.Context.Diagnostics = ds
	return f, ds, s.codeAction(p)
}

func findAction(acts []CodeAction, title string) (CodeAction, bool) {
	for _, a := range acts {
		if a.Title == title {
			return a, true
		}
	}
	return CodeAction{}, false
}

func TestOptInQuickFixFunction(t *testing.T) {
	src := `package app

import lib.risky

class Screen {
    @Suppress("unused")
    fun draw() {
        risky()
    }
}
`
	f, _, acts := optInActionsFor(t, src)
	a, ok := findAction(acts, "Opt in for 'ExperimentalTool' on 'draw'")
	if !ok {
		t.Fatalf("no function action in %+v", acts)
	}
	want := `package app

import lib.ExperimentalTool
import lib.risky

class Screen {
    @OptIn(ExperimentalTool::class)
    @Suppress("unused")
    fun draw() {
        risky()
    }
}
`
	if got := applyEdits(t, f, a); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestOptInQuickFixExistingOptIn(t *testing.T) {
	src := `package app

import lib.ExperimentalTool
import lib.risky
import kotlin.OptIn

@OptIn(kotlin.time.ExperimentalTime::class)
fun draw() {
    risky()
}
`
	f, _, acts := optInActionsFor(t, src)
	a, ok := findAction(acts, "Opt in for 'ExperimentalTool' on 'draw'")
	if !ok {
		t.Fatalf("no action in %+v", acts)
	}
	got := applyEdits(t, f, a)
	if !strings.Contains(got, "@OptIn(kotlin.time.ExperimentalTime::class, ExperimentalTool::class)\nfun draw()") ||
		strings.Count(got, "import lib.ExperimentalTool") != 1 {
		t.Errorf("got:\n%s", got)
	}
}

func TestOptInQuickFixFile(t *testing.T) {
	src := `// header
package app

import lib.risky

val x = risky()
`
	f, _, acts := optInActionsFor(t, src)
	a, ok := findAction(acts, "Opt in for 'ExperimentalTool' in the file")
	if !ok {
		t.Fatalf("no file action in %+v", acts)
	}
	want := `// header
@file:OptIn(ExperimentalTool::class)
package app

import lib.ExperimentalTool
import lib.risky

val x = risky()
`
	if got := applyEdits(t, f, a); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// no enclosing function: only the file-level fix (a top-level property is offered by name)
	if _, ok := findAction(acts, "Opt in for 'ExperimentalTool' on 'x'"); !ok {
		t.Errorf("expected a property action: %+v", acts)
	}
}
