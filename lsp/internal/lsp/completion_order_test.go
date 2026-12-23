package lsp

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/Azedevco/kun/lsp/internal/text"
)

// The same request gives the same list in the same order, however the index iterates.
func TestCompletionOrderIsStable(t *testing.T) {
	var ext, types strings.Builder
	ext.WriteString("package a\n")
	types.WriteString("package b\n")
	for i := range 40 {
		fmt.Fprintf(&ext, "fun String.ext%d() = 1\n", i)
		fmt.Fprintf(&types, "class Thing%d\nfun Things%d() {}\n", i, i)
	}
	first := map[string][]string{}
	for range 5 {
		s := NewServer(nil, nil, nil)
		s.ws.Update(text.New("file:///p/a.kt", 1, ext.String()), true)
		s.ws.Update(text.New("file:///p/b.kt", 1, types.String()), true)
		for _, src := range []string{"package a\nval x = \"\".|", "package a\nval x = Thing|"} {
			off := strings.Index(src, "|")
			s.ws.Update(text.New("file:///p/c.kt", 1, strings.Replace(src, "|", "", 1)), true)
			var p CompletionParams
			p.TextDocument.URI = "file:///p/c.kt"
			p.Position = s.file("file:///p/c.kt").Doc.Position(off)
			var got []string
			for _, it := range s.completion(p).Items {
				got = append(got, it.SortText+" "+it.Label)
			}
			if len(got) < 40 {
				t.Fatalf("%s: %d items", src, len(got))
			}
			if first[src] == nil {
				first[src] = got
			} else if !reflect.DeepEqual(first[src], got) {
				t.Errorf("%s: another order", src)
			}
		}
	}
}
