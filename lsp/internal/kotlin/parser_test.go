package kotlin

import (
	"os"
	"testing"
)

func TestParseModern(t *testing.T) {
	src, err := os.ReadFile("../../testdata/modern.kt")
	if err != nil {
		t.Fatal(err)
	}
	f := Parse(string(src), false)
	for _, e := range f.Errors {
		t.Errorf("unexpected error %q at %d: %q", e.Msg, e.Start, string(src[e.Start:min(len(src), e.End+10)]))
	}
	names := map[string]bool{}
	f.Walk(func(d *Decl) bool {
		names[d.Name] = true
		if testing.Verbose() {
			t.Logf("%-16s %-12s %q", d.Kind, d.Name, d.Signature())
		}
		return true
	})
	for _, n := range []string{"Logger", "Shape", "Circle", "Empty", "Handler", "area", "Vm", "city", "RED", "hex",
		"shout", "second", "json", "tpl", "i", "x", "k", "n", "inner", "main", "v", "c", "e", "logger", "it"} {
		if !names[n] {
			t.Errorf("missing decl %s", n)
		}
	}
	if f.Package != "com.example.app" || len(f.Imports) != 3 || f.Imports[2].Name() != "Id" {
		t.Errorf("package/imports wrong: %q %+v", f.Package, f.Imports)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"fun f( { }":           "",
		"class { }":            "Name expected",
		"val x = \"abc":        "Unterminated string literal",
		"fun f() { val y = 1 ": "Missing '}'",
		"fun g(a) {}":          "Parameters must have type annotation",
	}
	for src, want := range cases {
		f := Parse(src, false)
		if len(f.Errors) == 0 {
			t.Errorf("%q: expected errors", src)
			continue
		}
		if want == "" {
			continue
		}
		found := false
		for _, e := range f.Errors {
			if e.Msg == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%q: want %q, got %+v", src, want, f.Errors)
		}
	}
}

func TestAnnotatedFunctionTypes(t *testing.T) {
	src := `package x

@Composable
fun Theme(dark: Boolean = false, content: @Composable () -> Unit) {}
fun Row(content: @Composable RowScope.() -> Unit, onClick: (@Composable () -> Unit)? = null) {}
val f: @Composable (Int) -> Unit = {}
fun g(a: @Suppress("x") String) {}
`
	f := Parse(src, false)
	for _, e := range f.Errors {
		t.Errorf("unexpected error %q at %q", e.Msg, src[e.Start:min(len(src), e.End+12)])
	}
	var types []string
	f.Walk(func(d *Decl) bool {
		if d.Kind == KindParameter {
			types = append(types, d.Name+": "+d.Type)
		}
		return true
	})
	want := []string{"dark: Boolean", "content: @Composable () -> Unit", "content: @Composable RowScope.() -> Unit",
		"onClick: (@Composable () -> Unit)?", "a: @Suppress(\"x\") String"}
	for i, w := range want {
		if i >= len(types) || types[i] != w {
			t.Errorf("param types = %q, want %q", types, want)
			break
		}
	}
}

func TestTypeParameterVariance(t *testing.T) {
	f := Parse("interface A<out T, in U, V, reified W>\nclass B<in X : Any>\nfun <out Y> g() {}\n", false)
	got := map[string]string{}
	f.Walk(func(d *Decl) bool {
		if d.Kind == KindTypeParameter {
			got[d.Name] = d.Variance
		}
		return true
	})
	want := map[string]string{"T": "out", "U": "in", "V": "", "W": "", "X": "in", "Y": "out"}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Errorf("variance of %s = %q (found %v), want %q", k, g, ok, v)
		}
	}
}
