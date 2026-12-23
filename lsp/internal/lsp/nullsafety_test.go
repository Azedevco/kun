package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

func TestUnsafeCallDiagnostic(t *testing.T) {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true // the in-memory builtins stand in for the stdlib here
	src := `package app
class User(val name: String) { fun greet() = name }
fun find(): User? = null
fun a(u: User?) {
    u.greet()
    u?.greet()
    if (u != null) u.greet()
    find().greet()
}
`
	f := s.ws.Update(text.New("file:///work/a.kt", 1, src), true)
	var got []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNSAFE_CALL" {
			got = append(got, d)
		}
	}
	if len(got) != 2 {
		t.Fatalf("want 2 UNSAFE_CALL diagnostics, got %+v", got)
	}
	d := got[0]
	if d.Severity != SevError || d.Range.Start.Line != 4 || d.Range.Start.Character != 5 ||
		d.Message != "Only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type 'User?'." {
		t.Errorf("first diagnostic: %+v", d)
	}
	if got[1].Range.Start.Line != 7 {
		t.Errorf("second diagnostic on line %d, want 7", got[1].Range.Start.Line)
	}
}
