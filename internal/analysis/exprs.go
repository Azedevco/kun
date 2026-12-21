package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// General expression typing: certainRange types a whole expression (not just a postfix chain):
// binary and unary operators, `as`, `?:`, `if` / `when` / `try` used as values, and the value
// of a block (the last statement). Every rule returns a type only when it is certain; whatever
// is not understood makes the whole expression unknown.

func tref(t Type) TypeRef { return TypeRef{Name: t.Name, Full: t} }

var (
	tyBool    = Type{Name: "Boolean"}
	tyString  = Type{Name: "String"}
	tyInt     = Type{Name: "Int"}
	tyUnit    = Type{Name: "Unit"}
	tyNothing = Type{Name: "Nothing"}
)

// operator precedences, lowest first
const (
	precOr = iota + 1
	precAnd
	precEq
	precCmp
	precIn
	precElvis
	precInfix
	precRange
	precAdd
	precMul
	precAs
)

type opCand struct {
	i    int
	prec int
}

// certainRange returns the type of the expression spanning code tokens first..last.
func (r *Resolver) certainRange(f *File, first, last, depth int) (TypeRef, bool) {
	code := f.Code()
	if depth > 10 || first < 0 || last >= len(code) || first > last {
		return TypeRef{}, false
	}
	for last > first && code[last].Kind == kotlin.Op && code[last].Text == ";" {
		last--
	}
	t0 := code[first]
	if t0.Kind == kotlin.Keyword {
		switch t0.Text {
		case "if":
			return r.certainIf(f, first, last, depth)
		case "when":
			return r.certainWhen(f, first, last, depth)
		case "try":
			return r.certainTry(f, first, last, depth)
		case "return", "throw", "break", "continue":
			return tref(tyNothing), true
		case "null":
			if first == last {
				return tref(Type{Name: "Nothing", Nullable: true}), true
			}
		}
	}
	ops, ok := r.scanOps(f, first, last)
	if !ok {
		return TypeRef{}, false
	}
	if len(ops) > 0 {
		return r.certainBinary(f, first, last, ops, depth)
	}
	// prefix operators
	if t0.Kind == kotlin.Op && first < last {
		switch t0.Text {
		case "!":
			ref, ok := r.certainRange(f, first+1, last, depth)
			if ok && ref.Static == nil && ref.Full.Known() && !ref.Full.Nullable && ref.Full.Name == "Boolean" {
				return tref(tyBool), true
			}
			return TypeRef{}, false
		case "-", "+":
			ref, ok := r.certainRange(f, first+1, last, depth)
			if ok && ref.Static == nil {
				if t, ok := unaryNumeric(ref.Full); ok {
					return tref(t), true
				}
			}
			return TypeRef{}, false
		}
	}
	ref, start, ok := r.certainFrom(f, last, depth+1)
	if !ok || start != first {
		return TypeRef{}, false
	}
	return ref, true
}

func unaryNumeric(t Type) (Type, bool) {
	if !t.Known() || t.Nullable {
		return Type{}, false
	}
	switch t.Name {
	case "Byte", "Short", "Int":
		return tyInt, true
	case "Long", "Float", "Double":
		return Type{Name: t.Name}, true
	}
	return Type{}, false
}

// endsOperandX is endsOperand extended with postfix operators.
func endsOperandX(t kotlin.Token) bool {
	if endsOperand(t) {
		return true
	}
	return t.Kind == kotlin.Op && (t.Text == "!!" || t.Text == "++" || t.Text == "--")
}

// typeEnd returns the index of the last token of a type written from code index i, or -1.
func typeEnd(code []kotlin.Token, i, last int) int {
	if i > last || code[i].Kind != kotlin.Ident {
		return -1
	}
	for {
		for i+2 <= last && code[i+1].Kind == kotlin.Op && code[i+1].Text == "." && code[i+2].Kind == kotlin.Ident {
			i += 2
		}
		if i+1 <= last && code[i+1].Kind == kotlin.Op && code[i+1].Text == "<" {
			g := genericEnd(code, i+1, last)
			if g < 0 {
				return -1
			}
			i = g
		}
		if i+2 <= last && code[i+1].Kind == kotlin.Op && code[i+1].Text == "." && code[i+2].Kind == kotlin.Ident {
			continue // `Outer<T>.Inner`
		}
		break
	}
	if i+1 <= last && code[i+1].Kind == kotlin.Op && code[i+1].Text == "?" {
		i++
	}
	return i
}

// genericEnd returns the index of the `>` closing the type-argument list opened by the `<` at
// code index lt, provided everything in between looks like types; -1 otherwise.
func genericEnd(code []kotlin.Token, lt, last int) int {
	depth := 0
	for k := lt; k <= last; k++ {
		t := code[k]
		switch {
		case t.Kind == kotlin.Op && t.Text == "<":
			depth++
		case t.Kind == kotlin.Op && t.Text == ">":
			depth--
			if depth == 0 {
				return k
			}
		case t.Kind == kotlin.Ident, t.Kind == kotlin.LParen, t.Kind == kotlin.RParen:
		case t.Kind == kotlin.Keyword && (t.Text == "in" || t.Text == "out"):
		case t.Kind == kotlin.Op && (t.Text == "." || t.Text == "," || t.Text == "?" || t.Text == "*" || t.Text == "->" || t.Text == "&"):
		default:
			return -1
		}
	}
	return -1
}

