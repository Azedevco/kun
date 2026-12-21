package lsp

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Format re-indents Kotlin source following the Kotlin coding conventions:
// one indent per open bracket line, continuation indent for operator-led
// lines, trailing whitespace removed, at most two consecutive blank lines,
// a single final newline. Contents of multi-line strings are never touched.
func Format(src string, indentUnit string, fromLine, toLine int) string {
	f := kotlin.Parse(src, false)
	lines := splitLines(src)

	// classify lines: verbatim (inside raw string) or comment-continuation
	type lineInfo struct {
		verbatim     bool
		commentStart int // line where an enclosing block comment starts, or -1
	}
	info := make([]lineInfo, len(lines))
	for i := range info {
		info[i].commentStart = -1
	}
	lineStarts := make([]int, len(lines)+1)
	off := 0
	for i, l := range lines {
		lineStarts[i] = off
		off += len(l.text) + len(l.eol)
	}
	lineStarts[len(lines)] = off
	lineOf := func(o int) int {
		lo, hi := 0, len(lines)-1
		for lo < hi {
			m := (lo + hi + 1) / 2
			if lineStarts[m] <= o {
				lo = m
			} else {
				hi = m - 1
			}
		}
		return lo
	}
	var strStack []int
	for _, t := range f.Tokens {
		switch t.Kind {
		case kotlin.StringStart:
			strStack = append(strStack, t.Start)
		case kotlin.StringEnd:
			if n := len(strStack); n > 0 {
				s := strStack[n-1]
				strStack = strStack[:n-1]
				for l := lineOf(s) + 1; l <= lineOf(t.Start); l++ {
					info[l].verbatim = true
				}
			}
		case kotlin.BlockComment, kotlin.DocComment:
			sl, el := lineOf(t.Start), lineOf(t.End)
			for l := sl + 1; l <= el; l++ {
				info[l].commentStart = sl
			}
		}
	}

	codeToks := make([][]kotlin.Token, len(lines))
	for _, t := range f.Tokens {
		if t.Kind == kotlin.Newline || t.IsComment() {
			continue
		}
		l := lineOf(t.Start)
		codeToks[l] = append(codeToks[l], t)
	}
	lvl := computeLevels(codeToks)

	var b strings.Builder
	blank := 0
	for i, l := range lines {
		inRange := i >= fromLine && i <= toLine
		text := l.text
		if info[i].verbatim || !inRange {
			b.WriteString(text + l.eol)
			blank = 0
			continue
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			blank++
			if blank > 2 {
				continue
			}
			b.WriteString(l.eol)
			continue
		}
		blank = 0
		var indent string
		if cs := info[i].commentStart; cs >= 0 {
			// continuation of a block comment: align `*` with the comment opener
			base := leadingWS(lines[cs].text)
			if cs >= fromLine && cs <= toLine {
				base = strings.Repeat(indentUnit, lvl[cs])
			}
			if strings.HasPrefix(trimmed, "*") {
				indent = base + " "
			} else {
				indent = leadingWS(text)
			}
		} else {
			indent = strings.Repeat(indentUnit, lvl[i])
		}
		b.WriteString(indent + strings.TrimRight(trimmed, " \t") + l.eol)
	}
	out := b.String()
	if toLine >= len(lines)-1 {
		out = strings.TrimRight(out, "\r\n \t") + "\n"
		if strings.Contains(src, "\r\n") {
			out = strings.TrimRight(out, "\n") + "\r\n"
		}
	}
	return out
}

