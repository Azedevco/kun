package analysis

import (
	"sort"
	"strconv"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Lambda modelling: for every `{ ... }` block the analysis determines the function type the
// lambda is expected to have from the callee's parameter type, which gives the implicit
// receiver (`RowScope.() -> Unit`), the types of `it` / named parameters and, together with
// generic substitution, e.g. `list.forEach { it.length }` with `List<String>`.

// lamSpan is a brace block: code indices and offsets of its `{` and `}`.
type lamSpan struct {
	open, close int
	start, end  int // offset just after `{` and offset of `}`
}

// lambdaSig is the function type a lambda is known to have.
type lambdaSig struct {
	Known   bool   // false: the callee or its parameter type could not be determined
	HasRecv bool   // the function type has a receiver (Recv may still be incompletely known)
	Recv    Type   // implicit receiver
	Params  []Type // parameter types of the function type (nil entries are unknown)
	Ret     Type
}

type fileLam struct {
	spans []lamSpan
	sigs  map[int]lambdaSig
	busy  map[int]bool
}

// declBodies returns the offsets of the `{` / `=` that start declaration bodies.
func declBodies(f *File) map[int]bool {
	bodies := map[int]bool{}
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.BodyStart >= 0 && d.Kind != kotlin.KindLocalVariable && d.Kind != kotlin.KindProperty && !d.Implicit {
			bodies[d.BodyStart] = true
		}
		return true
	})
	return bodies
}

func (r *Resolver) lamOf(f *File) *fileLam {
	if r.lam == nil {
		r.lam = map[*File]*fileLam{}
	}
	if fl := r.lam[f]; fl != nil {
		return fl
	}
	code := f.Code()
	bodies := declBodies(f)
	fl := &fileLam{sigs: map[int]lambdaSig{}, busy: map[int]bool{}}
	var stack []int
	for i, t := range code {
		switch t.Kind {
		case kotlin.LBrace:
			stack = append(stack, i)
		case kotlin.RBrace:
			if n := len(stack); n > 0 {
				o := stack[n-1]
				stack = stack[:n-1]
				if !bodies[code[o].Start] {
					fl.spans = append(fl.spans, lamSpan{open: o, close: i, start: code[o].End, end: t.Start})
				}
			}
		}
	}
	sort.Slice(fl.spans, func(a, b int) bool { return fl.spans[a].open < fl.spans[b].open })
	r.lam[f] = fl
	return fl
}

// enclosingBlocks returns the brace blocks (non-declaration) containing off, innermost first.
func (r *Resolver) enclosingBlocks(f *File, off int) []lamSpan {
	fl := r.lamOf(f)
	var out []lamSpan
	for i := len(fl.spans) - 1; i >= 0; i-- {
		s := fl.spans[i]
		if s.start <= off && off <= s.end {
			out = append(out, s)
		}
	}
	return out
}