// scanOps lists the top-level binary operators of the expression first..last. ok is false when
// something that is not an expression operator (an assignment, a callable reference, ...)
// appears at the top level.
func (r *Resolver) scanOps(f *File, first, last int) (ops []opCand, ok bool) {
	code := f.Code()
	depth := 0
	for i := first; i <= last; i++ {
		t := code[i]
		switch t.Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
			continue
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
			continue
		case kotlin.StringStart:
			depth++
			continue
		case kotlin.StringEnd:
			depth--
			continue
		}
		if depth != 0 {
			continue
		}
		switch t.Kind {
		case kotlin.Keyword:
			switch t.Text {
			case "if", "when", "try":
				if i > first {
					return ops, true // the rest belongs to that expression's branches
				}
			case "as", "as?":
				e := typeEnd(code, i+1, last)
				if e < 0 {
					return nil, false
				}
				ops = append(ops, opCand{i, precAs})
				i = e
			case "is", "!is":
				e := typeEnd(code, i+1, last)
				if e < 0 {
					return nil, false
				}
				ops = append(ops, opCand{i, precIn})
				i = e
			case "in", "!in":
				ops = append(ops, opCand{i, precIn})
			case "this", "super", "true", "false", "null":
			case "return", "throw", "break", "continue":
				if i > first {
					return ops, true // `x ?: return y`: the jump takes the rest
				}
			case "object", "fun", "for", "while", "do", "val", "var":
				if i > first {
					return nil, false
				}
			}
		case kotlin.Ident:
			if i > first && endsOperandX(code[i-1]) && i < last {
				ops = append(ops, opCand{i, precInfix})
			}
		case kotlin.Op:
			switch t.Text {
			case "||":
				ops = append(ops, opCand{i, precOr})
			case "&&":
				ops = append(ops, opCand{i, precAnd})
			case "==", "!=", "===", "!==":
				ops = append(ops, opCand{i, precEq})
			case "<":
				if i > first && code[i-1].Kind == kotlin.Ident {
					if g := genericEnd(code, i, last); g > 0 && g < last && (code[g+1].Kind == kotlin.LParen || code[g+1].Kind == kotlin.LBrace ||
						code[g+1].Kind == kotlin.Op && code[g+1].Text == "::") {
						i = g
						continue
					}
				}
				ops = append(ops, opCand{i, precCmp})
			case ">", "<=", ">=":
				ops = append(ops, opCand{i, precCmp})
			case "!in", "!is":
				ops = append(ops, opCand{i, precIn})
			case "?:":
				ops = append(ops, opCand{i, precElvis})
			case "..", "..<":
				ops = append(ops, opCand{i, precRange})
			case "+", "-":
				if i > first && endsOperandX(code[i-1]) {
					ops = append(ops, opCand{i, precAdd})
				}
			case "*", "/", "%":
				ops = append(ops, opCand{i, precMul})
			case ".", "?.", "!!", "++", "--":
			case "!":
			default:
				return nil, false // `=`, `+=`, `::`, `->`, `:`, ...
			}
		}
	}
	return ops, true
}

// pickOp chooses the operator at which the expression splits: the lowest precedence, the last of
// equal left-associative ones and the first of the right-associative `?:`.
func pickOp(ops []opCand) opCand {
	best := ops[0]
	for _, o := range ops[1:] {
		if o.prec < best.prec || o.prec == best.prec && o.prec != precElvis {
			best = o
		}
	}
	return best
}

// certainBinary types first..last, whose top-level binary operators are ops.
func (r *Resolver) certainBinary(f *File, first, last int, ops []opCand, depth int) (TypeRef, bool) {
	code := f.Code()
	best := pickOp(ops)
	i := best.i
	opText := code[i].Text
	switch best.prec {
	case precOr, precAnd, precEq, precCmp, precIn:
		if i == first || i == last {
			return TypeRef{}, false
		}
		return tref(tyBool), true
	case precAs:
		lhs, ok := r.certainRange(f, first, i-1, depth)
		if !ok || lhs.Static != nil {
			return TypeRef{}, false
		}
		e := typeEnd(code, i+1, last)
		if e != last {
			return TypeRef{}, false
		}
		ty := ParseType(f.Doc.Text[code[i+1].Start:code[last].End])
		if ty.Name == "" || ty.Func != nil || ty.Star {
			return TypeRef{}, false
		}
		for _, d := range Enclosing(f, code[i].Start) {
			for p := d; p != nil; p = p.Parent {
				if isTypeParam(p, ty.Name) {
					return TypeRef{}, false
				}
			}
		}
		if opText == "as?" {
			ty.Nullable = true
		}
		return TypeRef{Name: ty.Name, Full: ty, Scoped: r.scopedClasses(f, ty.Name), Declared: ty.Fully()}, true
	}
	lhs, ok := r.certainRange(f, first, i-1, depth)
	if !ok || lhs.Static != nil {
		return TypeRef{}, false
	}
	rhs, ok := r.certainRange(f, i+1, last, depth)
	if !ok || rhs.Static != nil {
		return TypeRef{}, false
	}
	l, rt := lhs.Full, rhs.Full
	switch best.prec {
	case precElvis:
		if lhs.Full.Name == "Nothing" && !lhs.Full.Nullable {
			return rhs, true
		}
		if !l.Known() && !(l.Name == "Nothing") {
			return TypeRef{}, false
		}
		ln := l.NonNull()
		if rt.Name == "Nothing" && !rt.Nullable {
			return withScope(tref(ln), lhs), true
		}
		j, ok := r.joinTypes(ln, rt)
		if !ok {
			return TypeRef{}, false
		}
		return tref(j), true
	case precRange:
		if t, ok := rangeType(opText, l, rt); ok {
			return r.stdRef(t, "kotlin.ranges"), true
		}
		return TypeRef{}, false
	case precInfix:
		switch code[i].Text {
		case "to":
			if l.Known() && rt.Known() && l.Name != "Nothing" && rt.Name != "Nothing" {
				return r.stdRef(Type{Name: "Pair", Args: []Type{l, rt}}, "kotlin"), true
			}
		case "until", "downTo":
			if t, ok := rangeType(code[i].Text, l, rt); ok {
				return r.stdRef(t, "kotlin.ranges"), true
			}
		}
		return TypeRef{}, false
	case precAdd, precMul:
		if t, ok := r.arith(f, opText, l, rt, depth); ok {
			return tref(t), true
		}
	}
	return TypeRef{}, false
}

