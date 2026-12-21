package lsp

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

func openDocs(t *testing.T, caps map[string]any, docs map[string]string) *client {
	t.Helper()
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": caps}, &init)
	c.notify("initialized", map[string]any{})
	for uri, src := range docs {
		c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: src}})
	}
	return c
}

// ---- selection range ----

const selSrc = `package app

class Box(val items: List<String>) {
    /** Counts long items. */
    fun count(limit: Int): Int {
        val n = items.filter { it.length > limit }.size
        println("n = ${n + 1} done")
        return n
    }
}
`

func selTexts(src string, sr *SelectionRange) []string {
	var out []string
	lines := strings.SplitAfter(src, "\n")
	off := func(p Position) int {
		o := 0
		for i := 0; i < p.Line; i++ {
			o += len(lines[i])
		}
		return o + p.Character
	}
	for r := sr; r != nil; r = r.Parent {
		out = append(out, src[off(r.Range.Start):off(r.Range.End)])
	}
	return out
}

func TestSelectionRange(t *testing.T) {
	uri := "file:///work/sel.kt"
	c := openDocs(t, map[string]any{}, map[string]string{uri: selSrc})
	var res []*SelectionRange
	c.request("textDocument/selectionRange", SelectionRangeParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Positions:    []Position{pos(selSrc, "filter {", 2), pos(selSrc, "n + 1", 0), pos(selSrc, "= ${", 0)},
	}, &res)
	if len(res) != 3 {
		t.Fatalf("got %d results", len(res))
	}
	got := selTexts(selSrc, res[0])
	want := []string{
		"filter",
		"items.filter { it.length > limit }",
		"items.filter { it.length > limit }.size",
		"val n = items.filter { it.length > limit }.size",
	}
	for i, w := range want {
		if i >= len(got) || got[i] != w {
			t.Fatalf("step %d: want %q, chain %q", i, w, got)
		}
	}
	mustContain := func(chain []string, s string) {
		t.Helper()
		for _, c := range chain {
			if c == s {
				return
			}
		}
		t.Errorf("chain lacks %q: %q", s, chain)
	}
	// later: the block contents, the block, the function, the function with its KDoc, the class body, the class, the file
	mustContain(got, "{\n        val n = items.filter { it.length > limit }.size\n        println(\"n = ${n + 1} done\")\n        return n\n    }")
	mustContain(got, "fun count(limit: Int): Int {\n        val n = items.filter { it.length > limit }.size\n        println(\"n = ${n + 1} done\")\n        return n\n    }")
	mustContain(got, selSrc)
	if !strings.HasPrefix(got[len(got)-2], "class Box") && !strings.HasPrefix(got[len(got)-2], "package") {
		t.Errorf("second to last: %q", got[len(got)-2])
	}
	for i := 1; i < len(got); i++ {
		if !strings.Contains(got[i], got[i-1]) || got[i] == got[i-1] {
			t.Errorf("not strictly growing at %d: %q -> %q", i, got[i-1], got[i])
		}
	}
	// inside a template expression: n -> n + 1 -> ${n + 1} -> string contents -> string
	got = selTexts(selSrc, res[1])
	want = []string{"n", "n + 1", "${n + 1}", "n = ${n + 1} done", "\"n = ${n + 1} done\""}
	for i, w := range want {
		if i >= len(got) || got[i] != w {
			t.Fatalf("template step %d: want %q, chain %q", i, w, got)
		}
	}
	// inside string text
	got = selTexts(selSrc, res[2])
	if len(got) < 3 || got[1] != "n = ${n + 1} done" && got[0] != "n = ${n + 1} done" {
		t.Errorf("string text chain: %q", got)
	}
}

func TestSelectionRangeKDoc(t *testing.T) {
	uri := "file:///work/sel.kt"
	c := openDocs(t, map[string]any{}, map[string]string{uri: selSrc})
	var res []*SelectionRange
	c.request("textDocument/selectionRange", SelectionRangeParams{
		TextDocument: TextDocumentIdentifier{URI: uri}, Positions: []Position{pos(selSrc, "count(", 1)},
	}, &res)
	got := selTexts(selSrc, res[0])
	if got[0] != "count" || !strings.HasPrefix(got[1], "fun count(limit: Int): Int") {
		t.Fatalf("chain: %q", got)
	}
	found := false
	for _, s := range got {
		if strings.HasPrefix(s, "/** Counts long items. */\n    fun count") {
			found = true
		}
	}
	if !found {
		t.Errorf("no step with the KDoc: %q", got)
	}
}

