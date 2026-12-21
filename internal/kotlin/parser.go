package kotlin

import (
	"sort"
	"strings"
)

type ptok struct {
	Token
	NL bool // a newline precedes this token
}

type parser struct {
	src      string
	toks     []ptok
	i        int
	file     *File
	comments []Token
	ctx      *Decl // container receiving local declarations
	parent   *Decl
	depth    int
}

// Parse parses a Kotlin source file. script selects .kts mode (top-level statements allowed).
func Parse(src string, script bool) *File {
	all, lexErrs := Lex(src)
	f := &File{Src: src, Tokens: all, Script: script}
	for _, e := range lexErrs {
		f.Errors = append(f.Errors, Error{Start: e.Start, End: e.End, Msg: e.Msg})
	}
	p := &parser{src: src, file: f}
	nl := false
	for _, t := range all {
		switch {
		case t.Kind == Newline:
			nl = true
		case t.IsComment():
			p.comments = append(p.comments, t)
		default:
			p.toks = append(p.toks, ptok{Token: t, NL: nl})
			nl = false
		}
	}
	p.toks = append(p.toks, ptok{Token: Token{Kind: EOF, Start: len(src), End: len(src)}, NL: true})
	checkBrackets(p.toks, f)
	p.parseFile()
	checkAdjacentOperands(p.toks, f)
	checkDanglingAccess(p.toks, f)
	return f
}

func (p *parser) cur() ptok { return p.toks[p.i] }
func (p *parser) peek(n int) ptok {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}
	return p.toks[len(p.toks)-1]
}
func (p *parser) next() ptok {
	t := p.toks[p.i]
	if p.i < len(p.toks)-1 {
		p.i++
	}
	return t
}
func (p *parser) at(s string) bool { return p.cur().Is(s) }
func (p *parser) accept(s string) bool {
	if p.at(s) {
		p.next()
		return true
	}
	return false
}
func (p *parser) eof() bool { return p.cur().Kind == EOF }
func (p *parser) prevEnd() int {
	if p.i == 0 {
		return 0
	}
	return p.toks[p.i-1].End
}

func (p *parser) errAt(t ptok, msg string) {
	start, end := t.Start, t.End
	if t.Kind == EOF || t.NL {
		// report at the end of the previous token: friendlier for "expected X"
		start = p.prevEnd()
		end = start
	}
	// avoid stacking errors at the same spot
	if n := len(p.file.Errors); n > 0 && p.file.Errors[n-1].Start == start {
		return
	}
	p.file.Errors = append(p.file.Errors, Error{Start: start, End: end, Msg: msg})
}

func (p *parser) expect(s, msg string) bool {
	if p.accept(s) {
		return true
	}
	p.errAt(p.cur(), msg)
	return false
}

func (p *parser) isIdent() bool { return p.cur().Kind == Ident }

// checkBrackets reports unbalanced brackets.
func checkBrackets(toks []ptok, f *File) {
	type open struct {
		t     ptok
		close string
	}
	var stack []open
	for _, t := range toks {
		switch t.Kind {
		case LParen:
			stack = append(stack, open{t, ")"})
		case LBracket:
			stack = append(stack, open{t, "]"})
		case LBrace:
			stack = append(stack, open{t, "}"})
		case TemplateStart:
			stack = append(stack, open{t, "}"})
		case RParen, RBracket, RBrace, TemplateEnd:
			want := t.Text
			if len(stack) == 0 {
				f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End, Msg: "Unexpected '" + want + "'"})
				continue
			}
			top := stack[len(stack)-1]
			if top.close != want {
				f.Errors = append(f.Errors, Error{Start: t.Start, End: t.End,
					Msg: "Expecting '" + top.close + "' to match '" + top.t.Text + "'"})
				// try to resync: pop until match
				for j := len(stack) - 1; j >= 0; j-- {
					if stack[j].close == want {
						stack = stack[:j]
						break
					}
				}
				continue
			}
			stack = stack[:len(stack)-1]
		}
	}
	for _, o := range stack {
		f.Errors = append(f.Errors, Error{Start: o.t.Start, End: o.t.End, Msg: "Missing '" + o.close + "'"})
	}
}

func (p *parser) parseFile() {
	f := p.file
	// file annotations: @file:JvmName("x")
	for p.at("@") && p.peek(1).Is("file") && p.peek(2).Is(":") {
		f.Annotations = append(f.Annotations, p.parseAnnotation())
	}
	if p.at("package") {
		p.next()
		start := p.cur().Start
		name := p.parseQualifiedName()
		f.Package = name
		f.PackageStart, f.PackageEnd = start, p.prevEnd()
		if name == "" {
			p.errAt(p.cur(), "Package name expected")
		}
		p.accept(";")
	}
	for p.at("import") {
		p.parseImport()
	}
	f.Decls = p.parseMembers(nil, true)
}

func (p *parser) parseQualifiedName() string {
	var parts []string
	for p.isIdent() {
		parts = append(parts, unquote(p.next().Text))
		if p.at(".") && p.peek(1).Kind == Ident && !p.peek(1).NL || p.at(".") && p.peek(1).Kind == Ident {
			p.next()
			continue
		}
		break
	}
	return strings.Join(parts, ".")
}