// stdRef is the reference to a value of the standard library class t (declared in package pkg),
// whose simple name is also used by unrelated classes of other libraries (`IntRange` annotations).
func (r *Resolver) stdRef(t Type, pkg string) TypeRef {
	ref := tref(t)
	var scoped []Target
	for _, c := range r.idx.topLevelOf(pkg, t.Name) {
		if IsClassLike(c.Decl) && c.File != r.W.builtins {
			scoped = append(scoped, c)
		}
	}
	if len(scoped) == 1 {
		ref.Scoped = scoped
	}
	return ref
}

// withScope keeps the scoped declarations of ref when the type is unchanged apart from nullability.
func withScope(t TypeRef, from TypeRef) TypeRef {
	if from.Name == t.Name {
		t.Scoped = from.Scoped
	}
	return t
}

func rangeType(op string, l, r Type) (Type, bool) {
	if !l.Known() || !r.Known() || l.Nullable || r.Nullable {
		return Type{}, false
	}
	switch {
	case l.Name == "Int" && r.Name == "Int":
		if op == "downTo" {
			return Type{Name: "IntProgression"}, true
		}
		return Type{Name: "IntRange"}, true
	case numericInt(l.Name) && numericInt(r.Name) && (l.Name == "Long" || r.Name == "Long"):
		if op == "downTo" {
			return Type{Name: "LongProgression"}, true
		}
		return Type{Name: "LongRange"}, true
	case l.Name == "Char" && r.Name == "Char":
		if op == "downTo" {
			return Type{Name: "CharProgression"}, true
		}
		return Type{Name: "CharRange"}, true
	}
	return Type{}, false
}

func numericInt(n string) bool { return n == "Int" || n == "Long" || n == "Short" || n == "Byte" }

// arith types `l op r` for the arithmetic operators.
func (r *Resolver) arith(f *File, op string, l, rt Type, depth int) (Type, bool) {
	if !l.Known() {
		return Type{}, false
	}
	if op == "+" && l.Name == "String" {
		return tyString, true // String.plus(Any?) (also for a nullable receiver)
	}
	if l.Nullable || !rt.Known() || rt.Nullable {
		return Type{}, false
	}
	primitive := func(n string) bool {
		switch n {
		case "Byte", "Short", "Int", "Long", "Float", "Double":
			return true
		}
		return false
	}
	switch {
	case primitive(l.Name) && primitive(rt.Name):
		switch {
		case l.Name == "Double" || rt.Name == "Double":
			return Type{Name: "Double"}, true
		case l.Name == "Float" || rt.Name == "Float":
			return Type{Name: "Float"}, true
		case l.Name == "Long" || rt.Name == "Long":
			return Type{Name: "Long"}, true
		}
		return tyInt, true
	case l.Name == "Char" && op == "-" && rt.Name == "Char":
		return tyInt, true
	case l.Name == "Char" && (op == "+" || op == "-") && rt.Name == "Int":
		return Type{Name: "Char"}, true
	}
	if primitive(l.Name) || l.Name == "Char" || l.Name == "Boolean" || l.Name == "String" {
		return Type{}, false
	}
	// operator overloads: `plus`, `minus`, `times`, `div`, `rem`
	name := map[string]string{"+": "plus", "-": "minus", "*": "times", "/": "div", "%": "rem"}[op]
	return r.operatorResult(f, l, name, 1, depth)
}

