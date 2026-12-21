package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Flow-sensitive smart casts for the null-safety check.
//
// There is no expression AST in the parser, so this file contains a small, deliberately forgiving
// expression/statement parser over the code tokens of one function body (only the constructs that
// matter for null flow are modelled) and an abstract interpreter over that tree that tracks, for ONE
// stable value (a dotted path such as `x` or `u.nick`), whether it is known to be non-null.
//
// The abstract state is one of
//
//	sDead  the point is unreachable (after return/throw/Nothing call)
//	sNN    the value is non-null here (smart cast)
//	sN     nothing is known: the value is nullable here
//	sU     the analysis does not understand what happens: stay silent
//
// Conditions produce a (whenTrue, whenFalse) pair of states, which gives `if`, `while`, `when`,
// `&&`, `||`, `!`, `?:`, `require(...)` and friends their meaning. A use is reported only when the
// state at the use is exactly sN. Anything unparseable makes the caller fall back to the old
// textual rule, which is silent as soon as the name has been checked anywhere earlier.

type fstate int8

const (
	sDead fstate = iota
	sNN
	sN
	sU
)

func fjoin(a, b fstate) fstate {
	switch {
	case a == sDead:
		return b
	case b == sDead:
		return a
	case a == sU || b == sU:
		return sU
	case a == sNN && b == sNN:
		return sNN
	}
	return sN
}

func fjoinAll(ss ...fstate) fstate {
	r := sDead
	for _, s := range ss {
		r = fjoin(r, s)
	}
	return r
}

func nnOf(s fstate) fstate {
	if s == sN {
		return sNN
	}
	return s
}

func unknownOf(s fstate) fstate {
	if s == sDead {
		return s
	}
	return sU
}

type nodeKind int

const (
	nLit nodeKind = iota
	nParen
	nNot
	nAnd
	nOr
	nCmp
	nIs
	nAs
	nElvis
	nBin
	nAssign
	nChain
	nIf
	nWhen
	nWhile
	nDo
	nFor
	nTry
	nJump
	nBlock
	nLambda
	nDecl
	nStr
	nOpaque
	nColl
	nFun
)

type fstep struct {
	kind byte // '.', '?' (?.), '!' (!!), '(' call, '[' index, '{' trailing lambda, ':' (::)
	tok  int
	args []*fnode
	lam  *fnode
}

type wcond struct {
	kind     byte // 'e' expression, 'i' is-check, 'n' in-check
	neg      bool
	nullable bool
	e        *fnode
	guard    *fnode
}

type wentry struct {
	isElse bool
	conds  []wcond
	body   *fnode
}

type fnode struct {
	kind     nodeKind
	op       string
	kids     []*fnode
	neg      bool
	nullable bool
	// chain
	root     int // token index of an identifier / this root, or -1
	rootNode *fnode
	steps    []fstep
	// when / try
	entries []wentry
	subj    *fnode
	catches []*fnode
	fin     *fnode
}

type flowFail struct{}

type fparser struct {
	toks  []kotlin.Token
	nl    []bool // newline before token i
	i     int
	insig bool // newlines are insignificant (inside parentheses / brackets)
}

func (p *fparser) fail() { panic(flowFail{}) }

func (p *fparser) at(i int) kotlin.Token {
	if i < 0 || i >= len(p.toks) {
		return kotlin.Token{Kind: kotlin.EOF}
	}
	return p.toks[i]
}

func (p *fparser) cur() kotlin.Token { return p.at(p.i) }

func (p *fparser) sigNL(i int) bool { return !p.insig && i < len(p.nl) && i >= 0 && p.nl[i] }

func (p *fparser) isOp(i int, s string) bool {
	t := p.at(i)
	return (t.Kind == kotlin.Op || t.Kind == kotlin.Keyword) && t.Text == s
}

func (p *fparser) isWord(i int, s string) bool {
	t := p.at(i)
	return (t.Kind == kotlin.Keyword || t.Kind == kotlin.Ident) && t.Text == s
}

func (p *fparser) expect(k kotlin.Kind) {
	if p.cur().Kind != k {
		p.fail()
	}
	p.i++
}

func isOpener(k kotlin.Kind) bool {
	return k == kotlin.LParen || k == kotlin.LBrace || k == kotlin.LBracket || k == kotlin.TemplateStart
}

func isCloser(k kotlin.Kind) bool {
	return k == kotlin.RParen || k == kotlin.RBrace || k == kotlin.RBracket || k == kotlin.TemplateEnd
}

// skipBalanced skips the bracket group opening at p.i.
func (p *fparser) skipBalanced() {
	if !isOpener(p.cur().Kind) {
		p.fail()
	}
	depth := 0
	for {
		t := p.cur()
		switch {
		case t.Kind == kotlin.EOF:
			p.fail()
		case isOpener(t.Kind):
			depth++
		case isCloser(t.Kind):
			depth--
		}
		p.i++
		if depth == 0 {
			return
		}
	}
}

var contOps = map[string]bool{"&&": true, "||": true, "?:": true, ".": true, "?.": true, "as": true, "as?": true}

func (p *fparser) binLevel(next func() *fnode, ops map[string]bool, mk func(op string, l, r *fnode) *fnode) *fnode {
	l := next()
	for {
		t := p.cur()
		if (t.Kind != kotlin.Op && t.Kind != kotlin.Keyword) || !ops[t.Text] {
			return l
		}
		if p.sigNL(p.i) && !contOps[t.Text] {
			return l
		}
		p.i++
		r := next()
		l = mk(t.Text, l, r)
	}
}

func mkBin(op string, l, r *fnode) *fnode { return &fnode{kind: nBin, op: op, kids: []*fnode{l, r}} }

var (
	opsEq    = map[string]bool{"==": true, "!=": true, "===": true, "!==": true}
	opsCmp   = map[string]bool{"<": true, ">": true, "<=": true, ">=": true}
	opsRange = map[string]bool{"..": true, "..<": true}
	opsAdd   = map[string]bool{"+": true, "-": true}
	opsMul   = map[string]bool{"*": true, "/": true, "%": true}
)

func (p *fparser) parseExpr() *fnode {
	l := p.parseDisj()
	t := p.cur()
	if t.Kind == kotlin.Op && (t.Text == "=" || t.Text == "+=" || t.Text == "-=" || t.Text == "*=" || t.Text == "/=" || t.Text == "%=") && !p.sigNL(p.i) {
		p.i++
		r := p.parseExpr()
		return &fnode{kind: nAssign, op: t.Text, kids: []*fnode{l, r}}
	}
	return l
}

func (p *fparser) parseDisj() *fnode {
	l := p.parseConj()
	for p.isOp(p.i, "||") {
		p.i++
		r := p.parseConj()
		l = &fnode{kind: nOr, kids: []*fnode{l, r}}
	}
	return l
}

func (p *fparser) parseConj() *fnode {
	l := p.parseEq()
	for p.isOp(p.i, "&&") {
		p.i++
		r := p.parseEq()
		l = &fnode{kind: nAnd, kids: []*fnode{l, r}}
	}
	return l
}

