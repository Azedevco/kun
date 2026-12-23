package lsp

// Regression tests for the false positives found by running `check` over real projects.

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Azedevco/kun/lsp/internal/text"
)

func diagsOf(src string) []Diagnostic {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	f := s.ws.Update(text.New("file:///d.kt", 1, src), true)
	return s.diagnostics(f)
}

func TestNullableAsThenStatement(t *testing.T) {
	src := "package p\nfun f4(s: Any?): Int { val a2 = s as String?\n    return a2?.length ?: 0 }\nfun f5(s: Any?) { val a = s as String?\n if (a != null) println(a) }\nfun f6(s: Any?) { val a = s as String?\n println(a) }\n"
	for _, d := range diagsOf(src) {
		t.Errorf("unexpected %s: %s", d.Code, d.Message)
	}
}

func TestSuppressUnusedLocal(t *testing.T) {
	src := "package p\nfun g() { @Suppress(\"UNUSED_VARIABLE\") val t = 5\n @Suppress(\"unused\") val u = 6 }\n"
	for _, d := range diagsOf(src) {
		t.Errorf("unexpected %s: %s", d.Code, d.Message)
	}
}

func TestRemoveUnusedVariableAction(t *testing.T) {
	src := "package p\nfun g() {\n    val t: Int = compute(1)\n}\nfun compute(x: Int) = x\n"
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	f := s.ws.Update(text.New("file:///d.kt", 1, src), true)
	var p CodeActionParams
	p.TextDocument.URI = f.URI
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNUSED_VARIABLE" {
			p.Context.Diagnostics = append(p.Context.Diagnostics, d)
			p.Range = d.Range
		}
	}
	if len(p.Context.Diagnostics) != 1 {
		t.Fatalf("diagnostics %v", p.Context.Diagnostics)
	}
	for _, a := range s.codeAction(p) {
		if strings.Contains(a.Title, "_") {
			t.Errorf("offers %q", a.Title)
		}
		if a.Title == "Remove variable 't'" {
			e := a.Edit.Changes[f.URI][0]
			got := src[:f.Doc.Offset(e.Range.Start)] + e.NewText + src[f.Doc.Offset(e.Range.End):]
			if want := "package p\nfun g() {\n    compute(1)\n}\nfun compute(x: Int) = x\n"; got != want {
				t.Errorf("got %q", got)
			}
			return
		}
	}
	t.Error("no 'Remove variable' action")
}

func TestDataClassSynthetics(t *testing.T) {
	src := "package p\ndata class P(val name: String, val age: Int) { override fun toString() = name }\nenum class E { A }\nfun f(p: P) {\n    p.copy(age = 3)\n    p.component2()\n    E.valueOf(\"A\")\n    p.\n}\n"
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	f := s.ws.Update(text.New("file:///d.kt", 1, src), true)
	hov := func(needle string) string {
		h := s.hover(TextDocumentPositionParams{TextDocumentIdentifier{f.URI}, f.Doc.Position(strings.Index(src, needle) + 1)})
		if h == nil {
			return ""
		}
		return h.Contents.Value
	}
	if h := hov("copy"); !strings.Contains(h, "copy(") || !strings.Contains(h, "age: Int") {
		t.Errorf("hover copy: %q", h)
	}
	if h := hov("component2"); !strings.Contains(h, "component2(): Int") {
		t.Errorf("hover component2: %q", h)
	}
	if h := hov("valueOf"); !strings.Contains(h, "value: String") {
		t.Errorf("hover valueOf: %q", h)
	}
	off := strings.Index(src, "p.\n") + 2
	list := s.completion(CompletionParams{TextDocumentPositionParams: TextDocumentPositionParams{TextDocumentIdentifier{f.URI}, f.Doc.Position(off)}})
	count := map[string]int{}
	for _, it := range list.Items {
		count[it.Label]++
	}
	for _, want := range []string{"copy", "component1", "component2", "toString", "hashCode", "name"} {
		if count[want] != 1 {
			t.Errorf("completion %s: %d items (all %v)", want, count[want], count)
		}
	}
}