// joinTypes computes the common type of two branch values; ok is false unless one is a subtype
// of the other (or they are equal up to nullability), so no unknown supertype is involved.
func (r *Resolver) joinTypes(a, b Type) (Type, bool) {
	aNothing, bNothing := a.Name == "Nothing" && !a.Nullable, b.Name == "Nothing" && !b.Nullable
	switch {
	case aNothing:
		return b, b.Known() || b.Name == "Nothing"
	case bNothing:
		return a, a.Known() || a.Name == "Nothing"
	case a.Name == "Nothing": // `null`
		b.Nullable = true
		return b, b.Known()
	case b.Name == "Nothing":
		a.Nullable = true
		return a, a.Known()
	}
	if !a.Known() || !b.Known() {
		return Type{}, false
	}
	nullable := a.Nullable || b.Nullable
	an, bn := a.NonNull(), b.NonNull()
	var res Type
	switch {
	case an.String() == bn.String():
		res = an
	case r.subtypeOf(an, bn):
		res = bn
	case r.subtypeOf(bn, an):
		res = an
	default:
		return Type{}, false
	}
	res.Nullable = nullable
	return res, true
}

// subtypeOf reports whether sub is (certainly) a subtype of super, type arguments included.
func (r *Resolver) subtypeOf(sub, super Type) bool {
	if sub.Name == super.Name {
		return sub.String() == super.String()
	}
	v, ok := r.AsSuper(sub, super.Name)
	return ok && v.NonNull().String() == super.NonNull().String()
}

// joinRefs joins branch types, keeping Scoped when all branches agree.
func (r *Resolver) joinRefs(refs []TypeRef) (TypeRef, bool) {
	if len(refs) == 0 {
		return TypeRef{}, false
	}
	out := refs[0]
	out.Static = nil
	for _, ref := range refs[1:] {
		j, ok := r.joinTypes(out.Full, ref.Full)
		if !ok {
			return TypeRef{}, false
		}
		sc := out.Scoped
		if !sameTargets(sc, ref.Scoped) || out.Name != j.Name || ref.Name != j.Name {
			sc = nil
		}
		out = TypeRef{Name: j.Name, Full: j, Scoped: sc}
	}
	if out.Full.Name == "Nothing" && !out.Full.Nullable || !out.Full.Known() {
		return TypeRef{}, false
	}
	return out, true
}

// ---- statements and blocks ----

// stmtRanges splits the tokens strictly between code indices open and close at top-level
// statement boundaries (`;` or a newline not continued by the surrounding syntax).
func stmtRanges(f *File, open, close int) [][2]int {
	code := f.Code()
	var out [][2]int
	s := open + 1
	depth := 0
	for i := open + 1; i < close; i++ {
		switch code[i].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
		}
		if depth != 0 {
			continue
		}
		if code[i].Kind == kotlin.Op && code[i].Text == ";" {
			if i > s {
				out = append(out, [2]int{s, i - 1})
			}
			s = i + 1
			continue
		}
		if i+1 >= close {
			break
		}
		next := code[i+1]
		if !strings.Contains(f.Doc.Text[code[i].End:next.Start], "\n") || continues(code[i], next) {
			continue
		}
		out = append(out, [2]int{s, i})
		s = i + 1
	}
	if s < close {
		out = append(out, [2]int{s, close - 1})
	}
	return out
}

// continues reports whether a statement continues from prev onto the next line starting with next.
func continues(prev, next kotlin.Token) bool {
	if prev.Kind == kotlin.Op {
		switch prev.Text {
		case "!!", "++", "--", "?", ">":
			// may end an expression or type
		default:
			return true
		}
	}
	if prev.Kind == kotlin.Keyword {
		switch prev.Text {
		case "return", "throw", "break", "continue", "this", "super", "true", "false", "null":
		default:
			return true // `else`, `in`, `is`, `as`, ... expect more
		}
	}
	switch next.Kind {
	case kotlin.Op:
		switch next.Text {
		case ".", "?.", "?:", "&&", "||", "->", ",":
			return true
		}
	case kotlin.Keyword:
		switch next.Text {
		case "else", "as", "as?", "in", "is":
			return true
		}
	case kotlin.Ident:
		return next.Text == "catch" || next.Text == "finally"
	}
	return false
}

// certainBlock types the value of the brace block open..close: its last statement.
func (r *Resolver) certainBlock(f *File, open, close, depth int) (TypeRef, bool) {
	code := f.Code()
	stmts := stmtRanges(f, open, close)
	if len(stmts) == 0 {
		return tref(tyUnit), true
	}
	s := stmts[len(stmts)-1]
	t := code[s[0]]
	if t.Kind == kotlin.Keyword {
		switch t.Text {
		case "return", "throw", "break", "continue":
			return tref(tyNothing), true
		}
	}
	return r.certainRange(f, s[0], s[1], depth)
}

// certainBranch types an `if` / `when` branch: a block or a plain expression.
func (r *Resolver) certainBranch(f *File, s, e, depth int) (TypeRef, bool) {
	code := f.Code()
	for e > s && code[e].Kind == kotlin.Op && code[e].Text == ";" {
		e--
	}
	if s > e {
		return TypeRef{}, false
	}
	if code[s].Kind == kotlin.LBrace && matchFwd(code, s) == e {
		return r.certainBlock(f, s, e, depth)
	}
	ref, ok := r.certainRange(f, s, e, depth)
	if ok && ref.Full.Nullable && code[e].Kind == kotlin.Ident {
		// `if (d != null) d else n`: a branch naming a nullable value may be smart cast by the
		// condition; it is nullable only when nothing narrows it
		if _, st, ok2 := r.certainFrom(f, e, depth+1); ok2 && st == s && !r.nullableCertain(f, s, e) {
			return TypeRef{}, false
		}
	}
	return ref, ok
}