func (p *fparser) parseEq() *fnode {
	return p.binLevel(p.parseCmp, opsEq, func(op string, l, r *fnode) *fnode {
		return &fnode{kind: nCmp, op: op, kids: []*fnode{l, r}}
	})
}

func (p *fparser) parseCmp() *fnode { return p.binLevel(p.parseNamed, opsCmp, mkBin) }

func (p *fparser) parseNamed() *fnode {
	l := p.parseElvis()
	for {
		t := p.cur()
		if t.Kind != kotlin.Keyword {
			return l
		}
		switch t.Text {
		case "in", "!in":
			if p.sigNL(p.i) {
				return l
			}
			p.i++
			r := p.parseElvis()
			l = mkBin("in", l, r)
		case "is", "!is":
			if p.sigNL(p.i) {
				return l
			}
			p.i++
			nullable := p.parseType()
			l = &fnode{kind: nIs, neg: t.Text == "!is", nullable: nullable, kids: []*fnode{l}}
		default:
			return l
		}
	}
}

func (p *fparser) parseElvis() *fnode {
	l := p.parseInfix()
	for p.isOp(p.i, "?:") {
		p.i++
		r := p.parseInfix()
		l = &fnode{kind: nElvis, kids: []*fnode{l, r}}
	}
	return l
}

var notInfix = map[string]bool{"by": true, "catch": true, "finally": true, "where": true, "get": true, "set": true,
	"constructor": true, "init": true, "else": true}

func (p *fparser) startsOperand(i int) bool {
	t := p.at(i)
	switch t.Kind {
	case kotlin.Ident, kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit, kotlin.StringStart, kotlin.LParen, kotlin.LBracket, kotlin.TemplateShort:
		return true
	case kotlin.Keyword:
		switch t.Text {
		case "this", "null", "true", "false", "if", "when", "super", "object":
			return true
		}
	case kotlin.Op:
		return t.Text == "!"
	}
	return false
}

func (p *fparser) parseInfix() *fnode {
	l := p.parseRange()
	for {
		t := p.cur()
		if t.Kind != kotlin.Ident || p.sigNL(p.i) || notInfix[t.Text] || !p.startsOperand(p.i+1) {
			return l
		}
		p.i++
		r := p.parseRange()
		l = mkBin(t.Text, l, r)
	}
}

func (p *fparser) parseRange() *fnode { return p.binLevel(p.parseAdd, opsRange, mkBin) }
func (p *fparser) parseAdd() *fnode   { return p.binLevel(p.parseMul, opsAdd, mkBin) }
func (p *fparser) parseMul() *fnode   { return p.binLevel(p.parseAs, opsMul, mkBin) }

func (p *fparser) parseAs() *fnode {
	l := p.parsePrefix()
	for {
		t := p.cur()
		if t.Kind != kotlin.Keyword || (t.Text != "as" && t.Text != "as?") {
			return l
		}
		p.i++
		nullable := p.parseType()
		l = &fnode{kind: nAs, op: t.Text, nullable: nullable, kids: []*fnode{l}}
	}
}

func (p *fparser) parsePrefix() *fnode {
	t := p.cur()
	switch {
	case t.Kind == kotlin.At:
		p.skipAnnotation()
		return p.parsePrefix()
	case t.Kind == kotlin.Op && t.Text == "!":
		p.i++
		return &fnode{kind: nNot, kids: []*fnode{p.parsePrefix()}}
	case t.Kind == kotlin.Op && (t.Text == "-" || t.Text == "+" || t.Text == "++" || t.Text == "--"):
		p.i++
		return &fnode{kind: nBin, op: "u" + t.Text, kids: []*fnode{p.parsePrefix()}}
	}
	return p.parsePostfix()
}

func (p *fparser) skipAnnotation() {
	p.i++ // @
	if p.cur().Kind == kotlin.LBracket {
		p.skipBalanced()
		return
	}
	if p.cur().Kind != kotlin.Ident && p.cur().Kind != kotlin.Keyword {
		p.fail()
	}
	p.i++
	if p.isOp(p.i, ":") && p.at(p.i+1).Kind == kotlin.Ident { // @file:Foo
		p.i += 2
	}
	for p.isOp(p.i, ".") && p.at(p.i+1).Kind == kotlin.Ident {
		p.i += 2
	}
	if p.cur().Kind == kotlin.LParen && !p.sigNL(p.i) {
		p.skipBalanced()
	}
}

// parseType skips a type reference and reports whether it is nullable.
func (p *fparser) parseType() bool {
	for p.isWord(p.i, "suspend") {
		p.i++
	}
	for p.cur().Kind == kotlin.At {
		p.skipAnnotation()
	}
	nullable := false
	if p.cur().Kind == kotlin.LParen {
		p.skipBalanced()
		if p.isOp(p.i, "?") {
			p.i++
			return true
		}
		if p.isOp(p.i, "->") {
			p.i++
			p.parseType()
		}
		return false
	}
	if t := p.cur(); t.Kind != kotlin.Ident && !(t.Kind == kotlin.Keyword && (t.Text == "in" || t.Text == "out")) {
		p.fail()
	}
	p.i++
	for {
		switch {
		case p.isOp(p.i, ".") && (p.at(p.i+1).Kind == kotlin.Ident):
			p.i += 2
		case p.isOp(p.i, "<"):
			p.skipAngle()
		default:
			goto done
		}
	}
done:
	for p.isOp(p.i, "?") && !p.sigNL(p.i) {
		nullable = true
		p.i++
	}
	if p.isOp(p.i, "&") && p.isWord(p.i+1, "Any") { // T & Any
		p.i += 2
		nullable = false
	}
	return nullable
}

func (p *fparser) skipAngle() {
	depth := 0
	for {
		t := p.cur()
		switch {
		case t.Kind == kotlin.EOF:
			p.fail()
		case t.Kind == kotlin.Op && t.Text == "<":
			depth++
		case t.Kind == kotlin.Op && t.Text == ">":
			depth--
		case t.Kind == kotlin.LParen || t.Kind == kotlin.RParen || t.Kind == kotlin.Ident || t.Kind == kotlin.Keyword ||
			t.Kind == kotlin.Op && (t.Text == "," || t.Text == "." || t.Text == "?" || t.Text == "*" || t.Text == "->" || t.Text == ":" || t.Text == "&"):
		default:
			p.fail()
		}
		p.i++
		if depth == 0 {
			return
		}
	}
}

// typeArgsEnd returns the index after the type-argument list starting at `<` token i, if the
// tokens look like type arguments followed by a call, or -1.
func (p *fparser) typeArgsEnd(i int) int {
	depth := 0
	for j := i; j < len(p.toks) && j < i+60; j++ {
		t := p.toks[j]
		switch {
		case t.Kind == kotlin.Op && t.Text == "<":
			depth++
		case t.Kind == kotlin.Op && t.Text == ">":
			depth--
			if depth == 0 {
				if nx := p.at(j + 1); nx.Kind == kotlin.LParen || nx.Kind == kotlin.LBrace || nx.Kind == kotlin.Op && nx.Text == "::" {
					return j + 1
				}
				return -1
			}
		case t.Kind == kotlin.Ident || t.Kind == kotlin.LParen || t.Kind == kotlin.RParen ||
			t.Kind == kotlin.Keyword && (t.Text == "in" || t.Text == "out") ||
			t.Kind == kotlin.Op && (t.Text == "," || t.Text == "." || t.Text == "?" || t.Text == "*" || t.Text == "->"):
		default:
			return -1
		}
	}
	return -1
}

