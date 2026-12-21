package lsp

import "testing"

const visSrc = `package app

class Greeter(private val prefix: String) {
    private fun secret() = 1
    fun greet() = prefix
    fun inside(other: Greeter) {
        other.
    }
    class Nested {
        fun f(g: Greeter) {
            g.
        }
    }
}

fun main() {
    val g = Greeter("x")
    g.
}
`

func TestCompletionHidesInaccessiblePrivateMembers(t *testing.T) {
	uri := "file:///work/vis.kt"
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": map[string]any{}}, &init)
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: visSrc}})
	td := TextDocumentIdentifier{URI: uri}
	labels := func(p Position) map[string]bool {
		var cl CompletionList
		c.request("textDocument/completion", CompletionParams{TextDocumentPositionParams: TextDocumentPositionParams{td, p}}, &cl)
		m := map[string]bool{}
		for _, it := range cl.Items {
			m[it.Label] = true
		}
		return m
	}
	// outside the class: private members are not accessible
	got := labels(pos(visSrc, "g.\n}", 2))
	if got["prefix"] || got["secret"] || !got["greet"] {
		t.Errorf("outside class: prefix=%v secret=%v greet=%v", got["prefix"], got["secret"], got["greet"])
	}
	// inside the declaring class (another instance): accessible
	got = labels(pos(visSrc, "other.\n", 6))
	if !got["prefix"] || !got["secret"] {
		t.Errorf("inside class: prefix=%v secret=%v", got["prefix"], got["secret"])
	}
	// nested class sees the outer class's private members
	got = labels(pos(visSrc, "g.\n        }", 2))
	if !got["prefix"] || !got["secret"] {
		t.Errorf("nested class: prefix=%v secret=%v", got["prefix"], got["secret"])
	}
}