// ifBranches returns the code ranges of the two branches of the `if (...) a else b` expression
// first..last.
func ifBranches(f *File, first, last int) ([][2]int, bool) {
	code := f.Code()
	if first+1 >= last || code[first+1].Kind != kotlin.LParen {
		return nil, false
	}
	cp := matchFwd(code, first+1)
	if cp < 0 || cp >= last {
		return nil, false
	}
	pending, elseIdx, nest := 0, -1, 0
loop:
	for i := cp + 1; i <= last; i++ {
		switch code[i].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			nest++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			nest--
		case kotlin.Keyword:
			if nest != 0 {
				continue
			}
			switch code[i].Text {
			case "if":
				pending++
			case "else":
				if pending == 0 {
					elseIdx = i
					break loop
				}
				pending--
			}
		}
	}
	if elseIdx < 0 || elseIdx == cp+1 || elseIdx == last {
		return nil, false
	}
	return [][2]int{{cp + 1, elseIdx - 1}, {elseIdx + 1, last}}, true
}

func (r *Resolver) certainIf(f *File, first, last, depth int) (TypeRef, bool) {
	brs, ok := ifBranches(f, first, last)
	if !ok {
		return TypeRef{}, false
	}
	a, ok := r.certainBranch(f, brs[0][0], brs[0][1], depth)
	if !ok {
		return TypeRef{}, false
	}
	b, ok := r.certainBranch(f, brs[1][0], brs[1][1], depth)
	if !ok {
		return TypeRef{}, false
	}
	return r.joinRefs([]TypeRef{a, b})
}

// whenBranches returns the code ranges of the result expressions of the `when` expression
// first..last (everything after each `->`).
func whenBranches(f *File, first, last int) ([][2]int, bool) {
	code := f.Code()
	i := first + 1
	if i <= last && code[i].Kind == kotlin.LParen {
		i = matchFwd(code, i)
		if i < 0 {
			return nil, false
		}
		i++
	}
	if i >= last || code[i].Kind != kotlin.LBrace || matchFwd(code, i) != last {
		return nil, false
	}
	var out [][2]int
	for _, e := range stmtRanges(f, i, last) {
		arrow, nest := -1, 0
		for k := e[0]; k <= e[1] && arrow < 0; k++ {
			switch code[k].Kind {
			case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
				nest++
			case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
				nest--
			case kotlin.Op:
				if nest == 0 && code[k].Text == "->" {
					arrow = k
				}
			}
		}
		if arrow < 0 || arrow >= e[1] {
			return nil, false
		}
		out = append(out, [2]int{arrow + 1, e[1]})
	}
	return out, true
}

func (r *Resolver) certainWhen(f *File, first, last, depth int) (TypeRef, bool) {
	brs, ok := whenBranches(f, first, last)
	if !ok {
		return TypeRef{}, false
	}
	var refs []TypeRef
	for _, e := range brs {
		ref, ok := r.certainBranch(f, e[0], e[1], depth)
		if !ok {
			return TypeRef{}, false
		}
		if ref.Full.Name == "Nothing" && !ref.Full.Nullable {
			continue
		}
		refs = append(refs, ref)
	}
	return r.joinRefs(refs)
}

// tryBlocks returns the brace blocks (open and close code indices) of the `try` expression
// first..last whose last statement can be its value: the try body and the catch bodies, but not
// `finally`.
func tryBlocks(f *File, first, last int) ([][2]int, bool) {
	code := f.Code()
	i := first + 1
	var out [][2]int
	for i <= last {
		switch {
		case code[i].Kind == kotlin.LBrace:
			e := matchFwd(code, i)
			if e < 0 || e > last {
				return nil, false
			}
			out = append(out, [2]int{i, e})
			i = e + 1
		case code[i].Text == "catch":
			if i+1 > last || code[i+1].Kind != kotlin.LParen {
				return nil, false
			}
			e := matchFwd(code, i+1)
			if e < 0 || e+1 > last || code[e+1].Kind != kotlin.LBrace {
				return nil, false
			}
			i = e + 1
		case code[i].Text == "finally":
			if i+1 > last || code[i+1].Kind != kotlin.LBrace {
				return nil, false
			}
			e := matchFwd(code, i+1)
			if e != last {
				return nil, false
			}
			i = last + 1
		default:
			return nil, false
		}
	}
	return out, true
}

func (r *Resolver) certainTry(f *File, first, last, depth int) (TypeRef, bool) {
	blocks, ok := tryBlocks(f, first, last)
	if !ok {
		return TypeRef{}, false
	}
	var vals []TypeRef
	for _, bl := range blocks {
		ref, ok := r.certainBlock(f, bl[0], bl[1], depth)
		if !ok {
			return TypeRef{}, false
		}
		if ref.Full.Name == "Nothing" && !ref.Full.Nullable {
			continue
		}
		vals = append(vals, ref)
	}
	return r.joinRefs(vals)
}

// ---- operators as function calls ----

