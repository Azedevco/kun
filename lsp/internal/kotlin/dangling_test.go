package kotlin

import "testing"

func danglingCount(src string) int {
	n := 0
	for _, e := range Parse(src, false).Errors {
		if e.Msg == "Name expected" {
			n++
		}
	}
	return n
}

func TestDanglingAccess(t *testing.T) {
	bad := []string{
		"fun f() {\n    g.\n}\n",
		"fun f() { foo(a.) }",
		"fun f() { val x = a?. }",
		"fun f() { val x = a. + 1 }",
		"fun f() = list[a.]",
		"fun f() = \"${a.}\"",
	}
	for _, src := range bad {
		if danglingCount(src) != 1 {
			t.Errorf("expected one error: %q -> %v", src, Parse(src, false).Errors)
		}
	}
	good := []string{
		"import a.b.*\nfun f() {}",
		"fun f() {\n    g.\n        foo()\n}\n",
		"fun f() { a?.b?.c }",
		"fun f() = 1..2",
		"fun f() = 0.5 + .5f",
		"fun f() = x.`fun`()",
		"package a.b.c\n",
		"fun f() = \"a.b ${x.y}.\"",
	}
	for _, src := range good {
		if n := danglingCount(src); n != 0 {
			t.Errorf("unexpected error: %q -> %v", src, Parse(src, false).Errors)
		}
	}
}