func (p *fparser) parseArgs(closer kotlin.Kind) []*fnode {
	old := p.insig
	p.insig = true
	p.i++ // opener
	var args []*fnode
	for p.cur().Kind != closer {
		if p.cur().Kind == kotlin.EOF {
			p.fail()
		}
		if p.isOp(p.i, ",") {
			p.i++
			continue
		}
		if p.isOp(p.i, "*") {
			p.i++
		}
		if p.cur().Kind == kotlin.Ident && p.isOp(p.i+1, "=") {
			p.i += 2
		}
		args = append(args, p.parseExpr())
		if p.cur().Kind != closer && !p.isOp(p.i, ",") {
			p.fail()
		}
	}
	p.i++
	p.insig = old
	return args
}

func (p *fparser) parsePostfix() *fnode {
	c := &fnode{kind: nChain, root: -1}
	prim := p.parsePrimary(c)
	if prim != nil {
		c.rootNode = prim
	}
	for {
		t := p.cur()
		i := p.i
		switch {
		case t.Kind == kotlin.Op && (t.Text == "." || t.Text == "?."):
			p.i++
			n := p.cur()
			if n.Kind != kotlin.Ident && n.Kind != kotlin.Keyword {
				p.fail()
			}
			k := byte('.')
			if t.Text == "?." {
				k = '?'
			}
			c.steps = append(c.steps, fstep{kind: k, tok: p.i})
			p.i++
		case t.Kind == kotlin.Op && t.Text == "!!" && !p.sigNL(i):
			p.i++
			c.steps = append(c.steps, fstep{kind: '!', tok: i})
		case t.Kind == kotlin.LParen && !p.sigNL(i):
			c.steps = append(c.steps, fstep{kind: '(', tok: i, args: p.parseArgs(kotlin.RParen)})
		case t.Kind == kotlin.LBracket && !p.sigNL(i):
			c.steps = append(c.steps, fstep{kind: '[', tok: i, args: p.parseArgs(kotlin.RBracket)})
		case t.Kind == kotlin.Ident && p.at(i+1).Kind == kotlin.At && p.at(i+1).Start == t.End && p.at(i+2).Kind == kotlin.LBrace && !p.sigNL(i) && (len(c.steps) > 0 || c.root >= 0):
			p.i += 2 // labeled trailing lambda
			c.steps = append(c.steps, fstep{kind: '{', tok: i, lam: p.parseLambda()})
		case t.Kind == kotlin.LBrace && !p.sigNL(i) && (len(c.steps) > 0 || c.root >= 0):
			c.steps = append(c.steps, fstep{kind: '{', tok: i, lam: p.parseLambda()})
		case t.Kind == kotlin.Op && t.Text == "::":
			p.i++
			if n := p.cur(); n.Kind != kotlin.Ident && n.Kind != kotlin.Keyword {
				p.fail()
			}
			c.steps = append(c.steps, fstep{kind: ':', tok: p.i})
			p.i++
		case t.Kind == kotlin.Op && (t.Text == "++" || t.Text == "--") && !p.sigNL(i):
			p.i++
			c.steps = append(c.steps, fstep{kind: '+', tok: i})
		case t.Kind == kotlin.Op && t.Text == "<" && !p.sigNL(i) && (len(c.steps) > 0 || c.root >= 0):
			if e := p.typeArgsEnd(i); e > 0 {
				p.i = e
			} else {
				return c.simplify()
			}
		default:
			return c.simplify()
		}
	}
}

func (c *fnode) simplify() *fnode {
	if c.root < 0 && len(c.steps) == 0 && c.rootNode != nil {
		return c.rootNode
	}
	return c
}

// parsePrimary parses a primary expression. For plain identifiers it records the token in
// c.root and returns nil; otherwise it returns the node.
func (p *fparser) parsePrimary(c *fnode) *fnode {
	t := p.cur()
	switch t.Kind {
	case kotlin.Ident, kotlin.TemplateShort:
		if p.at(p.i+1).Kind == kotlin.At && p.at(p.i+1).Start == t.End && p.at(p.i+2).Kind == kotlin.LBrace {
			p.i += 2 // labeled lambda
			return p.parseLambda()
		}
		c.root = p.i
		p.i++
		return nil
	case kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit:
		p.i++
		return &fnode{kind: nLit, op: "lit"}
	case kotlin.StringStart:
		return p.parseString()
	case kotlin.LParen:
		old := p.insig
		p.insig = true
		p.i++
		e := p.parseExpr()
		p.expect(kotlin.RParen)
		p.insig = old
		return &fnode{kind: nParen, kids: []*fnode{e}}
	case kotlin.LBracket:
		return &fnode{kind: nColl, kids: p.parseArgs(kotlin.RBracket)}
	case kotlin.LBrace:
		return p.parseLambda()
	case kotlin.At:
		p.skipAnnotation()
		return p.parsePrimary(c)
	case kotlin.Op:
		if t.Text == "::" {
			p.i++
			if n := p.cur(); n.Kind != kotlin.Ident && n.Kind != kotlin.Keyword {
				p.fail()
			}
			p.i++
			return &fnode{kind: nLit, op: "ref"}
		}
	case kotlin.Keyword:
		switch t.Text {
		case "this", "super":
			c.root = p.i
			p.i++
			if p.cur().Kind == kotlin.At && p.cur().Start == t.End { // this@Label
				p.i += 2
			}
			return nil
		case "null", "true", "false":
			p.i++
			return &fnode{kind: nLit, op: t.Text}
		case "if":
			return p.parseIf()
		case "when":
			return p.parseWhen()
		case "while":
			return p.parseWhile()
		case "do":
			return p.parseDo()
		case "for":
			return p.parseFor()
		case "try":
			return p.parseTry()
		case "return", "throw", "break", "continue":
			return p.parseJump()
		case "fun":
			return p.parseLocalFun()
		case "object":
			return p.skipClassLike()
		}
	}
	p.fail()
	return nil
}

func (p *fparser) parseString() *fnode {
	n := &fnode{kind: nStr}
	p.i++
	for p.cur().Kind != kotlin.StringEnd {
		switch p.cur().Kind {
		case kotlin.StringText, kotlin.EscapeSeq:
			p.i++
		case kotlin.TemplateShort:
			n.kids = append(n.kids, &fnode{kind: nChain, root: p.i})
			p.i++
		case kotlin.TemplateStart:
			old := p.insig
			p.insig = true
			p.i++
			n.kids = append(n.kids, p.parseExpr())
			p.expect(kotlin.TemplateEnd)
			p.insig = old
		default:
			p.fail()
		}
	}
	p.i++
	return n
}