func matchFwd(code []kotlin.Token, i int) int {
	depth := 0
	for j := i; j < len(code); j++ {
		switch code[j].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

type siteKind int

const (
	siteBlock   siteKind = iota // plain block / lambda value: no implicit receiver
	siteUnknown                 // a call we cannot analyse
	siteCall                    // lambda argument of a call
)

type callSite struct {
	kind      siteKind
	callee    int // code index of the callee name
	open      int // `(` of the argument list, or -1
	close     int
	trailing  bool
	argIdx    int
	argName   string
	typeArgs  []Type
	hasTyArgs bool
	lam       int // code index of the trailing lambda's `{`, or 0
}

var blockWords = map[string]bool{"catch": true, "finally": true, "when": true, "init": true, "constructor": true,
	"get": true, "set": true, "else": true, "try": true, "do": true}

// calleeBefore resolves the callee for a `)` / `>` preceding the argument list at open-1.
func (r *Resolver) calleeBefore(f *File, cs *callSite, b int) bool {
	code := f.Code()
	switch {
	case code[b].Kind == kotlin.Ident:
		cs.callee = b
		return true
	case code[b].Kind == kotlin.Op && code[b].Text == ">":
		lt := matchAngleBack(code, b)
		if lt > 0 && code[lt-1].Kind == kotlin.Ident {
			cs.callee = lt - 1
			cs.hasTyArgs = true
			cs.typeArgs = r.parseTypeArgs(f, lt, b)
			return true
		}
	}
	return false
}

// parseTypeArgs parses the type arguments between code indices lt (`<`) and gt (`>`).
func (r *Resolver) parseTypeArgs(f *File, lt, gt int) []Type {
	code := f.Code()
	text := f.Doc.Text[code[lt].End:code[gt].Start]
	var out []Type
	depth, last := 0, 0
	for i := 0; i <= len(text); i++ {
		if i == len(text) || text[i] == ',' && depth == 0 {
			out = append(out, ParseType(text[last:i]))
			last = i + 1
			continue
		}
		switch text[i] {
		case '<', '(':
			depth++
		case '>', ')':
			depth--
		}
	}
	return out
}

func (r *Resolver) callSiteOf(f *File, k int) callSite {
	code := f.Code()
	cs := callSite{kind: siteCall, open: -1, close: -1, callee: -1}
	if k == 0 {
		return callSite{kind: siteBlock}
	}
	prev := code[k-1]
	unknown := callSite{kind: siteUnknown}
	switch {
	case prev.Kind == kotlin.Ident:
		cs.callee, cs.trailing = k-1, true
	case prev.Kind == kotlin.RParen:
		open := matchBack(code, k-1)
		if open <= 0 {
			return unknown
		}
		b := code[open-1]
		if b.Kind == kotlin.Keyword || b.Kind == kotlin.Ident && blockWords[b.Text] {
			return callSite{kind: siteBlock}
		}
		cs.open, cs.close, cs.trailing = open, k-1, true
		if !r.calleeBefore(f, &cs, open-1) {
			return unknown
		}
	case prev.Kind == kotlin.Op && prev.Text == ">":
		lt := matchAngleBack(code, k-1)
		if lt <= 0 || code[lt-1].Kind != kotlin.Ident {
			return callSite{kind: siteBlock}
		}
		cs.callee, cs.trailing, cs.hasTyArgs = lt-1, true, true
		cs.typeArgs = r.parseTypeArgs(f, lt, k-1)
	case prev.Kind == kotlin.LParen || prev.Kind == kotlin.Op && prev.Text == ",",
		prev.Kind == kotlin.Op && prev.Text == "=" && k >= 3 && code[k-2].Kind == kotlin.Ident &&
			(code[k-3].Kind == kotlin.LParen || code[k-3].Kind == kotlin.Op && code[k-3].Text == ","):
		if prev.Text == "=" {
			cs.argName = strings.Trim(code[k-2].Text, "`")
		}
		open := enclosingParen(code, k)
		if open <= 0 {
			return unknown
		}
		b := code[open-1]
		if b.Kind == kotlin.Keyword || b.Kind == kotlin.Ident && blockWords[b.Text] {
			return callSite{kind: siteBlock}
		}
		cs.open = open
		cs.close = matchFwd(code, open)
		if cs.close < 0 || !r.calleeBefore(f, &cs, open-1) {
			return unknown
		}
		// positional index: commas at depth 0 between open and k
		depth := 0
		for i := open + 1; i < k; i++ {
			switch code[i].Kind {
			case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
				depth++
			case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
				depth--
			case kotlin.Op:
				if depth == 0 && code[i].Text == "," {
					cs.argIdx++
				}
			}
		}
	default:
		return callSite{kind: siteBlock}
	}
	if cs.callee < 0 || blockWords[code[cs.callee].Text] {
		return callSite{kind: siteBlock}
	}
	if cs.trailing {
		cs.lam = k
	}
	return cs
}

type hdrEntry struct {
	names    []int // code indices of the declared names
	destruct bool
}

// lambdaHeader parses `{ a, (b, c): T, _ ->`; hasArrow is false for lambdas without parameters.
func lambdaHeader(code []kotlin.Token, k int) (entries []hdrEntry, hasArrow bool) {
	j := k + 1
	for j < len(code) {
		t := code[j]
		switch {
		case t.Kind == kotlin.Ident:
			entries = append(entries, hdrEntry{names: []int{j}})
			j++
			if j < len(code) && code[j].Kind == kotlin.Op && code[j].Text == ":" {
				j++
				depth := 0
				for j < len(code) {
					c := code[j]
					if c.Kind == kotlin.LParen || c.Kind == kotlin.LBracket || c.Kind == kotlin.Op && c.Text == "<" {
						depth++
					} else if c.Kind == kotlin.RParen || c.Kind == kotlin.RBracket || c.Kind == kotlin.Op && c.Text == ">" {
						depth--
					} else if depth <= 0 && c.Kind == kotlin.Op && (c.Text == "," || c.Text == "->") {
						break
					} else if c.Kind == kotlin.LBrace || c.Kind == kotlin.RBrace {
						return nil, false
					}
					j++
				}
			}
		case t.Kind == kotlin.LParen:
			e := hdrEntry{destruct: true}
			j++
			for j < len(code) && code[j].Kind != kotlin.RParen {
				if code[j].Kind == kotlin.Ident {
					e.names = append(e.names, j)
				} else if !(code[j].Kind == kotlin.Op && (code[j].Text == "," || code[j].Text == ":")) {
					return nil, false
				}
				j++
			}
			j++
			entries = append(entries, e)
			if j < len(code) && code[j].Kind == kotlin.Op && code[j].Text == ":" {
				j++
				for j < len(code) && !(code[j].Kind == kotlin.Op && (code[j].Text == "," || code[j].Text == "->")) {
					j++
				}
			}
		default:
			return nil, false
		}
		if j >= len(code) {
			return nil, false
		}
		switch {
		case code[j].Kind == kotlin.Op && code[j].Text == ",":
			j++
		case code[j].Kind == kotlin.Op && code[j].Text == "->":
			return entries, true
		default:
			return nil, false
		}
	}
	return nil, false
}

// lambdaSigAt returns the (cached) signature of the lambda whose `{` is code token k.
func (r *Resolver) lambdaSigAt(f *File, k int) lambdaSig {
	fl := r.lamOf(f)
	if s, ok := fl.sigs[k]; ok {
		return s
	}
	if fl.busy[k] || r.depth > maxDepth {
		return lambdaSig{}
	}
	fl.busy[k] = true
	r.depth++
	s := r.computeSig(f, k)
	r.depth--
	delete(fl.busy, k)
	fl.sigs[k] = s
	return s
}

// callCand is a callee candidate with the receiver it would be applied to.
type callCand struct {
	T    Target
	Recv Type // actual receiver (zero if none / unknown)
	// Implicit: Recv is an implicit receiver in scope (`runCatching { }` inside a class), not
	// an explicit `x.` receiver
	Implicit bool
}

func (r *Resolver) calleeCandidates(f *File, cs callSite) ([]callCand, bool) {
	code := f.Code()
	c := cs.callee
	var out []callCand
	if IsQualified(code, c) {
		if code[c-1].Text == "::" {
			return nil, false
		}
		ref, _, ok := r.certainFrom(f, c-2, 0)
		if !ok {
			return nil, false
		}
		recv := ref.Full
		if ref.Static != nil {
			recv = Type{Name: ref.Static.Decl.Name}
		}
		if !recv.Known() || generatedName(recv.Name) {
			return nil, false
		}
		if _, ok := r.classCandidates(recv.Name); !ok {
			return nil, false // receiver class unknown (generated code, missing library): its members are too
		}
		if code[c-1].Text == "?." {
			recv = recv.NonNull()
		}
		if recv.Nullable && code[c-2].Kind == kotlin.Ident &&
			r.hasNullEvidence(f, c-2, strings.Trim(code[c-2].Text, "`"), c) {
			recv = recv.NonNull() // smart-cast by a null check: `if (x != null) x.let { ... }`
		}
		seen := map[*kotlin.Decl]bool{}
		for _, tg := range r.qualifiedTargets(f, c, TypeRef{Name: recv.Name, Static: ref.Static}) {
			out = append(out, callCand{T: tg, Recv: recv})
			seen[tg.Decl] = true
		}
		// extensions overloading a member of the same name (`Grid.items(count)` / `Grid.items(list)`)
		for _, tg := range r.Extensions(f, recv.Name, strings.Trim(code[c].Text, "`")) {
			if !seen[tg.Decl] {
				out = append(out, callCand{T: tg, Recv: recv})
			}
		}
		return out, len(out) > 0
	}
	name := strings.Trim(code[c].Text, "`")
	all, _ := r.implicitThises(f, code[c].Start)
	var thises []Type
	for _, th := range all {
		if _, ok := r.classCandidates(th.Name); ok && th.Known() && !generatedName(th.Name) {
			thises = append(thises, th)
		}
	}
	for _, tg := range r.resolveIdentAt(f, c) {
		out = append(out, callCand{T: tg})
	}
	for _, th := range thises {
		if th.Known() {
			for _, tg := range r.Extensions(f, th.Name, name) {
				out = append(out, callCand{tg, th, true})
			}
		}
	}
	// members and extensions apply to an implicit receiver: pick the first that fits
	for i := range out {
		d := out[i].T.Decl
		if d.Kind != kotlin.KindFunction && d.Kind != kotlin.KindConstructor {
			continue
		}
		var owner *kotlin.Decl
		if d.Receiver == "" && d.Parent != nil && IsClassLike(d.Parent) {
			owner = d.Parent
		}
		if d.Receiver == "" && owner == nil || out[i].Recv.Known() {
			continue
		}
		pat := Type{}
		if d.Receiver != "" {
			pat = r.declReceiver(out[i].T)
		} else {
			pat = Type{Name: owner.Name}
		}
		for _, th := range thises {
			if th.Known() && r.recvCompatible(pat, th) {
				out[i].Recv = th
				out[i].Implicit = true
				break
			}
		}
	}
	return out, len(out) > 0
}

// declReceiver returns the extension receiver type of a function declaration.
func (r *Resolver) declReceiver(t Target) Type {
	return ParseType(t.Decl.Receiver).MarkParams(r.paramNamer(t.Decl))
}

// paramNamer reports names that are type parameters of d or of its enclosing declarations.
func (r *Resolver) paramNamer(d *kotlin.Decl) func(string) bool {
	return func(n string) bool {
		for p := d; p != nil; p = p.Parent {
			if isTypeParam(p, n) {
				return true
			}
		}
		return false
	}
}

// recvCompatible reports whether actual may be passed where pattern is the receiver.
func (r *Resolver) recvCompatible(pattern, actual Type) bool {
	if pattern.Param || pattern.Name == "" || pattern.Name == "Any" {
		return true
	}
	if pattern.Name == actual.Name {
		return true
	}
	_, ok := r.AsSuper(actual, pattern.Name)
	return ok
}

// typeParamSet collects the names of d's own type parameters.
func typeParamSet(d *kotlin.Decl) map[string]bool {
	m := map[string]bool{}
	for _, tp := range d.TypeParams {
		m[tp.Name] = true
	}
	return m
}

func (r *Resolver) computeSig(f *File, k int) lambdaSig {
	code := f.Code()
	cs := r.callSiteOf(f, k)
	switch cs.kind {
	case siteBlock:
		return lambdaSig{Known: true}
	case siteUnknown:
		return lambdaSig{}
	}
	entries, hasHeader := lambdaHeader(code, k)
	arity := len(entries)
	cands, ok := r.calleeCandidates(f, cs)
	if !ok {
		if r.noReceiverLambda(f, cs) {
			return lambdaSig{Known: true}
		}
		return lambdaSig{}
	}
	var sigs []lambdaSig
	for _, cd := range cands {
		d := cd.T.Decl
		if d.Kind == kotlin.KindTypeAlias {
			continue // `kotlin.Comparator`: stands for the interface candidate
		}
		if d.Kind == kotlin.KindInterface {
			// `Runnable { ... }`, `Comparator { a, b -> ... }`: the SAM constructor
			ft, ok := r.samFuncType(cd.T.File, Type{Name: d.Name, Args: cs.typeArgs})
			if !ok || hasHeader && len(ft.Params) != arity || !hasHeader && len(ft.Params) > 1 {
				return lambdaSig{}
			}
			sigs = append(sigs, lambdaSig{Known: true, Params: ft.Params, Ret: ft.Ret})
			continue
		}
		if d.Kind == kotlin.KindFunction && len(d.Params) == 0 && !arityOK(code, cs, d) {
			continue // `Iterable<T>.firstOrNull()`: an overload that takes no arguments cannot take this lambda
		}
		if d.Kind != kotlin.KindFunction && d.Kind != kotlin.KindConstructor || len(d.Params) == 0 {
			return lambdaSig{} // class constructors, invoke operators, ...: not modelled
		}
		var p *kotlin.Decl
		switch {
		case cs.argName != "":
			for _, q := range d.Params {
				if q.Name == cs.argName {
					p = q
				}
			}
		case cs.trailing:
			p = d.Params[len(d.Params)-1]
		case cs.argIdx < len(d.Params):
			p = d.Params[cs.argIdx]
		}
		if p == nil || p.HasModifier("vararg") {
			continue
		}
		if !r.argsCompatible(f, cs, d, p) {
			continue // another overload takes these arguments
		}
		pt := ParseType(p.Type).MarkParams(r.paramNamer(d))
		if pt.Func == nil {
			// a SAM interface (`Runnable`, `View.OnClickListener`, a Kotlin `fun interface`) takes the
			// lambda as its single abstract method; a generic parameter says nothing
			ft, ok := r.samFuncType(cd.T.File, pt)
			if !ok {
				continue
			}
			pt = Type{Func: ft}
		}
		if n := len(pt.Func.Params); hasHeader && n != arity || !hasHeader && n > 1 {
			continue
		}
		bind, _, ok := r.bindCallee(f, cd, &cs, p)
		if !ok {
			continue
		}
		ft := pt.Subst(bind)
		s := lambdaSig{Known: true, Params: ft.Func.Params, Ret: ft.Func.Ret}
		if ft.Func.Recv != nil && !(cd.Implicit && d.Receiver != "" && ft.Func.Recv.String() == cd.Recv.String()) {
			// (a lambda receiver that is the implicit receiver of the call itself, as in
			// `runCatching { }` inside a class, adds nothing to the scope)
			s.HasRecv, s.Recv = true, *ft.Func.Recv
		}
		sigs = append(sigs, s)
	}
	if len(sigs) == 0 {
		return lambdaSig{}
	}
	for _, s := range sigs[1:] {
		if s.HasRecv != sigs[0].HasRecv || s.Recv.String() != sigs[0].Recv.String() || len(s.Params) != len(sigs[0].Params) {
			return lambdaSig{}
		}
		for i := range s.Params {
			if s.Params[i].String() != sigs[0].Params[i].String() {
				sigs[0].Params[i] = Type{}
			}
		}
	}
	return sigs[0]
}

// noReceiverLambda reports whether a lambda passed to the qualified call cs, whose receiver is
// not known, certainly has no implicit receiver: every function of that name that could take
// the lambda declares a plain (receiver-less) function type, SAM interface or generic type for
// the parameter, and the name is not also declared as a property, class, ...
func (r *Resolver) noReceiverLambda(f *File, cs callSite) bool {
	code := f.Code()
	c := cs.callee
	if c < 2 || !IsQualified(code, c) || code[c-1].Text == "::" {
		return false
	}
	name := strings.Trim(code[c].Text, "`")
	if r.idx.nonFuncName(name) {
		return false
	}
	for _, im := range f.AST.Imports {
		if im.Alias == name {
			return false
		}
	}
	local := false
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.Name == name && d.Parent != nil && !IsClassLike(d.Parent) {
			local = true // local declarations are not indexed
		}
		return true
	})
	if local {
		return false
	}
	fits := 0
	for _, tg := range r.idx.funcsOf(name) {
		d := tg.Decl
		if !arityOK(code, cs, d) {
			continue
		}
		var p *kotlin.Decl
		switch {
		case cs.argName != "":
			for _, q := range d.Params {
				if q.Name == cs.argName {
					p = q
				}
			}
		case cs.trailing:
			if len(d.Params) > 0 {
				p = d.Params[len(d.Params)-1]
			}
		case cs.argIdx < len(d.Params):
			p = d.Params[cs.argIdx]
		}
		if p == nil {
			continue
		}
		if p.HasModifier("vararg") {
			return false
		}
		pt := ParseType(p.Type).MarkParams(r.paramNamer(d))
		switch {
		case pt.Func != nil:
			if pt.Func.Recv != nil {
				return false
			}
		case pt.Name == "":
			return false
		case !pt.Param:
			for _, t := range r.idx.typesOf(pt.Name) {
				if t.Decl.Kind == kotlin.KindTypeAlias {
					return false // may stand for a function type with receiver
				}
			}
		}
		fits++
	}
	return fits > 0
}

