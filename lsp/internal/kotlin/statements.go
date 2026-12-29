package kotlin

// Statement/expression walking. We do not build an expression tree; we walk
// tokens with bracket balance and Kotlin's newline rules, collecting local
// declarations (vals, local funs/classes, lambda params, loop variables...)
// into the current container (p.ctx) with their visibility scopes.

var controlKw = map[string]bool{"if": true, "while": true, "for": true, "when": true, "catch": true}

// tokens after which a newline does not end an expression
func continuesAfter(t ptok) bool {
	if t.Kind == Op {
		switch t.Text {
		case ";", "!!", "++", "--", ">", "*", "?":
			// `>` usually closes type arguments (`as List<Int>`), `*` a star projection, `?` a
			// nullable type (`as String?`): Kotlin has no `?` operator that continues a line
			return false
		}
		return true
	}
	if t.Kind == Keyword {
		switch t.Text {
		case "as", "as?", "is", "!is", "in", "!in", "else", "try", "do":
			return true
		}
	}
	return t.Kind == LParen || t.Kind == LBracket || t.Kind == TemplateStart
}

// tokens that continue an expression from the start of a new line
func continuesBefore(t ptok) bool {
	if t.Kind == Op {
		switch t.Text {
		case ".", "?.", "?:", "&&", "||", "::", "..", "..<", "=", "==", "!=", "===", "!==",
			"+=", "-=", "*=", "/=", "%=", ">", "<", ">=", "<=", "*", "/", "%", "|", "&", "->":
			return true
		}
	}
	if t.Kind == Keyword {
		switch t.Text {
		case "as", "as?", "else", "!in", "!is":
			return true
		}
	}
	if t.Is("catch") || t.Is("finally") {
		return true
	}
	return false
}

// parseBlock parses `{ statements }`. If lambda, lambda parameters are detected.
func (p *parser) parseBlock(lambda bool) {
	open := p.next() // {
	end := p.matchingEnd()
	if lambda {
		p.parseLambdaParams(open.Start, end)
	}
	for !p.eof() && !p.at("}") {
		if p.accept(";") {
			continue
		}
		before := p.i
		p.parseStatement()
		if p.i == before {
			p.next()
		}
	}
	if p.at("}") {
		p.next()
	}
}

// matchingEnd returns the end offset of the bracket group starting at p.i-1.
func (p *parser) matchingEnd() int {
	depth := 1
	for j := p.i; j < len(p.toks); j++ {
		switch p.toks[j].Kind {
		case LBrace, LParen, LBracket, TemplateStart:
			depth++
		case RBrace, RParen, RBracket, TemplateEnd:
			depth--
			if depth == 0 {
				return p.toks[j].End
			}
		}
	}
	return len(p.src)
}

func (p *parser) addLocal(d *Decl, scopeStart, scopeEnd int) {
	if p.ctx == nil || d.Name == "" || d.Name == "_" {
		return
	}
	d.ScopeStart, d.ScopeEnd = scopeStart, scopeEnd
	d.src = p.src
	if d.Parent == nil {
		d.Parent = p.ctx
	}
	p.ctx.Locals = append(p.ctx.Locals, d)
}

func (p *parser) parseLambdaParams(start, end int) {
	// look ahead for `a, (b, c): T, _ ->`
	j := p.i
	var names []ptok
	var types []string
	depth := 0
	for j < len(p.toks) {
		t := p.toks[j]
		if depth == 0 && t.Is("->") {
			break
		}
		switch {
		case t.Kind == Ident || t.Is("_"):
			if depth >= 0 {
				names = append(names, t)
				types = append(types, "")
			}
		case t.Kind == LParen:
			depth++
		case t.Kind == RParen:
			depth--
		case t.Is(","):
		case t.Is(":"):
			// type annotation: skip the type
			save := p.i
			p.i = j + 1
			typ := p.parseType()
			if len(types) > 0 {
				types[len(types)-1] = typ
			}
			j = p.i - 1
			p.i = save
		default:
			names = nil
			j = len(p.toks)
		}
		j++
		if j < len(p.toks) && p.toks[j].Kind == EOF {
			return
		}
	}
	if j >= len(p.toks) || !p.toks[j].Is("->") {
		// implicit `it`
		it := newDecl(KindLambdaParam, p.src)
		it.Name, it.Implicit = "it", true
		it.NameStart, it.NameEnd, it.Start, it.End = start, start+1, start, start+1
		p.addLocal(it, start, end)
		return
	}
	for k, n := range names {
		d := newDecl(KindLambdaParam, p.src)
		d.Name, d.NameStart, d.NameEnd, d.Start, d.End = unquote(n.Text), n.Start, n.End, n.Start, n.End
		d.Type = types[k]
		p.addLocal(d, n.Start, end)
	}
	p.i = j + 1
}