// lambdaArrow returns the index of the `->` ending a lambda parameter list starting at i, or -1.
func (p *fparser) lambdaArrow(i int) int {
	depth := 0
	for j := i; j < len(p.toks); j++ {
		t := p.toks[j]
		switch {
		case t.Kind == kotlin.LParen:
			depth++
		case t.Kind == kotlin.RParen:
			depth--
			if depth < 0 {
				return -1
			}
		case t.Kind == kotlin.Op && t.Text == "->":
			if depth == 0 {
				return j
			}
		case t.Kind == kotlin.Ident, t.Kind == kotlin.Keyword && (t.Text == "in" || t.Text == "out"):
		case t.Kind == kotlin.Op && (t.Text == "," || t.Text == ":" || t.Text == "?" || t.Text == "." || t.Text == "<" || t.Text == ">" || t.Text == "*"):
		default:
			return -1
		}
	}
	return -1
}

func (p *fparser) parseLambda() *fnode {
	p.expect(kotlin.LBrace)
	old := p.insig
	p.insig = false
	if j := p.lambdaArrow(p.i); j >= 0 {
		p.i = j + 1
	}
	n := &fnode{kind: nLambda, kids: p.parseStmts()}
	p.expect(kotlin.RBrace)
	p.insig = old
	return n
}

func (p *fparser) parseBlock() *fnode {
	p.expect(kotlin.LBrace)
	old := p.insig
	p.insig = false
	n := &fnode{kind: nBlock, kids: p.parseStmts()}
	p.expect(kotlin.RBrace)
	p.insig = old
	return n
}

func (p *fparser) parseStmts() []*fnode {
	var out []*fnode
	for {
		for p.isOp(p.i, ";") {
			p.i++
		}
		k := p.cur().Kind
		if k == kotlin.RBrace || k == kotlin.EOF || k == kotlin.TemplateEnd {
			return out
		}
		start := p.i
		out = append(out, p.parseStmt())
		if p.i == start {
			p.fail()
		}
		if k := p.cur().Kind; k != kotlin.RBrace && k != kotlin.EOF && !p.isOp(p.i, ";") && !p.sigNL(p.i) {
			p.fail() // two statements on one line without `;`: the parser lost its way
		}
	}
}

var stmtModifiers = map[string]bool{"private": true, "public": true, "protected": true, "internal": true, "inline": true,
	"suspend": true, "tailrec": true, "operator": true, "infix": true, "external": true, "abstract": true, "open": true,
	"final": true, "override": true, "lateinit": true, "const": true, "data": true, "sealed": true, "enum": true,
	"annotation": true, "inner": true, "companion": true, "value": true, "noinline": true, "crossinline": true, "vararg": true}

var stmtStarters = map[string]bool{"val": true, "var": true, "fun": true, "class": true, "interface": true, "object": true, "typealias": true}

func (p *fparser) parseStmt() *fnode {
	for {
		t := p.cur()
		switch {
		case t.Kind == kotlin.At:
			p.skipAnnotation()
			continue
		case t.Kind == kotlin.Ident && p.at(p.i+1).Kind == kotlin.At && p.at(p.i+1).Start == t.End:
			p.i += 2 // label
			continue
		case (t.Kind == kotlin.Ident || t.Kind == kotlin.Keyword) && stmtModifiers[t.Text] &&
			(stmtModifiers[p.at(p.i+1).Text] || stmtStarters[p.at(p.i+1).Text]):
			p.i++
			continue
		}
		break
	}
	t := p.cur()
	switch {
	case t.Kind == kotlin.Keyword && (t.Text == "val" || t.Text == "var"):
		return p.parseDecl()
	case t.Kind == kotlin.Keyword && t.Text == "fun" && p.at(p.i+1).Kind != kotlin.LParen:
		return p.parseLocalFun()
	case t.Kind == kotlin.Keyword && (t.Text == "class" || t.Text == "interface" || t.Text == "object"):
		return p.skipClassLike()
	case t.Kind == kotlin.Keyword && t.Text == "typealias":
		for p.i < len(p.toks) && (p.i == 0 || !p.sigNL(p.i) || p.toks[p.i].Text == "typealias") {
			p.i++
		}
		return &fnode{kind: nOpaque}
	}
	return p.parseExpr()
}

func (p *fparser) parseDecl() *fnode {
	p.i++ // val / var
	depth := 0
	for {
		t := p.cur()
		switch {
		case t.Kind == kotlin.EOF:
			return &fnode{kind: nDecl}
		case depth == 0 && (t.Kind == kotlin.RBrace || t.Kind == kotlin.RParen || t.Kind == kotlin.TemplateEnd):
			return &fnode{kind: nDecl}
		case depth == 0 && t.Kind == kotlin.Op && t.Text == "=":
			p.i++
			return &fnode{kind: nDecl, kids: []*fnode{p.parseExpr()}}
		case depth == 0 && t.Kind == kotlin.Ident && t.Text == "by":
			p.i++
			return &fnode{kind: nDecl, kids: []*fnode{p.parseExpr()}}
		case depth == 0 && p.sigNL(p.i) && p.i > 0 && !p.isOp(p.i-1, ":") && !p.isOp(p.i-1, ",") && !p.isOp(p.i, ":"):
			return &fnode{kind: nDecl}
		case depth == 0 && t.Kind == kotlin.Op && t.Text == ";":
			return &fnode{kind: nDecl}
		case t.Kind == kotlin.LParen || t.Kind == kotlin.LBracket:
			depth++
		case t.Kind == kotlin.RParen || t.Kind == kotlin.RBracket:
			depth--
		case t.Kind == kotlin.LBrace || t.Kind == kotlin.StringStart:
			p.fail()
		}
		p.i++
	}
}

// skipClassLike skips a local class / object declaration or an anonymous object expression.
func (p *fparser) skipClassLike() *fnode {
	p.i++
	for {
		t := p.cur()
		switch {
		case t.Kind == kotlin.EOF:
			p.fail()
		case t.Kind == kotlin.LBrace:
			// members are analysed like local functions: they see the facts of the declaration point
			p.i++
			old := p.insig
			p.insig = false
			body := p.parseStmts()
			p.expect(kotlin.RBrace)
			p.insig = old
			return &fnode{kind: nFun, kids: body}
		case t.Kind == kotlin.LParen || t.Kind == kotlin.LBracket:
			p.skipBalanced()
		case p.sigNL(p.i) && !p.isOp(p.i, ":") && !p.isOp(p.i, ",") && !p.isWord(p.i, "where") && !p.isWord(p.i, "by") &&
			!p.isOp(p.i-1, ":") && !p.isOp(p.i-1, ","):
			return &fnode{kind: nOpaque}
		case t.Kind == kotlin.RBrace || t.Kind == kotlin.RParen || p.isOp(p.i, ";"):
			return &fnode{kind: nOpaque}
		default:
			p.i++
		}
	}
}

func (p *fparser) parseLocalFun() *fnode {
	p.i++ // fun
	for {
		t := p.cur()
		switch {
		case t.Kind == kotlin.EOF:
			p.fail()
		case t.Kind == kotlin.LParen:
			p.skipBalanced()
		case t.Kind == kotlin.LBrace:
			old := p.insig
			p.insig = false
			b := p.parseBlock()
			p.insig = old
			return &fnode{kind: nFun, kids: []*fnode{b}}
		case t.Kind == kotlin.Op && t.Text == "=":
			p.i++
			return &fnode{kind: nFun, kids: []*fnode{p.parseExpr()}}
		case p.sigNL(p.i) && p.i > 0 && !p.isOp(p.i-1, ":") && !p.isOp(p.i, ":") && !p.isOp(p.i-1, ","):
			return &fnode{kind: nOpaque} // abstract / no body
		default:
			p.i++
		}
	}
}

