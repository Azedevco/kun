package lsp

import (
	"strings"
	"testing"
)

const lambdaSrc = `package app

interface RowScope {
    fun align(a: Int): Int
    val rowOnly: Int
}
interface ColumnScope { fun colOnly(): Int }
fun Row(content: RowScope.() -> Unit) {}
fun Column(content: ColumnScope.() -> Unit) {}

fun screen() {
    Row {
        ali
    }
    Column {
        Row {
            this.
        }
    }
}
`

func TestCompletionInsideReceiverLambda(t *testing.T) {
	uri := "file:///work/screen.kt"
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": map[string]any{}}, &init)
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: lambdaSrc}})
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
	// scope completion inside Row { } offers RowScope members but not ColumnScope's
	got := labels(pos(lambdaSrc, "ali\n", 3))
	if !got["align"] || !got["rowOnly"] || got["colOnly"] {
		t.Errorf("scope completion in Row: align=%v rowOnly=%v colOnly=%v", got["align"], got["rowOnly"], got["colOnly"])
	}
	// `this.` in the innermost lambda completes the innermost receiver
	got = labels(pos(lambdaSrc, "this.\n", 5))
	if !got["align"] || got["colOnly"] {
		t.Errorf("this. in Row: align=%v colOnly=%v", got["align"], got["colOnly"])
	}
	// in Column { Row { } } both receivers are visible unqualified
	got = labels(pos(lambdaSrc, "this.\n", 0))
	if !got["colOnly"] || !got["align"] {
		t.Errorf("nested scope: colOnly=%v align=%v", got["colOnly"], got["align"])
	}
	if strings.Contains(lambdaSrc, "\t") {
		t.Fatal("test source must use spaces")
	}
}
