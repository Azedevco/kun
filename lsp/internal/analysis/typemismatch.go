package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Deeper type-mismatch detection: an argument, initializer, assignment or return value whose
// type is certain (see certainRange) and definitely not assignable to the declared type.
// Everything here is deliberately one-sided: whenever a hierarchy is not fully known, a name is
// ambiguous, a smart cast could be at work or a Kotlin conversion rule might apply, the check
// stays silent.

type tmOrigin int

const (
	tmNone   tmOrigin = iota // unknown, ambiguous or not a plain class
	tmSource                 // a single class-like declaration of the project
	tmLib                    // declared by a library stub (or the bundled stdlib stubs)
)

type tmClass struct {
	origin tmOrigin
	decl   *kotlin.Decl
}

// finalScalars are final classes of kotlin: nothing but themselves is assignable to them.
var finalScalars = map[string]bool{"Int": true, "Long": true, "Short": true, "Byte": true, "Double": true,
	"Float": true, "String": true, "Char": true, "Boolean": true}

var numericScalars = map[string]bool{"Int": true, "Long": true, "Short": true, "Byte": true, "Double": true, "Float": true}

// scalarSupers are all supertypes of the scalar classes (besides Any).
var scalarSupers = map[string][]string{
	"Int": {"Number", "Comparable", "Serializable"}, "Long": {"Number", "Comparable", "Serializable"},
	"Short": {"Number", "Comparable", "Serializable"}, "Byte": {"Number", "Comparable", "Serializable"},
	"Double": {"Number", "Comparable", "Serializable"}, "Float": {"Number", "Comparable", "Serializable"},
	"String": {"CharSequence", "Comparable", "Serializable"}, "Char": {"Comparable", "Serializable"},
	"Boolean": {"Comparable", "Serializable"},
}

// tmSkipExpected: expected types that every (or an unmodelled set of) class converts to.
var tmSkipExpected = map[string]bool{"Any": true, "Enum": true, "Comparable": true, "Serializable": true,
	"Cloneable": true, "Annotation": true, "Unit": true, "Nothing": true, "Object": true, "Parcelable": true,
	"Dynamic": true}

var tmSkipActual = map[string]bool{"Any": true, "Nothing": true, "Unit": true, "Object": true, "Dynamic": true}

// tmLeafLibs are library supertypes known to have no supertypes of their own.
var tmLeafLibs = map[string]bool{"Parcelable": true, "Serializable": true, "Comparable": true, "Cloneable": true,
	"Runnable": true}

func tmFuncLike(name string) bool {
	return strings.HasPrefix(name, "Function") || strings.HasPrefix(name, "KFunction") || strings.HasPrefix(name, "SuspendFunction") ||
		strings.HasPrefix(name, "KSuspendFunction") || strings.HasPrefix(name, "KProperty") || name == "KCallable"
}

// classOrigin classifies the simple class name.
func (r *Resolver) classOrigin(name string) tmClass {
	if c, ok := r.tmOrig[name]; ok {
		return c
	}
	c := r.classOriginUncached(name)
	if r.tmOrig == nil {
		r.tmOrig = map[string]tmClass{}
	}
	r.tmOrig[name] = c
	return c
}

func (r *Resolver) classOriginUncached(name string) tmClass {
	ts := r.idx.typesOf(name)
	if len(ts) == 0 {
		return tmClass{}
	}
	r.W.mu.RLock()
	javaName := r.W.javaNames[name]
	r.W.mu.RUnlock()
	if javaName {
		return tmClass{}
	}
	var origin tmOrigin
	var decl *kotlin.Decl
	for _, t := range ts {
		if !IsClassLike(t.Decl) || t.Decl.Kind == kotlin.KindEnumEntry || t.Decl.HasModifier("expect") {
			return tmClass{}
		}
		o := tmSource
		if t.File == r.W.builtins || r.W.IsLibrary(t.File) {
			o = tmLib
		}
		if origin != tmNone && o != origin {
			return tmClass{}
		}
		origin = o
		decl = t.Decl
	}
	if origin == tmSource && len(ts) != 1 {
		return tmClass{}
	}
	return tmClass{origin: origin, decl: decl}
}

