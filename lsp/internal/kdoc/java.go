package kdoc

import (
	"strings"
	"unicode"
)

type jtok struct {
	s   string
	doc bool // a /** */ comment (s holds the cleaned text)
}

// javaTokens splits Java source into identifiers, single-character punctuation and
// Javadoc comments; other comments and literals are dropped.
func javaTokens(src string) []jtok {
	var out []jtok
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < n && src[i+1] == '/':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return out
			}
			text := src[i : i+2+end+2]
			if strings.HasPrefix(text, "/**") && len(text) > 4 {
				out = append(out, jtok{s: cleanDoc(text), doc: true})
			}
			i += 2 + end + 2
		case c == '"' && strings.HasPrefix(src[i:], `"""`):
			end := strings.Index(src[i+3:], `"""`)
			if end < 0 {
				return out
			}
			i += 3 + end + 3
			out = append(out, jtok{s: `"`})
		case c == '"' || c == '\'':
			i++
			for i < n && src[i] != c && src[i] != '\n' {
				if src[i] == '\\' {
					i++
				}
				i++
			}
			i++
			out = append(out, jtok{s: `"`})
		case isIdentByte(c):
			j := i
			for j < n && isIdentByte(src[j]) {
				j++
			}
			out = append(out, jtok{s: src[i:j]})
			i = j
		default:
			out = append(out, jtok{s: string(c)})
			i++
		}
	}
	return out
}

// cleanDoc strips the comment delimiters and leading asterisks of a doc comment.
func cleanDoc(s string) string {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "/**"), "*/")
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		l = strings.TrimPrefix(l, "*")
		l = strings.TrimPrefix(l, " ")
		out = append(out, strings.TrimRight(l, " \t\r"))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

type jframe struct {
	name  string
	class bool
	enum  bool
}

func isJavaIdent(s string) bool {
	if s == "" {
		return false
	}
	r := []rune(s)[0]
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

var javaClassWords = map[string]bool{"class": true, "interface": true, "enum": true, "record": true}

// ExtractJava adds the documented declarations of a Java source to ix. It is a light scanner:
// it tracks class nesting by braces and reads one declaration header at a time.
func ExtractJava(ix *Index, src string) {
	if !strings.Contains(src, "/**") {
		return
	}
	toks := javaTokens(src)
	pkg := ""
	stack := []jframe{{class: true}}
	var hdr []string
	var doc string
	hasParen := false
	parenAt := 0
	var params []string
	isClass := false
	reset := func() { hdr, doc, hasParen, params, isClass, parenAt = nil, "", false, nil, false, 0 }
	path := func() []string {
		var p []string
		for _, f := range stack {
			if f.name != "" {
				p = append(p, f.name)
			}
		}
		return p
	}
	lastIdent := func(h []string) string {
		for i := len(h) - 1; i >= 0; i-- {
			if isJavaIdent(h[i]) {
				return h[i]
			}
		}
		return ""
	}
	// skipGroup returns the tokens inside the balanced open..close group starting at i
	// (toks[i] is the opener) and the index after the closer.
	skipGroup := func(i int, open, close string) ([]string, int) {
		depth := 0
		var inner []string
		for ; i < len(toks); i++ {
			t := toks[i]
			if t.doc {
				continue
			}
			if t.s == open {
				depth++
				if depth == 1 {
					continue
				}
			} else if t.s == close {
				depth--
				if depth == 0 {
					return inner, i + 1
				}
			}
			inner = append(inner, t.s)
		}
		return inner, i
	}
	register := func(kind byte, name string, isFunc bool) {
		if name == "" {
			return
		}
		ix.add(kind, pkg, path(), name, params, isFunc, doc)
	}
	for i := 0; i < len(toks); {
		t := toks[i]
		top := &stack[len(stack)-1]
		if !top.class {
			switch {
			case t.s == "{" && !t.doc:
				stack = append(stack, jframe{})
			case t.s == "}" && !t.doc:
				stack = stack[:len(stack)-1]
			}
			i++
			continue
		}
		if t.doc {
			doc = t.s
			i++
			continue
		}
		switch t.s {
		case "@":
			if i+1 < len(toks) && toks[i+1].s != "interface" {
				i += 2
				for i+1 < len(toks) && toks[i].s == "." && isJavaIdent(toks[i+1].s) {
					i += 2
				}
				if i < len(toks) && toks[i].s == "(" {
					_, i = skipGroup(i, "(", ")")
				}
				continue
			}
			i++
		case "(":
			if !hasParen && !isClass {
				for j, h := range hdr {
					if javaClassWords[h] && j+1 < len(hdr) && isJavaIdent(hdr[j+1]) {
						isClass = true
					}
				}
			}
			var inner []string
			inner, i = skipGroup(i, "(", ")")
			if !hasParen && !isClass {
				hasParen = true
				parenAt = len(hdr)
				params = splitJavaParams(inner)
			}
		case "{":
			switch {
			case isClass || classHeader(hdr):
				name := classNameOf(hdr)
				if name != "" {
					register(KClass, name, false)
				}
				enum := false
				for _, h := range hdr {
					if h == "enum" {
						enum = true
					}
				}
				stack = append(stack, jframe{name: name, class: true, enum: enum})
			case top.enum && len(hdr) > 0 && !hasParen || top.enum && hasParen && len(hdr) == 1:
				register(KProperty, hdr[0], false)
				stack = append(stack, jframe{})
			case hasParen:
				if name := lastIdent(hdr[:parenAt]); name != top.name {
					register(KFunction, name, true)
				}
				stack = append(stack, jframe{})
			default:
				stack = append(stack, jframe{})
			}
			reset()
			i++
		case "=":
			if !hasParen && !top.enum {
				register(KProperty, lastIdent(hdr), false)
				// skip the initializer
				depth := 0
				for i < len(toks) {
					s := toks[i].s
					if !toks[i].doc {
						if s == "{" || s == "(" || s == "[" {
							depth++
						} else if s == "}" || s == ")" || s == "]" {
							depth--
						} else if s == ";" && depth <= 0 {
							break
						}
					}
					i++
				}
				reset()
				continue
			}
			hdr = append(hdr, "=")
			i++
		case ";", ",":
			if t.s == "," && !top.enum {
				hdr = append(hdr, ",")
				i++
				continue
			}
			switch {
			case top.enum:
				if len(hdr) > 0 && isJavaIdent(hdr[0]) {
					register(KProperty, hdr[0], false)
				}
				if t.s == ";" {
					top.enum = false
				}
			case hasParen && !isClass:
				if name := lastIdent(hdr[:parenAt]); name != top.name {
					register(KFunction, name, true)
				}
			case len(hdr) > 0 && !isClass:
				register(KProperty, lastIdent(hdr), false)
			}
			reset()
			i++
		case "}":
			if top.enum && len(hdr) > 0 && isJavaIdent(hdr[0]) {
				register(KProperty, hdr[0], false)
			}
			reset()
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				stack = []jframe{{class: true}}
			}
			i++
		default:
			if t.s == "package" && len(stack) == 1 && len(hdr) == 0 {
				var parts []string
				i++
				for i < len(toks) && toks[i].s != ";" {
					parts = append(parts, toks[i].s)
					i++
				}
				pkg = strings.Join(parts, "")
				reset()
				continue
			}
			if t.s == "import" && len(hdr) == 0 {
				for i < len(toks) && toks[i].s != ";" {
					i++
				}
				reset()
				continue
			}
			hdr = append(hdr, t.s)
			i++
		}
	}
}

