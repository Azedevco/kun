package analysis

import (
	"strings"
)

// Type is a parsed Kotlin type: a (possibly generic, possibly nullable) class type, a type
// parameter, or a function type with optional receiver. The zero Type means "unknown".
type Type struct {
	Name     string // simple class or type-parameter name; "" = unknown
	Qual     string // qualifier as written (`Map` in `Map.Entry`, `a.b` in `a.b.C`)
	Args     []Type // type arguments (star projections are Type{Star: true})
	Nullable bool
	Param    bool   // Name is a type parameter that has not been substituted
	Star     bool   // `*` projection
	Var      string // use-site variance of a type argument as written: "in", "out" or ""
	Func     *FuncType
	// Origin is the file the type was written in: its names mean what that file's imports and
	// package make them mean, not what they mean where the value is used. nil when unknown.
	Origin *File
}

// WithOrigin records f as the file t (and its unset parts) was written in.
func (t Type) WithOrigin(f *File) Type {
	if f == nil || t.Origin != nil {
		return t
	}
	t.Origin = f
	if len(t.Args) > 0 {
		args := make([]Type, len(t.Args))
		for i, a := range t.Args {
			args[i] = a.WithOrigin(f)
		}
		t.Args = args
	}
	if t.Func != nil {
		fn := *t.Func
		if fn.Recv != nil {
			rc := fn.Recv.WithOrigin(f)
			fn.Recv = &rc
		}
		ps := make([]Type, len(fn.Params))
		for i, p := range fn.Params {
			ps[i] = p.WithOrigin(f)
		}
		fn.Params, fn.Ret = ps, fn.Ret.WithOrigin(f)
		t.Func = &fn
	}
	return t
}

// QualName is the class name as written, with its qualifier (`Map.Entry`, `a.b.C`).
func (t Type) QualName() string {
	if t.Qual != "" {
		return t.Qual + "." + t.Name
	}
	return t.Name
}

// FuncType is a function type `Recv.(Params) -> Ret`.
type FuncType struct {
	Recv    *Type
	Params  []Type
	Ret     Type
	Suspend bool
}

// Known reports whether the type names a concrete class (not unknown, a type parameter or `*`).
func (t Type) Known() bool { return t.Name != "" && !t.Param && !t.Star && t.Func == nil }

// IsFunc reports whether t is a function type.
func (t Type) IsFunc() bool { return t.Func != nil }

// NonNull returns t without its nullability.
func (t Type) NonNull() Type { t.Nullable = false; return t }

// Fully reports whether t and all its type arguments are known.
func (t Type) Fully() bool {
	if t.Func != nil {
		if t.Func.Recv != nil && !t.Func.Recv.Fully() || !t.Func.Ret.Fully() {
			return false
		}
		for _, p := range t.Func.Params {
			if !p.Fully() {
				return false
			}
		}
		return true
	}
	if !t.Known() {
		return false
	}
	for _, a := range t.Args {
		if !a.Star && !a.Fully() {
			return false
		}
	}
	return true
}

// String renders the type the way kotlinc prints it.
func (t Type) String() string {
	var b strings.Builder
	t.write(&b, false)
	return b.String()
}

// StringVar is String that also renders use-site variance (`MutableList<out Number>`); String
// leaves it out so that types written with and without a projection compare equal.
func (t Type) StringVar() string {
	var b strings.Builder
	t.write(&b, true)
	return b.String()
}

func (t Type) write(b *strings.Builder, showVar bool) {
	if showVar && t.Var != "" {
		b.WriteString(t.Var + " ")
		t.Var = ""
	}
	if t.Star {
		b.WriteByte('*')
		return
	}
	if t.Func != nil {
		if t.Nullable {
			b.WriteByte('(')
		}
		if t.Func.Suspend {
			b.WriteString("suspend ")
		}
		if t.Func.Recv != nil {
			t.Func.Recv.write(b, showVar)
			b.WriteByte('.')
		}
		b.WriteByte('(')
		for i, p := range t.Func.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			p.write(b, showVar)
		}
		b.WriteString(") -> ")
		t.Func.Ret.write(b, showVar)
		if t.Nullable {
			b.WriteString(")?")
		}
		return
	}
	if t.Name == "" {
		b.WriteString("???")
	} else {
		if t.Qual != "" {
			b.WriteString(t.Qual)
			b.WriteByte('.')
		}
		b.WriteString(t.Name)
	}
	if len(t.Args) > 0 {
		b.WriteByte('<')
		for i, a := range t.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			a.write(b, showVar)
		}
		b.WriteByte('>')
	}
	if t.Nullable {
		b.WriteByte('?')
	}
}