// targetOrigin classifies one specific declaration (a type whose name was pinned down).
func (r *Resolver) targetOrigin(t Target, name string) tmClass {
	d := t.Decl
	r.W.mu.RLock()
	javaName := r.W.javaNames[name]
	r.W.mu.RUnlock()
	if javaName || d.Name != name || !IsClassLike(d) || d.Kind == kotlin.KindEnumEntry || d.HasModifier("expect") {
		return tmClass{}
	}
	if t.File == r.W.builtins || r.W.IsLibrary(t.File) {
		return tmClass{origin: tmLib, decl: d}
	}
	return tmClass{origin: tmSource, decl: d}
}

// sourceClosure collects the names of all supertypes of the source class name. complete is
// false when some supertype cannot be resolved; libOpaque is set when a library supertype whose
// own supertypes are unknown is involved (it can never lead to a project class).
func (r *Resolver) sourceClosure(c tmClass, out map[string]bool, depth int) (complete, libOpaque bool) {
	if c.origin != tmSource || depth > maxDepth {
		return false, false
	}
	complete = true
	for _, s := range c.decl.Supertypes {
		st := ParseType(s)
		if st.Name == "" || st.Func != nil {
			return false, false
		}
		if out[st.Name] {
			continue
		}
		out[st.Name] = true
		sc := r.classOrigin(st.Name)
		switch sc.origin {
		case tmSource:
			cm, lo := r.sourceClosure(sc, out, depth+1)
			complete = complete && cm
			libOpaque = libOpaque || lo
		case tmLib:
			if !tmLeafLibs[st.Name] {
				libOpaque = true
			}
		default:
			return false, false
		}
	}
	return complete, libOpaque
}

// classIncompatible reports whether a value of class a (non-null parts) can certainly never be
// assigned to class e. numericPure says whether a numeric a may be a literal-typed expression.
func (r *Resolver) classIncompatible(a, e Type, numericOK bool, pin []Target) bool {
	if a.Name == e.Name || tmSkipActual[a.Name] || tmSkipExpected[e.Name] || tmFuncLike(a.Name) || tmFuncLike(e.Name) {
		return false
	}
	ac, ec := r.classOrigin(a.Name), r.classOrigin(e.Name)
	if len(pin) == 1 {
		ac = r.targetOrigin(pin[0], a.Name)
	} else if r.ambiguousName(a.Name) {
		return false
	}
	if ac.origin == tmNone || ec.origin == tmNone || r.ambiguousName(e.Name) {
		return false
	}
	if finalScalars[e.Name] && ec.origin == tmLib {
		if numericScalars[a.Name] && numericScalars[e.Name] {
			return numericOK && ac.origin == tmLib
		}
		return true
	}
	if finalScalars[a.Name] && ac.origin == tmLib {
		for _, s := range scalarSupers[a.Name] {
			if s == e.Name {
				return false
			}
		}
		return true
	}
	if ac.origin == tmLib {
		return ec.origin == tmSource // a library class never extends a project class
	}
	names := map[string]bool{}
	complete, opaque := r.sourceClosure(ac, names, 0)
	if !complete || names[e.Name] {
		return false
	}
	if ec.origin == tmSource {
		return true
	}
	return !opaque
}