type argSeg struct{ s, e int }

// argSegments splits the argument list between code indices open `(` and close `)` at top-level commas.
func argSegments(code []kotlin.Token, open, close int) []argSeg {
	var segs []argSeg
	depth, s := 0, open+1
	for i := open + 1; i <= close; i++ {
		switch code[i].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
		}
		if i == close || depth == 0 && code[i].Kind == kotlin.Op && code[i].Text == "," {
			if i > s {
				segs = append(segs, argSeg{s, i - 1})
			}
			s = i + 1
		}
	}
	return segs
}

// arityOK reports whether d can be called with the argument list described by cs.
func arityOK(code []kotlin.Token, cs callSite, d *kotlin.Decl) bool {
	n := 0
	if cs.open >= 0 && cs.close > cs.open {
		n = len(argSegments(code, cs.open, cs.close))
	}
	if cs.trailing && cs.lam > 0 {
		n++
	}
	required := 0
	for _, p := range d.Params {
		if p.HasModifier("vararg") {
			return n >= required
		}
		if p.Initializer == "" {
			required++
		}
	}
	return n >= required && n <= len(d.Params)
}

// argsCompatible reports false when some argument of known type certainly cannot be passed to
// the parameter of fn it lines up with (a `List` where `Int` or `Array<T>` is declared), which
// rules fn out as the callee. It errs on the side of true: numeric literals, nullable
// mismatches, generic, function-typed and unknown parameter types are never rejected.
func (r *Resolver) argsCompatible(f *File, cs callSite, d *kotlin.Decl, lamParam *kotlin.Decl) bool {
	if cs.open < 0 || cs.close < 0 {
		return true
	}
	code := f.Code()
	isP := r.paramNamer(d)
	for idx, sg := range argSegments(code, cs.open, cs.close) {
		var p *kotlin.Decl
		start := sg.s
		if sg.e-sg.s >= 2 && code[sg.s].Kind == kotlin.Ident && code[sg.s+1].Kind == kotlin.Op && code[sg.s+1].Text == "=" {
			for _, q := range d.Params {
				if q.Name == strings.Trim(code[sg.s].Text, "`") {
					p = q
				}
			}
			start = sg.s + 2
		} else if idx < len(d.Params) {
			p = d.Params[idx]
		}
		if p == nil || p == lamParam || p.Type == "" || p.HasModifier("vararg") {
			continue
		}
		pt := ParseType(p.Type).MarkParams(isP)
		if pt.Param {
			// `<T : Bound>`: the argument must fit the bound
			if pt.Qual != "" || len(pt.Args) > 0 {
				continue
			}
			bound := Type{}
			for _, tp := range d.TypeParams {
				if tp.Name == pt.Name {
					bound = ParseType(tp.Type).MarkParams(isP)
				}
			}
			if bound.Param || bound.Star {
				continue
			}
			pt = bound
		}
		if pt.Param || pt.Func != nil || pt.Name == "" || pt.Name == "Any" {
			continue
		}
		ref, st, ok := r.certainFrom(f, sg.e, 1)
		if !ok || st != start || ref.Static != nil || !ref.Full.Known() || numericType[ref.Full.Name] {
			continue
		}
		if ref.Full.Name == pt.Name {
			continue
		}
		pc, ok1 := r.classCandidates(pt.Name)
		ac, ok2 := r.classCandidates(ref.Full.Name)
		if !ok1 || !ok2 || len(pc) == 0 {
			continue
		}
		complete := true
		for _, c := range ac {
			if !r.complete(c, 0, map[*kotlin.Decl]bool{}) {
				complete = false
			}
		}
		if !complete {
			continue
		}
		if _, sub := r.AsSuper(ref.Full, pt.Name); !sub {
			return false
		}
	}
	return true
}