func unquote(s string) string {
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1]
	}
	return s
}

func (p *parser) parseImport() {
	start := p.next().Start
	im := Import{Start: start, PathStart: p.cur().Start}
	var parts []string
	for {
		if p.isIdent() {
			parts = append(parts, unquote(p.next().Text))
		} else if p.at("*") {
			p.next()
			im.Star = true
			break
		} else {
			p.errAt(p.cur(), "Name expected")
			break
		}
		if p.at(".") && !p.cur().NL {
			p.next()
			continue
		}
		break
	}
	im.PathEnd = p.prevEnd()
	im.Path = strings.Join(parts, ".")
	if p.at("as") {
		p.next()
		if p.isIdent() {
			im.Alias = unquote(p.next().Text)
		} else {
			p.errAt(p.cur(), "Alias name expected")
		}
	}
	p.accept(";")
	im.End = p.prevEnd()
	p.file.Imports = append(p.file.Imports, im)
}

// parseMembers parses declarations until '}' or EOF.
func (p *parser) parseMembers(parent *Decl, top bool) []*Decl {
	var out []*Decl
	for !p.eof() && !p.at("}") {
		if p.accept(";") {
			continue
		}
		before := p.i
		d := p.parseDeclaration(parent)
		if d != nil {
			out = append(out, d)
			continue
		}
		if p.i == before {
			if top && p.file.Script {
				// script: top-level statements
				p.withCtx(p.scriptCtx(), func() { p.parseStatement() })
				if p.i == before {
					p.next()
				}
				continue
			}
			t := p.cur()
			if top {
				p.errAt(t, "Expecting a top level declaration")
			} else {
				p.errAt(t, "Expecting member declaration")
			}
			p.skipBadMember()
		}
	}
	return out
}

func (p *parser) scriptCtx() *Decl {
	// statements of a script are collected into a synthetic container
	for _, d := range p.file.Decls {
		if d.Kind == KindInit && d.Name == "<script>" {
			return d
		}
	}
	d := &Decl{Kind: KindInit, Name: "<script>", Start: 0, End: len(p.src), BodyStart: 0, BodyEnd: len(p.src), src: p.src}
	p.file.Decls = append(p.file.Decls, d)
	return d
}

func (p *parser) skipBadMember() {
	p.next()
	for !p.eof() && !p.cur().NL && !p.at("}") {
		if p.cur().Kind == LBrace || p.cur().Kind == LParen || p.cur().Kind == LBracket {
			p.skipBalanced()
			continue
		}
		p.next()
	}
}

// skipBalanced skips a bracketed group starting at the current open bracket.
func (p *parser) skipBalanced() {
	depth := 0
	for !p.eof() {
		t := p.next()
		switch t.Kind {
		case LParen, LBracket, LBrace, TemplateStart:
			depth++
		case RParen, RBracket, RBrace, TemplateEnd:
			depth--
		}
		if depth <= 0 {
			return
		}
	}
}

func (p *parser) withCtx(ctx *Decl, fn func()) {
	old := p.ctx
	p.ctx = ctx
	fn()
	p.ctx = old
}

func (p *parser) docBefore(off int) string {
	i := sort.Search(len(p.comments), func(i int) bool { return p.comments[i].End > off }) - 1
	if i < 0 {
		return ""
	}
	c := p.comments[i]
	if c.Kind != DocComment {
		return ""
	}
	if strings.TrimSpace(p.src[c.End:off]) != "" {
		return ""
	}
	return cleanKDoc(c.Text)
}