// exprMismatch checks that the expression code[first..last] is assignable to the declared type
// e. It returns the actual type when it is definitely not.
func (r *Resolver) exprMismatch(f *File, first, last int, e Type) (Type, bool) {
	code := f.Code()
	if first < 0 || last >= len(code) || first > last || !e.Known() || e.Param {
		return Type{}, false
	}
	if classifyLiteral(code[first:last+1]) != litNone {
		return Type{}, false // literals: see literalArgChecks / initializerChecks
	}
	ref, ok := r.certainRange(f, first, last, 0)
	if !ok || ref.Static != nil || !ref.Full.Known() {
		return Type{}, false
	}
	a := ref.Full
	nonNullBad := r.classIncompatible(a.NonNull(), e.NonNull(), true, ref.Scoped)
	genericBad := false
	if !nonNullBad && ref.Declared && len(e.Args) > 0 {
		genericBad = r.genericMismatch(a, e)
		nonNullBad = genericBad
	}
	nullBad := !nonNullBad && a.Nullable && !e.Nullable && r.classOrigin(e.Name).origin != tmNone &&
		r.classOrigin(a.Name).origin != tmNone && !tmFuncLike(e.Name) && e.Name != "Nothing"
	if !nonNullBad && !nullBad {
		return Type{}, false
	}
	// guards, only evaluated for a candidate problem: smart casts (`is`, `as`, `!= null`, ...)
	// of any name used may change the type, lambda receivers we cannot see may supply names,
	// and a receiver typed by an ambiguous simple name makes the member types unreliable
	literal := false
	for i := first; i <= last; i++ {
		switch code[i].Kind {
		case kotlin.Ident:
			if !IsQualified(code, i) && r.inReceiverLambda(f, i) {
				return Type{}, false
			}
			if nonNullBad && r.hasNullEvidence(f, i, strings.Trim(code[i].Text, "`"), i) {
				return Type{}, false
			}
			if rr, _, ok := r.certainFrom(f, i, 0); ok && rr.Static == nil && rr.Full.Known() && r.ambiguousName(rr.Full.Name) {
				return Type{}, false
			}
		case kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit:
			literal = true
		}
	}
	if nonNullBad {
		if literal && !genericBad && !r.classIncompatible(a.NonNull(), e.NonNull(), false, ref.Scoped) {
			return Type{}, false
		}
		return a, true
	}
	if r.nullableRange(f, first, last, 0) {
		return a, true
	}
	return Type{}, false
}

// ambiguousName: several class declarations share the simple name (so a type is not pinned down).
func (r *Resolver) ambiguousName(name string) bool {
	if finalScalars[name] {
		return false
	}
	ts := r.idx.typesOf(name)
	if len(ts) <= 1 {
		return false
	}
	// the bundled stub of a mapped platform class and the platform class itself are one type
	for _, t := range ts {
		if t.File != r.W.builtins {
			switch r.W.PackageOf(t.File) {
			case "kotlin", "kotlin.collections", "kotlin.text", "kotlin.sequences", "kotlin.ranges", "java.util", "java.lang", "java.io":
				continue
			}
			return true
		}
	}
	return false
}

// nullableCertain: the expression is a plain postfix chain whose nullable type is certain and
// not narrowed by any visible null check.
func (r *Resolver) nullableCertain(f *File, first, last int) bool {
	code := f.Code()
	ref, start, ok := r.certainFrom(f, last, 0)
	if !ok || start != first || ref.Static != nil || !ref.Full.Known() || !ref.Full.Nullable {
		return false
	}
	for i := first; i <= last; i++ {
		if code[i].Kind == kotlin.Op && (code[i].Text == "!!" || code[i].Text == "::" || code[i].Text == "?:") {
			return false
		}
	}
	switch code[last].Kind {
	case kotlin.RParen, kotlin.RBrace:
		return true
	case kotlin.Ident:
		name := strings.Trim(code[last].Text, "`")
		if !r.stableNullable(f, last, first) {
			return false
		}
		if st, ok := r.flowNullable(f, first, last); ok {
			return st == sN
		}
		return !r.hasNullEvidence(f, last, name, last)
	}
	return false
}

// scopeNamer reports the type parameters visible at offset off.
func (r *Resolver) scopeNamer(f *File, off int, extra *kotlin.Decl) func(string) bool {
	chain := Enclosing(f, off)
	return func(n string) bool {
		for _, d := range chain {
			if isTypeParam(d, n) {
				return true
			}
		}
		for p := extra; p != nil; p = p.Parent {
			if isTypeParam(p, n) {
				return true
			}
		}
		return false
	}
}

