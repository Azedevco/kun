package lsp

import (
	"strings"
	"testing"
)

const lamParamSrc = `package app

class PaddingValues { fun calculateTopPadding(): Int = 0 }
annotation class Composable
fun Scaffold(modifier: Int = 0, content: @Composable (PaddingValues) -> Unit) {}
fun <T> withItem(x: T, block: T.(Int) -> Unit) {}
fun each(list: List<String>, f: (String) -> Unit) {}

fun screen() {
    Scaffold { innerPadding ->
        innerPadding.calc
    }
    Scaffold(content = { pad -> pad.calculateTopPadding() })
    each(listOf("a")) { it.length }
    each(listOf("a"), f = { s -> s.length })
}
`

func hoverText(t *testing.T, src, marker string, delta int) string {
	t.Helper()
	uri := "file:///work/lp.kt"
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": map[string]any{}}, &init)
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: src}})
	var h *Hover
	c.request("textDocument/hover", TextDocumentPositionParams{TextDocumentIdentifier{URI: uri}, pos(src, marker, delta)}, &h)
	if h == nil {
		return ""
	}
	return h.Contents.Value
}

func TestHoverLambdaParamTypes(t *testing.T) {
	for _, tc := range []struct{ marker, want string }{
		{"innerPadding ->", "innerPadding: PaddingValues"},
		{"pad ->", "pad: PaddingValues"},
		{"s ->", "s: String"},
		{"it.length", "it: String"},
	} {
		got := hoverText(t, lamParamSrc, tc.marker, 1)
		if !strings.Contains(got, tc.want) {
			t.Errorf("hover %q: want %q, got %q", tc.marker, tc.want, got)
		}
	}
}

func TestCompletionLambdaParamMembers(t *testing.T) {
	uri := "file:///work/lp.kt"
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": map[string]any{}}, &init)
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: lamParamSrc}})
	var cl CompletionList
	c.request("textDocument/completion", CompletionParams{TextDocumentPositionParams: TextDocumentPositionParams{TextDocumentIdentifier{URI: uri}, pos(lamParamSrc, "innerPadding.calc", 17)}}, &cl)
	ok := false
	for _, it := range cl.Items {
		if it.Label == "calculateTopPadding" {
			ok = true
		}
	}
	if !ok {
		t.Errorf("completion on innerPadding. lacks calculateTopPadding (%d items)", len(cl.Items))
	}
}

func TestHoverLambdaParamNegative(t *testing.T) {
	src := `package app
fun unknownCallee(block: (Int) -> Unit) {}
fun screen() {
    mystery { x -> x }
    unknownCallee { y -> y }
}
`
	if got := hoverText(t, src, "x ->", 0); strings.Contains(got, "x:") {
		t.Errorf("unknown callee must not type x: %q", got)
	}
	if got := hoverText(t, src, "y ->", 0); !strings.Contains(got, "y: Int") {
		t.Errorf("y: %q", got)
	}
}
