package analysis

import (
	"os"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

func load(t *testing.T) (*Workspace, *File) {
	src, err := os.ReadFile("../../testdata/modern.kt")
	if err != nil {
		t.Fatal(err)
	}
	w := New()
	f := w.Update(text.New("file:///modern.kt", 1, string(src)), true)
	return w, f
}

// resolve finds the n-th occurrence of needle and resolves the identifier at offset+delta.
func resolve(t *testing.T, w *Workspace, f *File, needle string, delta int) []Target {
	i := strings.Index(f.Doc.Text, needle)
	if i < 0 {
		t.Fatalf("needle %q not found", needle)
	}
	_, ts := w.NewResolver().ResolveAt(f, i+delta)
	return ts
}

func TestResolve(t *testing.T) {
	w, f := load(t)
	cases := []struct {
		needle string
		delta  int
		kind   kotlin.DeclKind
		name   string
		sig    string
	}{
		{"v.update(", 0, kotlin.KindLocalVariable, "v", ""},
		{"v.update(", 2, kotlin.KindFunction, "update", "fun update(v: String)"},
		{"c.hex()", 2, kotlin.KindFunction, "hex", ""},
		{"hex().shout()", 6, kotlin.KindFunction, "shout", "fun String.shout(): String"},
		{"Color.RED\n", 6, kotlin.KindEnumEntry, "RED", ""},
		{"println(k)", 8, kotlin.KindLocalVariable, "k", ""},
		{"println(k)", 0, kotlin.KindFunction, "println", ""},
		{"println(inner)", 9, kotlin.KindLocalVariable, "inner", ""},
		{"n == 2", 0, kotlin.KindLambdaParam, "n", ""},
		{"it + 1", 0, kotlin.KindLambdaParam, "it", ""},
		{"e.message", 0, kotlin.KindLocalVariable, "e", ""},
		{"e.message", 2, kotlin.KindProperty, "message", ""},
		{"s.r > 0", 2, kotlin.KindProperty, "r", "val r: Double"},
		{"city.value", 0, kotlin.KindProperty, "city", ""},
		{"rgb.toString", 0, kotlin.KindProperty, "rgb", ""},
		{"rgb.toString", 4, kotlin.KindFunction, "toString", "fun toString(radix: Int): String"},
		{"Shape.Circle if", 6, kotlin.KindClass, "Circle", ""},
		{"x * 2", 0, kotlin.KindLocalVariable, "x", ""},
		{"listOf(1, 2).withIndex", 13, kotlin.KindFunction, "withIndex", ""},
		{"uppercase() +", 0, kotlin.KindFunction, "uppercase", ""},
	}
	for _, c := range cases {
		ts := resolve(t, w, f, c.needle, c.delta)
		if len(ts) == 0 {
			t.Errorf("%q+%d: unresolved", c.needle, c.delta)
			continue
		}
		d := ts[0].Decl
		if d.Kind != c.kind || d.Name != c.name || (c.sig != "" && d.Signature() != c.sig) {
			t.Errorf("%q+%d: got %s %s %q", c.needle, c.delta, d.Kind, d.Name, d.Signature())
		}
	}
}