func tmProblem(code string, a, e Type, start, end int) CallProblem {
	switch code {
	case "ARGUMENT_TYPE_MISMATCH":
		return CallProblem{Start: start, End: end, Code: code,
			Message: "Argument type mismatch: actual type is '" + a.StringVar() + "', but '" + e.StringVar() + "' was expected."}
	case "ASSIGNMENT_TYPE_MISMATCH":
		return CallProblem{Start: start, End: end, Code: code,
			Message: "Assignment type mismatch: actual type is '" + a.StringVar() + "', but '" + e.StringVar() + "' was expected."}
	case "RETURN_TYPE_MISMATCH":
		return CallProblem{Start: start, End: end, Code: code,
			Message: "Return type mismatch: expected '" + e.StringVar() + "', actual '" + a.StringVar() + "'."}
	}
	return CallProblem{Start: start, End: end, Code: code,
		Message: "Initializer type mismatch: expected '" + e.StringVar() + "', actual '" + a.StringVar() + "'."}
}

// typedArgChecks reports non-literal arguments of a call that certainly do not fit the
// parameter every applicable candidate maps them to.
func (r *Resolver) typedArgChecks(f *File, cands []candidate, results []callResult, args []arg) []CallProblem {
	var out []CallProblem
	for ai, a := range args {
		if a.spread || len(a.tokens) == 0 {
			continue
		}
		var want *Type
		var actual Type
		reject := true
		first := f.CodeIndex(a.tokens[0].Start)
		last := f.CodeIndex(a.tokens[len(a.tokens)-1].Start)
		if first < 0 || last < first {
			continue
		}
		for ci, c := range cands {
			if results[ci].kind != pkOK {
				continue
			}
			p := results[ci].mapping[ai]
			if p == nil || c.java || c.unknown || p.Type == "" || p.HasModifier("vararg") {
				reject = false
				break
			}
			e := ParseType(p.Type).MarkParams(r.paramNamer(p))
			if !e.Known() {
				reject = false
				break
			}
			act, bad := r.exprMismatch(f, first, last, e)
			if !bad {
				reject = false
				break
			}
			if want == nil {
				ee := e
				want = &ee
				actual = act
			} else if want.String() != e.String() {
				reject = false
				break
			}
		}
		if !reject || want == nil {
			continue
		}
		out = append(out, tmProblem("ARGUMENT_TYPE_MISMATCH", actual, *want, a.tokens[0].Start, a.end))
	}
	return out
}

// stmtEndFrom returns the last code index of the expression starting at code index i.
func stmtEndFrom(f *File, i int) int {
	code := f.Code()
	depth := 0
	for k := i; k < len(code); k++ {
		switch code[k].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
			if depth < 0 {
				return k - 1
			}
		}
		if depth != 0 {
			continue
		}
		if code[k].Kind == kotlin.Op && code[k].Text == ";" {
			return k - 1
		}
		if k+1 >= len(code) {
			return k
		}
		if strings.Contains(f.Doc.Text[code[k].End:code[k+1].Start], "\n") && !continues(code[k], code[k+1]) {
			return k
		}
	}
	return len(code) - 1
}

// bodyRange returns the code range of a declaration's initializer or expression body.
func bodyRange(f *File, d *kotlin.Decl) (int, int, bool) {
	code := f.Code()
	if d.BodyStart < 0 || d.BodyEnd <= d.BodyStart {
		return 0, 0, false
	}
	a, b := f.CodeIndex(d.BodyStart), f.CodeIndex(d.BodyEnd-1)
	if a < 0 || b < a || code[a].Start != d.BodyStart || code[b].End != d.BodyEnd {
		return 0, 0, false
	}
	if code[a].Kind == kotlin.Op && code[a].Text == "=" {
		a++
	}
	if a > b {
		return 0, 0, false
	}
	return a, b, true
}