// operatorResult is the return type of the operator function name (get, getValue, plus, ...)
// called on a receiver of type recv with nargs arguments: the declared return type of the
// member or extension, with the receiver's type arguments substituted. All applicable
// candidates must agree on it.
func (r *Resolver) operatorResult(f *File, recv Type, name string, nargs int, depth int) (Type, bool) {
	if !recv.Known() || recv.Nullable || generatedName(recv.Name) {
		return Type{}, false
	}
	if _, ok := r.classCandidates(recv.Name); !ok {
		return Type{}, false
	}
	var cands []Target
	for _, tg := range r.MemberLookup(f, TypeRef{Name: recv.Name}, name) {
		d := tg.Decl
		if d.Kind != kotlin.KindFunction || d.Name != name {
			continue
		}
		req := 0
		for _, p := range d.Params {
			if p.Initializer == "" && !p.HasModifier("vararg") {
				req++
			}
		}
		if nargs < req || nargs > len(d.Params) {
			continue
		}
		if d.Receiver != "" {
			switch r.extensionApplies(tg, recv) {
			case applyNo:
				continue
			case applyUnsure:
				return Type{}, false
			}
		}
		cands = append(cands, tg)
	}
	if len(cands) == 0 {
		return Type{}, false
	}
	cands = r.mostSpecificExts(cands, recv)
	var out Type
	for i, tg := range cands {
		full := r.targetFull(f, tg, true, recv, nil, depth+1)
		if !full.Known() {
			return Type{}, false
		}
		if i == 0 {
			out = full
		} else if full.String() != out.String() {
			return Type{}, false
		}
	}
	return out, true
}

// certainIndex types `a[i, ...]` ending at the `]` at code index j: the return type of the
// receiver's `get` operator.
func (r *Resolver) certainIndex(f *File, j, depth int) (TypeRef, int, bool) {
	code := f.Code()
	open := matchBack(code, j)
	if open <= 0 || code[open].Kind != kotlin.LBracket || !endsOperand(code[open-1]) {
		return TypeRef{}, -1, false
	}
	nargs := len(argSegments(code, open, j))
	if nargs == 0 {
		return TypeRef{}, -1, false
	}
	recv, start, ok := r.certainFrom(f, open-1, depth+1)
	if !ok || recv.Static != nil || !recv.Full.Known() {
		return TypeRef{}, -1, false
	}
	t, ok := r.operatorResult(f, recv.Full, "get", nargs, depth)
	if !ok {
		return TypeRef{}, -1, false
	}
	return tref(t), start, true
}

// delegatedType types a property declared `by <delegate>`: the return type of the delegate's
// getValue operator.
func (r *Resolver) delegatedType(t Target, depth int) (Type, bool) {
	d := t.Decl
	if d.Type != "" {
		ty := ParseType(d.Type).MarkParams(r.paramNamer(d))
		return ty, ty.Name != ""
	}
	ref, ok := r.certainBodyRef(t, depth+1)
	if !ok || !ref.Full.Known() {
		return Type{}, false
	}
	return r.operatorResult(t.File, ref.Full, "getValue", 2, depth)
}

type applies int

const (
	applyYes applies = iota
	applyNo
	applyUnsure
)

// extensionApplies checks the type arguments of an extension's receiver pattern against the
// actual receiver (`List<ScriptDiagnostic>.plus` does not apply to a `List<String>`); the class
// match itself has been checked by the caller's lookup.
func (r *Resolver) extensionApplies(tg Target, recv Type) applies {
	pat := r.declReceiver(tg)
	if pat.Param || !pat.Known() {
		return applyYes
	}
	view := recv
	if pat.Name != recv.Name {
		v, ok := r.AsSuper(recv, pat.Name)
		if !ok {
			return applyUnsure
		}
		view = v
	}
	for i, pa := range pat.Args {
		if i >= len(view.Args) || pa.Star || !pa.Fully() {
			continue
		}
		va := view.Args[i]
		if !va.Known() {
			return applyUnsure
		}
		if pa.NonNull().String() == va.NonNull().String() || r.subtypeOf(va.NonNull(), pa.NonNull()) {
			continue
		}
		if r.typeComplete(va) && r.typeComplete(pa) {
			return applyNo
		}
		return applyUnsure
	}
	return applyYes
}

// typeComplete reports whether every class the simple name of t may denote has a complete hierarchy.
func (r *Resolver) typeComplete(t Type) bool {
	cands, ok := r.classCandidates(t.Name)
	if !ok {
		return false
	}
	for _, c := range cands {
		if !r.complete(c, 0, map[*kotlin.Decl]bool{}) {
			return false
		}
	}
	return true
}

// ---- compiler-generated members ----

type synKey struct {
	d    *kotlin.Decl
	name string
}

// syntheticMembers returns the members the compiler generates for data classes (`copy`,
// `componentN`) and enums (`name`, `ordinal`, `compareTo`) that are named name. They are used
// for typing only: member existence checks have their own allowances.
func (r *Resolver) syntheticMembers(recv Type, name string) []Target {
	if !recv.Known() || name == "" {
		return nil
	}
	cands, ok := r.classCandidates(recv.Name)
	if !ok || len(cands) != 1 {
		return nil
	}
	return r.syntheticOf(cands[0], name)
}