// parseCtrlBody parses the body of if / else / loops: a block or a single statement.
func (p *fparser) parseCtrlBody() *fnode {
	if p.isOp(p.i, ";") {
		p.i++
		return &fnode{kind: nBlock}
	}
	if p.cur().Kind == kotlin.LBrace {
		return p.parseBlock()
	}
	return p.parseStmt()
}

func (p *fparser) parseCond() *fnode {
	p.expect(kotlin.LParen)
	old := p.insig
	p.insig = true
	e := p.parseExpr()
	p.expect(kotlin.RParen)
	p.insig = old
	return e
}

func (p *fparser) parseIf() *fnode {
	p.i++
	n := &fnode{kind: nIf}
	n.kids = []*fnode{p.parseCond(), p.parseCtrlBody()}
	j := p.i
	if p.isOp(j, ";") {
		j++
	}
	if p.isWord(j, "else") && !p.isOp(j+1, "->") {
		p.i = j + 1
		n.kids = append(n.kids, p.parseCtrlBody())
	}
	return n
}

func (p *fparser) parseWhile() *fnode {
	p.i++
	return &fnode{kind: nWhile, kids: []*fnode{p.parseCond(), p.parseCtrlBody()}}
}

func (p *fparser) parseDo() *fnode {
	p.i++
	body := p.parseCtrlBody()
	if !p.isWord(p.i, "while") {
		p.fail()
	}
	p.i++
	return &fnode{kind: nDo, kids: []*fnode{body, p.parseCond()}}
}

func (p *fparser) parseFor() *fnode {
	p.i++
	p.expect(kotlin.LParen)
	old := p.insig
	p.insig = true
	depth := 0
	for {
		t := p.cur()
		if t.Kind == kotlin.EOF || t.Kind == kotlin.RBrace {
			p.fail()
		}
		if depth == 0 && t.Kind == kotlin.Keyword && t.Text == "in" {
			break
		}
		if t.Kind == kotlin.LParen {
			depth++
		}
		if t.Kind == kotlin.RParen {
			depth--
		}
		p.i++
	}
	p.i++
	it := p.parseExpr()
	p.expect(kotlin.RParen)
	p.insig = old
	return &fnode{kind: nFor, kids: []*fnode{it, p.parseCtrlBody()}}
}

func (p *fparser) parseTry() *fnode {
	p.i++
	n := &fnode{kind: nTry, kids: []*fnode{p.parseBlock()}}
	for p.isWord(p.i, "catch") {
		p.i++
		p.skipBalanced()
		n.catches = append(n.catches, p.parseBlock())
	}
	if p.isWord(p.i, "finally") {
		p.i++
		n.fin = p.parseBlock()
	}
	return n
}

func (p *fparser) parseJump() *fnode {
	t := p.cur()
	p.i++
	n := &fnode{kind: nJump, op: t.Text}
	if p.cur().Kind == kotlin.At && p.cur().Start == t.End {
		n.neg = true // labeled
		p.i += 2
	}
	if t.Text == "return" || t.Text == "throw" {
		c := p.cur()
		switch {
		case c.Kind == kotlin.EOF, c.Kind == kotlin.RBrace, c.Kind == kotlin.RParen, c.Kind == kotlin.RBracket, c.Kind == kotlin.TemplateEnd,
			p.isOp(p.i, ";"), p.isOp(p.i, ","), p.isWord(p.i, "else"), p.isOp(p.i, "->"), p.isOp(p.i, "?:"), p.isOp(p.i, "&&"), p.isOp(p.i, "||"):
		case p.sigNL(p.i) && t.Text == "return":
		default:
			n.kids = []*fnode{p.parseExpr()}
		}
	}
	return n
}

func (p *fparser) parseWhen() *fnode {
	p.i++
	n := &fnode{kind: nWhen}
	if p.cur().Kind == kotlin.LParen {
		old := p.insig
		p.insig = true
		p.i++
		if t := p.cur(); t.Kind == kotlin.Keyword && (t.Text == "val" || t.Text == "var") {
			for !p.isOp(p.i, "=") {
				if p.cur().Kind == kotlin.EOF || p.cur().Kind == kotlin.RParen {
					p.fail()
				}
				p.i++
			}
			p.i++
		}
		n.subj = p.parseExpr()
		p.expect(kotlin.RParen)
		p.insig = old
	}
	p.expect(kotlin.LBrace)
	old := p.insig
	p.insig = false
	for {
		for p.isOp(p.i, ";") {
			p.i++
		}
		if p.cur().Kind == kotlin.RBrace {
			break
		}
		var e wentry
		if p.isWord(p.i, "else") && p.isOp(p.i+1, "->") {
			e.isElse = true
			p.i++
		} else {
			for {
				t := p.cur()
				switch {
				case t.Kind == kotlin.Keyword && (t.Text == "is" || t.Text == "!is"):
					p.i++
					nullable := p.parseType()
					e.conds = append(e.conds, wcond{kind: 'i', neg: t.Text == "!is", nullable: nullable})
				case t.Kind == kotlin.Keyword && (t.Text == "in" || t.Text == "!in"):
					p.i++
					e.conds = append(e.conds, wcond{kind: 'n', neg: t.Text == "!in", e: p.parseExpr()})
				default:
					e.conds = append(e.conds, wcond{kind: 'e', e: p.parseExpr()})
				}
				if p.isWord(p.i, "if") {
					p.i++
					e.conds[len(e.conds)-1].guard = p.parseExpr()
				}
				if p.isOp(p.i, ",") {
					p.i++
					if p.isOp(p.i, "->") {
						break
					}
					continue
				}
				break
			}
		}
		if !p.isOp(p.i, "->") {
			p.fail()
		}
		p.i++
		start := p.i
		e.body = p.parseCtrlBody()
		if p.i == start {
			p.fail()
		}
		if k := p.cur().Kind; k != kotlin.RBrace && !p.isOp(p.i, ";") && !p.sigNL(p.i) {
			p.fail()
		}
		n.entries = append(n.entries, e)
	}
	p.i++
	p.insig = old
	return n
}

// ---------------------------------------------------------------------------------------------
// interpreter

type flowTarget struct {
	names []string
	roots []*kotlin.Decl // declarations the root identifier resolves to
}

type walker struct {
	r       *Resolver
	f       *File
	base    int // code index of toks[0]
	toks    []kotlin.Token
	tgt     flowTarget
	useRoot int
	found   fstate
	foundOK bool
	loops   [][]fstate
	rootMem map[int]bool
	ctrMem  map[string]bool
}

func nm(t kotlin.Token) string {
	return strings.Trim(strings.TrimPrefix(t.Text, "$"), "`")
}