// typeMismatchChecks covers typed initializers, expression bodies, returns and assignments.
func (r *Resolver) typeMismatchChecks(f *File) []CallProblem {
	var out []CallProblem
	code := f.Code()
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.Type == "" || d.Initializer == "" || d.Delegated || d.Implicit || strings.HasPrefix(d.Initializer, "for:") ||
			strings.HasPrefix(d.Initializer, "catch:") {
			return true
		}
		var kind string
		switch d.Kind {
		case kotlin.KindProperty, kotlin.KindLocalVariable:
			kind = "INITIALIZER_TYPE_MISMATCH"
		case kotlin.KindFunction:
			if d.Name == "" {
				return true
			}
			kind = "RETURN_TYPE_MISMATCH"
		default:
			return true
		}
		a, b, ok := bodyRange(f, d)
		if !ok {
			return true
		}
		e := ParseType(d.Type).MarkParams(r.scopeNamer(f, d.Start, d))
		if act, bad := r.exprMismatch(f, a, b, e); bad {
			out = append(out, tmProblem(kind, act, e, code[a].Start, code[b].End))
		}
		return true
	})
	for j, t := range code {
		switch {
		case t.Kind == kotlin.Keyword && t.Text == "return":
			if p, ok := r.returnCheck(f, j); ok {
				out = append(out, p)
			}
		case t.Kind == kotlin.Op && t.Text == "=":
			if p, ok := r.assignCheck(f, j); ok {
				out = append(out, p)
			}
		}
	}
	return out
}

func (r *Resolver) returnCheck(f *File, j int) (CallProblem, bool) {
	code := f.Code()
	if j+1 >= len(code) || code[j+1].Kind == kotlin.At || strings.Contains(f.Doc.Text[code[j].End:code[j+1].Start], "\n") {
		return CallProblem{}, false
	}
	chain := Enclosing(f, code[j].Start)
	if len(chain) == 0 {
		return CallProblem{}, false
	}
	fn := chain[len(chain)-1]
	if fn.Kind != kotlin.KindFunction || fn.Name == "" || fn.Type == "" || fn.BodyStart < 0 || fn.Initializer != "" {
		return CallProblem{}, false
	}
	last := stmtEndFrom(f, j+1)
	if last <= j {
		return CallProblem{}, false
	}
	e := ParseType(fn.Type).MarkParams(r.scopeNamer(f, fn.Start, fn))
	act, bad := r.exprMismatch(f, j+1, last, e)
	if !bad {
		return CallProblem{}, false
	}
	return tmProblem("RETURN_TYPE_MISMATCH", act, e, code[j+1].Start, code[last].End), true
}

func (r *Resolver) assignCheck(f *File, j int) (CallProblem, bool) {
	code := f.Code()
	if j < 1 || j+1 >= len(code) || code[j-1].Kind != kotlin.Ident {
		return CallProblem{}, false
	}
	lref, start, ok := r.certainFrom(f, j-1, 0)
	if !ok || lref.Static != nil || !lref.Full.Known() {
		return CallProblem{}, false
	}
	// the target must start a statement (not `val x = ...`, a named argument, a default value)
	if start > 0 {
		prev := code[start-1]
		nl := strings.Contains(f.Doc.Text[prev.End:code[start].Start], "\n")
		switch {
		case prev.Kind == kotlin.LBrace || prev.Kind == kotlin.RBrace || prev.Kind == kotlin.Op && prev.Text == ";":
		case nl && !continues(prev, code[start]):
		default:
			return CallProblem{}, false
		}
	}
	for i := start; i < j; i++ {
		if code[i].Kind == kotlin.Op && (code[i].Text == "?." || code[i].Text == "!!") {
			return CallProblem{}, false
		}
	}
	targets := r.resolveIdentAt(f, j-1)
	if len(targets) == 0 {
		return CallProblem{}, false
	}
	for _, tg := range targets {
		d := tg.Decl
		if !d.IsVar || d.Delegated || d.Type == "" || d.HasModifier("vararg") ||
			d.Kind != kotlin.KindProperty && d.Kind != kotlin.KindLocalVariable {
			return CallProblem{}, false
		}
	}
	last := stmtEndFrom(f, j+1)
	if last <= j {
		return CallProblem{}, false
	}
	e := lref.Full
	e.Nullable = lref.Full.Nullable
	act, bad := r.exprMismatch(f, j+1, last, e)
	if !bad {
		return CallProblem{}, false
	}
	return tmProblem("ASSIGNMENT_TYPE_MISMATCH", act, e, code[j+1].Start, code[last].End), true
}