func classHeader(h []string) bool { return classNameOf(h) != "" }

func classNameOf(h []string) string {
	for j, w := range h {
		if javaClassWords[w] && j+1 < len(h) && isJavaIdent(h[j+1]) && !javaClassWords[h[j+1]] {
			// "enum"/"record" could be plain identifiers (type or field names)
			if (w == "record" || w == "enum") && j > 0 && h[j-1] != "public" && h[j-1] != "static" &&
				h[j-1] != "final" && h[j-1] != "private" && h[j-1] != "protected" && h[j-1] != "abstract" {
				continue
			}
			return h[j+1]
		}
	}
	return ""
}

// splitJavaParams turns the tokens between a method's parentheses into normalized types.
func splitJavaParams(inner []string) []string {
	var out []string
	var cur []string
	depth := 0
	flush := func() {
		var toks []string
		for i := 0; i < len(cur); i++ {
			switch {
			case cur[i] == "final":
			case cur[i] == "@":
				i++ // annotation name
				for i+2 < len(cur) && cur[i+1] == "." {
					i += 2
				}
				if i+1 < len(cur) && cur[i+1] == "(" {
					d := 0
					for i++; i < len(cur); i++ {
						if cur[i] == "(" {
							d++
						} else if cur[i] == ")" {
							d--
							if d == 0 {
								break
							}
						}
					}
				}
			default:
				toks = append(toks, cur[i])
			}
		}
		cur = nil
		// drop the parameter name (last identifier), keep the rest as the type
		for len(toks) > 0 && (toks[len(toks)-1] == "]" || toks[len(toks)-1] == "[") {
			toks = toks[:len(toks)-1]
		}
		if len(toks) < 2 {
			return
		}
		out = append(out, NormType(strings.Join(toks[:len(toks)-1], "")))
	}
	for _, t := range inner {
		switch t {
		case "<", "(":
			depth++
		case ">", ")":
			depth--
		}
		if t == "," && depth == 0 {
			flush()
			continue
		}
		cur = append(cur, t)
	}
	if len(cur) > 0 {
		flush()
	}
	return out
}
