package analysis

import (
	"strings"
	"testing"
)

// An extension declared in another package is only visible once imported.
func TestExtensionNeedsImport(t *testing.T) {
	lib := `package ui.layout
import ui.Modifier
fun Modifier.padding(x: Int): Modifier = this
`
	mod := "package ui\nclass Modifier { companion object : Modifier() }\nfun Modifier.sameFile(): Modifier = this\n"
	cases := []struct {
		src  string
		want string
	}{
		{"package app\nimport ui.Modifier\nfun f() { Modifier.padding(1) }\n", "padding"},
		{"package app\nimport ui.Modifier\nimport ui.layout.padding\nfun f() { Modifier.padding(1) }\n", ""},
		{"package app\nimport ui.Modifier\nimport ui.layout.*\nfun f() { Modifier.padding(1) }\n", ""},
		{"package ui.layout\nimport ui.Modifier\nfun f() { Modifier.padding(1) }\n", ""},
		{"package app\nimport ui.Modifier\nimport ui.layout.padding as pad\nfun f() { Modifier.padding(1) }\n", ""},
	}
	for _, c := range cases {
		w := New()
		loadSrc(w, "lib.kt", lib)
		loadSrc(w, "mod.kt", mod)
		f := loadSrc(w, "a.kt", c.src)
		got := strings.Join(flaggedNames(w, f), ",")
		if got != c.want {
			t.Errorf("%q: flagged %q, want %q", c.src, got, c.want)
		}
		if c.want != "" {
			code := f.Code()
			for j, tk := range code {
				if tk.Text == "padding" {
					if n := len(w.NewResolver().ImportableExtensions(f, j)); n != 1 {
						t.Errorf("ImportableExtensions = %d, want 1", n)
					}
				}
			}
		}
	}
}
