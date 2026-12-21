package analysis

import (
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// bindCallee computes the type-parameter bindings of calling cd (with the call's arguments
// described by cs, which may be nil): the receiver (explicit or implicit) binds the type
// parameters of an extension's receiver type or of the owning generic class, explicit type
// arguments bind the function's own parameters, and plain arguments bind the rest.
// skip is the lambda parameter that is being inferred (not used for binding).
func (r *Resolver) bindCallee(f *File, cd callCand, cs *callSite, skip *kotlin.Decl) (bind map[string]Type, tps map[string]bool, ok bool) {
	d := cd.T.Decl
	tps = typeParamSet(d)
	for pp := d.Parent; pp != nil; pp = pp.Parent {
		for n := range typeParamSet(pp) {
			tps[n] = true
		}
	}
	bind = map[string]Type{}
	if cs != nil && cs.hasTyArgs {
		for i, tp := range d.TypeParams {
			if i < len(cs.typeArgs) && cs.typeArgs[i].Name != "" {
				bind[tp.Name] = cs.typeArgs[i]
			}
		}
	}
	if cd.Recv.Name != "" {
		switch {
		case d.Receiver != "":
			pat := r.declReceiver(cd.T)
			if !r.recvCompatible(pat, cd.Recv) || pat.Name == "Any" && !r.isKotlinAny(cd.T.File) {
				return nil, nil, false
			}
			r.unify(pat, cd.Recv, tps, bind)
		case d.Parent != nil && IsClassLike(d.Parent) && len(d.Parent.TypeParams) > 0:
			owner := Type{Name: d.Parent.Name}
			for _, tp := range d.Parent.TypeParams {
				owner.Args = append(owner.Args, Type{Name: tp.Name, Param: true})
			}
			if !r.recvCompatible(owner, cd.Recv) {
				return nil, nil, false
			}
			r.unify(owner, cd.Recv, tps, bind)
		}
	} else if d.Receiver != "" && d.Parent == nil {
		return nil, nil, false // extension without a matching receiver in scope
	}
	if cs != nil {
		r.bindArgs(f, *cs, cd.T, skip, tps, bind)
		if skip == nil {
			r.bindLambdaRet(f, *cs, cd.T, tps, bind)
		}
	}
	return bind, tps, true
}

// targetFull computes the full type of a name's declaration used (as a value or called) on
// receiver recv (zero if unqualified), best effort: the zero Type means unknown.
func (r *Resolver) targetFull(f *File, tg Target, call bool, recv Type, cs *callSite, depth int) Type {
	d := tg.Decl
	switch {
	case d.Kind == kotlin.KindEnumEntry:
		if d.Parent != nil && !call {
			return Type{Name: d.Parent.Name}
		}
		return Type{}
	case IsClassLike(d):
		t := Type{Name: d.Name}
		if call && cs != nil && cs.hasTyArgs {
			t.Args = cs.typeArgs
		}
		return t
	case d.Kind == kotlin.KindTypeAlias || d.HasModifier("vararg"):
		return Type{}
	case d.Delegated && d.Type == "":
		if dt, ok := r.delegatedType(tg, depth); ok {
			return dt
		}
		return Type{}
	case d.Kind == kotlin.KindLambdaParam:
		return r.lambdaParamType(tg.File, d)
	case d.Kind == kotlin.KindConstructor:
		if d.Parent != nil {
			return Type{Name: d.Parent.Name}
		}
		return Type{}
	}
	if fv, ok := fieldView(f, tg); ok {
		tg, d = fv, fv.Decl
	}
	var base Type
	switch {
	case d.Type != "":
		base = ParseType(d.Type).MarkParams(r.paramNamer(d)).WithOrigin(tg.File)
	case d.Kind == kotlin.KindFunction && d.Initializer == "" && d.BodyStart >= 0:
		base = Type{Name: "Unit"}
	default:
		ref, ok := r.certainBodyRef(tg, depth)
		if !ok {
			return Type{}
		}
		base = ref.Full
	}
	if base.Name == "" && base.Func == nil {
		return Type{}
	}
	if d.Kind != kotlin.KindFunction && d.Kind != kotlin.KindProperty {
		return base
	}
	bind, _, ok := r.bindCallee(f, callCand{T: tg, Recv: recv}, cs, nil)
	if !ok {
		return Type{}
	}
	return base.Subst(bind)
}

// fieldView returns the explicit backing field of the property tg (Kotlin 2.3 `field =
// MutableStateFlow(0)`) when the use site f can see it: there the property has the field's type.
// The field is private to the declaring class; any use in the declaring file is accepted, which
// at worst gives a use outside the class the more specific type (fewer diagnostics, never more).
func fieldView(f *File, tg Target) (Target, bool) {
	d := tg.Decl
	if d.Field == nil || f == nil || f != tg.File || d.Kind != kotlin.KindProperty {
		return tg, false
	}
	return Target{d.Field, tg.File}, true
}

// isKotlinAny reports whether the name `Any` as written in file f denotes kotlin.Any (and not,
// say, `com.google.protobuf.Any` that a protobuf extension is declared on).
func (r *Resolver) isKotlinAny(f *File) bool {
	for _, c := range r.LookupType(f, "Any") {
		if c.File == r.W.builtins || r.W.PackageOf(c.File) == "kotlin" {
			return true
		}
	}
	return false
}

// declaredFull reports whether the type of the declaration tg (a variable read, or a function
// called) is written out in a declaration of the project, with no type parameter in it: such a
// type is exactly what the compiler sees, whatever the expected type at the use site.
func (r *Resolver) declaredFull(tg Target, call bool) bool {
	d := tg.Decl
	if tg.File == nil || tg.File == r.W.builtins || r.W.IsLibrary(tg.File) || d.Type == "" || d.Delegated ||
		d.HasModifier("vararg") || d.HasModifier("expect") || d.HasModifier("actual") {
		return false
	}
	switch d.Kind {
	case kotlin.KindProperty, kotlin.KindLocalVariable, kotlin.KindParameter:
		if call {
			return false
		}
	case kotlin.KindFunction:
		if !call {
			return false
		}
	default:
		return false
	}
	return ParseType(d.Type).MarkParams(r.paramNamer(d)).Fully()
}
