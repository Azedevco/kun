package lsp

import (
	"io"
	"log"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

const delegateLibSrc = `package rt

import kotlin.reflect.KProperty

interface State<out T> { val value: T }
interface MutableState<T> : State<T> { override var value: T }
fun <T> mutableStateOf(v: T): MutableState<T> = TODO()
fun <T> remember(calc: () -> T): T = calc()

operator fun <T> State<T>.getValue(thisObj: Any?, property: KProperty<*>): T = value
operator fun <T> MutableState<T>.setValue(thisObj: Any?, property: KProperty<*>, value: T) { this.value = value }
`

func delegateActionsFor(t *testing.T, src string) (*analysis.File, []Diagnostic, []CodeAction) {
	t.Helper()
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	s.ws.Update(text.New("file:///rt.kt", 1, delegateLibSrc), true)
	f := s.ws.Update(text.New("file:///app.kt", 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "DELEGATE_SPECIAL_FUNCTION_MISSING" {
			ds = append(ds, d)
		}
	}
	if len(ds) == 0 {
		return f, nil, nil
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: ds[0].Range}
	p.Context.Diagnostics = ds
	return f, ds, s.codeAction(p)
}

func TestDelegateQuickFixes(t *testing.T) {
	src := `package app

import rt.mutableStateOf
import rt.remember

fun f() {
    var x by remember { mutableStateOf(1) }
}
`
	f, ds, acts := delegateActionsFor(t, src)
	if len(ds) != 2 || ds[0].Severity != SevError || !strings.Contains(ds[0].Message, "getValue(Nothing?, KProperty<*>)") ||
		!strings.Contains(ds[0].Message, "Import 'rt.getValue'?") {
		t.Fatalf("diagnostics: %+v", ds)
	}
	a, ok := findAction(acts, "Import 'rt.getValue'")
	if !ok {
		t.Fatalf("no getValue action in %+v", acts)
	}
	if got := applyEdits(t, f, a); !strings.Contains(got, "import rt.getValue\nimport rt.mutableStateOf") {
		t.Errorf("edit result:\n%s", got)
	}
	if _, ok := findAction(acts, "Import 'rt.setValue'"); !ok {
		t.Errorf("no setValue action")
	}
	both, ok := findAction(acts, "Import 'rt.getValue' and 'rt.setValue'")
	if !ok {
		t.Fatalf("no combined action in %+v", acts)
	}
	got := applyEdits(t, f, both)
	if !strings.Contains(got, "import rt.getValue\nimport rt.mutableStateOf\nimport rt.remember\nimport rt.setValue") &&
		!(strings.Contains(got, "import rt.getValue") && strings.Contains(got, "import rt.setValue")) {
		t.Errorf("combined edit:\n%s", got)
	}
}

func TestDelegateNoDiagnosticWhenImported(t *testing.T) {
	_, ds, _ := delegateActionsFor(t, `package app

import rt.*

fun f() {
    var x by remember { mutableStateOf(1) }
}
`)
	if len(ds) != 0 {
		t.Errorf("unexpected %+v", ds)
	}
}