// ---- semantic tokens range / delta ----

func TestSemanticTokensRangeAndDelta(t *testing.T) {
	uri := "file:///work/sem.kt"
	var b strings.Builder
	b.WriteString("package app\n\n")
	for i := 0; i < 50; i++ {
		b.WriteString("@Deprecated(\"x\")\nfun f" + itoa(i) + "(a: Int): Int = a + " + itoa(i) + " // c\n")
	}
	src := b.String()
	c := openDocs(t, map[string]any{}, map[string]string{uri: src})
	td := TextDocumentIdentifier{URI: uri}

	var full SemanticTokensResult
	c.request("textDocument/semanticTokens/full", DocumentParams{td}, &full)
	if full.ResultID == "" || len(full.Data) == 0 {
		t.Fatalf("full: %+v", full)
	}
	abs := decodeTokens(full.Data)

	// range: lines 20..30 must equal the full result's tokens on those lines
	var rng SemanticTokens
	r := Range{Start: Position{Line: 20, Character: 0}, End: Position{Line: 31, Character: 0}}
	c.request("textDocument/semanticTokens/range", SemanticTokensRangeParams{td, r}, &rng)
	got := decodeTokens(rng.Data)
	var want [][5]uint32
	for _, tk := range abs {
		if tk[0] >= 20 && tk[0] <= 30 {
			want = append(want, tk)
		}
	}
	if len(got) == 0 || len(got) != len(want) {
		t.Fatalf("range: %d tokens, want %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("range token %d: %v, want %v", i, got[i], want[i])
		}
	}

	// delta after an edit: applying the edits to the old data gives the new full data
	edit := strings.Replace(src, "fun f10(", "fun renamed10(", 1)
	c.notify("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": uri, "version": 2},
		"contentChanges": []map[string]any{{"text": edit}}})
	var raw json.RawMessage
	c.request("textDocument/semanticTokens/full/delta", SemanticTokensDeltaParams{td, full.ResultID}, &raw)
	var delta SemanticTokensDelta
	if err := json.Unmarshal(raw, &delta); err != nil || delta.Edits == nil {
		t.Fatalf("delta: %s", raw)
	}
	data := append([]uint32{}, full.Data...)
	for _, e := range delta.Edits {
		data = append(append(append([]uint32{}, data[:e.Start]...), e.Data...), data[e.Start+e.DeleteCount:]...)
	}
	var now SemanticTokensResult
	c.request("textDocument/semanticTokens/full", DocumentParams{td}, &now)
	if len(now.Data) != len(data) {
		t.Fatalf("delta applied: %d values, full has %d", len(data), len(now.Data))
	}
	for i := range data {
		if data[i] != now.Data[i] {
			t.Fatalf("delta applied differs at %d", i)
		}
	}
	if len(delta.Edits) != 1 || len(delta.Edits[0].Data) > 10 {
		t.Errorf("delta not minimal: %+v", delta.Edits)
	}
	// an unknown previous id gets a full result
	raw = nil
	c.request("textDocument/semanticTokens/full/delta", SemanticTokensDeltaParams{td, "nope"}, &raw)
	var again SemanticTokensResult
	json.Unmarshal(raw, &again)
	if len(again.Data) != len(now.Data) {
		t.Errorf("stale delta: %s", raw)
	}
}

// decodeTokens turns relative semantic token data into absolute [line, char, len, type, mods].
func decodeTokens(d []uint32) [][5]uint32 {
	var out [][5]uint32
	var line, ch uint32
	for i := 0; i+4 < len(d); i += 5 {
		if d[i] > 0 {
			line += d[i]
			ch = d[i+1]
		} else {
			ch += d[i+1]
		}
		out = append(out, [5]uint32{line, ch, d[i+2], d[i+3], d[i+4]})
	}
	return out
}