func (p *parser) parseStatement() {
	// labels: loop@ for (...)
	if p.isIdent() && p.peek(1).Kind == At && p.peek(1).Start == p.cur().End {
		p.next()
		p.next()
	}
	save := p.i
	errs := len(p.file.Errors)
	m := p.parseModifiers()
	t := p.cur()
	switch {
	case t.Is("val") || t.Is("var"):
		d := p.parseProperty(m, p.ctx, true)
		d.Start = m.start
		d.Modifiers, d.Annotations = m.mods, m.annos
		end := p.blockEnd()
		if len(d.Children) > 0 {
			for _, v := range d.Children {
				v.Annotations = d.Annotations
				p.addLocal(v, d.End, end)
			}
			d.Children = nil
		} else {
			p.addLocal(d, d.End, end)
		}
		return
	case t.Is("fun") && p.peek(1).Kind != LParen,
		t.Is("class"), t.Is("interface"), t.Is("typealias"),
		t.Is("object") && p.peek(1).Kind == Ident:
		p.i = save
		p.file.Errors = p.file.Errors[:errs]
		d := p.parseDeclaration(nil)
		if d != nil {
			d.Parent = p.ctx
			p.addLocal(d, d.Start, p.blockEnd())
		}
		return
	}
	if m.any && (len(m.mods) > 0) {
		p.errAt(p.cur(), "Expecting a declaration after modifiers")
	}
	p.skipExpr(nil)
}

// blockEnd returns the end offset of the innermost enclosing block.
func (p *parser) blockEnd() int {
	depth := 0
	for j := p.i; j < len(p.toks); j++ {
		switch p.toks[j].Kind {
		case LBrace, LParen, LBracket, TemplateStart:
			depth++
		case RBrace, RParen, RBracket, TemplateEnd:
			if depth == 0 {
				return p.toks[j].Start
			}
			depth--
		}
	}
	return len(p.src)
}

// skipGroup walks a bracket group ((...) or [...]) including nested lambdas.
func (p *parser) skipGroup() {
	open := p.next()
	closer := ")"
	if open.Kind == LBracket {
		closer = "]"
	}
	for !p.eof() && !p.at(closer) {
		if p.at("}") {
			return // unbalanced; let the caller recover
		}
		before := p.i
		p.skipExpr(map[string]bool{",": true, closer: true})
		p.accept(",")
		if p.i == before {
			p.next()
		}
	}
	p.accept(closer)
}