// computeLevels returns the indent level of every line. A line inside brackets is indented one
// level more than the line holding the innermost open bracket (so the continuation indent of
// that line carries over); a line starting with closers aligns with the line of the bracket it
// closes. Continuation lines (operator-led, or after a line ending in an operator) get one more
// level, except directly inside a `(`/`[` whose line goes on after it, where the bracket's own
// level already sets them apart. Property accessors (`get()`, `private set`) are indented below
// their property.
func computeLevels(codeToks [][]kotlin.Token) []int {
	type open struct {
		line  int
		base  int  // the level of the line holding the bracket (its contents go one deeper)
		brace bool // `{` rather than `(` / `[` / `${`
		last  bool // the bracket ends its line
	}
	lvl := make([]int, len(codeToks))
	exprLvl := make([]int, len(codeToks))
	accessor := make([]bool, len(codeToks))
	var stack []open
	var prevCode kotlin.Token
	prevCodeLine := -1
	closedTo := -1 // for a line starting with closers: the line of the outermost bracket closed
	for l, toks := range codeToks {
		lc := 0
		for _, t := range toks {
			if t.Kind == kotlin.RBrace || t.Kind == kotlin.RParen || t.Kind == kotlin.RBracket || t.Kind == kotlin.TemplateEnd {
				lc++
				continue
			}
			break
		}
		n := min(lc, len(stack))
		inner := stack[:len(stack)-n]
		level := 0
		if len(inner) > 0 {
			level = inner[len(inner)-1].base + 1
		}
		expr := level // the level continuation lines of this line's expression relate to
		switch {
		case len(toks) == 0:
		case n > 0:
			level = stack[len(stack)-n].base
			expr = exprLvl[stack[len(stack)-n].line] // `}.onSuccess {` continues that expression
		case isAccessorLine(toks) && prevCodeLine >= 0:
			accessor[l] = true
			p := prevCodeLine
			if closedTo >= 0 && len(codeToks[p]) > 0 && isCloser(codeToks[p][0]) {
				p = closedTo // `}` ending a getter body
			}
			if accessor[p] {
				level = lvl[p]
			} else if hasPropertyKeyword(codeToks[p]) {
				level = lvl[p] + 1
			}
			expr = level
		case prevCodeLine >= 0 && toks[0].Is("else") && codeToks[prevCodeLine][0].Is("if"):
			// `if (c) a` / `else b`: the else lines up with its if
			level, expr = lvl[prevCodeLine], exprLvl[prevCodeLine]
		case prevCodeLine >= 0 && !isHeaderLine(codeToks[prevCodeLine]) && isContinuation(toks, prevCode):
			top := open{line: -1}
			if len(inner) > 0 {
				top = inner[len(inner)-1]
			}
			arrowOrAssign := prevCode.Kind == kotlin.Op && (prevCode.Text == "=" || prevCode.Text == "->")
			switch {
			case top.line == prevCodeLine && top.brace && prevCode.Kind == kotlin.Op && prevCode.Text == "->":
				// `{ x ->`: the lambda body, already indented by the brace
			case top.line >= 0 && !top.brace && !top.last:
				// `foo(a,` … `.b()`: the bracket's indent already marks the continuation
				expr = level - 1
			case arrowOrAssign:
				// `fun f() =` / `cond ->` then the expression on the next line: it starts here
				level = exprLvl[prevCodeLine] + 1
				expr = level
			default:
				// `.b()`, `?: c`, `a +` … : one level below where the expression started
				expr = exprLvl[prevCodeLine]
				level = expr + 1
			}
		}
		lvl[l], exprLvl[l] = level, expr
		// `class A :` / `Base() {`: the body belongs to the declaration, not to the wrapped
		// supertype (or return type) line
		bodyBase := level
		if len(toks) > 0 && prevCodeLine >= 0 && level > 0 && (toks[0].Kind == kotlin.Op && toks[0].Text == ":" ||
			prevCode.Kind == kotlin.Op && prevCode.Text == ":") && n == 0 && isContinuation(toks, prevCode) {
			bodyBase = level - 1
		}
		if len(toks) > 0 && n > 0 {
			closedTo = stack[len(stack)-n].line
		} else if len(toks) > 0 {
			closedTo = -1
		}
		// brackets of earlier lines that this line closes: what it opens afterwards, and the
		// expression it continues, belong to the line of the outermost of them
		// (`fun f(a,` / `b) {`, `combine(` / `x) { … }` / `.filter { … }`)
		startLen, minLen := len(stack), len(stack)
		var outer open
		for k, t := range toks {
			switch t.Kind {
			case kotlin.LBrace, kotlin.LParen, kotlin.LBracket, kotlin.TemplateStart:
				base := level
				if t.Kind == kotlin.LBrace {
					base = bodyBase
				}
				if minLen < startLen {
					base = outer.base
				}
				stack = append(stack, open{line: l, base: base, brace: t.Kind == kotlin.LBrace, last: k == len(toks)-1})
			case kotlin.RBrace, kotlin.RParen, kotlin.RBracket, kotlin.TemplateEnd:
				if len(stack) > 0 {
					if len(stack)-1 < minLen {
						minLen = len(stack) - 1
						outer = stack[minLen]
					}
					stack = stack[:len(stack)-1]
				}
			}
		}
		if minLen < startLen {
			exprLvl[l] = exprLvl[outer.line]
		}
		if len(toks) > 0 {
			prevCode = toks[len(toks)-1]
			prevCodeLine = l
		}
	}
	// a comment line goes with the code that follows it (`fun f() =` / `// why` / `expr`),
	// unless that code closes the block
	next := -1
	for l := len(codeToks) - 1; l >= 0; l-- {
		if len(codeToks[l]) > 0 {
			next = l
			continue
		}
		if next >= 0 && !isCloser(codeToks[next][0]) {
			lvl[l] = lvl[next]
		}
	}
	return lvl
}

// isHeaderLine reports whether toks are a `package` or `import` line (`import a.*` ends in `*`,
// which is no operator).
func isHeaderLine(toks []kotlin.Token) bool {
	return len(toks) > 0 && (toks[0].Is("import") || toks[0].Is("package"))
}