func TestRenameRefusesUnresolvedUses(t *testing.T) {
	src := "package p\nclass X { val localName = 1 }\nfun f(x: X) = x.localName\nfun g(y: Any?) = (y as dynamicThing).localName\n"
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	f := s.ws.Update(text.New("file:///d.kt", 1, src), true)
	var p RenameParams
	p.TextDocument.URI = f.URI
	p.Position = f.Doc.Position(strings.Index(src, "localName"))
	p.NewName = "other"
	if _, err := s.rename(p); err == nil || !strings.Contains(err.Message, "could not be resolved") {
		t.Errorf("rename with an unresolved use: err %v", err)
	}
	src2 := "package p\nclass X { val localName = 1 }\nfun f(x: X) = x.localName\n"
	f = s.ws.Update(text.New("file:///d.kt", 2, src2), true)
	p.Position = f.Doc.Position(strings.Index(src2, "localName"))
	res, err := s.rename(p)
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if n := len(res.(WorkspaceEdit).Changes[f.URI]); n != 2 {
		t.Errorf("edits %d, want 2", n)
	}
}

// Already well-formatted code (Kotlin coding conventions) must come out unchanged.
func TestFormatKeepsConventions(t *testing.T) {
	src := `import org.junit.Assert.*

/** Doc. */
@RunWith(X::class)
class A {
    fun login(): Result<User> =
        apiCall { api.login() }
            .onSuccess { set(it) }

    fun logout(): Result<Unit> =
        apiCall {
            api.logout()
        }.map { }
            .onSuccess {
                clear()
            }

    fun wrapped(a: Int,
        b: Int) {
        combine(
            a,
            b) { x, y -> x to y }
            .filter { it.first > 0 }
        val m = ph(1,
            "a") +
            ph(2,
                "b")
        val f = g(1,
            2)
            ?: 0
        val t =
            if (a > 0) "x"
            else "y"
        val l = FLAG_A or
            FLAG_B
        var step = 0
        settled += step
        state.update { it }
        val p = listOf(
            *pair(1),
            -1,
        )
    }

    var x = 0
        private set
    val y: Int
        get() = 1
    var z = 0
        get() {
            return field
        }
        private set

    fun f(xs: List<Int>, ok: Boolean) {
        for (b in xs) when (b) {
            is Int -> println(b)
            else -> {}
        }
        val e = when (xs.size) {
            1, 2 ->
                "small"
            else -> "big"
        }
        val ok2 = xs.isEmpty() ||
            check(xs, 1,
                2) == 3
        arr.put(JSONObject().put("a", 1)
            .put("b", 2))
        store(listOf(1) +
            xs.filter { it > 0 })
        xs.forEach { x ->
            val y = x.takeIf { it > 0 }
                ?: 0
            println(y)
        }
        foo(
            1,
            2,
        )
        val q = xs.firstOrNull()
            ?.let { it + 1 }
            ?: 0
        if (ok &&
            q > 0
        ) {
            println(q)
        }
    }
}
`
	if got := Format(src, "    ", 0, 1<<30); got != src {
		t.Errorf("format changed conventional code:\n%s", lineDiff(src, got))
	}
}

func lineDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for i := 0; i < len(al) && i < len(bl); i++ {
		if al[i] != bl[i] {
			out = append(out, "- "+al[i], "+ "+bl[i])
		}
	}
	return strings.Join(out, "\n")
}

func TestFormatEditorConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(p, s string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, ".editorconfig"), "root = true\n[*]\nindent_size = 4\n[*.{kt,kts}]\nindent_style = space\nindent_size = 2\n")
	src := "class A {\n  fun f() {\n    g()\n  }\n}\n"
	kt := filepath.Join(dir, "src", "A.kt")
	write(kt, src)
	if code := FormatFiles("kotlin-lsp", []string{kt}, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got, _ := os.ReadFile(kt); string(got) != src {
		t.Errorf("2-space .editorconfig not honoured:\n%s", got)
	}
	if code := FormatFiles("kotlin-lsp", []string{"--indent", "4", kt}, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got, _ := os.ReadFile(kt); string(got) != "class A {\n    fun f() {\n        g()\n    }\n}\n" {
		t.Errorf("--indent 4:\n%s", got)
	}
}