// Subst replaces type parameters by name. A substituted nullable parameter makes the result nullable.
func (t Type) Subst(m map[string]Type) Type {
	if len(m) == 0 {
		return t
	}
	if t.Func != nil {
		f := *t.Func
		if f.Recv != nil {
			rc := f.Recv.Subst(m)
			f.Recv = &rc
		}
		f.Params = substAll(f.Params, m)
		f.Ret = f.Ret.Subst(m)
		t.Func = &f
		return t
	}
	if t.Param {
		if r, ok := m[t.Name]; ok {
			if t.Nullable {
				r.Nullable = true
			}
			return r
		}
		return t
	}
	t.Args = substAll(t.Args, m)
	return t
}

func substAll(ts []Type, m map[string]Type) []Type {
	if len(ts) == 0 {
		return ts
	}
	out := make([]Type, len(ts))
	for i, t := range ts {
		out[i] = t.Subst(m)
	}
	return out
}

// MarkParams flags bare names that are type parameters.
func (t Type) MarkParams(isParam func(string) bool) Type {
	if t.Star {
		return t
	}
	if t.Func != nil {
		f := *t.Func
		if f.Recv != nil {
			rc := f.Recv.MarkParams(isParam)
			f.Recv = &rc
		}
		ps := make([]Type, len(f.Params))
		for i, p := range f.Params {
			ps[i] = p.MarkParams(isParam)
		}
		f.Params = ps
		f.Ret = f.Ret.MarkParams(isParam)
		t.Func = &f
		return t
	}
	if t.Qual == "" && len(t.Args) == 0 && isParam(t.Name) {
		t.Param = true
		return t
	}
	if len(t.Args) > 0 {
		as := make([]Type, len(t.Args))
		for i, a := range t.Args {
			as[i] = a.MarkParams(isParam)
		}
		t.Args = as
	}
	return t
}

// ParseType parses a type expression as written in source or stubs. Unparsable input yields
// the zero (unknown) Type.
func ParseType(s string) Type {
	p := &typeParser{s: s}
	t, ok := p.parseType()
	p.skipSpace()
	if !ok || p.i != len(p.s) {
		return Type{}
	}
	return t
}

type typeParser struct {
	s string
	i int
}

func (p *typeParser) skipSpace() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t' || p.s[p.i] == '\n' || p.s[p.i] == '\r') {
		p.i++
	}
}

func (p *typeParser) accept(tok string) bool {
	p.skipSpace()
	if strings.HasPrefix(p.s[p.i:], tok) {
		p.i += len(tok)
		return true
	}
	return false
}