// sameRoot reports whether the identifier at token index i denotes the tracked root variable.
func (w *walker) sameRoot(i int) bool {
	if v, ok := w.rootMem[i]; ok {
		return v
	}
	res := true
	ts := w.r.resolveIdentAt(w.f, w.base+i)
	if len(ts) > 0 && len(w.tgt.roots) > 0 {
		res = false
		for _, t := range ts {
			for _, d := range w.tgt.roots {
				if t.Decl == d {
					res = true
				}
			}
		}
	}
	w.rootMem[i] = res
	return res
}

// match reports how many steps of chain c spell out the tracked path (k) when it does.
func (w *walker) match(c *fnode) (int, bool) {
	if c.root < 0 {
		return 0, false
	}
	rt := w.toks[c.root]
	si := 0
	first := c.root
	if rt.Kind == kotlin.Keyword && rt.Text == "this" {
		if len(c.steps) == 0 || c.steps[0].kind != '.' {
			return 0, false
		}
		first = c.steps[0].tok
		si = 1
	} else if rt.Kind != kotlin.Ident && rt.Kind != kotlin.TemplateShort {
		return 0, false
	}
	names := w.tgt.names
	if nm(w.toks[first]) != names[0] || !w.sameRoot(first) {
		return 0, false
	}
	for k := 1; k < len(names); k++ {
		if si >= len(c.steps) || c.steps[si].kind != '.' && c.steps[si].kind != '?' || nm(w.toks[c.steps[si].tok]) != names[k] {
			return 0, false
		}
		si++
	}
	if si < len(c.steps) {
		switch c.steps[si].kind {
		case '(', '[', '{', ':':
			return 0, false
		}
	}
	return si, true
}

// classify says whether n is exactly the tracked path or a safe-call chain starting with it.
func (w *walker) classify(n *fnode) (exact, safe bool) {
	for n.kind == nParen {
		n = n.kids[0]
	}
	if n.kind != nChain {
		return
	}
	k, ok := w.match(n)
	if !ok {
		return
	}
	if k == len(n.steps) {
		return true, false
	}
	return false, n.steps[k].kind == '?'
}

func isNullLit(n *fnode) bool {
	for n.kind == nParen {
		n = n.kids[0]
	}
	return n.kind == nLit && n.op == "null"
}

func isNonNullLit(n *fnode) bool {
	for n.kind == nParen {
		n = n.kids[0]
	}
	return n.kind == nLit && n.op != "null" && n.op != "ref" || n.kind == nStr
}

func (w *walker) evalJoin(n *fnode, s fstate) fstate {
	t, f := w.eval(n, s, false)
	return fjoin(t, f)
}

func (w *walker) evalSeq(ns []*fnode, s fstate) fstate {
	for _, n := range ns {
		s = w.evalJoin(n, s)
	}
	return s
}

var nothingFuncs = map[string]bool{"error": true, "TODO": true, "fail": true, "exitProcess": true}

func (w *walker) returnsNothing(name string) bool {
	if nothingFuncs[name] {
		return true
	}
	for _, t := range w.r.idx.funcsOf(name) {
		if strings.TrimSpace(t.Decl.Type) == "Nothing" {
			return true
		}
	}
	return false
}

// hasContract reports whether a project function of this name declares a `contract { ... }`.
func (w *walker) hasContract(name string) bool {
	if v, ok := w.ctrMem[name]; ok {
		return v
	}
	res := false
	for _, t := range w.r.idx.funcsOf(name) {
		d := t.Decl
		if t.File == nil || d.BodyStart < 0 || d.BodyEnd <= d.BodyStart {
			continue
		}
		txt := t.File.Doc.Text
		if d.BodyEnd > len(txt) {
			continue
		}
		body := txt[d.BodyStart:d.BodyEnd]
		if len(body) > 300 {
			body = body[:300]
		}
		if strings.Contains(body, "contract") {
			res = true
		}
	}
	w.ctrMem[name] = res
	return res
}

func (w *walker) eval(n *fnode, s fstate, boolCtx bool) (fstate, fstate) {
	switch n.kind {
	case nLit:
		switch n.op {
		case "true":
			return s, sDead
		case "false":
			return sDead, s
		}
		return s, s
	case nParen:
		return w.eval(n.kids[0], s, boolCtx)
	case nNot:
		t, f := w.eval(n.kids[0], s, boolCtx)
		return f, t
	case nAnd:
		at, af := w.eval(n.kids[0], s, true)
		bt, bf := w.eval(n.kids[1], at, true)
		return bt, fjoin(af, bf)
	case nOr:
		at, af := w.eval(n.kids[0], s, true)
		bt, bf := w.eval(n.kids[1], af, true)
		return fjoin(at, bt), bf
	case nCmp:
		return w.evalCmp(n, s)
	case nIs:
		sa := w.evalJoin(n.kids[0], s)
		if ex, sf := w.classify(n.kids[0]); (ex || sf) && !n.nullable {
			if n.neg {
				return sa, nnOf(sa)
			}
			return nnOf(sa), sa
		}
		return sa, sa
	case nAs:
		sa := w.evalJoin(n.kids[0], s)
		if ex, _ := w.classify(n.kids[0]); ex && n.op == "as" && !n.nullable {
			sa = nnOf(sa)
		}
		return sa, sa
	case nElvis:
		return w.evalElvis(n, s, boolCtx)
	case nBin:
		return w.pair(w.evalSeq(n.kids, s))
	case nAssign:
		ex, _ := w.classify(n.kids[0])
		s2 := w.evalSeq(n.kids, s)
		if ex || n.kids[0].kind == nChain && w.touches(n.kids[0]) {
			s2 = unknownOf(s2)
		}
		return w.pair(s2)
	case nChain:
		return w.evalChain(n, s)
	case nIf:
		t, f := w.eval(n.kids[0], s, true)
		a := w.evalBranch(n.kids[1], t)
		b := f
		if len(n.kids) > 2 {
			b = w.evalBranch(n.kids[2], f)
		}
		return w.pair(fjoin(a, b))
	case nWhen:
		return w.pair(w.evalWhen(n, s))
	case nWhile:
		t, f := w.eval(n.kids[0], s, true)
		w.loops = append(w.loops, nil)
		w.evalBranch(n.kids[1], t)
		brk := w.loops[len(w.loops)-1]
		w.loops = w.loops[:len(w.loops)-1]
		return w.pair(fjoinAll(append(brk, f)...))
	case nDo:
		w.loops = append(w.loops, nil)
		b := w.evalBranch(n.kids[0], s)
		brk := w.loops[len(w.loops)-1]
		w.loops = w.loops[:len(w.loops)-1]
		_, f := w.eval(n.kids[1], b, true)
		return w.pair(fjoinAll(append(brk, f)...))
	case nFor:
		s2 := w.evalJoin(n.kids[0], s)
		w.loops = append(w.loops, nil)
		w.evalBranch(n.kids[1], s2)
		brk := w.loops[len(w.loops)-1]
		w.loops = w.loops[:len(w.loops)-1]
		return w.pair(fjoinAll(append(brk, s2)...))
	case nTry:
		ends := []fstate{w.evalBranch(n.kids[0], s)}
		for _, c := range n.catches {
			ends = append(ends, w.evalBranch(c, s))
		}
		if n.fin != nil {
			w.evalBranch(n.fin, s)
		}
		return w.pair(fjoinAll(ends...))
	case nJump:
		s2 := w.evalSeq(n.kids, s)
		switch n.op {
		case "break":
			if n.neg {
				for i := range w.loops {
					w.loops[i] = append(w.loops[i], sU)
				}
			} else if len(w.loops) > 0 {
				w.loops[len(w.loops)-1] = append(w.loops[len(w.loops)-1], s2)
			}
		case "continue":
			if n.neg {
				for i := range w.loops {
					w.loops[i] = append(w.loops[i], sU)
				}
			}
		}
		return sDead, sDead
	case nBlock:
		return w.pair(w.evalSeq(n.kids, s))
	case nLambda, nFun:
		end := w.evalSeq(n.kids, s)
		if n.kind == nLambda && end == sNN && s == sN {
			return sU, sU // effects of a lambda that may run in place: do not guess
		}
		return s, s
	case nDecl, nColl:
		return w.pair(w.evalSeq(n.kids, s))
	case nStr:
		return w.pair(w.evalSeq(n.kids, s))
	case nOpaque:
		return s, s
	}
	return sU, sU
}

