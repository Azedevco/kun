package kotlin

// CodeAdjacentOperands is the diagnostic code for two operands with nothing between them.
const CodeAdjacentOperands = "SYNTAX_ADJACENT_OPERANDS"

// CodeMissingComma is the diagnostic code for two arguments without a comma between them.
const CodeMissingComma = "SYNTAX_MISSING_COMMA"

// CodeNamedArgColon is the diagnostic code for `name: value` where a call argument needs `name = value`.
const CodeNamedArgColon = "SYNTAX_NAMED_ARG_COLON"

// endsArg reports whether t can end an argument expression.
func endsArg(t ptok) bool {
	switch t.Kind {
	case RParen, RBracket, RBrace, Ident:
		return true
	}
	return isLiteralEnd(t.Kind)
}

type adjFrame struct {
	kind  Kind // LParen, LBracket, LBrace, TemplateStart
	skip  bool // condition / annotation arguments: nothing is checked inside
	class bool // brace of a class-like body (declaration level)
}

var stmtStartKeywords = map[string]bool{"val": true, "var": true, "fun": true, "return": true, "break": true,
	"continue": true, "throw": true, "for": true, "while": true, "do": true, "class": true, "interface": true}

func isLiteralEnd(k Kind) bool {
	return k == IntLit || k == FloatLit || k == CharLit || k == StringEnd
}

func isLiteralStart(k Kind) bool {
	return k == IntLit || k == FloatLit || k == CharLit || k == StringStart
}

