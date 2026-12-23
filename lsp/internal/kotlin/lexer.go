package kotlin

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// LexError is a lexical error.
type LexError struct {
	Start, End int
	Msg        string
}

type strMode struct {
	raw     bool // triple-quoted
	dollars int  // number of $ needed for interpolation (Kotlin 2.2 multi-dollar)
	braces  int  // brace depth inside ${ } (only meaningful for template frames)
	inTmpl  bool
}

// Lexer tokenizes Kotlin source.
type Lexer struct {
	src   string
	pos   int
	toks  []Token
	errs  []LexError
	stack []*strMode // string/template nesting
}

// Lex tokenizes the whole source. Comments and newlines are included.
func Lex(src string) ([]Token, []LexError) {
	l := &Lexer{src: src}
	l.run()
	return l.toks, l.errs
}

var operators = []string{
	"...", "..<", "===", "!==", "!in", "!is", "as?",
	"?:", "?.", "::", "->", "==", "!=", "<=", ">=", "&&", "||", "++", "--",
	"+=", "-=", "*=", "/=", "%=", "..", "!!",
	"+", "-", "*", "/", "%", "=", "<", ">", "!", "?", ":", ";", ",", ".", "&", "|", "#", "~", "^",
}

func (l *Lexer) emit(k Kind, start int) {
	l.toks = append(l.toks, Token{Kind: k, Text: l.src[start:l.pos], Start: start, End: l.pos})
}

func (l *Lexer) errorf(start, end int, msg string) {
	l.errs = append(l.errs, LexError{Start: start, End: end, Msg: msg})
}

func (l *Lexer) top() *strMode {
	if len(l.stack) == 0 {
		return nil
	}
	return l.stack[len(l.stack)-1]
}

func (l *Lexer) run() {
	if strings.HasPrefix(l.src, "#!") {
		for l.pos < len(l.src) && l.src[l.pos] != '\n' {
			l.pos++
		}
		l.emit(ShebangComment, 0)
	}
	for l.pos < len(l.src) {
		m := l.top()
		if m != nil && !m.inTmpl {
			l.lexStringContent(m)
			continue
		}
		l.lexCode()
	}
	for i := len(l.stack) - 1; i >= 0; i-- {
		if !l.stack[i].inTmpl {
			l.errorf(len(l.src), len(l.src), "Unterminated string literal")
			break
		}
	}
}

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isIdentPart(r rune) bool  { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

func (l *Lexer) lexCode() {
	start := l.pos
	c := l.src[l.pos]
	switch {
	case c == '\n' || c == '\r':
		if c == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
			l.pos++
		}
		l.pos++
		l.emit(Newline, start)
		return
	case c == ' ' || c == '\t' || c == '\f':
		l.pos++
		return
	case c == '/' && l.peek(1) == '/':
		for l.pos < len(l.src) && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' {
			l.pos++
		}
		l.emit(LineComment, start)
		return
	case c == '/' && l.peek(1) == '*':
		kind := BlockComment
		if l.peek(2) == '*' && l.peek(3) != '/' {
			kind = DocComment
		}
		l.pos += 2
		depth := 1 // Kotlin block comments nest
		for l.pos < len(l.src) && depth > 0 {
			if l.src[l.pos] == '/' && l.peek(1) == '*' {
				depth++
				l.pos += 2
			} else if l.src[l.pos] == '*' && l.peek(1) == '/' {
				depth--
				l.pos += 2
			} else {
				l.pos++
			}
		}
		if depth > 0 {
			l.errorf(start, l.pos, "Unclosed comment")
		}
		l.emit(kind, start)
		return
	case c == '"' || (c == '$' && l.isMultiDollarString()):
		l.lexStringStart()
		return
	case c == '\'':
		l.lexChar()
		return
	case c == '`':
		l.pos++
		for l.pos < len(l.src) && l.src[l.pos] != '`' && l.src[l.pos] != '\n' {
			l.pos++
		}
		if l.pos < len(l.src) && l.src[l.pos] == '`' {
			l.pos++
		} else {
			l.errorf(start, l.pos, "Unterminated backtick identifier")
		}
		l.emit(Ident, start)
		return
	case c >= '0' && c <= '9' || (c == '.' && l.peek(1) >= '0' && l.peek(1) <= '9' && !l.prevIsDot()):
		l.lexNumber()
		return
	case c == '(':
		l.pos++
		l.emit(LParen, start)
		return
	case c == ')':
		l.pos++
		l.emit(RParen, start)
		return
	case c == '[':
		l.pos++
		l.emit(LBracket, start)
		return
	case c == ']':
		l.pos++
		l.emit(RBracket, start)
		return
	case c == '{':
		l.pos++
		if m := l.top(); m != nil && m.inTmpl {
			m.braces++
		}
		l.emit(LBrace, start)
		return
	case c == '}':
		l.pos++
		if m := l.top(); m != nil && m.inTmpl {
			if m.braces == 0 {
				l.stack = l.stack[:len(l.stack)-1]
				l.emit(TemplateEnd, start)
				return
			}
			m.braces--
		}
		l.emit(RBrace, start)
		return
	case c == '@':
		l.pos++
		l.emit(At, start)
		return
	}
	r, size := utf8.DecodeRuneInString(l.src[l.pos:])
	if isIdentStart(r) {
		l.pos += size
		for l.pos < len(l.src) {
			r, size = utf8.DecodeRuneInString(l.src[l.pos:])
			if !isIdentPart(r) {
				break
			}
			l.pos += size
		}
		word := l.src[start:l.pos]
		// `as?`, `!in`, `!is` are handled as operators; check as? here.
		if word == "as" && l.peek(0) == '?' {
			l.pos++
			l.emit(Keyword, start)
			return
		}
		if HardKeywords[word] {
			l.emit(Keyword, start)
		} else {
			l.emit(Ident, start)
		}
		return
	}
	for _, op := range operators {
		if strings.HasPrefix(l.src[l.pos:], op) {
			if (op == "!in" || op == "!is") && l.pos+len(op) < len(l.src) {
				nr, _ := utf8.DecodeRuneInString(l.src[l.pos+len(op):])
				if isIdentPart(nr) {
					continue
				}
			}
			l.pos += len(op)
			if op == "!in" || op == "!is" {
				l.emit(Keyword, start)
			} else {
				l.emit(Op, start)
			}
			return
		}
	}
	l.pos += size
	l.errorf(start, l.pos, "Illegal character '"+string(r)+"'")
	l.emit(Illegal, start)
}

