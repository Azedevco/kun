package lsp

import (
	"sort"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// ---- selection range (expand / shrink selection) ----
//
// The ranges are built from the token stream and the declaration tree, so they are purely
// syntactic: the token under the cursor, a whole string literal, a postfix call chain
// (`a.b.c(x)`), a statement, the contents of each enclosing bracket pair and the pair itself,
// each enclosing declaration, and finally the whole file. Every range strictly contains the
// previous one.

type span struct{ start, end int }

func (s *Server) selectionRange(p SelectionRangeParams) []*SelectionRange {
	f := s.file(p.TextDocument.URI)
	out := []*SelectionRange{}
	if f == nil {
		return out
	}
	for _, pos := range p.Positions {
		off := f.Doc.Offset(pos)
		spans := selectionSpans(f, off)
		var cur *SelectionRange
		for i := len(spans) - 1; i >= 0; i-- {
			cur = &SelectionRange{Range: f.Doc.Range(spans[i].start, spans[i].end), Parent: cur}
		}
		if cur == nil {
			cur = &SelectionRange{Range: f.Doc.Range(off, off)}
		}
		out = append(out, cur)
	}
	return out
}

// selectionSpans returns the nested spans around off, innermost first.
func selectionSpans(f *analysis.File, off int) []span {
	src := f.Doc.Text
	toks := f.AST.Tokens
	code := f.Code()
	var cands []span
	add := func(a, b int) {
		if a < b && a <= off && off <= b && b <= len(src) {
			cands = append(cands, span{a, b})
		}
	}

	// comments: the comment itself (doc comments then extend to their declaration via Decl spans)
	if i := f.AST.TokenAt(off); i >= 0 && toks[i].IsComment() && toks[i].Start < off {
		add(toks[i].Start, toks[i].End)
	}

	j := f.CodeIndex(off)
	// prefer the token starting at off over the one ending there when the cursor sits between two
	if k := j + 1; j >= 0 && k < len(code) && code[k].Start == off && code[j].End == off && isWordTok(code[k]) && !isWordTok(code[j]) {
		j = k
	}
	if j >= 0 {
		t := code[j]
		if t.Kind == kotlin.TemplateShort {
			add(t.Start+lastDollar(t.Text)+1, t.End)
		}
		add(t.Start, t.End)
		// postfix chain: receiver chain up to this selector (with its call suffix), then the whole chain
		if (t.Kind == kotlin.Ident || t.Kind == kotlin.Keyword && (t.Text == "this" || t.Text == "super")) && f.DeclAtName(t.Start) == nil {
			cs := chainStart(code, j)
			ce := callSuffixEnd(code, j)
			add(code[cs].Start, code[ce].End)
			add(code[cs].Start, code[chainEnd(code, j)].End)
		}
	}

	// enclosing bracket groups and the statements inside them
	stack := []int{}
	type group struct{ open, close int } // code indices
	var groups []group
	for i, t := range code {
		if t.Start >= off && len(stack) == 0 {
			break
		}
		switch t.Kind {
		case kotlin.LParen, kotlin.LBrace, kotlin.LBracket, kotlin.TemplateStart, kotlin.StringStart:
			stack = append(stack, i)
		case kotlin.RParen, kotlin.RBrace, kotlin.RBracket, kotlin.TemplateEnd, kotlin.StringEnd:
			if len(stack) == 0 {
				continue
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if code[o].Start < off && off <= t.Start || code[o].End <= off && off <= t.Start {
				groups = append(groups, group{o, i})
			}
		}
	}
	// groups whose closing bracket lies after the scan stop: find their closers
	for _, o := range stack {
		if code[o].Kind == kotlin.StringStart {
			continue
		}
		if c := matchClose(code, o); c > 0 {
			groups = append(groups, group{o, c})
		}
	}
	for _, g := range groups {
		if code[g.open].End > off || off > code[g.close].Start {
			continue
		}
		if code[g.open].Kind == kotlin.StringStart {
			add(code[g.open].End, code[g.close].Start) // the text between the quotes
		} else if g.open+1 < g.close {
			add(code[g.open+1].Start, code[g.close-1].End) // contents, trimmed
			if a, b, ok := statementAround(f, code, g.open+1, g.close, off); ok {
				add(a, b)
			}
		}
		add(code[g.open].Start, code[g.close].End)
	}
	// top-level statements of a script or file
	if len(code) > 0 {
		if a, b, ok := statementAround(f, code, 0, len(code), off); ok {
			add(a, b)
		}
	}

	// declarations (outermost first)
	for _, d := range analysis.Enclosing(f, off) {
		if d.Name == "<script>" {
			continue
		}
		if d.BodyStart > 0 && d.BodyEnd > d.BodyStart {
			add(d.BodyStart, d.BodyEnd)
		}
		if d.SigEnd > d.SigStart && d.SigStart > 0 {
			add(d.SigStart, d.SigEnd)
		}
		add(d.Start, d.End)
		if dc := docCommentBefore(toks, d.Start); dc >= 0 {
			add(dc, d.End)
		}
	}
	add(0, len(src))

	// innermost first; keep a strictly growing chain of nested spans
	sort.SliceStable(cands, func(a, b int) bool {
		la, lb := cands[a].end-cands[a].start, cands[b].end-cands[b].start
		if la != lb {
			return la < lb
		}
		return cands[a].start > cands[b].start
	})
	var out []span
	for _, c := range cands {
		if n := len(out); n > 0 {
			last := out[n-1]
			if c == last || c.start > last.start || c.end < last.end {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func isWordTok(t kotlin.Token) bool {
	switch t.Kind {
	case kotlin.Ident, kotlin.Keyword, kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit, kotlin.TemplateShort:
		return true
	}
	return false
}

func lastDollar(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '$' {
			return i
		}
	}
	return -1
}

// matchClose returns the code index of the bracket closing the one at o, or -1.
func matchClose(code []kotlin.Token, o int) int {
	depth := 0
	for k := o; k < len(code); k++ {
		switch code[k].Kind {
		case kotlin.LParen, kotlin.LBrace, kotlin.LBracket, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBrace, kotlin.RBracket, kotlin.TemplateEnd:
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
}

// matchOpen returns the code index of the bracket opening the one closed at c, or -1.
func matchOpen(code []kotlin.Token, c int) int {
	depth := 0
	for k := c; k >= 0; k-- {
		switch code[k].Kind {
		case kotlin.RParen, kotlin.RBrace, kotlin.RBracket, kotlin.TemplateEnd:
			depth++
		case kotlin.LParen, kotlin.LBrace, kotlin.LBracket, kotlin.TemplateStart:
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
}

func isSel(t kotlin.Token) bool {
	return t.Kind == kotlin.Op && (t.Text == "." || t.Text == "?." || t.Text == "::" || t.Text == "!!")
}

// chainStart walks left from code token j over `recv.`, `recv?.`, `recv::` (where recv may end in
// a bracket group) and returns the first token of the receiver chain.
func chainStart(code []kotlin.Token, j int) int {
	k := j
	for k > 0 {
		p := code[k-1]
		if !isSel(p) || p.Text == "!!" {
			break
		}
		r := k - 2
		// skip `!!` after the receiver
		for r >= 0 && code[r].Kind == kotlin.Op && code[r].Text == "!!" {
			r--
		}
		if r < 0 {
			break
		}
		// receiver: a call/index/lambda suffix chain ending at r
		for r >= 0 && (code[r].Kind == kotlin.RParen || code[r].Kind == kotlin.RBracket || code[r].Kind == kotlin.RBrace) {
			o := matchOpen(code, r)
			if o <= 0 {
				return k
			}
			r = o - 1
			// generic call `foo<T>(...)` is not walked; stop at anything that is not an atom
		}
		if r < 0 {
			break
		}
		switch {
		case code[r].Kind == kotlin.Ident || code[r].Kind == kotlin.Keyword && (code[r].Text == "this" || code[r].Text == "super"):
			k = r
		case code[r].Kind == kotlin.StringEnd:
			o := r
			for o >= 0 && code[o].Kind != kotlin.StringStart {
				o--
			}
			if o < 0 {
				return k
			}
			k = o
		case code[r].Kind == kotlin.IntLit || code[r].Kind == kotlin.FloatLit:
			k = r
		default:
			// the receiver is a bracket group itself: `(a + b).c`
			if r+1 < len(code) && (code[r+1].Kind == kotlin.LParen) && r+1 <= k-2 {
				k = r + 1
			}
			return k
		}
	}
	return k
}

// callSuffixEnd returns the last code token of the call/index/trailing-lambda suffix following
// the selector at j (j itself when there is none).
func callSuffixEnd(code []kotlin.Token, j int) int {
	e := j
	for e+1 < len(code) {
		n := code[e+1]
		if n.Kind == kotlin.LParen || n.Kind == kotlin.LBracket || n.Kind == kotlin.LBrace && suffixLambda(code, e) {
			c := matchClose(code, e+1)
			if c < 0 {
				break
			}
			e = c
			continue
		}
		if n.Kind == kotlin.Op && n.Text == "!!" {
			e++
			continue
		}
		break
	}
	return e
}

// suffixLambda reports whether a `{` following code token e is a trailing lambda (not a block of
// an `if (...)`, a class body, ...): only after a call's `)` or directly after the callee name.
func suffixLambda(code []kotlin.Token, e int) bool {
	t := code[e]
	if t.Kind == kotlin.RParen {
		o := matchOpen(code, e)
		if o <= 0 {
			return false
		}
		e = o - 1
		t = code[e]
	}
	if t.Kind != kotlin.Ident || notCallee[t.Text] {
		return false
	}
	// `class Foo {`, `fun f(): Unit {`, `object : Base {`: a type, not a callee
	if e > 0 {
		p := code[e-1]
		if p.Kind == kotlin.Op && (p.Text == ":" || p.Text == ",") || p.Kind == kotlin.Keyword {
			return false
		}
	}
	return true
}

// soft keywords that are lexed as identifiers but start a block rather than call a function
var notCallee = map[string]bool{"catch": true, "finally": true, "init": true, "get": true, "set": true,
	"constructor": true, "where": true}

// chainEnd returns the last code token of the whole postfix chain containing the selector at j.
func chainEnd(code []kotlin.Token, j int) int {
	e := callSuffixEnd(code, j)
	for e+2 < len(code) && isSel(code[e+1]) && code[e+1].Text != "!!" && code[e+2].Kind == kotlin.Ident {
		e = callSuffixEnd(code, e+2)
	}
	return e
}

// statementAround finds the statement containing off among code tokens [lo, hi) at bracket depth
// zero. Statements are separated by `;` and by newlines that do not continue an expression.
func statementAround(f *analysis.File, code []kotlin.Token, lo, hi, off int) (int, int, bool) {
	src := f.Doc.Text
	start := lo
	depth := 0
	for k := lo; k < hi; k++ {
		t := code[k]
		switch t.Kind {
		case kotlin.LParen, kotlin.LBrace, kotlin.LBracket, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBrace, kotlin.RBracket, kotlin.TemplateEnd:
			depth--
		}
		if depth != 0 {
			continue
		}
		end := false
		if t.Kind == kotlin.Op && t.Text == ";" {
			end = true
		} else if k+1 < hi && newlineBetween(src, t.End, code[k+1].Start) && !continues(t, code[k+1]) {
			end = true
		}
		if end || k+1 == hi {
			last := k
			if t.Kind == kotlin.Op && t.Text == ";" && k > start {
				last = k - 1
			}
			if code[start].Start <= off && off <= code[last].End {
				return code[start].Start, code[last].End, true
			}
			if code[start].Start > off {
				return 0, 0, false
			}
			start = k + 1
		}
		if depth < 0 {
			return 0, 0, false
		}
	}
	return 0, 0, false
}

func newlineBetween(src string, a, b int) bool {
	for i := a; i < b && i < len(src); i++ {
		if src[i] == '\n' {
			return true
		}
	}
	return false
}

// continues reports whether a line break between prev and next leaves the expression open.
func continues(prev, next kotlin.Token) bool {
	if prev.Kind == kotlin.Op {
		switch prev.Text {
		case ";":
			return false
		case "++", "--", "!!":
			// postfix
		default:
			return true
		}
	}
	if prev.Kind == kotlin.LParen || prev.Kind == kotlin.LBracket || prev.Kind == kotlin.LBrace || prev.Kind == kotlin.At {
		return true
	}
	if prev.Kind == kotlin.Keyword {
		switch prev.Text {
		case "in", "is", "as", "else":
			return true
		}
	}
	if next.Kind == kotlin.Op {
		switch next.Text {
		case ".", "?.", "?:", "&&", "||", "as?", ":", "=", "->":
			return true
		}
	}
	if next.Kind == kotlin.Keyword || next.Kind == kotlin.Ident {
		switch next.Text {
		case "else", "catch", "finally", "as", "by", "where":
			return true
		}
	}
	if next.Kind == kotlin.LBrace && (prev.Kind == kotlin.RParen || prev.Kind == kotlin.Ident) {
		// `if (c)\n{` / `fun f()\n{`: the block belongs to the statement
		return true
	}
	return false
}

// docCommentBefore returns the start of a KDoc comment directly preceding off, or -1.
func docCommentBefore(toks []kotlin.Token, off int) int {
	i := len(toks) - 1
	lo, hi := 0, len(toks)-1
	for lo <= hi {
		m := (lo + hi) / 2
		if toks[m].Start < off {
			lo = m + 1
		} else {
			hi = m - 1
		}
	}
	i = hi
	for i >= 0 && toks[i].Kind == kotlin.Newline {
		i--
	}
	if i >= 0 && toks[i].Kind == kotlin.DocComment {
		return toks[i].Start
	}
	return -1
}
