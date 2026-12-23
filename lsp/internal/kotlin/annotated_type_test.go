package kotlin

import "testing"

func TestAnnotatedTypeVariants(t *testing.T) {
	ok := []string{
		"fun f(content: @Composable () -> Unit) {}",
		"fun f(content: @Composable RowScope.() -> Unit) {}",
		"val x: (@Composable () -> Unit)? = null",
		"val y: List<@Composable (Int) -> Unit> = emptyList()",
		"val z: Map<String, @Composable (Int, String) -> Unit>? = null",
		"@Suppress(\"x\") fun g() {}",
		"fun h(a: @Ann(1) Int, b: @Ann(2) () -> Unit) {}",
		"fun i(a: @[A B] () -> Unit) {}",
		"@Composable fun j(c: @Composable (() -> Unit)? = null) {}",
		"val k: suspend @Composable () -> Unit = {}",
	}
	for _, src := range ok {
		f := Parse(src, false)
		for _, e := range f.Errors {
			t.Errorf("%q: unexpected error %q", src, e.Msg)
		}
	}
	f := Parse("@Suppress(\"x\") fun g() {}", false)
	found := false
	f.Walk(func(d *Decl) bool {
		if d.Name == "g" {
			found = true
		}
		return true
	})
	if !found {
		t.Error("fun g not parsed")
	}
}