func (l *Lexer) prevIsDot() bool {
	return l.pos > 0 && l.src[l.pos-1] == '.'
}

func (l *Lexer) peek(n int) byte {
	if l.pos+n < len(l.src) {
		return l.src[l.pos+n]
	}
	return 0
}

func (l *Lexer) isMultiDollarString() bool {
	i := l.pos
	for i < len(l.src) && l.src[i] == '$' {
		i++
	}
	return i-l.pos >= 1 && i < len(l.src) && l.src[i] == '"'
}

func (l *Lexer) lexStringStart() {
	start := l.pos
	dollars := 1
	if l.src[l.pos] == '$' {
		n := 0
		for l.src[l.pos] == '$' {
			n++
			l.pos++
		}
		dollars = n
	}
	m := &strMode{dollars: dollars}
	if strings.HasPrefix(l.src[l.pos:], `"""`) {
		m.raw = true
		l.pos += 3
	} else {
		l.pos++
	}
	l.emit(StringStart, start)
	l.stack = append(l.stack, m)
}

func (l *Lexer) lexStringContent(m *strMode) {
	start := l.pos
	flush := func() {
		if l.pos > start {
			l.emit(StringText, start)
		}
	}
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if m.raw {
			if strings.HasPrefix(l.src[l.pos:], `"""`) {
				flush()
				s := l.pos
				// extra quotes before the final """ belong to the content
				l.pos += 3
				for l.pos < len(l.src) && l.src[l.pos] == '"' {
					l.pos++
				}
				l.emit(StringEnd, s)
				l.stack = l.stack[:len(l.stack)-1]
				return
			}
		} else {
			if c == '"' {
				flush()
				s := l.pos
				l.pos++
				l.emit(StringEnd, s)
				l.stack = l.stack[:len(l.stack)-1]
				return
			}
			if c == '\n' || c == '\r' {
				flush()
				l.errorf(start, l.pos, "Unterminated string literal")
				l.stack = l.stack[:len(l.stack)-1]
				return
			}
			if c == '\\' {
				flush()
				s := l.pos
				l.lexEscape()
				l.emit(EscapeSeq, s)
				start = l.pos
				continue
			}
		}
		if c == '$' {
			n := 0
			for l.pos+n < len(l.src) && l.src[l.pos+n] == '$' {
				n++
			}
			if n >= m.dollars {
				// the last m.dollars dollars form the interpolation prefix
				lead := n - m.dollars
				after := l.pos + n
				if after < len(l.src) {
					if l.src[after] == '{' {
						l.pos += lead
						flush()
						s := l.pos
						l.pos = after + 1
						l.emit(TemplateStart, s)
						l.stack = append(l.stack, &strMode{inTmpl: true})
						return
					}
					r, _ := utf8.DecodeRuneInString(l.src[after:])
					if isIdentStart(r) || r == '`' {
						l.pos += lead
						flush()
						s := l.pos
						l.pos = after
						if r == '`' {
							l.pos++
							for l.pos < len(l.src) && l.src[l.pos] != '`' && l.src[l.pos] != '\n' {
								l.pos++
							}
							if l.pos < len(l.src) && l.src[l.pos] == '`' {
								l.pos++
							}
						} else {
							for l.pos < len(l.src) {
								r, size := utf8.DecodeRuneInString(l.src[l.pos:])
								if !isIdentPart(r) {
									break
								}
								l.pos += size
							}
						}
						l.emit(TemplateShort, s)
						start = l.pos
						continue
					}
				}
			}
			l.pos += n
			continue
		}
		l.pos++
	}
	flush()
}