// syntheticOf returns the compiler-generated member name of class c (see syntheticMembers).
func (r *Resolver) syntheticOf(c Target, name string) []Target {
	d := c.Decl
	if d.Kind != kotlin.KindClass {
		return nil
	}
	key := synKey{d, name}
	if m, ok := r.synth[key]; ok {
		if m == nil {
			return nil
		}
		return []Target{{m, c.File}}
	}
	if r.synth == nil {
		r.synth = map[synKey]*kotlin.Decl{}
	}
	mk := func(kind kotlin.DeclKind, typ string) *kotlin.Decl {
		return &kotlin.Decl{Name: name, Kind: kind, Type: typ, Implicit: true, BodyStart: -1, BodyEnd: -1, Parent: d}
	}
	var m *kotlin.Decl
	switch {
	case d.HasModifier("data") && name == "copy":
		self := d.Name
		if len(d.TypeParams) > 0 {
			var names []string
			for _, tp := range d.TypeParams {
				names = append(names, tp.Name)
			}
			self += "<" + strings.Join(names, ", ") + ">"
		}
		m = mk(kotlin.KindFunction, self)
		for _, p := range d.Params {
			if p.Kind == kotlin.KindProperty {
				m.Params = append(m.Params, &kotlin.Decl{Name: p.Name, Kind: kotlin.KindParameter, Type: p.Type, Initializer: "_", Parent: m, BodyStart: -1, BodyEnd: -1})
			}
		}
	case d.HasModifier("data") && strings.HasPrefix(name, "component") && len(name) > len("component"):
		n := 0
		for _, ch := range name[len("component"):] {
			if ch < '0' || ch > '9' {
				n = -1
				break
			}
			n = n*10 + int(ch-'0')
		}
		var props []*kotlin.Decl
		for _, p := range d.Params {
			if p.Kind == kotlin.KindProperty {
				props = append(props, p)
			}
		}
		if n >= 1 && n <= len(props) && props[n-1].Type != "" {
			m = mk(kotlin.KindFunction, props[n-1].Type)
		}
	case d.HasModifier("enum") && name == "name":
		m = mk(kotlin.KindProperty, "String")
	case d.HasModifier("enum") && name == "ordinal":
		m = mk(kotlin.KindProperty, "Int")
	}
	r.synth[key] = m
	if m == nil {
		return nil
	}
	return []Target{{m, c.File}}
}

// implicitRecvFor returns the implicit receiver an unqualified extension (`viewModelScope` inside a
// ViewModel) is applied to at off, or the zero Type when it is not certain.
func (r *Resolver) implicitRecvFor(f *File, tg Target, off int) Type {
	pat := r.declReceiver(tg)
	if pat.Name == "" {
		return Type{}
	}
	ths, complete := r.implicitThises(f, off)
	if !complete {
		return Type{}
	}
	for _, th := range ths {
		if th.Known() && r.recvCompatible(pat, th) {
			return th
		}
	}
	return Type{}
}