func (w *walker) pair(s fstate) (fstate, fstate) { return s, s }

func (w *walker) evalBranch(n *fnode, s fstate) fstate { return w.evalJoin(n, s) }

// touches reports whether an assignment target is the tracked path or a prefix of it.
func (w *walker) touches(c *fnode) bool {
	if c.root < 0 {
		return false
	}
	rt := w.toks[c.root]
	if nm(rt) != w.tgt.names[0] && rt.Text != "this" {
		return false
	}
	if rt.Text == "this" {
		return len(c.steps) > 0 && nm(w.toks[c.steps[0].tok]) == w.tgt.names[0]
	}
	return true
}

func (w *walker) evalCmp(n *fnode, s fstate) (fstate, fstate) {
	a, b := n.kids[0], n.kids[1]
	sb := w.evalJoin(b, w.evalJoin(a, s))
	ax, as := w.classify(a)
	bx, bs := w.classify(b)
	eqT, eqF := sb, sb
	switch {
	case (ax || as) && isNullLit(b), (bx || bs) && isNullLit(a):
		eqF = nnOf(sb)
	case as && isNonNullLit(b), bs && isNonNullLit(a):
		eqT = nnOf(sb)
	case ax || bx || as || bs:
		eqT = unknownOf(sb)
	}
	if n.op == "==" || n.op == "===" {
		return eqT, eqF
	}
	return eqF, eqT
}

func (w *walker) evalElvis(n *fnode, s fstate, boolCtx bool) (fstate, fstate) {
	a, b := n.kids[0], n.kids[1]
	sa := w.evalJoin(a, s)
	ex, sf := w.classify(a)
	rel := ex || sf
	bend := w.evalJoin(b, sa)
	nonNullPath := sa
	if rel {
		nonNullPath = nnOf(sa)
	}
	after := fjoin(nonNullPath, bend)
	if boolCtx && rel {
		switch {
		case b.kind == nLit && b.op == "false":
			return nonNullPath, sa
		case b.kind == nLit && b.op == "true":
			return sa, nonNullPath
		}
		return unknownOf(after), unknownOf(after)
	}
	return after, after
}

func (w *walker) evalWhen(n *fnode, s fstate) fstate {
	cur := s
	subjX, subjS := false, false
	if n.subj != nil {
		cur = w.evalJoin(n.subj, s)
		subjX, subjS = w.classify(n.subj)
	}
	var ends []fstate
	hasElse := false
	for _, e := range n.entries {
		if e.isElse {
			hasElse = true
			ends = append(ends, w.evalBranch(e.body, cur))
			cur = sDead
			continue
		}
		tstate := sDead
		fcur := cur
		for _, c := range e.conds {
			var ct, cf fstate
			switch {
			case n.subj == nil:
				ct, cf = w.eval(c.e, fcur, true)
			case c.kind == 'i':
				ct, cf = fcur, fcur
				if (subjX || subjS) && !c.nullable {
					// `x?.p is T` (T not nullable) holds only when x is not null, too
					if c.neg {
						cf = nnOf(fcur)
					} else {
						ct = nnOf(fcur)
					}
				}
			case c.kind == 'n':
				se := w.evalJoin(c.e, fcur)
				ct, cf = se, se
				if subjX {
					ct, cf = unknownOf(se), unknownOf(se)
				}
			default:
				se := w.evalJoin(c.e, fcur)
				ct, cf = se, se
				if subjX {
					if isNullLit(c.e) {
						cf = nnOf(se)
					} else {
						ct = unknownOf(se)
					}
				} else if subjS {
					// `when (x?.p) { "k" -> … }`: a non-null constant matches only when x is not
					// null; after a `null ->` branch, x?.p (hence x) is not null
					if isNullLit(c.e) {
						cf = nnOf(se)
					} else if isNonNullLit(c.e) {
						ct = nnOf(se)
					} else {
						// `Intent.ACTION_VIEW -> intent.data`: a constant of non-null type smart
						// casts x as well; whether this one has such a type is not known here
						ct = unknownOf(se)
					}
				}
			}
			if c.guard != nil {
				gt, gf := w.eval(c.guard, ct, true)
				ct, cf = gt, fjoin(cf, gf)
			}
			tstate = fjoin(tstate, ct)
			fcur = cf
		}
		ends = append(ends, w.evalBranch(e.body, tstate))
		cur = fcur
	}
	if !hasElse {
		fall := cur
		for _, e := range ends {
			if e == sNN && fall == sN {
				fall = sU
			}
		}
		ends = append(ends, fall)
	}
	return fjoinAll(ends...)
}

var assertLike = map[string]bool{"require": true, "check": true, "assert": true, "assertTrue": true, "assertFalse": true}