func (l *Lexer) lexEscape() {
	start := l.pos
	l.pos++ // backslash
	if l.pos >= len(l.src) {
		return
	}
	switch l.src[l.pos] {
	case 't', 'b', 'n', 'r', '\'', '"', '\\', '$':
		l.pos++
	case 'u':
		l.pos++
		for i := 0; i < 4; i++ {
			if l.pos < len(l.src) && isHex(l.src[l.pos]) {
				l.pos++
			} else {
				l.errorf(start, l.pos, "Illegal unicode escape")
				return
			}
		}
	default:
		l.pos++
		l.errorf(start, l.pos, "Illegal escape: '"+l.src[start:l.pos]+"'")
	}
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func (l *Lexer) lexChar() {
	start := l.pos
	l.pos++
	n := 0
	for l.pos < len(l.src) && l.src[l.pos] != '\'' && l.src[l.pos] != '\n' {
		if l.src[l.pos] == '\\' {
			l.lexEscape()
		} else {
			_, size := utf8.DecodeRuneInString(l.src[l.pos:])
			l.pos += size
		}
		n++
	}
	if l.pos < len(l.src) && l.src[l.pos] == '\'' {
		l.pos++
		if n == 0 {
			l.errorf(start, l.pos, "Empty character literal")
		} else if n > 1 {
			l.errorf(start, l.pos, "Too many characters in a character literal")
		}
	} else {
		l.errorf(start, l.pos, "Incorrect character literal")
	}
	l.emit(CharLit, start)
}

func (l *Lexer) lexNumber() {
	start := l.pos
	isFloat := false
	digits := func(ok func(byte) bool) {
		for l.pos < len(l.src) && (ok(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	dec := func(c byte) bool { return c >= '0' && c <= '9' }
	if l.src[l.pos] == '0' && (l.peek(1) == 'x' || l.peek(1) == 'X') {
		l.pos += 2
		digits(isHex)
	} else if l.src[l.pos] == '0' && (l.peek(1) == 'b' || l.peek(1) == 'B') {
		l.pos += 2
		digits(func(c byte) bool { return c == '0' || c == '1' })
	} else {
		digits(dec)
		if l.peek(0) == '.' && l.peek(1) >= '0' && l.peek(1) <= '9' {
			isFloat = true
			l.pos++
			digits(dec)
		}
		if c := l.peek(0); c == 'e' || c == 'E' {
			save := l.pos
			l.pos++
			if c := l.peek(0); c == '+' || c == '-' {
				l.pos++
			}
			if l.peek(0) >= '0' && l.peek(0) <= '9' {
				isFloat = true
				digits(dec)
			} else {
				l.pos = save
			}
		}
		if c := l.peek(0); c == 'f' || c == 'F' {
			isFloat = true
			l.pos++
		}
	}
	if !isFloat {
		if c := l.peek(0); c == 'u' || c == 'U' {
			l.pos++
		}
		if c := l.peek(0); c == 'L' {
			l.pos++
		}
	}
	text := l.src[start:l.pos]
	if strings.HasSuffix(strings.TrimRight(text, "uUL"), "_") || strings.Contains(text, "_.") {
		l.errorf(start, l.pos, "Illegal underscore in numeric literal")
	}
	if isFloat {
		l.emit(FloatLit, start)
	} else {
		l.emit(IntLit, start)
	}
}
