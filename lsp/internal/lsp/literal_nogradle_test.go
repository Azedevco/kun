package lsp

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// Outside a Gradle project no libraries are indexed; literal mismatches against builtin
// scalar types must still be reported, and look-alikes must stay silent.
func TestLiteralMismatchWithoutGradle(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.kt": `fun demo() {
    val x: Int = "bad"
    println(x)
}

fun answer(): Int = "bad"
fun flag(): Boolean { return 5 }
val s: String = null

fun ok1(): Int = 1
fun ok2(): String { return "x" }
val ok3: Long = 5
val ok4: Double? = null
fun ok5(): Any = "a"
fun ok6(): Float = 1.5f
`, "b.kt": `import foo.Int
val shadow: Int = "x"
`})
	var out bytes.Buffer
	CheckFiles("kotlin-lsp", []string{dir}, &out, io.Discard)
	got := out.String()
	for _, want := range []string{"a.kt:2:18:", "a.kt:6:21:", "a.kt:7:30:", "a.kt:8:17:"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "\n"); n != 4 {
		t.Errorf("want exactly 4 diagnostics, got %d:\n%s", n, got)
	}
}