func (p *typeParser) peekWord() string {
	p.skipSpace()
	j := p.i
	for j < len(p.s) && isIdentByte(p.s[j]) {
		j++
	}
	return p.s[p.i:j]
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// skipAnnotations skips `@Foo`, `@Foo(...)` and `@a.b.Foo` prefixes and `suspend`; reports suspend.
func (p *typeParser) skipAnnotations() (suspend bool) {
	for {
		p.skipSpace()
		if p.i < len(p.s) && p.s[p.i] == '@' {
			p.i++
			for p.i < len(p.s) && (isIdentByte(p.s[p.i]) || p.s[p.i] == '.' || p.s[p.i] == ':') {
				p.i++
			}
			if p.i < len(p.s) && p.s[p.i] == '(' {
				depth := 0
				for p.i < len(p.s) {
					if p.s[p.i] == '(' {
						depth++
					} else if p.s[p.i] == ')' {
						depth--
						if depth == 0 {
							p.i++
							break
						}
					}
					p.i++
				}
			}
			continue
		}
		if w := p.peekWord(); w == "suspend" {
			p.i += len(w)
			suspend = true
			continue
		}
		return
	}
}

func (p *typeParser) parseType() (Type, bool) {
	suspend := p.skipAnnotations()
	p.skipSpace()
	if p.i >= len(p.s) {
		return Type{}, false
	}
	var t Type
	switch {
	case p.s[p.i] == '(':
		p.i++
		// either a parenthesized type `(A)` / `((A) -> B)?` or the parameter list of a function type
		params, ok := p.parseList(')')
		if !ok {
			return Type{}, false
		}
		if p.accept("->") {
			ret, ok := p.parseType()
			if !ok {
				return Type{}, false
			}
			t = Type{Name: "Function", Func: &FuncType{Params: params, Ret: ret, Suspend: suspend}}
		} else if len(params) == 1 {
			t = params[0]
		} else {
			return Type{}, false
		}
	case p.s[p.i] == '*':
		p.i++
		return Type{Star: true}, true
	default:
		var ok bool
		t, ok = p.parseNamed()
		if !ok {
			return Type{}, false
		}
		// receiver function type: `Recv.(A) -> R`
		p.skipSpace()
		if p.i+1 < len(p.s) && p.s[p.i] == '.' && p.s[p.i+1] == '(' {
			p.i += 2
			params, ok := p.parseList(')')
			if !ok || !p.accept("->") {
				return Type{}, false
			}
			ret, ok := p.parseType()
			if !ok {
				return Type{}, false
			}
			recv := t
			t = Type{Name: "Function", Func: &FuncType{Recv: &recv, Params: params, Ret: ret, Suspend: suspend}}
		}
	}
	for p.accept("?") {
		t.Nullable = true
	}
	// definitely-non-null `T & Any`
	if p.accept("&") {
		if w := p.peekWord(); w == "Any" {
			p.i += 3
			t.Nullable = false
		} else {
			return Type{}, false
		}
	}
	return t, true
}

// parseList parses comma separated types (function type parameters may be named) up to closer.
func (p *typeParser) parseList(closer byte) ([]Type, bool) {
	var out []Type
	p.skipSpace()
	if p.i < len(p.s) && p.s[p.i] == closer {
		p.i++
		return out, true
	}
	for {
		// optional `name:` prefix of function type parameters, or variance modifiers
		save := p.i
		variance := ""
		if w := p.peekWord(); w != "" {
			p.i += len(w)
			p.skipSpace()
			if p.i < len(p.s) && p.s[p.i] == ':' && closer == ')' {
				p.i++
			} else if (w == "in" || w == "out") && p.i < len(p.s) && p.s[p.i] != ',' && p.s[p.i] != closer {
				if closer == '>' {
					variance = w
				}
			} else {
				p.i = save
			}
		}
		t, ok := p.parseType()
		if !ok {
			return nil, false
		}
		t.Var = variance
		out = append(out, t)
		p.skipSpace()
		if p.i >= len(p.s) {
			return nil, false
		}
		if p.s[p.i] == ',' {
			p.i++
			p.skipSpace()
			if p.i < len(p.s) && p.s[p.i] == closer { // trailing comma
				p.i++
				return out, true
			}
			continue
		}
		if p.s[p.i] == closer {
			p.i++
			return out, true
		}
		return nil, false
	}
}

// parseNamed parses `a.b.C<D>.E<F>` (a qualified, possibly generic name).
func (p *typeParser) parseNamed() (Type, bool) {
	var t Type
	var parts []string
	for {
		p.skipSpace()
		var name string
		if p.i < len(p.s) && p.s[p.i] == '`' {
			j := strings.IndexByte(p.s[p.i+1:], '`')
			if j < 0 {
				return Type{}, false
			}
			name = p.s[p.i+1 : p.i+1+j]
			p.i += j + 2
		} else {
			j := p.i
			for j < len(p.s) && isIdentByte(p.s[j]) {
				j++
			}
			if j == p.i {
				return Type{}, false
			}
			name = p.s[p.i:j]
			p.i = j
		}
		parts = append(parts, name)
		t.Args = nil
		if p.i < len(p.s) && p.s[p.i] == '<' {
			p.i++
			args, ok := p.parseList('>')
			if !ok {
				return Type{}, false
			}
			t.Args = args
		}
		// continue a dotted name, but not into `.(` (receiver function type)
		if p.i+1 < len(p.s) && p.s[p.i] == '.' && p.s[p.i+1] != '(' {
			p.i++
			continue
		}
		break
	}
	t.Name = parts[len(parts)-1]
	t.Qual = strings.Join(parts[:len(parts)-1], ".")
	return t, true
}

// ---- generics: unification and supertype views ----

// unify binds the type parameters named in params by matching pattern against actual.
// Existing bindings are kept. Returns false only on a definite structural mismatch of a bare
// parameter; mismatches elsewhere are ignored (best-effort inference).
func (r *Resolver) unify(pattern, actual Type, params map[string]bool, bind map[string]Type) {
	if pattern.Star || actual.Star || actual.Name == "" && actual.Func == nil {
		return
	}
	if pattern.Param && params[pattern.Name] {
		if _, ok := bind[pattern.Name]; ok {
			return
		}
		v := actual
		if pattern.Nullable && actual.Nullable {
			v.Nullable = false
		}
		if v.Name == "Nothing" && v.Nullable { // `null` literal
			return
		}
		bind[pattern.Name] = v
		return
	}
	if pattern.Func != nil {
		if actual.Func == nil {
			return
		}
		pf, af := pattern.Func, actual.Func
		if pf.Recv != nil && af.Recv != nil {
			r.unify(*pf.Recv, *af.Recv, params, bind)
		}
		for i := range pf.Params {
			if i < len(af.Params) {
				r.unify(pf.Params[i], af.Params[i], params, bind)
			}
		}
		r.unify(pf.Ret, af.Ret, params, bind)
		return
	}
	if len(pattern.Args) == 0 || actual.Func != nil {
		return
	}
	view := actual
	if pattern.Name != actual.Name {
		v, ok := r.AsSuper(actual, pattern.Name)
		if !ok {
			return
		}
		view = v
	}
	for i := range pattern.Args {
		if i < len(view.Args) {
			r.unify(pattern.Args[i], view.Args[i], params, bind)
		}
	}
}

// AsSuper views t as its supertype named super, substituting type arguments along the way
// (`ArrayList<String>` as `Iterable` is `Iterable<String>`).
func (r *Resolver) AsSuper(t Type, super string) (Type, bool) {
	if t.Name == super {
		return t, true
	}
	if r.noSuper == nil {
		r.noSuper = map[string]bool{}
	}
	key := t.Name + "|" + super
	if r.noSuper[key] {
		return Type{}, false
	}
	v, ok := r.asSuper(t, super, 0, map[string]bool{})
	if !ok {
		r.noSuper[key] = true
	}
	return v, ok
}

func (r *Resolver) asSuper(t Type, super string, depth int, seen map[string]bool) (Type, bool) {
	if t.Name == super {
		return t, true
	}
	if depth > maxDepth || t.Name == "" || t.Func != nil || seen[t.Name] {
		return Type{}, false
	}
	seen[t.Name] = true
	cands, ok := r.classCandidates(t.Name)
	if !ok {
		return Type{}, false
	}
	for _, c := range cands {
		m := map[string]Type{}
		for i, tp := range c.Decl.TypeParams {
			if i < len(t.Args) {
				m[tp.Name] = t.Args[i]
			}
		}
		isP := func(n string) bool { return isTypeParam(c.Decl, n) }
		for _, s := range c.Decl.Supertypes {
			st := ParseType(s).MarkParams(isP)
			if st.Name == "" {
				continue
			}
			st = st.Subst(m)
			st.Nullable = false
			if v, ok := r.asSuper(st, super, depth+1, seen); ok {
				return v, true
			}
		}
	}
	return Type{}, false
}