var numericType = map[string]bool{"Int": true, "Long": true, "Short": true, "Byte": true, "Double": true, "Float": true,
	"UInt": true, "ULong": true, "UShort": true, "UByte": true}

// bindArgs binds type parameters from the non-lambda arguments of the call.
func (r *Resolver) bindArgs(f *File, cs callSite, fn Target, lamParam *kotlin.Decl, tps map[string]bool, bind map[string]Type) {
	if cs.open < 0 || cs.close < 0 {
		return
	}
	code := f.Code()
	d := fn.Decl
	isP := r.paramNamer(d)
	segs := argSegments(code, cs.open, cs.close)
	varargSeen, varargBad := map[*kotlin.Decl]string{}, map[*kotlin.Decl]bool{}
	varargArg := map[*kotlin.Decl][2]any{}
	for idx, sg := range segs {
		var p *kotlin.Decl
		start := sg.s
		if sg.e-sg.s >= 2 && code[sg.s].Kind == kotlin.Ident && code[sg.s+1].Kind == kotlin.Op && code[sg.s+1].Text == "=" {
			for _, q := range d.Params {
				if q.Name == strings.Trim(code[sg.s].Text, "`") {
					p = q
				}
			}
			start = sg.s + 2
		} else if idx < len(d.Params) {
			p = d.Params[idx]
		} else if n := len(d.Params); n > 0 && d.Params[n-1].HasModifier("vararg") {
			p = d.Params[n-1] // further positional arguments feed the vararg
		}
		if p == nil || p == lamParam || p.Type == "" {
			continue
		}
		// `vararg elements: T?` (listOfNotNull) binds T to the non-null argument type: unify
		// strips the `?` the pattern already accounts for
		pt := ParseType(p.Type).MarkParams(isP)
		ref, st, ok := r.certainFrom(f, sg.e, 1)
		if !ok || st != start || ref.Static != nil || !ref.Full.Known() {
			if p.HasModifier("vararg") {
				varargBad[p] = true // an argument of unknown type: the element type is unknown
			}
			continue
		}
		if p.HasModifier("vararg") {
			// all vararg elements must agree, otherwise the element type is their (unknown) supertype
			key := ref.Full.NonNull().String()
			if prev, seen := varargSeen[p]; seen && prev != key {
				varargBad[p] = true
				continue
			}
			varargSeen[p] = key
			varargArg[p] = [2]any{pt, ref.Full}
			continue
		}
		r.unify(pt, ref.Full, tps, bind)
	}
	for p, a := range varargArg {
		if !varargBad[p] {
			r.unify(a[0].(Type), a[1].(Type), tps, bind)
		}
	}
}

