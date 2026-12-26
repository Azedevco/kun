package classfile

import (
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/classfile/classtest"
)

func TestCompare(t *testing.T) {
	base := func() classtest.Class {
		return classtest.Class{Name: "com/x/Foo", Source: "Foo.kt", Methods: []string{"a", "b"}, Consts: map[string]int32{"A": 1, "-B": 2}, Code: "1", Line: 5, Note: "n", Offset: "1"}
	}
	for _, c := range []struct {
		name       string
		change     func(*classtest.Class)
		structural string
		same       bool
	}{
		{"nothing", func(*classtest.Class) {}, "", true},
		{"body and lines", func(c *classtest.Class) { c.Code, c.Line, c.Offset = "changed", 9, "77" }, "", true},
		{"a body mentions a nested class of another one", func(c *classtest.Class) { c.Inner = []string{"com/y/Bar$Baz"} }, "", true},
		{"private constant", func(c *classtest.Class) { c.Consts["-B"] = 3 }, "", true},
		{"constant", func(c *classtest.Class) { c.Consts["A"] = 3 }, "", false},
		{"annotation", func(c *classtest.Class) { c.Note = "m" }, "", false},
		{"own nested class", func(c *classtest.Class) { c.Inner = []string{"com/x/Foo$In"} }, "", false},
		{"method added", func(c *classtest.Class) { c.Methods = append(c.Methods, "c") }, "method added: Foo.c", false},
		{"method removed", func(c *classtest.Class) { c.Methods = c.Methods[:1] }, "method removed: Foo.b", false},
		{"field added", func(c *classtest.Class) { c.Consts["C"] = 1 }, "field added: Foo.C", false},
		{"visibility", func(c *classtest.Class) { delete(c.Consts, "A"); c.Consts["-A"] = 1 }, "modifiers changed: Foo.A", false},
		{"superclass", func(c *classtest.Class) { c.Super = "com/x/Base" }, "class declaration changed: Foo", false},
		{"order of methods", func(c *classtest.Class) { c.Methods = []string{"b", "a"} }, "", true},
	} {
		n := base()
		c.change(&n)
		o, err := Parse(classtest.Build(base()))
		if err != nil {
			t.Fatal(err)
		}
		k, err := Parse(classtest.Build(n))
		if err != nil {
			t.Fatal(c.name, err)
		}
		if k.Name != "com/x/Foo" || k.SourceFile != "Foo.kt" {
			t.Errorf("%+v", k)
		}
		if got := Structural(o, k); got != c.structural {
			t.Errorf("%s: structural %q", c.name, got)
		}
		if got := SameABI(o, k); got != c.same {
			t.Errorf("%s: same ABI %v\n%s\n%s", c.name, got, strings.Join(o.abi, "\n"), strings.Join(k.abi, "\n"))
		}
	}
}

func TestBroken(t *testing.T) {
	b := classtest.Build(classtest.Class{Name: "A", Source: "A.kt", Methods: []string{"m"}, Consts: map[string]int32{"A": 1}, Code: "x"})
	for i := range b {
		if _, err := Parse(b[:i]); err == nil {
			t.Fatalf("no error for %d of %d bytes", i, len(b))
		}
		c := append([]byte(nil), b...)
		c[i] ^= 0xff
		_, _ = Parse(c) // must not panic or hang
	}
}

func TestTypeParams(t *testing.T) {
	for sig, want := range map[string]int{
		"Ljava/lang/Object;":                       0,
		"<T:Ljava/lang/Object;>Lx/A<TT;>;":         1,
		"<T:Ljava/lang/Object;K::Lx/I<TT;>;>Lx/A;": 2,
		"<T:Ljava/lang/Number;:Lx/I;V:TT;>Lx/A;":   2,
	} {
		if got := typeParams(sig); got != want {
			t.Errorf("%s: %d, want %d", sig, got, want)
		}
	}
}
