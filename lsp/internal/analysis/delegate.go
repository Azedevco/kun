package analysis

import (
	"sort"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Delegated-property checks (DELEGATE_SPECIAL_FUNCTION_MISSING): `val x by expr` needs an operator
// getValue (and `var x by expr` also setValue) on the delegate's type, as a member or as an
// extension visible from the file. Reported only when the delegate's type is certain and every
// part of the lookup is understood.

// DelegateProblem is a delegated property whose delegate lacks an operator function.
type DelegateProblem struct {
	Start, End int    // the delegate expression
	Code       string // DELEGATE_SPECIAL_FUNCTION_MISSING
	Message    string
	Func       string   // getValue or setValue
	Imports    []string // qualified names of extensions that would fix it once imported
}

// delegateOpaque are delegate types whose operators live in the standard library in ways the
// index may not model (Lazy.getValue, Map.getValue, KProperty delegates, ...).
var delegateOpaque = map[string]bool{"Lazy": true, "Map": true, "MutableMap": true, "KProperty": true, "KProperty0": true,
	"KProperty1": true, "KProperty2": true, "KMutableProperty": true, "KMutableProperty0": true, "KMutableProperty1": true,
	"ReadOnlyProperty": true, "ReadWriteProperty": true, "PropertyDelegateProvider": true, "ObservableProperty": true,
	"Function": true, "Any": false}

// DelegateChecks reports delegated properties of f whose delegate has no getValue/setValue.
func (r *Resolver) DelegateChecks(f *File) []DelegateProblem {
	if len(f.AST.Errors) > 0 || f.AST.Script || r.W.IsLibrary(f) || r.W.IsBuiltin(f) || !r.ImportsResolved(f) {
		return nil
	}
	var out []DelegateProblem
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if !d.Delegated || (d.Kind != kotlin.KindProperty && d.Kind != kotlin.KindLocalVariable) || d.BodyStart < 0 || d.BodyEnd <= d.BodyStart {
			return true
		}
		out = append(out, r.delegateProblems(f, d)...)
		return true
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func (r *Resolver) delegateProblems(f *File, d *kotlin.Decl) []DelegateProblem {
	tg := Target{Decl: d, File: f}
	ref, ok := r.certainBodyRef(tg, 0)
	if !ok || !ref.Full.Known() || ref.Static != nil {
		return nil
	}
	recv := ref.Full
	if recv.Nullable || recv.Param || recv.Func != nil || generatedName(recv.Name) || recv.Name == "Nothing" {
		return nil
	}
	if j := f.CodeIndex(d.BodyStart); j >= 0 && r.inReceiverLambda(f, j) {
		return nil
	}
	cands, ok := r.classCandidates(recv.Name)
	if !ok {
		return nil
	}
	for _, c := range cands {
		if !r.complete(c, 0, map[*kotlin.Decl]bool{}) {
			return nil
		}
	}
	closure := r.typeClosure(f, recv.Name)
	for n := range closure {
		if delegateOpaque[n] {
			return nil
		}
	}
	// a member or visible extension provideDelegate changes what the delegate is
	if r.delegateHas(f, cands, closure, "provideDelegate", false) != delegateMissing {
		return nil
	}
	want := []string{"getValue"}
	if d.IsVar {
		want = append(want, "setValue")
	}
	var out []DelegateProblem
	for _, fn := range want {
		if len(r.idx.memberExtsOf(fn)) > 0 {
			return nil // depends on implicit receivers we do not model
		}
		var imports []string
		switch r.delegateHas(f, cands, closure, fn, true) {
		case delegateFound, delegateUnsure:
			continue
		}
		seen := map[string]bool{}
		for _, t := range r.idx.extsOf(fn) {
			if r.extensionVisible(f, t) || !r.extReceiverMatches(t, closure) || r.extensionApplies(t, recv) == applyNo {
				continue
			}
			if qn := r.QualifiedName(t); qn != "" && strings.Contains(qn, ".") && !seen[qn] {
				seen[qn] = true
				imports = append(imports, qn)
			}
		}
		sort.Strings(imports)
		sig := "getValue(Nothing?, KProperty<*>)"
		if fn == "setValue" {
			sig = "setValue(Nothing?, KProperty<*>, T)"
		}
		msg := "Property delegate must have a '" + sig + "' method."
		switch len(imports) {
		case 0:
			msg = "Type '" + recv.String() + "' has no method '" + sig + "' and thus it cannot serve as a delegate."
		case 1:
			msg += " Import '" + imports[0] + "'?"
		default:
			msg += " Import one of: '" + strings.Join(imports, "', '") + "'?"
		}
		out = append(out, DelegateProblem{Start: d.BodyStart, End: d.BodyEnd, Code: "DELEGATE_SPECIAL_FUNCTION_MISSING",
			Message: msg, Func: fn, Imports: imports})
	}
	return out
}

type delegateResult int

const (
	delegateMissing delegateResult = iota
	delegateFound
	delegateUnsure
)

func (r *Resolver) extReceiverMatches(t Target, closure map[string]bool) bool {
	recv := BaseType(t.Decl.Receiver)
	return recv == "" || closure[recv] || recv == "Any" || isTypeParam(t.Decl, recv)
}

// delegateHas looks for an operator fn as a member of the delegate classes or as an extension
// visible from f whose receiver is a supertype of the delegate type.
func (r *Resolver) delegateHas(f *File, cands []Target, closure map[string]bool, fn string, _ bool) delegateResult {
	for _, c := range cands {
		for _, m := range r.Members(c) {
			if m.Decl.Name == fn && m.Decl.Kind == kotlin.KindFunction && m.Decl.Receiver == "" {
				return delegateFound
			}
		}
	}
	for _, t := range r.idx.extsOf(fn) {
		if t.Decl.Kind != kotlin.KindFunction || !r.extensionVisible(f, t) {
			continue
		}
		recv := BaseType(t.Decl.Receiver)
		if r.extReceiverMatches(t, closure) {
			return delegateFound
		}
		if _, ok := r.classCandidates(recv); !ok {
			return delegateUnsure // receiver type we do not know: might be a supertype
		}
	}
	return delegateMissing
}