// ---- implicit receivers ----

type recvEntry struct {
	pos   int
	T     Type
	Known bool
}

// implicitThises lists the implicit receivers in scope at off, innermost first (enclosing
// receiver lambdas, extension-function receivers, classes). complete is false when some
// enclosing lambda has a receiver that cannot be determined.
func (r *Resolver) implicitThises(f *File, off int) (out []Type, complete bool) {
	out, complete, _ = r.implicitThisesLead(f, off)
	return
}

// implicitThisesLead also reports whether the innermost receiver is known (so `this` is determined).
func (r *Resolver) implicitThisesLead(f *File, off int) (out []Type, complete, lead bool) {
	var es []recvEntry
	complete = true
	code := f.Code()
	for _, s := range r.enclosingBlocks(f, off) {
		sig := r.lambdaSigAt(f, s.open)
		if !sig.Known {
			es = append(es, recvEntry{code[s.open].Start, Type{}, false})
			continue
		}
		if sig.HasRecv {
			es = append(es, recvEntry{code[s.open].Start, sig.Recv, sig.Recv.Known()})
		}
	}
	chain := Enclosing(f, off)
	for _, d := range chain {
		pos := d.Start
		if d.BodyStart >= 0 {
			pos = d.BodyStart
		}
		if off < pos {
			continue
		}
		switch {
		case d.Receiver != "" && d.Kind == kotlin.KindFunction:
			t := ParseType(d.Receiver).MarkParams(r.paramNamer(d))
			es = append(es, recvEntry{pos, t, t.Known()})
		case d.Kind == kotlin.KindProperty && d.Receiver != "":
			t := ParseType(d.Receiver).MarkParams(r.paramNamer(d))
			es = append(es, recvEntry{pos, t, t.Known()})
		case IsClassLike(d):
			name := d.Name
			if d.Kind == kotlin.KindEnumEntry && d.Parent != nil {
				name = d.Parent.Name
			}
			t := Type{Name: name}
			for _, tp := range d.TypeParams {
				t.Args = append(t.Args, Type{Name: tp.Name, Param: true})
			}
			es = append(es, recvEntry{pos, t, true})
		}
	}
	sort.SliceStable(es, func(a, b int) bool { return es[a].pos > es[b].pos })
	lead = len(es) > 0 && es[0].Known
	for _, e := range es {
		if !e.Known {
			complete = false
			continue
		}
		out = append(out, e.T)
	}
	return out, complete, lead
}