func cleanKDoc(s string) string {
	s = strings.TrimPrefix(s, "/**")
	s = strings.TrimSuffix(s, "*/")
	lines := strings.Split(s, "\n")
	var out []string
	for _, l := range lines {
		l = strings.TrimSpace(l)
		l = strings.TrimPrefix(l, "*")
		if strings.HasPrefix(l, " ") {
			l = l[1:]
		}
		out = append(out, strings.TrimRight(l, " \t\r"))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

var declKeywords = map[string]bool{
	"class": true, "interface": true, "object": true, "fun": true, "val": true, "var": true,
	"typealias": true, "constructor": true, "init": true,
}

// isModifierAt reports whether the current identifier acts as a modifier.
func (p *parser) isModifierAt() bool {
	t := p.cur()
	if t.Kind != Ident || !IsModifier(t.Text) {
		return false
	}
	n := p.peek(1)
	if n.Kind == At {
		return true
	}
	if n.Kind == Keyword && declKeywords[n.Text] {
		return true
	}
	if n.Kind == Ident && (IsModifier(n.Text) || n.Text == "constructor" || n.Text == "init" || n.Text == "context") {
		return true
	}
	// parameter modifiers: vararg xs: Int, noinline block: () -> Unit
	if n.Kind == Ident && (t.Text == "vararg" || t.Text == "noinline" || t.Text == "crossinline") {
		return true
	}
	// accessor visibility: private set / protected get
	if n.Kind == Ident && (n.Text == "get" || n.Text == "set") {
		return true
	}
	return false
}

type modifiers struct {
	start     int
	sigStart  int
	mods      []string
	annos     []string
	ctxParams []*Decl
	any       bool
}

func (p *parser) parseModifiers() modifiers {
	m := modifiers{start: p.cur().Start, sigStart: -1}
	for {
		switch {
		case p.cur().Kind == At:
			m.any = true
			m.annos = append(m.annos, p.parseAnnotation())
		case p.at("context") && p.peek(1).Kind == LParen && !p.peek(1).NL:
			// Kotlin 2.2 context parameters: context(logger: Logger, _: Scope)
			if m.sigStart < 0 {
				m.sigStart = p.cur().Start
			}
			m.any = true
			p.next()
			m.ctxParams = p.parseContextParams()
		case p.isModifierAt():
			if m.sigStart < 0 {
				m.sigStart = p.cur().Start
			}
			m.any = true
			m.mods = append(m.mods, p.next().Text)
		default:
			return m
		}
	}
}

func (p *parser) parseContextParams() []*Decl {
	var out []*Decl
	p.next() // (
	for !p.eof() && !p.at(")") {
		start := p.cur().Start
		if (p.isIdent() || p.at("_")) && p.peek(1).Is(":") {
			nameTok := p.next()
			p.next()
			typ := p.parseType()
			d := &Decl{Kind: KindParameter, Name: unquote(nameTok.Text), NameStart: nameTok.Start, NameEnd: nameTok.End,
				Start: start, End: p.prevEnd(), SigStart: start, SigEnd: p.prevEnd(), Type: typ, src: p.src, BodyStart: -1, BodyEnd: -1}
			if d.Name != "_" {
				out = append(out, d)
			}
		} else {
			// legacy context receivers: context(Logger) — deprecated since Kotlin 2.2
			typ := p.parseType()
			if typ == "" {
				p.errAt(p.cur(), "Type expected")
				p.next()
			} else {
				p.file.Errors = append(p.file.Errors, Error{Start: start, End: p.prevEnd(), Warning: true,
					Msg: "Context receivers are deprecated; use context parameters instead: context(_: " + typ + ")"})
			}
		}
		if !p.accept(",") {
			break
		}
	}
	p.expect(")", "Expecting ')'")
	return out
}

func (p *parser) parseAnnotation() string { return p.parseAnnotationIn(false) }

// parseAnnotationIn parses an annotation. In a type (`@Composable () -> Unit`), a `(` after
// whitespace starts a function type rather than the annotation's arguments.
func (p *parser) parseAnnotationIn(inType bool) string {
	start := p.next().Start // @
	if p.cur().Kind == Ident && p.peek(1).Is(":") && !p.peek(1).NL {
		p.next() // use-site target
		p.next()
	}
	if p.cur().Kind == LBracket {
		p.skipBalanced()
		return p.src[start:p.prevEnd()]
	}
	if !p.isIdent() {
		p.errAt(p.cur(), "Expecting annotation name")
		return "@"
	}
	p.parseQualifiedName()
	if p.at("<") {
		p.parseTypeArgs()
	}
	if p.cur().Kind == LParen && !p.cur().NL && (!inType || p.cur().Start == p.prevEnd()) {
		p.withCtx(p.ctxOrDummy(), func() { p.skipGroup() })
	}
	return p.src[start:p.prevEnd()]
}

func (p *parser) ctxOrDummy() *Decl {
	if p.ctx != nil {
		return p.ctx
	}
	return &Decl{}
}

// parseDeclaration parses a declaration or returns nil without consuming if none.
func (p *parser) parseDeclaration(parent *Decl) *Decl {
	save := p.i
	errs := len(p.file.Errors)
	m := p.parseModifiers()
	t := p.cur()
	var d *Decl
	switch {
	case t.Is("class") || t.Is("interface"):
		d = p.parseClass(m, parent)
	case t.Is("fun") && p.peek(1).Is("interface"):
		p.next()
		d = p.parseClass(m, parent)
		d.ClassWord = "fun interface"
	case t.Is("object"):
		d = p.parseClass(m, parent)
	case t.Is("fun"):
		d = p.parseFunction(m, parent)
	case t.Is("val") || t.Is("var"):
		d = p.parseProperty(m, parent, false)
	case t.Is("typealias"):
		d = p.parseTypeAlias(m, parent)
	case t.Is("constructor") && parent != nil && (t.Kind == Ident) && (p.peek(1).Kind == LParen):
		d = p.parseSecondaryConstructor(m, parent)
	case t.Is("init") && p.peek(1).Kind == LBrace && parent != nil:
		d = &Decl{Kind: KindInit, Name: "init", Start: m.start, NameStart: t.Start, NameEnd: t.End, src: p.src, Parent: parent}
		p.next()
		d.BodyStart = p.cur().Start
		p.withCtx(d, func() { p.parseBlock(false) })
		d.BodyEnd = p.prevEnd()
		d.End = p.prevEnd()
	default:
		if m.any {
			if len(m.annos) > 0 && len(m.mods) == 0 && m.ctxParams == nil {
				// annotation on a statement / expression; let caller handle
				p.i = save
				p.file.Errors = p.file.Errors[:errs]
				return nil
			}
			p.errAt(p.cur(), "Expecting a declaration after modifiers")
			return nil
		}
		p.i = save
		return nil
	}
	if d != nil {
		d.Start = m.start
		if d.SigStart == 0 || m.sigStart >= 0 && m.sigStart < d.SigStart {
			if m.sigStart >= 0 {
				d.SigStart = m.sigStart
			}
		}
		d.Modifiers = append(m.mods, d.Modifiers...)
		d.Annotations = m.annos
		d.ContextParams = m.ctxParams
		d.Doc = p.docBefore(m.start)
		d.Parent = parent
		d.src = p.src
	}
	return d
}

func newDecl(kind DeclKind, src string) *Decl {
	return &Decl{Kind: kind, BodyStart: -1, BodyEnd: -1, src: src}
}

func (p *parser) parseTypeParams() []*Decl {
	var out []*Decl
	if !p.at("<") {
		return nil
	}
	p.next()
	for !p.eof() && !p.at(">") {
		start := p.cur().Start
		for p.cur().Kind == At {
			p.parseAnnotation()
		}
		variance := ""
		for p.isIdent() && (p.cur().Text == "in" || p.cur().Text == "out" || p.cur().Text == "reified") && p.peek(1).Kind == Ident {
			if p.cur().Text != "reified" {
				variance = p.cur().Text
			}
			p.next()
		}
		if p.at("in") { // `in` is a hard keyword
			variance = "in"
			p.next()
		}
		if !p.isIdent() {
			p.errAt(p.cur(), "Type parameter name expected")
			break
		}
		nt := p.next()
		d := newDecl(KindTypeParameter, p.src)
		d.Name, d.NameStart, d.NameEnd, d.Start = unquote(nt.Text), nt.Start, nt.End, start
		d.Variance = variance
		if p.accept(":") {
			d.Type = p.parseType()
		}
		d.End = p.prevEnd()
		d.SigStart, d.SigEnd = d.Start, d.End
		out = append(out, d)
		if !p.accept(",") {
			break
		}
	}
	p.expect(">", "Expecting '>'")
	return out
}

func (p *parser) parseTypeArgs() {
	p.next() // <
	for !p.eof() && !p.at(">") {
		if p.at("*") {
			p.next()
		} else {
			if p.at("in") || (p.isIdent() && p.cur().Text == "out" && p.peek(1).Kind != Op) {
				p.next()
			}
			if p.parseType() == "" {
				p.errAt(p.cur(), "Type expected")
				return
			}
		}
		if !p.accept(",") {
			break
		}
	}
	p.expect(">", "Expecting '>'")
}

// parseType parses a type and returns its source text ("" if none).
func (p *parser) parseType() string {
	start := p.cur().Start
	if !p.parseTypeInner() {
		return ""
	}
	return collapseSpace(p.src[start:p.prevEnd()])
}

func (p *parser) parseTypeInner() bool {
	for p.cur().Kind == At {
		p.parseAnnotationIn(true)
	}
	if p.at("suspend") && (p.peek(1).Kind == LParen || p.peek(1).Kind == Ident || p.peek(1).Kind == At) {
		p.next()
		for p.cur().Kind == At {
			p.parseAnnotationIn(true)
		}
	}
	ok := false
	if p.cur().Kind == LParen {
		// parenthesized type or function type parameter list
		p.next()
		for !p.eof() && !p.at(")") {
			if (p.isIdent() || p.at("_")) && p.peek(1).Is(":") {
				p.next()
				p.next()
			}
			if !p.parseTypeInner() {
				p.errAt(p.cur(), "Type expected")
				break
			}
			if !p.accept(",") {
				break
			}
		}
		p.expect(")", "Expecting ')'")
		ok = true
		for p.at("?") && !p.cur().NL {
			p.next()
		}
		if p.at("->") {
			p.next()
			return p.parseTypeInner()
		}
		if p.at(".") && p.peek(1).Kind == LParen {
			p.next()
			return p.parseTypeInner()
		}
	} else if p.isIdent() {
		ok = true
		for {
			p.next()
			if p.at("<") && !p.cur().NL {
				p.parseTypeArgs()
			}
			if p.at(".") && p.peek(1).Kind == Ident && !p.peek(1).NL {
				p.next()
				continue
			}
			break
		}
		for p.at("?") && !p.cur().NL {
			p.next()
		}
		// receiver function type: String.(Int) -> Unit, String?.() -> Unit
		if (p.at(".") || p.at("?.")) && p.peek(1).Kind == LParen {
			p.next()
			return p.parseTypeInner()
		}
	} else {
		return false
	}
	// definitely non-nullable: T & Any
	if p.at("&") && !p.cur().NL {
		p.next()
		return p.parseTypeInner()
	}
	return ok
}

func (p *parser) parseClass(m modifiers, parent *Decl) *Decl {
	kw := p.next()
	d := newDecl(KindClass, p.src)
	d.Parent = parent
	if m.sigStart < 0 {
		d.SigStart = kw.Start
	} else {
		d.SigStart = m.sigStart
	}
	word := kw.Text
	switch kw.Text {
	case "interface":
		d.Kind = KindInterface
	case "object":
		d.Kind = KindObject
	}
	for _, mod := range []string{"data", "enum", "annotation", "value", "sealed", "companion", "inner", "abstract", "open"} {
		for _, x := range m.mods {
			if x == mod {
				word = mod + " " + word
			}
		}
	}
	d.ClassWord = word
	if p.isIdent() && !(d.Kind == KindObject && p.at("by")) {
		nt := p.next()
		d.Name, d.NameStart, d.NameEnd = unquote(nt.Text), nt.Start, nt.End
	} else if d.Kind == KindObject && contains(m.mods, "companion") {
		d.Name = "Companion"
		d.NameStart, d.NameEnd = kw.Start, kw.End
	} else if d.Kind != KindObject || parent != nil && p.ctx == nil {
		p.errAt(p.cur(), "Name expected")
		d.NameStart, d.NameEnd = kw.Start, kw.End
	} else {
		d.NameStart, d.NameEnd = kw.Start, kw.End
	}
	d.TypeParams = p.parseTypeParams()
	// primary constructor: `class A @Inject private constructor(...)`
	saveCtor := p.i
	saveErrs := len(p.file.Errors)
	pm := p.parseModifiers()
	if p.at("constructor") && p.peek(1).Kind == LParen {
		p.next()
	} else if pm.any {
		// those modifiers belong to the next declaration
		p.i = saveCtor
		p.file.Errors = p.file.Errors[:saveErrs]
		pm = modifiers{}
	}
	if p.cur().Kind == LParen && (!p.cur().NL || pm.any) {
		d.Params = p.parseParams(d, true)
		for _, prm := range d.Params {
			if prm.Kind == KindProperty {
				d.Children = append(d.Children, prm)
			}
		}
	}
	if p.at(":") {
		p.next()
		d.Supertypes = p.parseSupertypes()
	}
	p.parseWhere()
	d.SigEnd = p.prevEnd()
	if p.cur().Kind == LBrace {
		d.BodyStart = p.cur().Start
		p.next()
		old := p.ctx
		p.ctx = nil
		if contains(m.mods, "enum") {
			d.Children = append(d.Children, p.parseEnumEntries(d)...)
		}
		d.Children = append(d.Children, p.parseMembers(d, false)...)
		p.ctx = old
		if p.at("}") {
			p.next()
		}
		d.BodyEnd = p.prevEnd()
	}
	d.End = p.prevEnd()
	return d
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func (p *parser) parseSupertypes() []string {
	var out []string
	for {
		for p.cur().Kind == At {
			p.parseAnnotation()
		}
		t := p.parseType()
		if t == "" {
			p.errAt(p.cur(), "Type expected")
			break
		}
		out = append(out, t)
		if p.cur().Kind == LParen && !p.cur().NL {
			p.withCtx(p.ctxOrDummy(), func() { p.skipGroup() })
		}
		if p.at("by") {
			p.next()
			p.withCtx(p.ctxOrDummy(), func() { p.skipExpr(stopSuper) })
		}
		if !p.accept(",") {
			break
		}
	}
	return out
}

var stopSuper = map[string]bool{",": true, "{": true, "where": true}

func (p *parser) parseWhere() {
	if !p.at("where") {
		return
	}
	p.next()
	for {
		if !p.isIdent() {
			p.errAt(p.cur(), "Type parameter name expected")
			return
		}
		p.next()
		p.expect(":", "Expecting ':'")
		p.parseType()
		if !p.accept(",") {
			return
		}
	}
}

func (p *parser) parseEnumEntries(parent *Decl) []*Decl {
	var out []*Decl
	for !p.eof() && !p.at("}") {
		save := p.i
		for p.cur().Kind == At {
			p.parseAnnotation()
		}
		if !p.isIdent() || p.isModifierAt() || declKeywords[p.cur().Text] && p.cur().Kind == Keyword {
			p.i = save
			break
		}
		// an identifier followed by something not entry-like means members started
		n := p.peek(1)
		if !(n.Is(",") || n.Is(";") || n.Is("}") || n.Kind == LParen || n.Kind == LBrace || n.NL) {
			p.i = save
			break
		}
		nt := p.next()
		d := newDecl(KindEnumEntry, p.src)
		d.Name, d.NameStart, d.NameEnd, d.Start = unquote(nt.Text), nt.Start, nt.End, p.toks[save].Start
		d.SigStart = nt.Start
		d.Parent = parent
		d.Doc = p.docBefore(d.Start)
		if p.cur().Kind == LParen {
			p.withCtx(d, func() { p.skipGroup() })
		}
		d.SigEnd = p.prevEnd()
		if p.cur().Kind == LBrace {
			d.BodyStart = p.cur().Start
			p.next()
			old := p.ctx
			p.ctx = nil
			d.Children = p.parseMembers(d, false)
			p.ctx = old
			p.accept("}")
			d.BodyEnd = p.prevEnd()
		}
		d.End = p.prevEnd()
		d.Type = parent.Name
		out = append(out, d)
		if p.accept(",") {
			continue
		}
		p.accept(";")
		break
	}
	return out
}

// parseParams parses a value parameter list. classParams allows val/var.
func (p *parser) parseParams(owner *Decl, classParams bool) []*Decl {
	var out []*Decl
	p.next() // (
	for !p.eof() && !p.at(")") {
		start := p.cur().Start
		m := p.parseModifiers()
		kind := KindParameter
		isVar := false
		if classParams && (p.at("val") || p.at("var")) {
			isVar = p.at("var")
			kind = KindProperty
			p.next()
		}
		if !p.isIdent() && !p.at("_") {
			p.errAt(p.cur(), "Parameter name expected")
			// resync
			for !p.eof() && !p.at(",") && !p.at(")") && p.cur().Kind != LBrace {
				p.next()
			}
			if p.accept(",") {
				continue
			}
			break
		}
		nt := p.next()
		d := newDecl(kind, p.src)
		d.Name, d.NameStart, d.NameEnd, d.Start = unquote(nt.Text), nt.Start, nt.End, start
		d.SigStart = start
		if m.sigStart >= 0 {
			d.SigStart = m.sigStart
		}
		d.Modifiers, d.Annotations, d.IsVar, d.Parent = m.mods, m.annos, isVar, owner
		d.Doc = p.docBefore(start)
		if p.accept(":") {
			d.Type = p.parseType()
			if d.Type == "" {
				p.errAt(p.cur(), "Type expected")
			}
		} else if owner != nil && owner.Kind != KindFunction || owner == nil {
			p.errAt(p.cur(), "Parameters must have type annotation")
		} else {
			p.errAt(p.cur(), "Parameters must have type annotation")
		}
		d.SigEnd = p.prevEnd()
		if p.accept("=") {
			s := p.cur().Start
			p.withCtx(p.ctxFor(owner), func() { p.skipExpr(stopParam) })
			d.Initializer = p.textFrom(s)
		}
		d.End = p.prevEnd()
		d.src = p.src
		out = append(out, d)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")", "Expecting ')'")
	return out
}

func (p *parser) ctxFor(owner *Decl) *Decl {
	if owner != nil {
		return owner
	}
	return p.ctxOrDummy()
}

var stopParam = map[string]bool{",": true, ")": true}

// scanNameWithReceiver scans `Receiver.name` or `name` up to a stop token.
// It returns the receiver text and the name token.
func (p *parser) scanNameWithReceiver(isFun bool) (string, ptok, bool) {
	start := p.cur().Start
	// fast path: simple name
	if p.isIdent() && !(p.peek(1).Is(".") || p.peek(1).Is("<") || p.peek(1).Is("?") || p.peek(1).Is("?.")) {
		return "", p.next(), true
	}
	if !p.isIdent() && p.cur().Kind != LParen {
		return "", ptok{}, false
	}
	// parse receiver type then '.' name
	saveI := p.i
	errs := len(p.file.Errors)
	// parse receiver as a type, but stop before the final ".name"
	if p.cur().Kind == LParen {
		p.parseTypeInner()
	} else {
		for {
			p.next()
			if p.at("<") {
				p.parseTypeArgs()
			}
			if p.at("?.") && p.peek(1).Kind == Ident {
				break
			}
			if p.at(".") && p.peek(1).Kind == Ident {
				// is this the last segment?
				after := p.peek(2)
				if after.Kind == LParen || after.Is(":") || after.Is("=") || after.Is("by") || after.NL ||
					after.Kind == EOF || after.Is(";") || after.Is("}") || after.Kind == LBrace || after.Is("get") || after.Is("set") {
					break
				}
				p.next()
				continue
			}
			break
		}
		for p.at("?") {
			p.next()
		}
	}
	if (p.at(".") || p.at("?.")) && p.peek(1).Kind == Ident {
		recv := collapseSpace(p.src[start:p.cur().Start])
		if p.at("?.") {
			recv += "?"
		}
		p.next()
		return recv, p.next(), true
	}
	// not a receiver form; fall back: last identifier consumed is the name
	p.i = saveI
	p.file.Errors = p.file.Errors[:errs]
	if p.isIdent() {
		return "", p.next(), true
	}
	return "", ptok{}, false
}

func (p *parser) parseFunction(m modifiers, parent *Decl) *Decl {
	kw := p.next() // fun
	d := newDecl(KindFunction, p.src)
	d.Parent = parent
	d.SigStart = kw.Start
	if m.sigStart >= 0 {
		d.SigStart = m.sigStart
	}
	d.TypeParams = p.parseTypeParams()
	recv, nt, ok := p.scanNameWithReceiver(true)
	if ok {
		d.Name, d.NameStart, d.NameEnd, d.Receiver = unquote(nt.Text), nt.Start, nt.End, recv
	} else {
		d.NameStart, d.NameEnd = kw.Start, kw.End
		if p.cur().Kind != LParen {
			p.errAt(p.cur(), "Function name expected")
		}
	}
	if len(d.TypeParams) == 0 {
		d.TypeParams = p.parseTypeParams()
	}
	if p.cur().Kind == LParen {
		d.Params = p.parseParams(d, false)
	} else {
		p.errAt(p.cur(), "Expecting '('")
	}
	if p.accept(":") {
		d.Type = p.parseType()
		if d.Type == "" {
			p.errAt(p.cur(), "Type expected")
		}
	}
	p.parseWhere()
	d.SigEnd = p.prevEnd()
	switch {
	case p.cur().Kind == LBrace:
		d.BodyStart = p.cur().Start
		p.withCtx(d, func() { p.parseBlock(false) })
		d.BodyEnd = p.prevEnd()
	case p.at("="):
		p.next()
		d.BodyStart = p.cur().Start
		s := p.cur().Start
		p.withCtx(d, func() { p.skipExpr(nil) })
		d.BodyEnd = p.prevEnd()
		d.Initializer = p.textFrom(s)
	}
	d.End = p.prevEnd()
	return d
}

func (p *parser) parseSecondaryConstructor(m modifiers, parent *Decl) *Decl {
	kw := p.next()
	d := newDecl(KindConstructor, p.src)
	d.Name, d.NameStart, d.NameEnd = "constructor", kw.Start, kw.End
	d.SigStart = kw.Start
	if m.sigStart >= 0 {
		d.SigStart = m.sigStart
	}
	d.Parent = parent
	d.Params = p.parseParams(d, false)
	d.SigEnd = p.prevEnd()
	if p.accept(":") {
		if p.at("this") || p.at("super") {
			p.next()
			if p.cur().Kind == LParen {
				p.withCtx(d, func() { p.skipGroup() })
			}
		} else {
			p.errAt(p.cur(), "Expecting 'this' or 'super' constructor call")
		}
	}
	if p.cur().Kind == LBrace {
		d.BodyStart = p.cur().Start
		p.withCtx(d, func() { p.parseBlock(false) })
		d.BodyEnd = p.prevEnd()
	}
	d.End = p.prevEnd()
	return d
}

func (p *parser) parseTypeAlias(m modifiers, parent *Decl) *Decl {
	kw := p.next()
	d := newDecl(KindTypeAlias, p.src)
	d.SigStart = kw.Start
	if m.sigStart >= 0 {
		d.SigStart = m.sigStart
	}
	if p.isIdent() {
		nt := p.next()
		d.Name, d.NameStart, d.NameEnd = unquote(nt.Text), nt.Start, nt.End
	} else {
		p.errAt(p.cur(), "Type name expected")
		d.NameStart, d.NameEnd = kw.Start, kw.End
	}
	d.TypeParams = p.parseTypeParams()
	if p.expect("=", "Expecting '='") {
		d.Type = p.parseType()
		if d.Type == "" {
			p.errAt(p.cur(), "Type expected")
		}
	}
	d.SigEnd = p.prevEnd()
	d.End = p.prevEnd()
	return d
}

var stopProp = map[string]bool{";": true}

func (p *parser) parseProperty(m modifiers, parent *Decl, local bool) *Decl {
	kw := p.next()
	d := newDecl(KindProperty, p.src)
	if local {
		d.Kind = KindLocalVariable
	}
	d.IsVar = kw.Text == "var"
	d.Parent = parent
	d.SigStart = kw.Start
	if m.sigStart >= 0 {
		d.SigStart = m.sigStart
	}
	d.TypeParams = p.parseTypeParams()
	var destructured []*Decl
	if p.cur().Kind == LParen {
		// destructuring declaration: val (a, b) = pair
		p.next()
		for !p.eof() && !p.at(")") {
			for p.cur().Kind == At {
				p.parseAnnotation()
			}
			if p.isIdent() || p.at("_") {
				nt := p.next()
				v := newDecl(KindLocalVariable, p.src)
				v.Name, v.NameStart, v.NameEnd, v.Start = unquote(nt.Text), nt.Start, nt.End, nt.Start
				v.IsVar = d.IsVar
				v.SigStart = kw.Start
				if p.accept(":") {
					v.Type = p.parseType()
				}
				v.SigEnd = p.prevEnd()
				v.End = p.prevEnd()
				if v.Name != "_" {
					destructured = append(destructured, v)
				}
			} else {
				p.errAt(p.cur(), "Expecting a name")
				break
			}
			if !p.accept(",") {
				break
			}
		}
		p.expect(")", "Expecting ')'")
		if !local && parent == nil && !p.file.Script {
			p.errAt(p.toks[p.i-1], "Destructuring declarations are only allowed for local variables/values")
		}
		d.Name = ""
		d.NameStart, d.NameEnd = kw.Start, kw.End
	} else {
		recv, nt, ok := p.scanNameWithReceiver(false)
		if ok {
			d.Name, d.NameStart, d.NameEnd, d.Receiver = unquote(nt.Text), nt.Start, nt.End, recv
		} else {
			p.errAt(p.cur(), "Property name expected")
			d.NameStart, d.NameEnd = kw.Start, kw.End
		}
	}
	if p.accept(":") {
		d.Type = p.parseType()
		if d.Type == "" {
			p.errAt(p.cur(), "Type expected")
		}
	}
	p.parseWhere()
	d.SigEnd = p.prevEnd()
	ctx := d
	if local && p.ctx != nil {
		ctx = p.ctx
	}
	if p.at("=") || p.at("by") {
		d.Delegated = p.at("by")
		p.next()
		s := p.cur().Start
		d.BodyStart = s
		p.withCtx(ctx, func() { p.skipExpr(stopProp) })
		d.BodyEnd = p.prevEnd()
		d.Initializer = p.textFrom(s)
	}
	if !local {
		p.parseAccessors(d)
	}
	d.End = p.prevEnd()
	for _, v := range destructured {
		v.Initializer = d.Initializer
		v.Parent = parent
		v.src = p.src
	}
	if len(destructured) > 0 {
		d.Children = destructured
	}
	return d
}

// parseAccessors parses getters, setters and Kotlin 2.3 explicit backing fields.
func (p *parser) parseAccessors(d *Decl) {
	for i := 0; i < 3; i++ {
		save := p.i
		p.accept(";")
		m := p.parseModifiers()
		switch {
		case (p.at("get") || p.at("set")) && (p.peek(1).Kind == LParen || p.peek(1).Kind == LBrace || p.peek(1).Is("=") || p.peek(1).NL || p.peek(1).Is("}") || p.peek(1).Kind == EOF || p.peek(1).Is(";")):
			isSet := p.at("set")
			p.next()
			if p.cur().Kind == LParen {
				if isSet {
					prms := p.parseParamsLoose(d)
					d.Locals = append(d.Locals, prms...)
				} else {
					p.next()
					p.expect(")", "Expecting ')'")
				}
			}
			if p.accept(":") {
				p.parseType()
			}
			if p.cur().Kind == LBrace {
				p.withCtx(d, func() { p.parseBlock(false) })
			} else if p.accept("=") {
				gs := p.cur().Start
				p.withCtx(d, func() { p.skipExpr(stopProp) })
				if !isSet {
					d.GetterStart, d.GetterEnd = gs, p.prevEnd()
				}
			}
		case p.at("field") && (p.peek(1).Is("=") || p.peek(1).Is(":")):
			// explicit backing field: `field = MutableStateFlow(0)`
			ft := p.next()
			f := newDecl(KindProperty, p.src)
			f.Name, f.NameStart, f.NameEnd, f.Start = "field", ft.Start, ft.End, ft.Start
			f.SigStart = ft.Start
			f.Implicit = true
			if p.accept(":") {
				f.Type = p.parseType()
			}
			f.SigEnd = p.prevEnd()
			f.BodyStart, f.BodyEnd = -1, -1
			if p.accept("=") {
				s := p.cur().Start
				p.withCtx(d, func() { p.skipExpr(stopProp) })
				f.Initializer = p.textFrom(s)
				f.BodyStart, f.BodyEnd = s, p.prevEnd()
			}
			f.End = p.prevEnd()
			f.ScopeStart, f.ScopeEnd = d.Start, d.Start // not visible to name lookup directly
			f.Parent = d.Parent
			f.src = p.src
			d.Field = f
			_ = m
		default:
			p.i = save
			return
		}
	}
}

// parseParamsLoose parses (name[: Type], ...) where types are optional (setter, lambdas).
func (p *parser) parseParamsLoose(owner *Decl) []*Decl {
	var out []*Decl
	p.next()
	for !p.eof() && !p.at(")") {
		p.parseModifiers()
		if !p.isIdent() && !p.at("_") {
			p.errAt(p.cur(), "Parameter name expected")
			break
		}
		nt := p.next()
		d := newDecl(KindParameter, p.src)
		d.Name, d.NameStart, d.NameEnd, d.Start = unquote(nt.Text), nt.Start, nt.End, nt.Start
		d.SigStart = nt.Start
		if p.accept(":") {
			d.Type = p.parseType()
		}
		d.SigEnd = p.prevEnd()
		d.End = p.prevEnd()
		d.Parent = owner
		if owner != nil {
			d.ScopeStart, d.ScopeEnd = owner.Start, 1<<31-1
		}
		out = append(out, d)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")", "Expecting ')'")
	if owner != nil {
		for _, d := range out {
			d.ScopeStart, d.ScopeEnd = d.NameStart, p.scopeEndGuess()
		}
	}
	return out
}

func (p *parser) scopeEndGuess() int {
	// till the end of the following block/expression; refined by caller when known
	depth := 0
	for j := p.i; j < len(p.toks); j++ {
		t := p.toks[j]
		switch t.Kind {
		case LBrace, LParen, LBracket:
			depth++
		case RBrace, RParen, RBracket:
			depth--
			if depth <= 0 {
				return t.End
			}
		}
		if depth == 0 && j > p.i && t.NL {
			return p.toks[j-1].End
		}
	}
	return len(p.src)
}

// textFrom returns the trimmed source from s to the end of the last consumed token.
func (p *parser) textFrom(s int) string {
	e := p.prevEnd()
	if e <= s {
		return ""
	}
	return strings.TrimSpace(p.src[s:e])
}