func isCloser(t kotlin.Token) bool {
	return t.Kind == kotlin.RBrace || t.Kind == kotlin.RParen || t.Kind == kotlin.RBracket || t.Kind == kotlin.TemplateEnd
}

var accessorMods = map[string]bool{"private": true, "protected": true, "internal": true, "public": true,
	"override": true, "open": true, "final": true, "inline": true, "external": true}

// isAccessorLine reports whether a line starts a property accessor: `get() = …`, `set(v) {`,
// `private set`.
func isAccessorLine(toks []kotlin.Token) bool {
	k := 0
	for k < len(toks) && accessorMods[toks[k].Text] {
		k++
	}
	if k >= len(toks) || toks[k].Text != "get" && toks[k].Text != "set" {
		return false
	}
	if k+1 == len(toks) {
		return true
	}
	switch toks[k+1].Kind {
	case kotlin.LParen, kotlin.LBrace:
		return true
	}
	return toks[k+1].Kind == kotlin.Op && (toks[k+1].Text == "=" || toks[k+1].Text == ":")
}

func hasPropertyKeyword(toks []kotlin.Token) bool {
	for _, t := range toks {
		if t.Kind == kotlin.Keyword && (t.Text == "val" || t.Text == "var") {
			return true
		}
	}
	return false
}

// isContinuation reports whether a line starting with first continues the previous line.
func isContinuation(toks []kotlin.Token, prev kotlin.Token) bool {
	first := toks[0]
	if first.Kind == kotlin.Op && (first.Text == "*" || first.Text == "-" || first.Text == "+") &&
		(prev.Kind == kotlin.Op && prev.Text == "," || prev.Kind == kotlin.LParen || prev.Kind == kotlin.LBracket) {
		return false // `*args` spread or a unary sign starting an argument
	}
	if prev.Kind == kotlin.Ident && infixWords[prev.Text] {
		return true // `a or` / `b`
	}
	if first.Kind == kotlin.Keyword && (first.Text == "is" || first.Text == "in") || first.Kind == kotlin.Op && (first.Text == "!is" || first.Text == "!in") {
		// `is Foo ->` starts a when branch; only an operand without an arrow continues
		for _, t := range toks {
			if t.Kind == kotlin.Op && t.Text == "->" {
				return false
			}
		}
	}
	if first.Kind == kotlin.Op {
		switch first.Text {
		case ".", "?.", "?:", "&&", "||", "+", "-", "*", "/", "%", "::", "..", "..<", ":", "=", "->":
			return true
		}
	}
	if first.Kind == kotlin.Keyword && (first.Text == "as" || first.Text == "as?" || first.Text == "is") {
		return true
	}
	if first.Is("where") || first.Is("by") {
		return true
	}
	if prev.Kind == kotlin.Op {
		switch prev.Text {
		case "=", "+", "-", "*", "/", "%", "&&", "||", "?:", ".", "?.", "->", ":", "+=", "-=", "==", "!=", "<", ">", "<=", ">=":
			if prev.Text == ">" || prev.Text == "<" {
				return false // generics
			}
			return true
		}
	}
	return false
}

// infixWords are standard infix functions that are unlikely variable names (not `to`, `step`); a
// line ending in one continues on the next.
var infixWords = map[string]bool{"or": true, "and": true, "xor": true, "shl": true, "shr": true, "ushr": true,
	"until": true, "downTo": true}

type line struct{ text, eol string }

func splitLines(s string) []line {
	var out []line
	for len(s) > 0 {
		i := strings.IndexAny(s, "\r\n")
		if i < 0 {
			out = append(out, line{s, ""})
			break
		}
		eol := s[i : i+1]
		if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			eol = "\r\n"
		}
		out = append(out, line{s[:i], eol})
		s = s[i+len(eol):]
	}
	if len(out) == 0 {
		out = append(out, line{"", ""})
	}
	return out
}

func leadingWS(s string) string {
	return s[:len(s)-len(strings.TrimLeft(s, " \t"))]
}

func indentUnit(o FormattingOptions) string {
	if !o.InsertSpaces && o.TabSize > 0 {
		return "\t"
	}
	n := o.TabSize
	if n <= 0 {
		n = 4
	}
	return strings.Repeat(" ", n)
}

func fullEdit(f *analysis.File, newText string) []TextEdit {
	if newText == f.Doc.Text {
		return []TextEdit{}
	}
	return []TextEdit{{Range: f.Doc.Range(0, len(f.Doc.Text)), NewText: newText}}
}

func (s *Server) formatting(p DocumentFormattingParams) []TextEdit {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return []TextEdit{}
	}
	return fullEdit(f, Format(f.Doc.Text, indentUnit(p.Options), 0, 1<<30))
}

func (s *Server) rangeFormatting(p DocumentRangeFormattingParams) []TextEdit {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return []TextEdit{}
	}
	return fullEdit(f, Format(f.Doc.Text, indentUnit(p.Options), p.Range.Start.Line, p.Range.End.Line))
}