// lambdaReceivers returns the known implicit receivers of enclosing lambdas at off (innermost first).
// unknown is true when some enclosing lambda may have a receiver we cannot see.
func (r *Resolver) lambdaReceivers(f *File, off int) (recvs []lamRecv, unknown bool) {
	code := f.Code()
	for _, s := range r.enclosingBlocks(f, off) {
		sig := r.lambdaSigAt(f, s.open)
		switch {
		case !sig.Known:
			unknown = true
		case sig.HasRecv && sig.Recv.Known():
			recvs = append(recvs, lamRecv{sig.Recv, code[s.open].Start})
			if !r.receiverComplete(f, sig.Recv) {
				unknown = true
			}
		case sig.HasRecv:
			unknown = true
		}
	}
	return recvs, unknown
}

type lamRecv struct {
	T   Type
	pos int
}

// receiverComplete reports whether every member of the receiver type is visible to the
// analysis: its class and all supertypes are known (resolved the way Members resolves them,
// by scoped lookup, so unrelated same-named classes in other libraries do not matter).
func (r *Resolver) receiverComplete(f *File, t Type) bool {
	if !t.Known() || generatedName(t.Name) {
		return false
	}
	cands := r.scopedClasses(f, t.Name)
	if len(cands) == 0 {
		return false
	}
	for _, c := range cands {
		if !r.completeScoped(c, 0, map[*kotlin.Decl]bool{}) {
			return false
		}
	}
	return true
}

// scopedClasses resolves a simple type name as seen from file from to class declarations,
// dropping `typealias X = X` shorthands that stand for a same-named platform class.
func (r *Resolver) scopedClasses(from *File, name string) []Target {
	key := scopedKey{from, name}
	if v, ok := r.scoped[key]; ok {
		return v
	}
	if r.scoped == nil {
		r.scoped = map[scopedKey][]Target{}
	}
	v := r.scopedClassesUncached(from, name)
	r.scoped[key] = v
	return v
}

