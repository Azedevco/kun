package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Non-function values used as functions: `onBack()` where `onBack: Unit`, and lambda literals
// passed to parameters whose declared type is certainly not a function type (or a SAM).
// Everything is one-sided: unknown, generic, aliased, nullable or library classes other than
// the scalars and Unit keep the checks silent.

// nonFunctionClass reports whether the declared type e (declared in scope) is certainly a plain
// class that is neither a function type, a SAM-convertible interface nor a type parameter.
func (r *Resolver) nonFunctionClass(f *File, e Type, scope *kotlin.Decl) bool {
	if f == nil || !e.Known() || e.Qual != "" || len(e.Args) > 0 || typeParamInChain(scope, e.Name) || tmFuncLike(e.Name) {
		return false
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" {
			return false
		}
	}
	c := r.classOrigin(e.Name)
	switch {
	case e.Name == "Unit" || finalScalars[e.Name]:
		return c.origin == tmLib
	case c.origin == tmSource && c.decl != nil:
		return (c.decl.Kind == kotlin.KindClass || c.decl.Kind == kotlin.KindObject) && !c.decl.HasModifier("expect") &&
			!r.ambiguousName(e.Name) && len(r.idx.typesOf(e.Name)) == 1
	}
	return false
}

// hasInvokeExtension: an extension `invoke` that could apply to the class name exists.
func (r *Resolver) hasInvokeExtension(name string, cis ...*callIndex) bool {
	for _, ci := range cis {
		if ci == nil {
			continue
		}
		for _, t := range ci.funs["invoke"] {
			d := t.Decl
			if d.Receiver == "" {
				continue
			}
			rb := BaseType(d.Receiver)
			if rb == name || rb == "Any" || typeParamInChain(d, rb) {
				return true
			}
		}
	}
	return false
}

// invokeNonFunction reports `name(...)` (code token j) when name is a parameter, local or property
// with a certain non-function declared type that has no invoke.
func (r *Resolver) invokeNonFunction(f *File, j int, wsCI, libCI *callIndex) (CallProblem, bool) {
	code := f.Code()
	t := code[j]
	if j > 0 {
		prev := code[j-1]
		switch {
		case prev.Kind == kotlin.At, prev.Kind == kotlin.Ident, prev.Kind == kotlin.Op && prev.Text != "=" && prev.Text != "," &&
			prev.Text != "&&" && prev.Text != "||" && prev.Text != "!" && prev.Text != "->":
			return CallProblem{}, false
		case prev.Kind == kotlin.Keyword && prev.Text != "return" && prev.Text != "else" && prev.Text != "throw":
			return CallProblem{}, false
		}
	}
	name := strings.Trim(t.Text, "`")
	ts := r.Lookup(f, t.Start, name)
	if len(ts) != 1 {
		return CallProblem{}, false
	}
	d := ts[0].Decl
	switch d.Kind {
	case kotlin.KindParameter, kotlin.KindLocalVariable, kotlin.KindLambdaParam:
	case kotlin.KindProperty:
		if r.inReceiverLambda(f, j) {
			return CallProblem{}, false
		}
	default:
		return CallProblem{}, false
	}
	if d.Type == "" || d.Delegated || d.HasModifier("vararg") || ts[0].File != f && d.Kind != kotlin.KindProperty {
		return CallProblem{}, false
	}
	e := ParseType(d.Type)
	if e.Nullable || !r.nonFunctionClass(ts[0].File, e, d) {
		return CallProblem{}, false
	}
	// a function of that name or any invoke operator could make the call valid
	for _, ci := range []*callIndex{wsCI, libCI} {
		if ci != nil && (len(ci.funs[name]) > 0 || len(ci.classes[name]) > 0) {
			return CallProblem{}, false
		}
	}
	for _, en := range Enclosing(f, t.Start) {
		for _, c := range en.Children {
			if c.Name == name && c.Kind == kotlin.KindFunction {
				return CallProblem{}, false
			}
		}
		for _, l := range en.Locals {
			if l.Name == name && l.Kind == kotlin.KindFunction {
				return CallProblem{}, false
			}
		}
	}
	if r.hasInvokeExtension(e.Name, wsCI, libCI) {
		return CallProblem{}, false
	}
	if c := r.classOrigin(e.Name); c.origin == tmSource {
		if !r.complete(Target{c.decl, ts[0].File}, 0, map[*kotlin.Decl]bool{}) {
			return CallProblem{}, false
		}
		for _, m := range r.Members(Target{c.decl, ts[0].File}) {
			if m.Decl.Name == "invoke" {
				return CallProblem{}, false
			}
		}
	}
	return CallProblem{Start: t.Start, End: t.End, Code: "FUNCTION_EXPECTED",
		Message: "Expression '" + name + "' of type '" + e.String() + "' cannot be invoked as a function. Function 'invoke()' is not found"}, true
}

// lambdaArgChecks reports lambda literals passed to parameters of a certain non-function type.
func (r *Resolver) lambdaArgChecks(f *File, cands []candidate, results []callResult, args []arg, lambda *arg) []CallProblem {
	all := append([]arg{}, args...)
	if lambda != nil {
		all = append(all, *lambda)
	}
	code := f.Code()
	var out []CallProblem
	for ai, a := range all {
		if a.spread || len(a.tokens) < 2 || a.tokens[0].Kind != kotlin.LBrace {
			continue
		}
		k := f.CodeIndex(a.tokens[0].Start)
		if k < 0 || matchBraceFwd(code, k) != f.CodeIndex(a.tokens[len(a.tokens)-1].Start) {
			continue
		}
		if _, arrow := lambdaHeader(code, k); arrow {
			continue
		}
		var want *Type
		reject := true
		for ci, c := range cands {
			if results[ci].kind != pkOK {
				continue
			}
			p := results[ci].mapping[ai]
			if p == nil || c.java || c.unknown || p.Type == "" || p.HasModifier("vararg") {
				reject = false
				break
			}
			e := ParseType(p.Type)
			if !r.nonFunctionClass(c.file, e.NonNull(), p) {
				reject = false
				break
			}
			if want == nil {
				ee := e
				want = &ee
			} else if want.String() != e.String() {
				reject = false
				break
			}
		}
		if !reject || want == nil {
			continue
		}
		out = append(out, CallProblem{Start: a.tokens[0].Start, End: a.end, Code: "ARGUMENT_TYPE_MISMATCH",
			Message: "Argument type mismatch: actual type is '() -> Unit', but '" + want.String() + "' was expected."})
	}
	return out
}
