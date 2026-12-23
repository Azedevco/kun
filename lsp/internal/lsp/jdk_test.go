package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/deps"
	"github.com/Azedevco/KotlineLSP/internal/library"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

// With the JDK's java.base indexed, java.lang/java.util names resolve and typos are reported.
func TestUnqualifiedWithJDK(t *testing.T) {
	jdk, err := deps.JDKJar()
	if err != nil {
		t.Skip("no JDK with jmods: ", err)
	}
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	var srcs []analysis.LibSource
	for _, st := range library.Stubs(t.TempDir(), []string{jdk}, nil) {
		srcs = append(srcs, analysis.LibSource{Path: st.Path, Source: st.Source})
	}
	s.ws.SetLibraries(srcs)
	s.libsReady = true
	f := s.ws.Update(text.New("file:///t.kt", 1, `import java.util.UUID
fun f(): Int {
	val t = Thread.currentThread(); val u = UUID.randomUUID()
	println("$t $u ${Integer.MAX_VALUE} $undefinedQz")
	return Math.max(1, 2) + typoFn()
}
`), true)
	var got []string
	for _, d := range s.unresolvedDiagnostics(f) {
		got = append(got, d.Message)
	}
	want := []string{"Unresolved reference 'undefinedQz'.", "Unresolved reference 'typoFn'."}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
}