// skipExpr walks an expression until a stop token at depth 0, an unmatched
// closing bracket, or a newline that ends the expression.
func (p *parser) skipExpr(stop map[string]bool) {
	first := true
	ctrlParen := false // last closed paren belonged to a control header
	callParen := false // last closed paren ended a call's value arguments
	var prev ptok
	for !p.eof() {
		t := p.cur()
		if !first {
			if t.Kind == RParen || t.Kind == RBracket || t.Kind == RBrace || t.Kind == TemplateEnd {
				return
			}
			if stop != nil && (stop[t.Text] && (t.Kind == Op || t.Kind == Ident || t.Kind == Keyword) || t.Kind == LBrace && stop["{"]) {
				return
			}
			if t.Is(";") {
				return
			}
			if t.NL && !continuesAfter(prev) && !continuesBefore(t) && !ctrlParen &&
				!(callParen && t.Kind == LBrace) && !p.afterInfixName(t) {
				return
			}
		} else if t.Kind == RParen || t.Kind == RBracket || t.Kind == RBrace || t.Kind == TemplateEnd || t.Is(";") {
			return
		}
		first = false
		wasCtrl := ctrlParen
		ctrlParen = false
		callParen = false
		switch {
		case t.Kind == At && (p.peek(1).Kind == Ident || p.peek(1).Kind == LBracket) && p.peek(1).Start == t.End &&
			!(prev.Kind == Keyword && prev.End == t.Start):
			// annotated expression: @Suppress("X") expr (may continue on the next line)
			p.parseAnnotation()
			first = true
			continue
		case t.Kind == LParen && controlKw[prev.Text] && prev.Kind == Keyword ||
			t.Kind == LParen && prev.Is("catch") && p.i >= 2 && p.toks[p.i-2].Kind == RBrace:
			p.parseControlHeader(prev)
			ctrlParen = true
		case t.Kind == LParen || t.Kind == LBracket:
			// A trailing lambda may start on the next line after f(...), but a
			// parenthesized expression alone does not introduce an argument list.
			callParen = !wasCtrl && t.Kind == LParen && (prev.Kind == Ident || prev.Kind == RParen ||
				prev.Kind == RBracket || prev.Is(">") && prev.End == t.Start)
			p.skipGroup()
		case t.Is("<") && prev.Kind == Ident && prev.End == t.Start && p.typeArgsEnd() > p.i:
			// explicit type arguments of a call, `make<A, B.C> { ... }`: the commas inside do not
			// end a parameter default value or an argument
			p.i = p.typeArgsEnd() + 1
		case t.Kind == TemplateStart:
			p.next()
			for !p.eof() && p.cur().Kind != TemplateEnd && !p.at("}") {
				before := p.i
				p.skipExpr(nil)
				if p.i == before {
					p.next()
				}
			}
			if p.cur().Kind == TemplateEnd {
				p.next()
			}
		case t.Kind == LBrace:
			isBlock := wasCtrl || prev.Is("else") || prev.Is("try") || prev.Is("finally") || prev.Is("do") ||
				prev.Is("->") || prev.Is("when")
			p.parseBlock(!isBlock)
		case t.Is("object") && (p.peek(1).Is(":") || p.peek(1).Kind == LBrace):
			// anonymous object
			d := p.parseClass(modifiers{sigStart: -1, start: t.Start}, p.ctx)
			d.Start = t.Start
			d.src = p.src
			if p.ctx != nil {
				d.Parent = p.ctx
				d.ScopeStart, d.ScopeEnd = d.Start, d.Start // not referable by name
				p.ctx.Locals = append(p.ctx.Locals, d)
			}
		case t.Is("fun") && p.peek(1).Kind == LParen:
			// anonymous function
			d := p.parseFunction(modifiers{sigStart: -1, start: t.Start}, p.ctx)
			d.src = p.src
			if p.ctx != nil {
				d.ScopeStart, d.ScopeEnd = d.Start, d.Start
				p.ctx.Locals = append(p.ctx.Locals, d)
			}
		case t.Is("when") && p.peek(1).Kind == LParen:
			prev = p.next()
			p.parseControlHeader(prev)
			ctrlParen = true
			continue
		case t.Is("else") || t.Is("try") || t.Is("finally") || t.Is("do"):
			p.next()
			ctrlParen = true
		default:
			p.next()
		}
		prev = p.toks[p.i-1]
		if t.Is("else") || t.Is("try") || t.Is("finally") || t.Is("do") {
			prev = t
		}
	}
}

// typeArgsEnd returns the index of the `>` closing the type argument list that starts at the
// current `<` when the tokens up to it can only be type arguments of a call (`f<A, B.C?>(`,
// `f<T> {`, `f<T>::`), or -1.
func (p *parser) typeArgsEnd() int {
	depth := 0
	for k := p.i; k < len(p.toks) && k < p.i+64; k++ {
		t := p.toks[k]
		switch {
		case t.Is("<"):
			depth++
		case t.Is(">"):
			depth--
			if depth == 0 {
				if k+1 >= len(p.toks) {
					return -1
				}
				n := p.toks[k+1]
				if n.NL || n.Start != t.End && n.Kind != LBrace {
					return -1
				}
				if n.Kind == LParen || n.Kind == LBrace || n.Is("::") || n.Is(".") || n.Is("?.") {
					return k
				}
				return -1
			}
		case t.Kind == Ident, t.Is(","), t.Is("."), t.Is("?"), t.Is("*"), t.Is("in"), t.Is("out"),
			t.Kind == LParen, t.Kind == RParen, t.Is("->"), t.Is(":"), t.Is("&"):
		case t.Kind == Keyword && t.Text == "suspend":
		default:
			return -1
		}
	}
	return -1
}

// afterInfixName reports whether the newline before t continues an infix call whose function
// name ends the previous line: `fadeIn() togetherWith⏎ fadeOut()`. Kotlin allows a newline
// after the name of an infix function. Only a name directly after a closed call, index or literal
// is taken as infix (`a to b⏎ c` is two statements).
func (p *parser) afterInfixName(t ptok) bool {
	if p.i < 2 {
		return false
	}
	name, before := p.toks[p.i-1], p.toks[p.i-2]
	if name.Kind != Ident || name.NL || SoftKeywords[name.Text] || Modifiers[name.Text] {
		return false
	}
	switch before.Kind {
	case RParen:
		// `if (c) name⏎ next()`: the name is the body of a control statement
		depth := 0
		for k := p.i - 2; k >= 0; k-- {
			if p.toks[k].Kind == RParen {
				depth++
			} else if p.toks[k].Kind == LParen {
				depth--
				if depth == 0 {
					if k > 0 && controlKw[p.toks[k-1].Text] {
						return false
					}
					break
				}
			}
		}
	case RBracket, StringEnd, IntLit, FloatLit, CharLit:
	default:
		return false
	}
	switch t.Kind {
	case Ident, LParen, IntLit, FloatLit, CharLit, StringStart:
	default:
		return false
	}
	return !SoftKeywords[t.Text] && !Modifiers[t.Text]
}

