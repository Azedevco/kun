package lsp

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/KotlineLSP/internal/jsonrpc"
)

type client struct {
	t     *testing.T
	conn  *jsonrpc.Conn
	id    int
	diags map[string][]Diagnostic
	msgs  chan *jsonrpc.Message
}

func startServer(t *testing.T) *client {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	s := NewServer(sr, sw, log.New(io.Discard, "", 0))
	go s.Run()
	c := &client{t: t, conn: jsonrpc.NewConn(cr, cw), diags: map[string][]Diagnostic{}, msgs: make(chan *jsonrpc.Message, 1000)}
	go func() {
		for {
			m, err := c.conn.Read()
			if err != nil {
				close(c.msgs)
				return
			}
			c.msgs <- m
		}
	}()
	t.Cleanup(func() { cw.Close() })
	return c
}

func (c *client) notify(method string, params any) {
	if err := c.conn.Notify(method, params); err != nil {
		c.t.Fatal(err)
	}
}

// request sends a request and waits for the response, collecting diagnostics meanwhile.
func (c *client) request(method string, params any, out any) {
	c.t.Helper()
	c.id++
	if err := c.conn.Request(c.id, method, params); err != nil {
		c.t.Fatal(err)
	}
	for {
		var m *jsonrpc.Message
		select {
		case m = <-c.msgs:
		case <-time.After(10 * time.Second):
			c.t.Fatalf("%s: timeout", method)
		}
		if m == nil {
			c.t.Fatal("connection closed")
		}
		if m.Method == "textDocument/publishDiagnostics" {
			var p PublishDiagnosticsParams
			json.Unmarshal(m.Params, &p)
			c.diags[p.URI] = p.Diagnostics
			continue
		}
		if m.ID != nil && m.Method == "" {
			if m.Error != nil {
				c.t.Fatalf("%s: %v", method, m.Error)
			}
			if out != nil {
				if err := json.Unmarshal(m.Result, out); err != nil {
					c.t.Fatalf("%s: decode %s: %v", method, m.Result, err)
				}
			}
			return
		}
	}
}

func pos(src, needle string, delta int) Position {
	i := strings.Index(src, needle)
	if i < 0 {
		panic("needle not found: " + needle)
	}
	i += delta
	line := strings.Count(src[:i], "\n")
	col := i - (strings.LastIndex(src[:i], "\n") + 1)
	return Position{Line: line, Character: col}
}

