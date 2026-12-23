package lsp

import (
	"io"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

// Every prefix of a real file is what an editor sends while typing: none may panic or hang.
func TestPrefixesDoNotPanic(t *testing.T) {
	data, err := os.ReadFile("../../testdata/modern.kt")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	step := 1
	if testing.Short() {
		step = 7
	}
	for i := 0; i <= len(src); i += step {
		f := s.ws.Update(text.New("file:///p.kt", i, src[:i]), true)
		s.diagnostics(f)
		s.semanticTokens(DocumentParams{TextDocumentIdentifier{f.URI}})
		p := f.Doc.Position(i)
		s.completion(CompletionParams{TextDocumentPositionParams: TextDocumentPositionParams{TextDocumentIdentifier{f.URI}, p}})
		s.hover(TextDocumentPositionParams{TextDocumentIdentifier{f.URI}, f.Doc.Position(max(i-1, 0))})
		s.signatureHelp(TextDocumentPositionParams{TextDocumentIdentifier{f.URI}, p})
		Format(src[:i], "    ", 0, 1<<30)
	}
}

func TestFormat(t *testing.T) {
	in := "package a\n\nclass Foo {\nfun bar(x: Int): Int {\n        val s = \"\"\"\n  keep\n   this\n\"\"\"\nreturn listOf(1, 2)\n.map { it * x }\n.sum()\n}\n\n\n\n\n/**\n* Doc\n*/\nval y = 1   \n}\n"
	want := "package a\n\nclass Foo {\n    fun bar(x: Int): Int {\n        val s = \"\"\"\n  keep\n   this\n\"\"\"\n        return listOf(1, 2)\n            .map { it * x }\n            .sum()\n    }\n\n\n    /**\n     * Doc\n     */\n    val y = 1\n}\n"
	got := Format(in, "    ", 0, 1<<30)
	if got != want {
		t.Errorf("format mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if again := Format(got, "    ", 0, 1<<30); again != got {
		t.Errorf("format not idempotent:\n%s", again)
	}
}

func TestDiagnostics(t *testing.T) {
	src := `package demo

import kotlin.math.max
import kotlin.math.max

class A {
    val x = 1
    val x = 2
    fun f(a: Int) = a
    fun f(b: Int) = b
}

context(Logger)
fun g(p: Int) {
    val unused = 3
    val used = 4
    p = 5
    println(used)
    for (i in 0..<3) println("ok")
    try { } catch (e: Exception) { }
}
`
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	f := s.ws.Update(text.New("file:///d.kt", 1, src), true)
	got := map[string]int{}
	for _, d := range s.diagnostics(f) {
		got[d.Code]++
		if d.Code == "SYNTAX" {
			t.Logf("syntax: %s", d.Message)
		}
	}
	want := map[string]int{"UNUSED_IMPORT": 1, "DUPLICATE_IMPORT": 1, "REDECLARATION": 4, "UNUSED_VARIABLE": 1,
		"VAL_REASSIGNMENT": 1, "SYNTAX": 1 /* deprecated context receiver warning */}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %d want %d (all: %v)", k, got[k], v, got)
		}
	}
	_ = strings.TrimSpace
	_ = analysis.BaseType
}