// scopedTypeClasses resolves a type as written in a declaration of file from (`Size`,
// `Step.Waiting`, `okhttp3.Request.Builder`) to class declarations. A qualified type is resolved
// segment by segment rather than by its last name, which other classes may share. nil when the
// type cannot be pinned down.
func (r *Resolver) scopedTypeClasses(from *File, typ string) []Target {
	q := qualifiedTypeName(typ)
	if q == "" {
		return nil
	}
	segs := strings.Split(q, ".")
	if len(segs) == 1 {
		return r.scopedClasses(from, q)
	}
	last := segs[len(segs)-1]
	// fully qualified (`pkg.Outer.Inner`)
	var out []Target
	for _, t := range r.idx.typesOf(last) {
		if IsClassLike(t.Decl) && r.QualifiedName(t) == q {
			out = append(out, t)
		}
	}
	if len(out) > 0 {
		return out
	}
	// `Outer.Inner` with Outer as from sees it
	cur := r.scopedClasses(from, segs[0])
	for _, s := range segs[1:] {
		var next []Target
		for _, c := range cur {
			for _, ch := range c.Decl.Children {
				if IsClassLike(ch) && ch.Name == s {
					next = append(next, Target{ch, c.File})
				}
			}
		}
		cur = next
	}
	return cur
}

// qualifiedTypeName strips annotations, `suspend`, type arguments and nullability from a type,
// keeping its (possibly dotted) name; "" for function types.
func qualifiedTypeName(t string) string {
	t = strings.TrimSpace(t)
	for strings.HasPrefix(t, "@") {
		i := strings.IndexByte(t, ' ')
		if i < 0 {
			return ""
		}
		t = strings.TrimSpace(t[i:])
	}
	t = strings.TrimPrefix(t, "suspend ")
	if strings.HasPrefix(t, "(") {
		return ""
	}
	if i := strings.IndexByte(t, '<'); i >= 0 {
		t = t[:i]
	}
	if i := strings.IndexAny(t, "?& ("); i >= 0 {
		t = t[:i] // also a supertype's constructor call: `Base(x)`
	}
	return strings.ReplaceAll(t, "`", "")
}

type scopedKey struct {
	f    *File
	name string
}

func (r *Resolver) scopedClassesUncached(from *File, name string) []Target {
	if from == r.W.builtins {
		// the bundled stubs refer to the standard library's own classes (`List`, `StringBuilder`),
		// whose real declarations, when indexed, replace the partial stubs
		if cc, ok := r.classCandidates(name); ok {
			real := true
			for _, c := range cc {
				real = real && c.File != r.W.builtins
			}
			if real {
				return cc
			}
		}
	}
	var out []Target
	for _, c := range r.LookupType(from, name) {
		if c.Decl.Kind == kotlin.KindTypeAlias {
			continue
		}
		if !IsClassLike(c.Decl) {
			return nil
		}
		out = append(out, c)
	}
	return out
}

func (r *Resolver) completeScoped(t Target, depth int, seen map[*kotlin.Decl]bool) bool {
	if depth > maxDepth {
		return false
	}
	if seen[t.Decl] {
		return true
	}
	seen[t.Decl] = true
	if t.File == r.W.builtins {
		return t.Decl.Name == "Any"
	}
	if t.Decl.Kind == kotlin.KindEnumEntry || t.Decl.HasModifier("annotation") || t.Decl.HasModifier("expect") {
		return false
	}
	for _, s := range t.Decl.Supertypes {
		name := BaseType(s)
		if name == "" {
			return false
		}
		if name == "Any" {
			continue
		}
		cands := r.scopedClasses(t.File, name)
		if len(cands) == 0 {
			return false
		}
		for _, c := range cands {
			if !r.completeScoped(c, depth+1, seen) {
				return false
			}
		}
	}
	return true
}

// lambdaParamType returns the type of lambda parameter d (explicit, or from the lambda's function type).
func (r *Resolver) lambdaParamType(f *File, d *kotlin.Decl) Type {
	if d.Type != "" {
		return ParseType(d.Type)
	}
	code := f.Code()
	var span *lamSpan
	for _, s := range r.enclosingBlocks(f, d.NameEnd) {
		if code[s.close].End == d.ScopeEnd {
			s := s
			span = &s
			break
		}
	}
	if span == nil {
		return Type{}
	}
	sig := r.lambdaSigAt(f, span.open)
	if !sig.Known {
		return Type{}
	}
	entries, hasHeader := lambdaHeader(code, span.open)
	if d.Implicit {
		if !hasHeader && len(sig.Params) == 1 {
			return sig.Params[0]
		}
		return Type{}
	}
	if !hasHeader {
		return Type{}
	}
	nameIdx := f.CodeIndex(d.NameStart)
	for i, e := range entries {
		for n, ni := range e.names {
			if ni != nameIdx || i >= len(sig.Params) {
				continue
			}
			if !e.destruct {
				return sig.Params[i]
			}
			return r.component(sig.Params[i], n)
		}
	}
	return Type{}
}

// LambdaParamTypeString renders the type of a lambda parameter inferred from the callee's
// function type ("" when it is not certain), for hover.
func (r *Resolver) LambdaParamTypeString(t Target) string {
	d := t.Decl
	if d.Kind != kotlin.KindLambdaParam || t.File == nil {
		return ""
	}
	ty := r.lambdaParamType(t.File, d)
	if !ty.Known() || !ty.Fully() {
		return ""
	}
	return ty.String()
}

