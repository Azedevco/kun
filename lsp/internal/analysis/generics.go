package analysis

// Generic argument mismatches: `List<Int>` where `List<String>` is expected. Only reported when
// both types are completely known, every class in them is a single, unambiguous declaration, the
// actual type is exactly as declared in the project (see TypeRef.Declared) and the verdict follows
// from the declaration-site variance of the class (or the use-site projection of the expected
// type). Whatever is not certain makes the verdict "unsure", which never reports.

type verdict int

const (
	vYes verdict = iota
	vNo
	vUnsure
)

// hasProj reports whether t contains a star or a use-site variance anywhere.
func hasProj(t Type) bool {
	if t.Star || t.Var != "" {
		return true
	}
	for _, a := range t.Args {
		if hasProj(a) {
			return true
		}
	}
	return false
}

// settled reports whether every class named in t is a single unambiguous class declaration (no
// type alias, Java class or qualified name) and t has no function types or type parameters.
func (r *Resolver) settled(t Type) bool {
	if t.Star {
		return true
	}
	if !t.Known() || t.Qual != "" || r.classOrigin(t.Name).origin == tmNone || r.ambiguousName(t.Name) {
		return false
	}
	for _, a := range t.Args {
		if !r.settled(a) {
			return false
		}
	}
	return true
}

// genericMismatch reports whether a (the certain type of an expression) is certainly not
// assignable to e because of their type arguments.
func (r *Resolver) genericMismatch(a, e Type) bool {
	a, e = a.NonNull(), e.NonNull()
	if len(e.Args) == 0 || len(a.Args) == 0 || hasProj(a) || !r.settled(a) || !r.settled(e) {
		return false
	}
	return r.subVerdict(a, e, 0) == vNo
}

// subVerdict decides whether a is a subtype of e, type arguments included.
func (r *Resolver) subVerdict(a, e Type, depth int) verdict {
	if depth > 6 || !r.settled(a) || !r.settled(e) {
		return vUnsure
	}
	if a.Nullable && !e.Nullable {
		if a.Name == "Nothing" {
			return vUnsure
		}
		return vNo
	}
	an, en := a.NonNull(), e.NonNull()
	switch {
	case en.Name == "Any" && !r.ambiguousName("Any"):
		return vYes
	case an.Name == "Nothing":
		return vYes
	case tmSkipExpected[en.Name] || tmSkipActual[an.Name] || tmFuncLike(an.Name) || tmFuncLike(en.Name):
		return vUnsure
	}
	if an.Name == en.Name {
		return r.argsVerdict(an, en, depth)
	}
	if view, ok := r.AsSuper(an, en.Name); ok {
		if view.Name != en.Name {
			return vUnsure
		}
		return r.argsVerdict(view, en, depth)
	}
	if r.classIncompatible(an, en, true, nil) {
		return vNo
	}
	return vUnsure
}

// classVariances returns the declaration-site variance of the type parameters of class name,
// provided every declaration of that name agrees.
func (r *Resolver) classVariances(name string) ([]string, bool) {
	cands, ok := r.classCandidates(name)
	if !ok || len(cands) == 0 {
		return nil, false
	}
	var out []string
	for i, c := range cands {
		var vs []string
		for _, tp := range c.Decl.TypeParams {
			vs = append(vs, tp.Variance)
		}
		if i == 0 {
			out = vs
			continue
		}
		if len(vs) != len(out) {
			return nil, false
		}
		for k := range vs {
			if vs[k] != out[k] {
				return nil, false
			}
		}
	}
	return out, true
}

// argsVerdict compares the type arguments of two types of the same class.
func (r *Resolver) argsVerdict(a, e Type, depth int) verdict {
	vars, ok := r.classVariances(a.Name)
	if !ok || len(a.Args) != len(vars) || len(e.Args) != len(vars) {
		if len(vars) == 0 && ok && len(a.Args) == 0 && len(e.Args) == 0 {
			return vYes
		}
		return vUnsure
	}
	res := vYes
	for i, v := range vars {
		aa, ea := a.Args[i], e.Args[i]
		if ea.Star {
			continue
		}
		if aa.Star || aa.Var != "" {
			res = vUnsure
			continue
		}
		eff := v
		if ea.Var != "" {
			if v != "" && v != ea.Var {
				res = vUnsure
				continue
			}
			eff = ea.Var
		}
		var sub verdict
		switch eff {
		case "out":
			sub = r.subVerdict(aa, ea, depth+1)
		case "in":
			sub = r.subVerdict(ea, aa, depth+1)
		default:
			sub = r.sameVerdict(aa, ea)
		}
		switch sub {
		case vNo:
			return vNo
		case vUnsure:
			res = vUnsure
		}
	}
	return res
}

// sameVerdict decides whether two type arguments of an invariant parameter are the same type.
func (r *Resolver) sameVerdict(a, e Type) verdict {
	if hasProj(a) || hasProj(e) || !r.settled(a) || !r.settled(e) {
		return vUnsure
	}
	if a.String() == e.String() {
		return vYes
	}
	return vNo
}
