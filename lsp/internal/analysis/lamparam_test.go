package analysis

import (
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

func TestLambdaParamTypeAnnotatedAndMemberTypo(t *testing.T) {
	src := `package p
class PaddingValues { fun top(): Int = 0 }
annotation class Composable
fun Scaffold(content: @Composable (PaddingValues) -> Unit) {}
fun f() {
    Scaffold { innerPadding ->
        innerPadding.top()
        innerPadding.bogus()
    }
}
`
	w := New()
	f := w.Update(text.New("file:///t.kt", 1, src), true)
	r := w.NewResolver()
	off := strings.Index(src, "innerPadding ->")
	ts := r.Lookup(f, off, "innerPadding")
	if len(ts) != 1 {
		t.Fatalf("lookup: %v", ts)
	}
	if got := r.LambdaParamTypeString(ts[0]); got != "PaddingValues" {
		t.Errorf("type = %q", got)
	}
	var found []string
	for j, tk := range f.Code() {
		if tk.Kind == kotlin.Ident && r.UnresolvedMember(f, j) {
			found = append(found, tk.Text)
		}
	}
	if len(found) != 1 || found[0] != "bogus" {
		t.Errorf("unresolved members: %v", found)
	}
}