// component returns the type of the n-th destructured component of t (Map.Entry, Pair, Triple).
func (r *Resolver) component(t Type, n int) Type {
	switch t.Name {
	case "Entry", "MutableEntry":
		if len(t.Args) == 2 && n < 2 {
			return t.Args[n]
		}
	case "Pair":
		if len(t.Args) == 2 && n < 2 {
			return t.Args[n]
		}
	case "Triple":
		if len(t.Args) == 3 && n < 3 {
			return t.Args[n]
		}
	}
	return Type{}
}

// lambdaMemberOf reports the members named name of the receiver type (non-extension members only).
func (r *Resolver) receiverMembers(f *File, t Type, name string) []Target {
	var out []Target
	for _, ct := range r.LookupType(f, t.Name) {
		if !IsClassLike(ct.Decl) {
			continue
		}
		for _, m := range r.Members(ct) {
			if (name == "" || m.Decl.Name == name) && m.Decl.Receiver == "" {
				out = append(out, m)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

// DescribeLambdas describes the lambdas enclosing off (innermost first) and what is known
// about their function types; used for debugging and tests.
func (r *Resolver) DescribeLambdas(f *File, off int) []string {
	var out []string
	code := f.Code()
	for _, s := range r.enclosingBlocks(f, off) {
		sig := r.lambdaSigAt(f, s.open)
		line := f.Doc.Position(code[s.open].Start)
		desc := "unknown"
		if sig.Known {
			desc = "no receiver"
			if sig.HasRecv {
				desc = "receiver " + sig.Recv.String()
			}
			desc += " params("
			for i, p := range sig.Params {
				if i > 0 {
					desc += ", "
				}
				desc += p.String()
			}
			desc += ")"
		}
		out = append(out, strings.TrimSpace(f.Doc.Text[code[s.open].Start:min(len(f.Doc.Text), code[s.open].Start+1)])+" @"+itoa(line.Line+1)+": "+desc)
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }

// bindLambdaRet binds the result type parameter of a trailing lambda's function type from the
// lambda's last expression: `list.map { it.name }` binds R to the type of `it.name`.
func (r *Resolver) bindLambdaRet(f *File, cs callSite, fn Target, tps map[string]bool, bind map[string]Type) {
	d := fn.Decl
	if cs.lam <= 0 || len(d.Params) == 0 {
		return
	}
	pt := ParseType(d.Params[len(d.Params)-1].Type).MarkParams(r.paramNamer(d))
	if pt.Func == nil {
		return
	}
	retName := pt.Func.Ret.Name
	if !pt.Func.Ret.Param || !tps[retName] {
		// the coroutine builders' stubs erase the lambda result to `Any?`
		// (`withContext(ctx, block: suspend CoroutineScope.() -> Any?): T`): it is the function's own type parameter
		pkg := ""
		if fn.File != nil {
			pkg = r.W.PackageOf(fn.File)
		}
		if !strings.HasPrefix(pkg, "kotlinx.coroutines") || pt.Func.Ret.Name != "Any" || !pt.Func.Ret.Nullable || len(d.TypeParams) != 1 {
			return
		}
		retName = d.TypeParams[0].Name
		if rt := ParseType(d.Type).MarkParams(r.paramNamer(d)); !mentionsParam(rt, retName) {
			return
		}
		if pt.Func.Recv != nil && mentionsParam(*pt.Func.Recv, retName) {
			// builder inference (`flow(block: suspend FlowCollector<T>.() -> Unit): Flow<T>`):
			// T comes from the `emit` calls inside, not from the lambda's result
			return
		}
	}
	if _, ok := bind[retName]; ok {
		return
	}
	code := f.Code()
	closeIdx := matchFwd(code, cs.lam)
	if closeIdx < 0 {
		return
	}
	// the body starts after the header's `->`
	bodyOpen := cs.lam
	if _, hasArrow := lambdaHeader(code, cs.lam); hasArrow {
		nest := 0
		for k := cs.lam + 1; k < closeIdx; k++ {
			switch code[k].Kind {
			case kotlin.LParen, kotlin.LBracket:
				nest++
			case kotlin.RParen, kotlin.RBracket:
				nest--
			case kotlin.Op:
				if code[k].Text == ":" && nest == 0 {
					return // typed parameters: the header's end is ambiguous
				}
				if code[k].Text == "->" && nest == 0 {
					bodyOpen = k
				}
			}
			if bodyOpen != cs.lam {
				break
			}
		}
		if bodyOpen == cs.lam {
			return
		}
	}
	for k := bodyOpen + 1; k+1 < closeIdx; k++ {
		if code[k].Kind == kotlin.Keyword && code[k].Text == "return" && code[k+1].Kind == kotlin.At {
			return // labelled returns add to the lambda's result type
		}
	}
	ref, ok := r.certainBlock(f, bodyOpen, closeIdx, 1)
	if !ok || ref.Static != nil || !ref.Full.Known() || ref.Full.Name == "Nothing" {
		return
	}
	v := ref.Full
	if pt.Func.Ret.Param && pt.Func.Ret.Name == retName && pt.Func.Ret.Nullable {
		// `transform: (T) -> R?` (mapNotNull): a lambda result of `User?` binds R to `User`
		v.Nullable = false
	}
	bind[retName] = v
}

// mentionsParam reports whether the type parameter name occurs in t.
func mentionsParam(t Type, name string) bool {
	if t.Param && t.Name == name {
		return true
	}
	for _, a := range t.Args {
		if mentionsParam(a, name) {
			return true
		}
	}
	return false
}