// checkAdjacentOperands reports two operands that sit next to each other on one line:
// a literal followed by a literal, or `)`/`]` followed by a name that ends the expression.
// It stays silent in declaration headers, annotation arguments and if/while/for/when/catch
// conditions.
func checkAdjacentOperands(toks []ptok, f *File) {
	var stack []adjFrame
	hdr, hdrClass, hdrAlias := false, false, false
	hdrDepth := 0
	lastCloseSkip := false
	inSkip := func() bool {
		for _, fr := range stack {
			if fr.skip {
				return true
			}
		}
		return false
	}
	declLevel := func() bool { return len(stack) == 0 || stack[len(stack)-1].class }
	isKw := func(t ptok, s string) bool { return (t.Kind == Keyword || t.Kind == Ident) && t.Text == s }
	for i, t := range toks {
		var prev ptok
		if i > 0 {
			prev = toks[i-1]
		}
		// header end
		if hdr {
			switch {
			case len(stack) < hdrDepth:
				hdr = false
			case len(stack) == hdrDepth && (t.Kind == EOF || (t.Kind == Op && ((t.Text == "=" && !hdrAlias) || t.Text == ";"))):
				hdr = false
			case len(stack) == hdrDepth && t.NL && !(t.Text == ":" || t.Text == "," || t.Text == "=" || isKw(t, "where") || isKw(t, "by")):
				hdr = false
			}
		}
		// header start
		if !hdr && !(prev.Kind == Op && (prev.Text == "::" || prev.Text == ".")) && !(prev.Kind == At) {
			start, class := false, false
			switch {
			case t.Kind == Keyword && (t.Text == "fun" || t.Text == "class" || t.Text == "interface" || t.Text == "typealias" || t.Text == "object"):
				start = true
				class = t.Text != "fun" && t.Text != "typealias"
			case t.Kind == Ident && t.Text == "constructor":
				start = true
			case t.Kind == Ident && declLevel() && (t.Text == "get" || t.Text == "set") && toks[min(i+1, len(toks)-1)].Kind == LParen:
				start = true
			case t.Kind == Ident && declLevel() && t.Text == "init" && toks[min(i+1, len(toks)-1)].Kind == LBrace:
				start = true
			}
			if start {
				hdr, hdrClass, hdrDepth, hdrAlias = true, class, len(stack), t.Text == "typealias"
			}
		}

		if i > 0 && !t.NL && !hdr && !inSkip() {
			switch {
			case isLiteralEnd(prev.Kind) && isLiteralStart(t.Kind):
				f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Code: CodeAdjacentOperands,
					Msg: "Syntax error: two operands without an operator between them"})
			case (prev.Kind == RParen || prev.Kind == RBracket) && !lastCloseSkip && t.Kind == Ident &&
				!SoftKeywords[t.Text] && !Modifiers[t.Text] && i+1 < len(toks):
				n := toks[i+1]
				// a name at the end of a line may be an infix call continued on the next line:
				// only count it when the next line starts a statement that cannot continue it
				nlEnd := n.NL && (n.Kind == EOF || n.Kind == RBrace || n.Kind == RParen || n.Kind == RBracket ||
					(n.Kind == Keyword && stmtStartKeywords[n.Text]))
				end := nlEnd || (!n.NL && n.Kind == EOF) || n.Kind == RParen || n.Kind == RBracket || n.Kind == RBrace ||
					n.Kind == TemplateEnd || (n.Kind == Op && (n.Text == "," || n.Text == ";"))
				if end {
					f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Code: CodeAdjacentOperands,
						Msg: "Syntax error: unexpected '" + t.Text + "' after '" + prev.Text + "'"})
				}
			}
		}

		// a missing comma between arguments: `f(a = 1` NL `b = 2)` or `f("a"` NL `"b")`
		if i > 0 && !inSkip() && len(stack) > 0 && stack[len(stack)-1].kind == LParen && !stack[len(stack)-1].skip &&
			!(hdr && len(stack) > hdrDepth) && endsArg(prev) && i+1 < len(toks) {
			n := toks[i+1]
			named := t.Kind == Ident && n.Kind == Op && n.Text == "=" && !SoftKeywords[t.Text]
			lit := t.NL && isLiteralStart(t.Kind) && (isLiteralEnd(prev.Kind) || prev.Kind == RParen || prev.Kind == RBrace)
			if named || lit {
				f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Code: CodeMissingComma,
					Msg: "Syntax error: expecting ',' before '" + t.Text + "'"})
			}
		}

		// `f(a, name: value)`: named arguments use '=' (function types `(x: Int) -> R` are not calls)
		if i >= 2 && t.Kind == Op && t.Text == ":" && prev.Kind == Ident && !inSkip() && !hdr && len(stack) > 0 &&
			stack[len(stack)-1].kind == LParen && !stack[len(stack)-1].skip &&
			(toks[i-2].Kind == LParen || (toks[i-2].Kind == Op && toks[i-2].Text == ",")) && isCallParen(toks, i) {
			f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Code: CodeNamedArgColon,
				Msg: "Syntax error: use '=' for named arguments, not ':'"})
		}

		// a stray comma directly in a statement block: `Foo(a),` inside a lambda or body
		if t.Kind == Op && t.Text == "," && !hdr && !inSkip() && len(stack) > 0 && stack[len(stack)-1].kind == LBrace &&
			!stack[len(stack)-1].class && (prev.Kind == RParen || prev.Kind == RBracket || prev.Kind == RBrace || isLiteralEnd(prev.Kind)) &&
			!arrowAhead(toks, i) {
			f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Code: CodeAdjacentOperands,
				Msg: "Syntax error: unexpected ','"})
		}

		switch t.Kind {
		case LParen:
			fr := adjFrame{kind: LParen}
			if hdr && len(stack) >= hdrDepth {
				fr.skip = true
			}
			if i > 0 && (isKw(prev, "if") || isKw(prev, "while") || isKw(prev, "for") || isKw(prev, "when") || isKw(prev, "catch")) {
				fr.skip = true
			}
			if isAnnotationArgs(toks, i) {
				fr.skip = true
			}
			stack = append(stack, fr)
		case LBracket, TemplateStart:
			stack = append(stack, adjFrame{kind: t.Kind})
		case LBrace:
			fr := adjFrame{kind: LBrace}
			if hdr && len(stack) == hdrDepth {
				fr.class = hdrClass
				hdr = false
			}
			stack = append(stack, fr)
		case RParen, RBracket, RBrace, TemplateEnd:
			lastCloseSkip = false
			if n := len(stack); n > 0 {
				lastCloseSkip = stack[n-1].skip
				stack = stack[:n-1]
			}
		}
		if t.Kind != RParen && t.Kind != RBracket {
			lastCloseSkip = false
		}
	}
}