// ---- type hierarchy ----

const thA = `package shapes

interface Shape { fun area(): Double }

abstract class Base : Shape

class Circle(val r: Double) : Base() {
    override fun area() = 3.14 * r * r
}

class Square(val s: Double) : Base(), Comparable<Square> {
    override fun area() = s * s
    override fun compareTo(other: Square) = 0
}
`

const thB = `package other

// an unrelated class with the same simple name
abstract class Base

class Fake : Base()

class Ring : shapes.Base()
`

func TestTypeHierarchy(t *testing.T) {
	ua, ub := "file:///work/a.kt", "file:///work/b.kt"
	c := openDocs(t, map[string]any{}, map[string]string{ua: thA, ub: thB})
	var items []HierarchyItem
	c.request("textDocument/prepareTypeHierarchy", TextDocumentPositionParams{TextDocumentIdentifier{ua}, pos(thA, "class Base", 7)}, &items)
	if len(items) != 1 || items[0].Name != "Base" || items[0].Data == nil {
		t.Fatalf("prepare: %+v", items)
	}
	names := func(xs []HierarchyItem) string {
		var n []string
		for _, x := range xs {
			n = append(n, x.Name)
		}
		return strings.Join(n, ",")
	}
	var subs []HierarchyItem
	c.request("typeHierarchy/subtypes", HierarchyItemParams{items[0]}, &subs)
	if got := names(subs); got != "Circle,Square,Ring" {
		t.Errorf("subtypes of shapes.Base: %s", got)
	}
	var sups []HierarchyItem
	c.request("typeHierarchy/supertypes", HierarchyItemParams{items[0]}, &sups)
	if got := names(sups); got != "Shape" {
		t.Errorf("supertypes of Base: %s", got)
	}
	// from a use site, through a supertype list
	c.request("textDocument/prepareTypeHierarchy", TextDocumentPositionParams{TextDocumentIdentifier{ua}, pos(thA, "class Square", 7)}, &items)
	c.request("typeHierarchy/supertypes", HierarchyItemParams{items[0]}, &sups)
	// (Comparable is a bundled builtin without a source location, so it is not listed)
	if got := names(sups); got != "Base" {
		t.Errorf("supertypes of Square: %s", got)
	}
	// the other package's Base has only Fake
	c.request("textDocument/prepareTypeHierarchy", TextDocumentPositionParams{TextDocumentIdentifier{ub}, pos(thB, "class Base", 7)}, &items)
	c.request("typeHierarchy/subtypes", HierarchyItemParams{items[0]}, &subs)
	if got := names(subs); got != "Fake" {
		t.Errorf("subtypes of other.Base: %s", got)
	}
	// not a type
	c.request("textDocument/prepareTypeHierarchy", TextDocumentPositionParams{TextDocumentIdentifier{ua}, pos(thA, "area()", 1)}, &items)
	if len(items) != 0 {
		t.Errorf("prepare on a function: %+v", items)
	}
}

// ---- call hierarchy ----

const chSrc = `package calls

class Repo(val name: String) {
    fun load(): String = name

    fun loadTwice(): String {
        val a = load()
        return a + load()
    }
}

fun helper(r: Repo) = r.load()

val shared = Repo("s")

fun main() {
    val r = Repo("x")
    println(helper(r))
    listOf(r).map(::helper)
    fun local() = r.loadTwice()
    local()
}
`