// scopeMemberExts finds extensions declared inside a class (`fun Modifier.weight()` in RowScope)
// that apply to a receiver of type recv: the declaring class must be an implicit receiver in
// scope at code index j (a lambda `Row { Modifier.weight(1f) }`).
func (r *Resolver) scopeMemberExts(f *File, j int, recv TypeRef, name string) []Target {
	cands := r.idx.memberExtsOf(name)
	if len(cands) == 0 || recv.Name == "" {
		return nil
	}
	if recv.Static != nil && !r.companionIs(*recv.Static, recv.Name) {
		return nil
	}
	ths, _ := r.implicitThises(f, f.Code()[j].Start)
	var out []Target
	for _, c := range cands {
		owner := c.Decl.Parent
		if owner == nil || !IsClassLike(owner) || c.Decl.Kind != kotlin.KindFunction && c.Decl.Kind != kotlin.KindProperty {
			continue
		}
		inScope := false
		for _, th := range ths {
			if !th.Known() {
				continue
			}
			if th.Name == owner.Name {
				inScope = true
			} else if _, ok := r.AsSuper(th, owner.Name); ok {
				inScope = true
			}
		}
		if !inScope {
			continue
		}
		if pat := r.declReceiver(c); !r.recvCompatible(pat, Type{Name: recv.Name}) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// companionIs reports whether the class cls has a companion object that is itself a value of type
// name (`interface Modifier { companion object : Modifier }`), so that the class name used as a
// value is a `name`.
func (r *Resolver) companionIs(cls Target, name string) bool {
	for _, ch := range cls.Decl.Children {
		if ch.Kind != kotlin.KindObject || !ch.HasModifier("companion") {
			continue
		}
		for _, s := range ch.Supertypes {
			if BaseType(s) == name {
				return true
			}
		}
	}
	return false
}

// ---- SAM conversion ----

// samAllow names the abstract method of well-known Java functional interfaces whose stubs also
// list default methods (the stubs do not say which methods are abstract).
var samAllow = map[string]string{
	"Comparator": "compare", "Function": "apply", "BiFunction": "apply", "UnaryOperator": "apply",
	"BinaryOperator": "apply", "Predicate": "test", "BiPredicate": "test", "Consumer": "accept",
	"BiConsumer": "accept", "Supplier": "get", "Callable": "call", "Runnable": "run",
}

// samFuncType returns the function type a lambda converts from when it is passed for a parameter
// of the interface type pt: the signature of the interface's single abstract method. pt is
// resolved from file from (the declaration that has the parameter).
func (r *Resolver) samFuncType(from *File, pt Type) (*FuncType, bool) {
	if !pt.Known() || generatedName(pt.Name) || from == nil {
		return nil, false
	}
	var cands []Target
	for _, c := range r.scopedClasses(from, pt.Name) {
		if pt.Qual != "" {
			q := pt.Qual
			if i := strings.LastIndexByte(q, '.'); i >= 0 {
				q = q[i+1:]
			}
			if c.Decl.Parent == nil || c.Decl.Parent.Name != q {
				continue
			}
		}
		cands = append(cands, c)
	}
	if len(cands) != 1 || cands[0].Decl.Kind != kotlin.KindInterface {
		return nil, false
	}
	c := cands[0]
	if !r.W.IsLibrary(c.File) && !strings.Contains(c.Decl.ClassWord, "fun") {
		return nil, false // only a `fun interface` of the project takes a lambda
	}
	var methods []Target
	for _, m := range r.Members(c) {
		d := m.Decl
		if d.Kind != kotlin.KindFunction || d.Receiver != "" || d.Initializer != "" || d.BodyStart >= 0 || m.File == r.W.builtins {
			continue
		}
		switch d.Name {
		case "equals", "hashCode", "toString":
			continue
		}
		if d.Parent == nil || !IsClassLike(d.Parent) || d.Parent.HasModifier("companion") || d.HasModifier("static") {
			continue
		}
		methods = append(methods, m)
	}
	if len(methods) != 1 {
		name, ok := samAllow[c.Decl.Name]
		if !ok || !r.W.IsLibrary(c.File) {
			return nil, false
		}
		methods = nil
		for _, m := range r.Members(c) {
			if m.Decl.Kind == kotlin.KindFunction && m.Decl.Name == name && m.Decl.Receiver == "" && m.File != r.W.builtins {
				methods = append(methods, m)
			}
		}
		if len(methods) != 1 {
			return nil, false
		}
	}
	m := methods[0]
	d := m.Decl
	if len(d.TypeParams) > 0 || d.Parent == nil {
		return nil, false
	}
	// the interface that declares the method, seen through pt's type arguments
	view := Type{Name: d.Parent.Name}
	if d.Parent != c.Decl {
		v, ok := r.AsSuper(pt, d.Parent.Name)
		if !ok {
			return nil, false
		}
		view = v
	} else {
		view = pt
	}
	bind := map[string]Type{}
	for i, tp := range d.Parent.TypeParams {
		if i < len(view.Args) && !view.Args[i].Star {
			bind[tp.Name] = view.Args[i]
		}
	}
	isP := r.paramNamer(d)
	ft := &FuncType{}
	for _, p := range d.Params {
		if p.Type == "" || p.HasModifier("vararg") {
			return nil, false
		}
		ft.Params = append(ft.Params, ParseType(p.Type).MarkParams(isP).Subst(bind))
	}
	ft.Ret = Type{Name: "Unit"}
	if d.Type != "" {
		ft.Ret = ParseType(d.Type).MarkParams(isP).Subst(bind)
	}
	return ft, true
}

// labelledThis types `this@Label` when Label names an enclosing class.
func (r *Resolver) labelledThis(f *File, off int, label string) (TypeRef, bool) {
	for _, d := range Enclosing(f, off) {
		if IsClassLike(d) && d.Kind != kotlin.KindEnumEntry && d.Name == label {
			t := Type{Name: d.Name}
			for _, tp := range d.TypeParams {
				t.Args = append(t.Args, Type{Name: tp.Name, Param: true})
			}
			return TypeRef{Name: d.Name, Full: t, Scoped: []Target{{d, f}}}, true
		}
	}
	return TypeRef{}, false
}

// superType types `super` inside a class with a single supertype (or none: Any): the members
// `super.x` may name are those of that supertype.
func (r *Resolver) superType(f *File, off int) (TypeRef, bool) {
	var cls *kotlin.Decl
	for _, d := range Enclosing(f, off) {
		if IsClassLike(d) && d.Kind != kotlin.KindEnumEntry {
			cls = d
		}
	}
	if cls == nil || cls.Kind == kotlin.KindObject && cls.Name == "" {
		return TypeRef{}, false // anonymous objects: several supertypes
	}
	name := "Any"
	switch len(cls.Supertypes) {
	case 0:
	case 1:
		t := ParseType(cls.Supertypes[0])
		if !t.Known() {
			return TypeRef{}, false
		}
		name = t.Name
	default:
		return TypeRef{}, false
	}
	return TypeRef{Name: name, Full: Type{Name: name}}, true
}

// SyntheticMembersOf lists the compiler-generated members of class c that are not declared in
// source: a data class's `copy` and `componentN` functions.
func (r *Resolver) SyntheticMembersOf(c Target) []Target {
	if !c.Decl.HasModifier("data") {
		return nil
	}
	out := r.syntheticOf(c, "copy")
	n := 0
	for _, p := range c.Decl.Params {
		if p.Kind == kotlin.KindProperty {
			n++
			out = append(out, r.syntheticOf(c, "component"+itoa(n))...)
		}
	}
	return out
}