func (w *walker) evalChain(c *fnode, s fstate) (fstate, fstate) {
	if c.root >= 0 && c.root == w.useRoot && !w.foundOK {
		w.found, w.foundOK = s, true
	}
	cur := s
	if c.rootNode != nil {
		cur = w.evalJoin(c.rootNode, cur)
	}
	k, ok := w.match(c)
	rootCall := ""
	if c.root >= 0 && w.toks[c.root].Kind == kotlin.Ident && len(c.steps) > 0 && c.steps[0].kind == '(' {
		rootCall = nm(w.toks[c.root])
	}
	// first safe call: everything after it only runs when the receiver is non-null
	safeAt := -1
	for i, st := range c.steps {
		if st.kind == '?' {
			safeAt = i
			break
		}
	}
	nnRegion := ok && safeAt >= k && safeAt >= 0
	var failBase *fstate
	hasRes := false
	var resT, resF fstate
	for si, st := range c.steps {
		switch st.kind {
		case '!':
			if ok && si == k {
				cur = nnOf(cur)
			}
		case '(', '[', '{':
			base := cur
			leak := true
			if safeAt >= 0 && si > safeAt {
				leak = false
				if nnRegion {
					base = nnOf(cur)
				}
			}
			if failBase != nil && st.kind == '{' {
				base, leak = *failBase, false
			}
			if st.kind == '{' {
				w.eval(st.lam, base, false)
				continue
			}
			if si == 0 && rootCall != "" && st.kind == '(' {
				if s2, handled := w.specialCall(rootCall, st, base, &failBase); handled {
					cur = s2
					continue
				}
			}
			out := base
			for _, a := range st.args {
				out = w.evalJoin(a, out)
				if ex, sf := w.classify(a); (ex || sf) && st.kind == '(' {
					callee := ""
					if si == 0 {
						callee = rootCall
					} else if c.steps[si-1].kind == '.' || c.steps[si-1].kind == '?' {
						callee = nm(w.toks[c.steps[si-1].tok])
					}
					if callee != "" && w.hasContract(callee) {
						out = unknownOf(out)
					}
				}
			}
			if st.kind == '(' && si > 0 && ok && si-1 == k && c.steps[k].kind == '.' {
				name := nm(w.toks[c.steps[k].tok])
				if (name == "isNullOrEmpty" || name == "isNullOrBlank") && len(st.args) == 0 && si == len(c.steps)-1 {
					hasRes, resT, resF = true, cur, nnOf(cur)
				} else if w.hasContract(name) {
					out = unknownOf(out)
				}
			}
			if leak {
				cur = out
			}
		}
	}
	if rootCall != "" && w.returnsNothing(rootCall) {
		cur = sDead
	}
	if hasRes {
		return resT, resF
	}
	return cur, cur
}

// specialCall interprets calls that establish facts (requireNotNull, require, error, ...).
func (w *walker) specialCall(name string, st fstep, s fstate, failBase **fstate) (fstate, bool) {
	switch {
	case name == "requireNotNull" || name == "checkNotNull" || name == "assertNotNull" || name == "assertIs":
		out := s
		for i, a := range st.args {
			out = w.evalJoin(a, out)
			if ex, sf := w.classify(a); i == 0 && (ex || sf) {
				out = nnOf(out)
			}
		}
		return out, true
	case assertLike[name]:
		if len(st.args) == 0 {
			return s, false
		}
		t, f := w.eval(st.args[0], s, true)
		rest := f
		for _, a := range st.args[1:] {
			rest = w.evalJoin(a, rest)
		}
		_ = rest
		fb := f
		*failBase = &fb
		if name == "assertFalse" {
			return f, true
		}
		return t, true
	}
	return s, false
}

// ---------------------------------------------------------------------------------------------
// entry point

// flowScope returns the declaration whose body is analysed for a use at off: the outermost
// function-like declaration (local functions, local classes and anonymous objects are analysed as
// part of it, so that facts about captured stable values carry over).
func flowScope(f *File, off int) *kotlin.Decl {
	for _, d := range Enclosing(f, off) {
		if !IsClassLike(d) {
			return d
		}
	}
	return nil
}

// flowNullable runs the flow analysis for the value spelled by code tokens start..end (a dotted
// path of identifiers) at its use. ok is false when the analysis cannot decide, in which case the
// caller falls back to the textual rule.
func (r *Resolver) flowNullable(f *File, start, end int) (state fstate, ok bool) {
	code := f.Code()
	var tgt flowTarget
	rootTok := start
	i := start
	if code[i].Kind == kotlin.Keyword && code[i].Text == "this" {
		if end < start+2 || code[i+1].Kind != kotlin.Op || code[i+1].Text != "." {
			return 0, false
		}
		i += 2
		rootTok = i
	}
	for ; i <= end; i += 2 {
		if code[i].Kind != kotlin.Ident || i < end && (code[i+1].Kind != kotlin.Op || code[i+1].Text != ".") {
			return 0, false
		}
		tgt.names = append(tgt.names, strings.Trim(code[i].Text, "`"))
	}
	if len(tgt.names) == 0 {
		return 0, false
	}
	roots := r.resolveIdentAt(f, rootTok)
	for _, t := range roots {
		tgt.roots = append(tgt.roots, t.Decl)
	}
	if len(tgt.names) > 1 {
		// a smart cast on a member path needs every link to be a stable value
		if len(roots) == 0 {
			return 0, false
		}
		for j := rootTok; j <= end; j += 2 {
			for _, t := range r.resolveIdentAt(f, j) {
				if t.Decl.IsVar || t.Decl.Delegated {
					return 0, false
				}
			}
			if j > rootTok && len(r.resolveIdentAt(f, j)) == 0 {
				return 0, false
			}
		}
	}
	d := flowScope(f, code[start].Start)
	if d == nil || d.BodyStart < 0 || d.BodyEnd <= d.BodyStart || d.Name == "<script>" {
		return 0, false
	}
	lo, hi := f.CodeIndex(d.BodyStart), f.CodeIndex(d.BodyEnd-1)
	if lo < 0 || hi < lo || start < lo || start > hi {
		return 0, false
	}
	if aliasedSafeChain(code[lo:start], tgt.names) {
		// `val v = x?.copy()` … `v?.also { x.f() }`: Kotlin 2 carries v's non-nullness back to x
		// through the alias; the walker does not model that, so stay silent
		return sU, true
	}
	hi++
	src := f.Doc.Text
	nl := make([]bool, hi-lo)
	for j := lo; j < hi; j++ {
		if j == lo {
			nl[0] = true
			continue
		}
		a, b := code[j-1].End, code[j].Start
		nl[j-lo] = a <= b && b <= len(src) && strings.Contains(src[a:b], "\n")
	}
	p := &fparser{toks: code[lo:hi], nl: nl}
	w := &walker{r: r, f: f, base: lo, toks: p.toks, tgt: tgt, useRoot: start - lo, rootMem: map[int]bool{}, ctrMem: map[string]bool{}}
	defer func() {
		if e := recover(); e != nil {
			if _, is := e.(flowFail); !is {
				panic(e)
			}
			state, ok = 0, false
		}
	}()
	var root *fnode
	if d.Kind == kotlin.KindProperty || d.Kind == kotlin.KindFunction && d.Initializer != "" {
		root = p.parseExpr()
	} else {
		root = p.parseBlock()
	}
	if p.i != len(p.toks) {
		return 0, false
	}
	w.eval(root, sN, false)
	if !w.foundOK {
		return 0, false
	}
	return w.found, true
}

// aliasedSafeChain reports whether toks declare `val v = <names>?.…`, a local whose
// initializer is a safe-call chain on the tracked path.
func aliasedSafeChain(toks []kotlin.Token, names []string) bool {
	for k := 0; k+3 < len(toks); k++ {
		if toks[k].Kind != kotlin.Keyword || toks[k].Text != "val" || toks[k+1].Kind != kotlin.Ident ||
			toks[k+2].Kind != kotlin.Op || toks[k+2].Text != "=" {
			continue
		}
		m := k + 3
		ok := true
		for n, name := range names {
			if m >= len(toks) || toks[m].Kind != kotlin.Ident || nm(toks[m]) != name {
				ok = false
				break
			}
			m++
			if n < len(names)-1 {
				if m >= len(toks) || toks[m].Text != "." {
					ok = false
					break
				}
				m++
			}
		}
		if ok && m < len(toks) && toks[m].Kind == kotlin.Op && toks[m].Text == "?." {
			return true
		}
	}
	return false
}
