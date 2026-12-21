package kotlin

// checkDanglingAccess reports a member access operator (`.` or `?.`) that is not
// followed by a name, e.g. `g.` right before `}` or `)`. A newline after the dot is
// legal Kotlin (`g.\n    foo()` is `g.foo()`), so only tokens that can never start
// a member name trigger the error; `import a.*` is left alone.
func checkDanglingAccess(toks []ptok, f *File) {
	for i := 0; i+1 < len(toks); i++ {
		t := toks[i]
		if t.Kind != Op || (t.Text != "." && t.Text != "?.") {
			continue
		}
		next := toks[i+1]
		bad := false
		switch next.Kind {
		case RParen, RBracket, RBrace, TemplateEnd, EOF:
			bad = true
		case Op:
			bad = next.Text != "*"
		}
		if bad {
			f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Msg: "Name expected"})
		}
	}
}