// isAnnotationArgs reports whether the '(' at toks[i] opens annotation arguments:
// @Name(, @a.b.Name(, @field:Name(.
func isAnnotationArgs(toks []ptok, i int) bool {
	j := i - 1
	if j < 0 || toks[j].Kind != Ident {
		return false
	}
	for j >= 2 && toks[j-1].Kind == Op && toks[j-1].Text == "." && toks[j-2].Kind == Ident {
		j -= 2
	}
	if j >= 2 && toks[j-1].Kind == Op && toks[j-1].Text == ":" && toks[j-2].Kind == Ident && j >= 3 && toks[j-3].Kind == At {
		return true
	}
	return j >= 1 && toks[j-1].Kind == At
}

// arrowAhead reports whether a `->` follows toks[i] in the same brace before it closes:
// lambda parameter lists and when-branch conditions use commas legitimately.
func arrowAhead(toks []ptok, i int) bool {
	depth := 0
	for j := i + 1; j < len(toks); j++ {
		switch t := toks[j]; t.Kind {
		case LParen, LBracket, LBrace, TemplateStart:
			depth++
		case RParen, RBracket, RBrace, TemplateEnd:
			depth--
			if depth < 0 {
				return false
			}
		case EOF:
			return false
		case Op:
			if depth == 0 && t.Text == "->" {
				return true
			}
		}
	}
	return false
}

// isCallParen reports whether the argument list around toks[i] is that of a call: not a function
// type `(x: Int) -> R` or lambda destructuring (its `)` is followed by `->`), not a destructuring
// declaration `val (a: Int, b) = ...`, not `context(a: A)`.
func isCallParen(toks []ptok, i int) bool {
	depth, open := 0, -1
	for j := i - 1; j >= 0; j-- {
		switch toks[j].Kind {
		case RParen, RBracket, RBrace, TemplateEnd:
			depth++
		case LParen, LBracket, LBrace, TemplateStart:
			if depth == 0 {
				open = j
				j = -1
			} else {
				depth--
			}
		}
	}
	if open < 0 || toks[open].Kind != LParen {
		return false
	}
	if open == 0 {
		return false
	}
	{
		pr := toks[open-1]
		// the callee: `f(`, `f<T>(`, `a.b(`, `f()(`, `x[0](`, `this(`, `super(`
		if !(pr.Kind == Ident || pr.Kind == RParen || pr.Kind == RBracket || pr.Kind == Op && pr.Text == ">" ||
			pr.Kind == Keyword && (pr.Text == "this" || pr.Text == "super")) {
			return false
		}
		if pr.Kind == Keyword && (pr.Text == "val" || pr.Text == "var" || pr.Text == "fun") || pr.Kind == Ident && pr.Text == "context" {
			return false
		}
	}
	// a declaration header whose generic list or receiver spans lines: `fun <T> A<T>.name(x: Int)`
	for j := open - 1; j >= 0 && j >= open-80; j-- {
		b := toks[j]
		if b.Kind == LBrace || b.Kind == RBrace || b.Kind == Op && (b.Text == "=" || b.Text == ";") {
			break
		}
		if b.Kind == Keyword && b.Text == "fun" {
			return false
		}
	}
	depth = 0
	for j := open; j < len(toks); j++ {
		switch toks[j].Kind {
		case LParen, LBracket, LBrace, TemplateStart:
			depth++
		case RParen, RBracket, RBrace, TemplateEnd:
			depth--
			if depth == 0 {
				if toks[j].Kind != RParen {
					return false
				}
				if j+1 < len(toks) {
					n := toks[j+1]
					if n.Kind == Op && n.Text == "->" || n.Kind == Op && n.Text == "?" && j+2 < len(toks) && toks[j+2].Text == "->" {
						return false
					}
				}
				return true
			}
		case EOF:
			return false
		}
	}
	return false
}