func TestCallHierarchy(t *testing.T) {
	uri := "file:///work/calls.kt"
	c := openDocs(t, map[string]any{}, map[string]string{uri: chSrc})
	td := TextDocumentIdentifier{uri}
	var items []HierarchyItem
	c.request("textDocument/prepareCallHierarchy", TextDocumentPositionParams{td, pos(chSrc, "fun load()", 5)}, &items)
	if len(items) != 1 || items[0].Name != "load" {
		t.Fatalf("prepare: %+v", items)
	}
	var in []CallHierarchyIncomingCall
	c.request("callHierarchy/incomingCalls", HierarchyItemParams{items[0]}, &in)
	got := map[string]int{}
	for _, x := range in {
		got[x.From.Name] = len(x.FromRanges)
	}
	if len(got) != 2 || got["loadTwice"] != 2 || got["helper"] != 1 {
		t.Errorf("incoming calls of load: %v", got)
	}

	// a class: instantiations only, grouped by caller (a top-level property counts as caller)
	c.request("textDocument/prepareCallHierarchy", TextDocumentPositionParams{td, pos(chSrc, "class Repo", 7)}, &items)
	if len(items) != 1 || items[0].Name != "Repo" {
		t.Fatalf("prepare class: %+v", items)
	}
	c.request("callHierarchy/incomingCalls", HierarchyItemParams{items[0]}, &in)
	got = map[string]int{}
	for _, x := range in {
		got[x.From.Name] = len(x.FromRanges)
	}
	if len(got) != 2 || got["shared"] != 1 || got["main"] != 1 {
		t.Errorf("incoming calls of Repo: %v", got)
	}

	// outgoing from main: Repo, println, helper (call and ::helper), listOf, map, local; not loadTwice (inside local)
	c.request("textDocument/prepareCallHierarchy", TextDocumentPositionParams{td, pos(chSrc, "fun main", 5)}, &items)
	var out []CallHierarchyOutgoingCall
	c.request("callHierarchy/outgoingCalls", HierarchyItemParams{items[0]}, &out)
	got = map[string]int{}
	for _, x := range out {
		got[x.To.Name] = len(x.FromRanges)
	}
	if got["Repo"] != 1 || got["helper"] != 2 || got["local"] != 1 || got["loadTwice"] != 0 {
		t.Errorf("outgoing calls of main: %v", got)
	}
	// a local function is a caller of its own calls
	c.request("textDocument/prepareCallHierarchy", TextDocumentPositionParams{td, pos(chSrc, "fun loadTwice", 5)}, &items)
	c.request("callHierarchy/incomingCalls", HierarchyItemParams{items[0]}, &in)
	if len(in) != 1 || in[0].From.Name != "local" {
		t.Errorf("incoming calls of loadTwice: %+v", in)
	}
	// stale item (file edited so the declaration moved): empty, no error
	stale := items[0]
	stale.Data.Offset += 1000
	c.request("callHierarchy/outgoingCalls", HierarchyItemParams{stale}, &out)
	if len(out) != 0 {
		t.Errorf("stale item: %+v", out)
	}
}

// ---- watched files ----

func TestWatchedFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "src", "a.kt")
	os.MkdirAll(filepath.Dir(a), 0o755)
	os.WriteFile(a, []byte("package p\nfun old() = 1\n"), 0o644)
	mainSrc := "package p\nfun use() = gen() + old()\n"
	mainURI := analysis.PathToURI(filepath.Join(dir, "src", "main.kt"))
	os.WriteFile(analysis.URIToPath(mainURI), []byte(mainSrc), 0o644)

	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": analysis.PathToURI(dir), "initializationOptions": map[string]any{"dependencies": false},
		"capabilities": map[string]any{"workspace": map[string]any{"didChangeWatchedFiles": map[string]any{"dynamicRegistration": true}}}}, &init)
	c.notify("initialized", map[string]any{})
	// the server asks the client to watch Kotlin files
	reg := waitFor(t, c, "client/registerCapability")
	if !strings.Contains(string(reg.Params), "**/*.kt") {
		t.Errorf("registration: %s", reg.Params)
	}
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: mainURI, LanguageID: "kotlin", Version: 1, Text: mainSrc}})
	td := TextDocumentIdentifier{mainURI}
	var locs []Location
	c.request("textDocument/definition", TextDocumentPositionParams{td, pos(mainSrc, "gen()", 0)}, &locs)
	if len(locs) != 0 {
		t.Fatalf("gen resolved before it exists: %+v", locs)
	}
	// a generator writes a new file; one under a skipped dir is ignored
	g := filepath.Join(dir, "src", "gen.kt")
	os.WriteFile(g, []byte("package p\nfun gen() = 2\n"), 0o644)
	skipped := filepath.Join(dir, ".hidden", "x.kt")
	os.MkdirAll(filepath.Dir(skipped), 0o755)
	os.WriteFile(skipped, []byte("package p\nfun hidden() = 3\n"), 0o644)
	c.notify("workspace/didChangeWatchedFiles", DidChangeWatchedFilesParams{Changes: []FileEvent{
		{URI: analysis.PathToURI(g), Type: 1}, {URI: analysis.PathToURI(skipped), Type: 1}}})
	c.request("textDocument/definition", TextDocumentPositionParams{td, pos(mainSrc, "gen()", 0)}, &locs)
	if len(locs) != 1 || !strings.HasSuffix(locs[0].URI, "gen.kt") {
		t.Fatalf("gen after create: %+v", locs)
	}
	var syms []SymbolInformation
	c.request("workspace/symbol", WorkspaceSymbolParams{Query: "hidden"}, &syms)
	if len(syms) != 0 {
		t.Errorf("file under a hidden dir was indexed: %+v", syms)
	}
	// the folder is deleted
	os.RemoveAll(filepath.Join(dir, "src", "a.kt"))
	os.Remove(g)
	c.notify("workspace/didChangeWatchedFiles", DidChangeWatchedFilesParams{Changes: []FileEvent{{URI: analysis.PathToURI(filepath.Join(dir, "src")), Type: 3}}})
	c.request("textDocument/definition", TextDocumentPositionParams{td, pos(mainSrc, "old()", 0)}, &locs)
	if len(locs) != 0 {
		t.Errorf("old still resolves after its folder was deleted: %+v", locs)
	}
	// the open document itself survives
	var h *Hover
	c.request("textDocument/hover", TextDocumentPositionParams{td, pos(mainSrc, "use()", 0)}, &h)
	if h == nil {
		t.Errorf("open document dropped by folder deletion")
	}
}

// waitFor reads messages until a server request with the given method arrives.
func waitFor(t *testing.T, c *client, method string) *jsonrpcMessage {
	t.Helper()
	for {
		select {
		case m := <-c.msgs:
			if m == nil {
				t.Fatal("connection closed")
			}
			if m.Method == method {
				return &jsonrpcMessage{Params: m.Params}
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %s", method)
		}
	}
}

type jsonrpcMessage struct{ Params json.RawMessage }

// Every offset of the test sources: selection chains grow strictly and end at the whole file, and
// semantic tokens of any line window equal the full result's tokens on those lines.
func TestSelectionAndRangeTokensOnTestdata(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/*.kt")
	if len(files) == 0 {
		t.Skip("no testdata")
	}
	s := NewServer(strings.NewReader(""), io.Discard, log.New(io.Discard, "", 0))
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		f := s.ws.Update(text.New("file://"+path, 1, src), true)
		for off := 0; off <= len(src); off++ {
			spans := selectionSpans(f, off)
			if len(spans) == 0 || spans[len(spans)-1] != (span{0, len(src)}) {
				t.Fatalf("%s@%d: chain does not end at the file: %v", path, off, spans)
			}
			for i := 1; i < len(spans); i++ {
				a, b := spans[i-1], spans[i]
				if b.start > a.start || b.end < a.end || a == b {
					t.Fatalf("%s@%d: not nested: %v", path, off, spans)
				}
			}
		}
		full := decodeTokens(s.semanticData(f, 0, len(src)))
		lines := f.Doc.LineCount()
		for lo := 0; lo < lines; lo += 7 {
			hi := lo + 5
			got := decodeTokens(s.semanticData(f, f.Doc.LineStart(lo), f.Doc.LineStart(min(hi, lines-1))))
			var want [][5]uint32
			for _, tk := range full {
				if int(tk[0]) >= lo && int(tk[0]) < min(hi, lines-1) {
					want = append(want, tk)
				}
			}
			if len(got) != len(want) {
				t.Fatalf("%s lines %d-%d: %d tokens, want %d", path, lo, hi, len(got), len(want))
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("%s lines %d-%d: token %d = %v, want %v", path, lo, hi, i, got[i], want[i])
				}
			}
		}
	}
}