// parseControlHeader parses the parenthesized header of if/while/for/when/catch.
func (p *parser) parseControlHeader(kw ptok) {
	open := p.next() // (
	headerEnd := p.matchingEnd()
	// scope of variables introduced in a header: until the end of the body
	bodyEnd := p.bodyEndAfter(headerEnd)
	switch {
	case kw.Is("for"):
		p.parseModifiers()
		if p.cur().Kind == LParen {
			p.next()
			for !p.eof() && !p.at(")") {
				if p.isIdent() || p.at("_") {
					nt := p.next()
					d := newDecl(KindLocalVariable, p.src)
					d.Name, d.NameStart, d.NameEnd, d.Start, d.End = unquote(nt.Text), nt.Start, nt.End, nt.Start, nt.End
					d.SigStart, d.SigEnd = nt.Start, nt.End
					if p.accept(":") {
						d.Type = p.parseType()
						d.SigEnd = p.prevEnd()
					}
					p.addLocal(d, headerEnd, bodyEnd)
				} else {
					break
				}
				if !p.accept(",") {
					break
				}
			}
			p.accept(")")
		} else if p.isIdent() || p.at("_") {
			nt := p.next()
			d := newDecl(KindLocalVariable, p.src)
			d.Name, d.NameStart, d.NameEnd, d.Start, d.End = unquote(nt.Text), nt.Start, nt.End, nt.Start, nt.End
			d.SigStart, d.SigEnd = nt.Start, nt.End
			if p.accept(":") {
				d.Type = p.parseType()
				d.SigEnd = p.prevEnd()
			}
			if p.at("in") {
				save := p.i
				p.next()
				s := p.cur().Start
				p.skipExpr(map[string]bool{")": true})
				d.Initializer = "for:" + p.textFrom(s)
				p.i = save
			}
			p.addLocal(d, headerEnd, bodyEnd)
		} else {
			p.errAt(p.cur(), "Expecting a variable name")
		}
		if !p.at("in") {
			p.errAt(p.cur(), "Expecting 'in'")
		}
	case kw.Is("catch"):
		if p.isIdent() {
			nt := p.next()
			d := newDecl(KindLocalVariable, p.src)
			d.Name, d.NameStart, d.NameEnd, d.Start = unquote(nt.Text), nt.Start, nt.End, nt.Start
			d.SigStart = nt.Start
			if p.expect(":", "Expecting ':'") {
				d.Type = p.parseType()
			}
			d.SigEnd, d.End = p.prevEnd(), p.prevEnd()
			d.Initializer = "catch:"
			p.addLocal(d, headerEnd, bodyEnd)
		}
	case kw.Is("when") && (p.at("val")):
		m := p.parseModifiers()
		d := p.parseProperty(m, p.ctx, true)
		p.addLocal(d, headerEnd, bodyEnd)
	}
	for !p.eof() && p.cur().Kind != RParen {
		if p.at("}") {
			return
		}
		before := p.i
		p.skipExpr(map[string]bool{")": true})
		if p.i == before {
			p.next()
		}
	}
	_ = open
	p.accept(")")
}

// bodyEndAfter estimates the end of the body following a header ending at off.
func (p *parser) bodyEndAfter(off int) int {
	j := p.i
	for j < len(p.toks) && p.toks[j].Start < off {
		j++
	}
	if j >= len(p.toks) {
		return len(p.src)
	}
	if p.toks[j].Kind == LBrace {
		depth := 0
		for k := j; k < len(p.toks); k++ {
			switch p.toks[k].Kind {
			case LBrace, LParen, LBracket, TemplateStart:
				depth++
			case RBrace, RParen, RBracket, TemplateEnd:
				depth--
				if depth == 0 {
					return p.toks[k].End
				}
			}
		}
		return len(p.src)
	}
	// single-statement body: until end of line at depth 0
	depth := 0
	for k := j; k < len(p.toks); k++ {
		t := p.toks[k]
		if depth == 0 && k > j && t.NL && !continuesBefore(t) {
			return p.toks[k-1].End
		}
		switch t.Kind {
		case LBrace, LParen, LBracket, TemplateStart:
			depth++
		case RBrace, RParen, RBracket, TemplateEnd:
			depth--
			if depth < 0 {
				return t.Start
			}
		}
	}
	return len(p.src)
}