func TestEndToEnd(t *testing.T) {
	data, err := os.ReadFile("../../testdata/modern.kt")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	uri := "file:///work/modern.kt"
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": map[string]any{
		"textDocument": map[string]any{"completion": map[string]any{"completionItem": map[string]any{"snippetSupport": true}}}}}, &init)
	if init["capabilities"] == nil {
		t.Fatal("no capabilities")
	}
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: src}})
	td := TextDocumentIdentifier{URI: uri}

	// hover
	var h Hover
	c.request("textDocument/hover", TextDocumentPositionParams{td, pos(src, "v.update(", 2)}, &h)
	if !strings.Contains(h.Contents.Value, "fun update(v: String)") {
		t.Errorf("hover: %q", h.Contents.Value)
	}
	c.request("textDocument/hover", TextDocumentPositionParams{td, pos(src, "val v = Vm()", 4)}, &h)
	if !strings.Contains(h.Contents.Value, "val v: Vm") {
		t.Errorf("hover inferred: %q", h.Contents.Value)
	}
	c.request("textDocument/hover", TextDocumentPositionParams{td, pos(src, "println(c", 1)}, &h)
	if !strings.Contains(h.Contents.Value, "Prints the given") {
		t.Errorf("hover stdlib: %q", h.Contents.Value)
	}

	// diagnostics arrived with the first response
	if d := c.diags[uri]; len(d) != 1 || d[0].Code != "UNUSED_IMPORT" {
		t.Errorf("diagnostics: %+v", d)
	}

	// definition
	var locs []Location
	c.request("textDocument/definition", TextDocumentPositionParams{td, pos(src, "c.hex()", 2)}, &locs)
	if len(locs) != 1 || locs[0].Range.Start != pos(src, "fun hex", 4) {
		t.Errorf("definition: %+v", locs)
	}

	// references
	c.request("textDocument/references", ReferenceParams{TextDocumentPositionParams: TextDocumentPositionParams{td, pos(src, "class Vm", 6)}}, &locs)
	if len(locs) != 1 {
		t.Errorf("references to Vm: %+v", locs)
	}

	// completion after a dot
	var cl CompletionList
	c.request("textDocument/completion", CompletionParams{TextDocumentPositionParams: TextDocumentPositionParams{td, pos(src, "v.update(", 2)}}, &cl)
	labels := map[string]bool{}
	for _, it := range cl.Items {
		labels[it.Label] = true
	}
	for _, want := range []string{"update", "city", "toString", "let", "apply"} {
		if !labels[want] {
			t.Errorf("member completion missing %q (got %d items)", want, len(cl.Items))
		}
	}
	// scope completion
	c.request("textDocument/completion", CompletionParams{TextDocumentPositionParams: TextDocumentPositionParams{td, pos(src, "    v.update(", 4)}}, &cl)
	labels = map[string]bool{}
	for _, it := range cl.Items {
		labels[it.Label] = true
	}
	for _, want := range []string{"v", "area", "Shape", "println", "listOf", "when", "Color"} {
		if !labels[want] {
			t.Errorf("scope completion missing %q", want)
		}
	}

	// signature help
	var sh SignatureHelp
	c.request("textDocument/signatureHelp", TextDocumentPositionParams{td, pos(src, "v.update(\"Baku\")", 9)}, &sh)
	if len(sh.Signatures) != 1 || sh.Signatures[0].Label != "update(v: String): Unit" {
		t.Errorf("signature help: %+v", sh)
	}

	// rename
	var we WorkspaceEdit
	c.request("textDocument/rename", RenameParams{TextDocumentPositionParams{td, pos(src, "fun hex", 4)}, "toHex"}, &we)
	if n := len(we.Changes[uri]); n != 2 {
		t.Errorf("rename edits: %d %+v", n, we)
	}

	// symbols
	var syms []DocumentSymbol
	c.request("textDocument/documentSymbol", DocumentParams{td}, &syms)
	if len(syms) < 10 {
		t.Errorf("document symbols: %d", len(syms))
	}

	// semantic tokens
	var st SemanticTokens
	c.request("textDocument/semanticTokens/full", DocumentParams{td}, &st)
	if len(st.Data) == 0 || len(st.Data)%5 != 0 {
		t.Errorf("semantic tokens: %d", len(st.Data))
	}

	// incremental change introduces a val reassignment
	change := DidChangeParams{}
	change.TextDocument.URI = uri
	change.TextDocument.Version = 2
	p := pos(src, "    v.update(\"Baku\")", 0)
	change.ContentChanges = append(change.ContentChanges, struct {
		Range *Range `json:"range,omitempty"`
		Text  string `json:"text"`
	}{&Range{Start: p, End: p}, "    v = Vm()\n"})
	c.notify("textDocument/didChange", change)
	c.request("textDocument/documentSymbol", DocumentParams{td}, &syms)
	found := false
	for _, d := range c.diags[uri] {
		if d.Code == "VAL_REASSIGNMENT" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected VAL_REASSIGNMENT after change, got %+v", c.diags[uri])
	}

	var acts []CodeAction
	c.request("textDocument/codeAction", CodeActionParams{TextDocument: td, Range: c.diags[uri][0].Range,
		Context: struct {
			Diagnostics []Diagnostic `json:"diagnostics"`
		}{c.diags[uri]}}, &acts)
	titles := map[string]bool{}
	for _, a := range acts {
		titles[a.Title] = true
	}
	if !titles["Remove unused import"] || !titles["Change 'val' to 'var'"] || !titles["Organize imports"] {
		t.Errorf("code actions: %v", titles)
	}

	c.request("shutdown", nil, nil)
}
