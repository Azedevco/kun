package analysis

import (
	"strings"

	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

// Unresolved-reference checks. They only report a name when the analysis is sure:
// the receiver's type is known, every class it could be (by simple name) has a fully known
// hierarchy, and no member, extension or member extension of that name could apply.

// members every enum / data class has without declaring them
var enumMembers = map[string]bool{"name": true, "ordinal": true, "compareTo": true, "declaringJavaClass": true,
	"getDeclaringClass": true, "describeConstable": true}

var anyMembers = map[string]bool{"equals": true, "hashCode": true, "toString": true}

// generatedName reports names of classes produced by build tools (Android R/BuildConfig,
// view binding, Dagger/Hilt, Room, Compose resources) that are never in sources or jars.
func generatedName(name string) bool {
	switch name {
	case "R", "BuildConfig", "Res", "Manifest":
		return true
	}
	return strings.HasSuffix(name, "Binding") || strings.HasPrefix(name, "Dagger") || strings.HasPrefix(name, "Hilt_") ||
		strings.HasSuffix(name, "_Impl") || strings.HasSuffix(name, "_Factory") || strings.HasSuffix(name, "_MembersInjector") ||
		strings.HasSuffix(name, "Directions") || strings.HasSuffix(name, "Args") && name != "Args"
}

// classCandidates returns every class-like declaration a simple type name may denote
// (type aliases followed); ok is false if the name is unknown or not a class.
func (r *Resolver) classCandidates(name string) ([]Target, bool) {
	var out []Target
	for _, t := range r.idx.typesOf(name) {
		if t.Decl.Kind == kotlin.KindTypeAlias {
			alias := BaseType(t.Decl.Type)
			if alias == name {
				continue // `typealias StringBuilder = StringBuilder`: stands for the same-named platform class
			}
			if alias == "" {
				return nil, false
			}
			r.depth++
			more, ok := r.classCandidates(alias)
			r.depth--
			if !ok || r.depth > maxDepth {
				return nil, false
			}
			out = append(out, more...)
			continue
		}
		if !IsClassLike(t.Decl) {
			return nil, false
		}
		out = append(out, t)
	}
	// the bundled stub `class ArrayList<E>` stands for the platform class it is a typealias of
	// on the JVM (java.util.ArrayList, ...), which has the full member list
	if len(out) > 1 {
		hasJava := false
		for _, t := range out {
			if t.File != r.W.builtins {
				if pkg := r.W.PackageOf(t.File); pkg == "java.util" || pkg == "java.lang" {
					hasJava = true
				}
			}
		}
		if hasJava {
			var keep []Target
			for _, t := range out {
				if t.File != r.W.builtins {
					keep = append(keep, t)
				}
			}
			out = keep
		}
	}
	// prefer the standard library's declarations over the bundled partial stubs
	var real []Target
	hasLib := false
	for _, t := range out {
		if t.File != r.W.builtins && isDefaultImport(r.W.PackageOf(t.File)) {
			hasLib = true
		}
	}
	if hasLib {
		for _, t := range out {
			if t.File != r.W.builtins {
				real = append(real, t)
			}
		}
		out = real
	}
	return out, len(out) > 0
}

// complete reports whether the whole supertype hierarchy of t is known (no builtin stubs,
// which are partial, except Any).
func (r *Resolver) complete(t Target, depth int, seen map[*kotlin.Decl]bool) bool {
	if depth == 0 {
		if v, ok := r.compl[t.Decl]; ok {
			return v
		}
		v := r.completeWalk(t, depth, seen)
		if r.compl == nil {
			r.compl = map[*kotlin.Decl]bool{}
		}
		r.compl[t.Decl] = v
		return v
	}
	return r.completeWalk(t, depth, seen)
}

func (r *Resolver) completeWalk(t Target, depth int, seen map[*kotlin.Decl]bool) bool {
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
	if t.Decl.Kind == kotlin.KindEnumEntry {
		return false
	}
	if t.Decl.HasModifier("annotation") || t.Decl.HasModifier("expect") {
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
		// resolve the supertype the way Members does (by scope), so that an unrelated
		// `kotlinx.serialization.Serializable` does not hide `java.io.Serializable`
		cands := r.scopedClasses(t.File, name)
		if len(cands) == 0 {
			return false
		}
		for _, c := range cands {
			if !r.complete(c, depth+1, seen) {
				return false
			}
		}
	}
	return true
}

func (r *Resolver) hasMember(t Target, static bool, name string) bool {
	if anyMembers[name] {
		return true
	}
	if t.Decl.HasModifier("enum") && (enumMembers[name] || name == "entries" || name == "values" || name == "valueOf") {
		return true
	}
	if t.Decl.HasModifier("data") && (name == "copy" || strings.HasPrefix(name, "component")) {
		return true
	}
	getter, setter := "", ""
	if name != "" && name[0] >= 'a' && name[0] <= 'z' {
		cap := strings.ToUpper(name[:1]) + name[1:]
		getter, setter = "get"+cap, "set"+cap // Java accessors are visible as synthetic properties
	}
	for _, m := range r.Members(t) {
		if m.Decl.Name == name || getter != "" && (m.Decl.Name == getter || m.Decl.Name == setter) {
			return true
		}
	}
	if static {
		for _, m := range r.StaticMembers(t) {
			if m.Decl.Name == name {
				return true
			}
		}
	}
	return false
}

// extensionMayApply reports whether some extension `name` might apply to a receiver whose
// classes are given (conservatively true when an extension's receiver is not understood).
//
// recvClasses, when known, are the receiver's actual class declarations: an extension whose
// receiver merely shares the simple name (`Icons.Filled` vs `Icons.AutoMirrored.Filled`) is then
// told apart by declaration.
func (r *Resolver) extensionMayApply(f *File, typeName string, static bool, name string, recvClasses []Target) bool {
	if len(r.idx.memberExtsOf(name)) > 0 {
		return true // `fun Modifier.weight()` inside RowScope etc.: depends on implicit receivers
	}
	exts := r.idx.extsOf(name)
	if len(exts) == 0 {
		return false
	}
	closure := r.typeClosure(f, typeName)
	for _, t := range exts {
		if !r.extensionVisible(f, t) {
			continue // declared elsewhere and not imported: Kotlin does not see it
		}
		recv := BaseType(t.Decl.Receiver)
		if recv == "" || isTypeParam(t.Decl, recv) || recv == "Any" {
			return true
		}
		if closure[recv] {
			if r.receiverDeclMismatch(t, recvClasses) {
				continue // same simple name, another class
			}
			return true
		}
		if static && recv == "Companion" {
			return true
		}
		if _, ok := r.classCandidates(recv); !ok {
			return true // receiver type unknown to us
		}
		// receiver class may be a supertype of one of the candidates through a same-named class
		for _, c := range r.idx.typesOf(typeName) {
			if r.isSubtype(c, recv, 0) {
				return true
			}
		}
	}
	return false
}

// extensionVisible reports whether a top-level extension may be called unqualified from f:
// same package, a default import, or imported by name or star. Unknown packages count as visible.
func (r *Resolver) extensionVisible(f *File, t Target) bool {
	if t.Decl.Parent != nil || t.File == nil {
		return true
	}
	pkg := r.W.PackageOf(t.File)
	if pkg == "" || pkg == r.W.PackageOf(f) || isDefaultImport(pkg) || r.isImported(f, t) {
		return true
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" && strings.HasSuffix(im.Path, "."+t.Decl.Name) {
			return true // aliased import of this name: let other checks judge
		}
	}
	return false
}

func (r *Resolver) isSubtype(t Target, super string, depth int) bool {
	return r.isSubtypeSeen(t, super, depth, map[*kotlin.Decl]bool{})
}

func (r *Resolver) isSubtypeSeen(t Target, super string, depth int, seen map[*kotlin.Decl]bool) bool {
	if depth > maxDepth || seen[t.Decl] {
		return false
	}
	seen[t.Decl] = true
	if t.Decl.Name == super {
		return true
	}
	for _, s := range t.Decl.Supertypes {
		cands, _ := r.classCandidates(BaseType(s))
		for _, c := range cands {
			if r.isSubtypeSeen(c, super, depth+1, seen) {
				return true
			}
		}
	}
	return false
}

// certain returns the type of the expression ending at code token j, but only when every
// step to it is certain: each name resolves, overloads agree on their type, inferred types of
// variables are themselves certain, and receivers of qualified calls are certain.
func (r *Resolver) certain(f *File, j int, depth int) (TypeRef, bool) {
	ref, _, ok := r.certainFrom(f, j, depth)
	return ref, ok
}

// certainFrom also returns the index of the expression's first token.
func (r *Resolver) certainFrom(f *File, j int, depth int) (TypeRef, int, bool) {
	code := f.Code()
	if depth > 8 || j < 0 || j >= len(code) {
		return TypeRef{}, -1, false
	}
	t := code[j]
	switch t.Kind {
	case kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit:
		ref := r.ExprTypeEndingAt(f, j)
		start := j
		if j > 0 && code[j-1].Kind == kotlin.Op && code[j-1].Text == "-" && (j == 1 || !endsOperand(code[j-2])) {
			start = j - 1
		}
		ref.Full = Type{Name: ref.Name}
		return ref, start, ref.Name != ""
	case kotlin.StringEnd:
		// the matching opening quote, skipping strings nested in `${...}` templates
		n := 0
		for k := j; k >= 0; k-- {
			switch code[k].Kind {
			case kotlin.StringEnd:
				n++
			case kotlin.StringStart:
				n--
				if n == 0 {
					return TypeRef{Name: "String", Full: Type{Name: "String"}}, k, true
				}
			}
		}
		return TypeRef{}, -1, false
	case kotlin.Keyword:
		if t.Text == "true" || t.Text == "false" {
			return TypeRef{Name: "Boolean", Full: Type{Name: "Boolean"}}, j, true
		}
		if t.Text == "this" && !(j+1 < len(code) && code[j+1].Kind == kotlin.At) {
			if ts, _, lead := r.implicitThisesLead(f, t.Start); lead && ts[0].Known() {
				return TypeRef{Name: ts[0].Name, Full: ts[0]}, j, true
			}
		}
		if t.Text == "super" && j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == "." {
			if ref, ok := r.superType(f, t.Start); ok {
				return ref, j, true
			}
		}
		return TypeRef{}, -1, false // this@label, null, ...
	case kotlin.Op:
		if t.Text == "!!" {
			ref, st, ok := r.certainFrom(f, j-1, depth+1)
			ref.Full = ref.Full.NonNull()
			return ref, st, ok
		}
		return TypeRef{}, -1, false
	case kotlin.RBrace:
		// call with a trailing lambda: `foo { }` / `a.foo(x) { }`
		open := matchBack(code, j)
		if open <= 0 || code[open].Kind != kotlin.LBrace {
			return TypeRef{}, -1, false
		}
		cs := r.callSiteOf(f, open)
		if cs.kind != siteCall || !cs.trailing {
			return TypeRef{}, -1, false
		}
		return r.certainNameSite(f, cs.callee, depth, true, &cs)
	case kotlin.RParen:
		open := matchBack(code, j)
		if open <= 0 {
			return TypeRef{}, -1, false
		}
		prev := code[open-1]
		// a `(` on a new line starts a new statement (a parenthesized expression), not a call
		newline := strings.Contains(f.Doc.Text[prev.End:code[open].Start], "\n")
		switch {
		case newline && prev.Kind != kotlin.Keyword:
			if ref, ok := r.certainRange(f, open+1, j-1, depth); ok && j-1 > open && ref.Static == nil {
				return ref, open, true
			}
		case prev.Kind == kotlin.Ident:
			return r.certainNameSite(f, open-1, depth, true, &callSite{open: open, close: j, callee: open - 1})
		case prev.Kind == kotlin.Op && prev.Text == ">":
			if lt := matchAngleBack(code, open-1); lt > 0 && code[lt-1].Kind == kotlin.Ident {
				cs := &callSite{open: open, close: j, callee: lt - 1, hasTyArgs: true, typeArgs: r.parseTypeArgs(f, lt, open-1)}
				return r.certainNameSite(f, lt-1, depth, true, cs)
			}
		default:
			// parenthesized expression
			if endsOperand(prev) || prev.Kind == kotlin.Keyword && (prev.Text == "if" || prev.Text == "while" || prev.Text == "when" ||
				prev.Text == "for" || prev.Text == "catch" || prev.Text == "fun") || j-1 <= open {
				break
			}
			if ref, ok := r.certainRange(f, open+1, j-1, depth+1); ok && ref.Static == nil {
				return ref, open, true
			}
		}
		return TypeRef{}, -1, false
	case kotlin.RBracket:
		return r.certainIndex(f, j, depth)
	case kotlin.Ident:
		if j > 0 && code[j-1].Kind == kotlin.At {
			if j >= 2 && code[j-2].Kind == kotlin.Keyword && code[j-2].Text == "this" {
				if ref, ok := r.labelledThis(f, code[j].Start, strings.Trim(code[j].Text, "`")); ok {
					return ref, j - 2, true
				}
			}
			return TypeRef{}, -1, false
		}
		return r.certainName(f, j, depth, false)
	}
	return TypeRef{}, -1, false
}

func endsOperand(t kotlin.Token) bool {
	switch t.Kind {
	case kotlin.Ident, kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit, kotlin.StringEnd, kotlin.RParen, kotlin.RBracket, kotlin.RBrace:
		return true
	case kotlin.Keyword:
		return t.Text == "this" || t.Text == "true" || t.Text == "false" || t.Text == "null"
	}
	return false
}

// certainName: the type of the name at j, used as a value (call=false) or called (call=true).
func (r *Resolver) certainName(f *File, j int, depth int, call bool) (TypeRef, int, bool) {
	return r.certainNameSite(f, j, depth, call, nil)
}

// certainNameSite is certainName for a call whose argument list is described by site.
func (r *Resolver) certainNameSite(f *File, j int, depth int, call bool, site *callSite) (TypeRef, int, bool) {
	code := f.Code()
	start := j
	var recv Type
	var recvStatic *Target
	var recvScoped []Target
	recvNullable := false
	if IsQualified(code, j) {
		if code[j-1].Text == "::" {
			return TypeRef{}, -1, false
		}
		rr, s, ok := r.certainFrom(f, j-2, depth+1)
		if !ok {
			return TypeRef{}, -1, false
		}
		start = s
		recv, recvStatic, recvScoped = rr.Full, rr.Static, rr.Scoped
		if recvStatic != nil {
			recv = Type{Name: recvStatic.Decl.Name}
		}
		if code[j-1].Text == "?." {
			recvNullable = true // `a?.b` is nullable whatever `a` is (even a platform or non-null type)
			recv = recv.NonNull()
		}
	}
	var targets []Target
	var cands []Target
	if IsQualified(code, j) && code[j-1].Text != "::" && (recv.Name != "" || recvStatic != nil) && f.DeclAtName(code[j].Start) == nil {
		// the receiver is certain: look the name up on it
		cands = r.qualifiedTargets(f, j, TypeRef{Name: recv.Name, Static: recvStatic, Scoped: recvScoped})
	} else {
		cands = r.resolveIdentAt(f, j)
	}
	if len(cands) == 0 && IsQualified(code, j) && recvStatic == nil && recv.Known() {
		cands = r.syntheticMembers(recv, strings.Trim(code[j].Text, "`"))
	}
	for _, tg := range cands {
		isFun := tg.Decl.Kind == kotlin.KindFunction || tg.Decl.Kind == kotlin.KindConstructor
		// `MaterialTheme.x` is the object, `MaterialTheme()` the function of the same name
		if !call && isFun || call && tg.Decl.Kind == kotlin.KindObject {
			continue
		}
		if call && site != nil && tg.Decl.Kind == kotlin.KindFunction && !arityOK(code, *site, tg.Decl) {
			continue // another overload fits the argument count
		}
		targets = append(targets, tg)
	}
	if call {
		// a factory function named like an interface (`MutableStateFlow(x)`): the interface has no constructor
		hasFn := false
		for _, tg := range targets {
			hasFn = hasFn || tg.Decl.Kind == kotlin.KindFunction
		}
		if hasFn {
			var keep []Target
			for _, tg := range targets {
				d := tg.Decl
				if d.Kind == kotlin.KindInterface || d.Kind == kotlin.KindClass && (d.HasModifier("abstract") || d.HasModifier("sealed")) {
					continue
				}
				keep = append(keep, tg)
			}
			targets = keep
		}
	}
	if len(targets) == 0 {
		return TypeRef{}, -1, false
	}
	if recv.Known() && IsQualified(code, j) {
		targets = r.mostSpecificExts(targets, recv)
	}
	if call && site != nil && len(targets) > 1 && returnTypesDiffer(targets) {
		// overloads that disagree on the result: the arguments may leave just one of them
		var keep []Target
		for _, tg := range targets {
			if tg.Decl.Kind != kotlin.KindFunction || r.argsCompatible(f, *site, tg.Decl, nil) {
				keep = append(keep, tg)
			}
		}
		if len(keep) > 0 {
			targets = keep
		}
	}
	one := func(tg Target) (TypeRef, bool) {
		if fv, ok := fieldView(f, tg); ok && !call {
			tg = fv
		}
		d := tg.Decl
		var tn string
		var bodyRef *TypeRef
		var static *Target
		switch {
		case d.Kind == kotlin.KindEnumEntry:
			if d.Parent == nil || call {
				return TypeRef{}, false
			}
			tn = d.Parent.Name
		case IsClassLike(d):
			tn = d.Name
			if !call {
				tt := tg
				static = &tt
			}
		case d.Kind == kotlin.KindTypeAlias:
			return TypeRef{}, false
		case d.Kind == kotlin.KindFunction || d.Kind == kotlin.KindConstructor:
			tn = r.TypeOf(tg)
			if d.Type == "" && d.Kind == kotlin.KindFunction && d.Initializer != "" {
				body, ok := r.certainBodyRef(tg, depth)
				if !ok {
					return TypeRef{}, false
				}
				tn, bodyRef = body.Name, &body
			}
		default:
			if call || d.HasModifier("vararg") {
				return TypeRef{}, false
			}
			if d.Delegated && d.Type == "" {
				dt, ok := r.delegatedType(tg, depth)
				if !ok {
					return TypeRef{}, false
				}
				tn, bodyRef = dt.Name, &TypeRef{Name: dt.Name, Full: dt}
				break
			}
			if d.Kind == kotlin.KindLambdaParam {
				lt := r.lambdaParamType(tg.File, d)
				if !lt.Known() {
					return TypeRef{}, false
				}
				tn = lt.Name
				break
			}
			tn = r.TypeOf(tg)
			if d.Type == "" {
				body, ok := r.certainBodyRef(tg, depth)
				if !ok {
					return TypeRef{}, false
				}
				tn, bodyRef = body.Name, &body
			}
		}
		recvFor := recv
		if !IsQualified(code, j) && d.Receiver != "" && (d.Kind == kotlin.KindFunction || d.Kind == kotlin.KindProperty) {
			recvFor = r.implicitRecvFor(f, tg, code[j].Start)
		}
		full := r.targetFull(f, tg, call, recvFor, site, depth)
		var scoped []Target
		switch {
		case IsClassLike(d):
			scoped = []Target{tg}
		case d.Kind == kotlin.KindEnumEntry && d.Parent != nil:
			scoped = []Target{{d.Parent, tg.File}}
		case d.Type != "" && BaseType(d.Type) == tn:
			scoped = r.scopedTypeClasses(tg.File, d.Type)
		case d.Type == "" && bodyRef != nil && bodyRef.Name == tn:
			scoped = bodyRef.Scoped
		}
		if tn == "" && full.Known() {
			tn = full.Name // generic return type bound from the receiver / arguments
			scoped = nil
		}
		if scoped == nil && full.Known() && full.Name == tn && full.Origin != nil {
			// a type argument substituted from where it was written (`List<Payout>` in another file)
			scoped = r.scopedTypeClasses(full.Origin, full.QualName())
		}
		if tn == "" {
			return TypeRef{}, false
		}
		if recvNullable && full.Name != "" {
			full.Nullable = true // `a?.b` on a nullable `a`
		}
		declared := r.declaredFull(tg, call)
		return TypeRef{Name: tn, Static: static, Full: full, Scoped: scoped, Declared: declared}, true
	}
	var out TypeRef
	var all []TypeRef
	for i, tg := range targets {
		ref, ok := one(tg)
		if !ok {
			return TypeRef{}, -1, false
		}
		all = append(all, ref)
		if i == 0 {
			out = ref
		} else if ref.Name != out.Name || (ref.Static == nil) != (out.Static == nil) {
			if r.wantAlts && len(all) == i+1 {
				// overloads / several declarations disagree: keep what each of them gives
				for _, t2 := range targets[i+1:] {
					rf, ok := one(t2)
					if !ok {
						r.alts = nil
						return TypeRef{}, -1, false
					}
					all = append(all, rf)
				}
				r.alts, r.altsAt = all, j
			}
			return TypeRef{}, -1, false
		} else {
			if ref.Full.String() != out.Full.String() {
				out.Full = Type{}
			}
			out.Declared = out.Declared && ref.Declared
			if !sameTargets(ref.Scoped, out.Scoped) {
				out.Scoped = nil
			}
		}
	}
	return out, start, true
}

// returnTypesDiffer reports whether the function declarations among ts do not all declare the same
// return type text.
func returnTypesDiffer(ts []Target) bool {
	seen := ""
	for i, tg := range ts {
		d := tg.Decl
		if d.Kind != kotlin.KindFunction {
			return true
		}
		if d.Type == "" {
			return true
		}
		if i == 0 {
			seen = d.Type
		} else if d.Type != seen {
			return true
		}
	}
	return false
}

// certainBody reports whether the inferred type of a declaration's initializer is certain:
// the initializer must be a single postfix expression (no top-level binary operator such as
// `?:`) whose type is certain.
func (r *Resolver) certainBody(t Target, depth int) bool {
	_, ok := r.certainBodyRef(t, depth)
	return ok
}

// certainBodyRef is certainBody that also returns the initializer's type.
func (r *Resolver) certainBodyRef(t Target, depth int) (TypeRef, bool) {
	if m := r.bodies[t.Decl]; m != nil {
		return m.ref, m.ok && !m.busy
	}
	if r.bodies == nil {
		r.bodies = map[*kotlin.Decl]*bodyMemo{}
	}
	m := &bodyMemo{busy: true}
	r.bodies[t.Decl] = m
	m.ref, m.ok = r.certainBodyRefUncached(t, depth)
	m.busy = false
	return m.ref, m.ok
}

// bodyMemo caches the (in)certainty of a declaration's inferred type; busy marks a declaration
// whose type is being computed (a cycle is unknown).
type bodyMemo struct {
	ref  TypeRef
	ok   bool
	busy bool
}

func (r *Resolver) certainBodyRefUncached(t Target, depth int) (TypeRef, bool) {
	d := t.Decl
	if t.File != nil && strings.HasPrefix(d.Initializer, "for:") && d.Kind == kotlin.KindLocalVariable {
		return r.certainForVar(t, depth)
	}
	bodyStart, bodyEnd := d.BodyStart, d.BodyEnd
	if bodyStart < 0 && d.Kind == kotlin.KindProperty && d.GetterEnd > d.GetterStart {
		bodyStart, bodyEnd = d.GetterStart, d.GetterEnd // `val x get() = expr`
	}
	if t.File == nil || bodyStart < 0 || bodyEnd <= bodyStart || strings.HasPrefix(d.Initializer, "for:") {
		return TypeRef{}, false
	}
	code := t.File.Code()
	k := t.File.CodeIndex(bodyEnd)
	if k > 0 && code[k].Start == bodyEnd && code[k-1].End == bodyEnd {
		k-- // a token (`;`, `)`) directly follows the body
	}
	if k < 0 || code[k].End != bodyEnd {
		return TypeRef{}, false
	}
	b0 := t.File.CodeIndex(bodyStart)
	for b0 >= 0 && b0 < len(code) && code[b0].Start < bodyStart {
		b0++
	}
	if b0 < 0 || b0 >= len(code) {
		return TypeRef{}, false
	}
	if code[b0].Kind == kotlin.Op && code[b0].Text == "=" {
		b0++
	}
	if b0 > k {
		return TypeRef{}, false
	}
	return r.certainRange(t.File, b0, k, depth)
}

// UnresolvedMember reports whether the identifier at code index j (preceded by `.` or `?.`)
// certainly names no member or extension of its receiver.
func (r *Resolver) UnresolvedMember(f *File, j int) bool {
	code := f.Code()
	if j < 2 || code[j].Kind != kotlin.Ident {
		return false
	}
	if op := code[j-1]; op.Kind != kotlin.Op || (op.Text != "." && op.Text != "?.") {
		return false
	}
	name := strings.Trim(code[j].Text, "`")
	if name == "" || name == "class" || anyMembers[name] {
		return false
	}
	for k := j - 2; k >= 0 && code[k].Kind == kotlin.Ident; k -= 2 {
		// an import alias (or the root of a chain starting at one): members unknown
		for _, im := range f.AST.Imports {
			if im.Alias != "" && im.Alias == strings.Trim(code[k].Text, "`") {
				return false
			}
		}
		if k < 2 || code[k-1].Kind != kotlin.Op || (code[k-1].Text != "." && code[k-1].Text != "?.") {
			break
		}
	}
	for _, im := range f.AST.Imports {
		if im.Alias == name {
			return false // an extension imported under an alias: `x.Alias`
		}
	}
	if flagged, handled := r.genObjectChain(f, j); handled {
		return flagged
	}
	r.wantAlts, r.alts = true, nil
	ref, ok := r.certain(f, j-2, 0)
	alts := r.alts
	r.wantAlts, r.alts = false, nil
	if generatedName(name) {
		return false
	}
	// the receiver types it may have: one, or (a call whose overloads disagree on the result and
	// which the arguments do not narrow down) each overload's; the member must exist in none
	type variant struct {
		name    string
		scoped  []Target
		full    Type
		static  bool
		primary bool
	}
	var variants []variant
	switch {
	case ok:
		if r.genChainOpaque(f, j-2, ref.Name) {
			return false
		}
		variants = append(variants, variant{ref.Name, ref.Scoped, ref.Full, ref.Static != nil, true})
	case len(alts) > 1 && code[j-2].Kind == kotlin.RParen && r.altsAreCall(f, j-2):
		seen := map[string]bool{}
		for _, a := range alts {
			if a.Static != nil || a.Name == "" || r.genChainOpaque(f, j-2, a.Name) {
				return false
			}
			key := a.Name
			if seen[key] {
				continue
			}
			seen[key] = true
			variants = append(variants, variant{a.Name, a.Scoped, a.Full, false, true})
		}
	default:
		return false
	}
	static := variants[0].static
	// smart casts: a member of a type the value was checked against (not for a qualified type
	// name such as `x is Outer.Inner`, where the receiver is a type, not a value)
	if ok && code[j-2].Kind == kotlin.Ident && !inTypeChain(code, j-2) {
		for _, st := range r.smartCastTypes(f, j-2) {
			if len(r.MemberLookup(f, TypeRef{Name: st}, name)) > 0 {
				return false
			}
			if _, ok := r.classCandidates(st); !ok {
				return false
			}
			variants = append(variants, variant{name: st})
		}
	}
	for _, v := range variants {
		tn := v.name
		if r.genOpaque(f, tn) {
			return false
		}
		cands, ok := r.classCandidates(tn)
		scoped := v.primary && len(v.scoped) > 0
		if scoped {
			// the type as the declaring file sees it, rather than every class of that simple name
			cands, ok = r.realClasses(v.scoped), true
		}
		if !ok {
			return false
		}
		if n := len(v.full.Args); !scoped && v.primary && n > 0 && v.full.Name == tn {
			// `List<T>` is not an annotation `List`, whatever shares the simple name: arities must agree
			var same []Target
			for _, c := range cands {
				if len(c.Decl.TypeParams) == n {
					same = append(same, c)
				}
			}
			if len(same) == 0 {
				return false
			}
			cands = same
		}
		for _, c := range cands {
			if scoped && !r.completeScoped(c, 0, map[*kotlin.Decl]bool{}) || !scoped && !r.complete(c, 0, map[*kotlin.Decl]bool{}) {
				return false
			}
			if r.hasMember(c, static || c.Decl.Kind == kotlin.KindObject, name) {
				return false
			}
			// Java statics and companions are reachable through the class name only
			if static {
				for _, ch := range c.Decl.Children {
					if ch.Name == name {
						return false
					}
				}
			}
		}
		if r.extensionMayApply(f, tn, static, name, cands) {
			return false
		}
	}
	return true
}

// altsAreCall reports whether r.alts are the per-declaration results of the plain call `callee(...)`
// whose `)` is code token end (not of some call nested in its arguments).
func (r *Resolver) altsAreCall(f *File, end int) bool {
	code := f.Code()
	open := matchBack(code, end)
	if open <= 0 || code[open-1].Kind != kotlin.Ident || r.altsAt != open-1 {
		return false
	}
	return true
}

// softNames are identifiers that are declared implicitly, plus soft keywords and modifiers
// (lexed as identifiers).
var softNames = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`field it value args _ Companion
		by catch constructor delegate dynamic file finally get import init param property receiver set setparam where
		actual abstract annotation companion const crossinline data enum expect external final infix inline inner
		internal lateinit noinline open operator out override private protected public reified sealed suspend
		tailrec vararg context value`) {
		m[w] = true
	}
	return m
}()

// UnresolvedName reports whether the unqualified identifier at code index j names nothing
// declared anywhere (workspace, libraries, builtins). Requires a complete classpath.
func (r *Resolver) UnresolvedName(f *File, j int) bool {
	code := f.Code()
	t := code[j]
	if t.Kind != kotlin.Ident && t.Kind != kotlin.TemplateShort {
		return false
	}
	name := strings.Trim(strings.TrimLeft(t.Text, "$"), "`")
	if name == "" || softNames[name] || generatedName(name) && !r.genNameExact(name) {
		return false
	}
	// `name = value` starting a statement: a member or parameter of that name elsewhere says nothing
	// (Lookup models the scopes); only top-level declarations are judged by name alone
	assign := t.Kind == kotlin.Ident && r.assignStatement(f, j)
	if assign {
		if len(r.idx.byNameAll(name)) > 0 && !r.topLevelOnlyElsewhere(f, name) {
			return false
		}
	} else {
		if r.idx.hasInnerName(name) {
			return false
		}
		if r.idx.hasName(name) && !r.topLevelOnlyElsewhere(f, name) {
			return false
		}
	}
	// every declaration of the name is top-level in a package f does not see: no implicit
	// receiver can supply it (members and member extensions are not top-level), so even inside
	// a lambda whose receiver is unknown (`Card { Row { } }` with Card not imported) it is unresolved
	elsewhere := !assign && r.idx.hasName(name)
	if t.Kind == kotlin.Ident {
		if f.DeclAtName(t.Start) != nil || IsQualified(code, j) {
			return false
		}
		if j+1 < len(code) && code[j+1].Kind == kotlin.At {
			return false // labels: `loop@`
		}
		if j > 0 && code[j-1].Kind == kotlin.At && !annotationName(f, code, j) {
			return false // `return@label`, use-site targets `@get:`
		}
		if j > 0 && code[j-1].Kind == kotlin.Op && code[j-1].Text == "::" {
			return false
		}
		if j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == ":" {
			return false // function-type parameter names
		}
		if j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == "=" &&
			(j == 0 || code[j-1].Kind == kotlin.LParen || code[j-1].Kind == kotlin.Op && code[j-1].Text == ",") {
			return false // named arguments (`name = value` elsewhere is an assignment)
		}
		if j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == "->" {
			return false // lambda parameters the parser did not model
		}
	}
	for _, im := range f.AST.Imports {
		if !im.Star && im.Name() == name {
			return false // introduced by an import (possibly under an alias)
		}
	}
	if javaLangMapped[name] {
		return false // java.lang classes Kotlin maps to its own types (Integer, Object, Character...): not in any stub
	}
	if !r.platformIndexed() {
		// no JDK/platform jar: java.lang is invisible (files importing unindexed java.* are
		// skipped altogether by ImportsResolved)
		if javaLangAll[name] {
			return false
		}
	}
	if len(r.Lookup(f, t.Start, name)) > 0 {
		return false
	}
	if t.Kind == kotlin.Ident && !elsewhere && r.inReceiverLambda(f, j) {
		return false // may be a member of an implicit receiver we cannot see (builder DSLs)
	}
	return true
}

// assignStatement reports whether code token j is the target of an assignment (`x = v`, `x += v`)
// that starts a statement inside a block body, and nothing about the enclosing scopes is
// uncertain (every enclosing class is fully known, no star import of an object or class).
func (r *Resolver) assignStatement(f *File, j int) bool {
	code := f.Code()
	if j == 0 || j+1 >= len(code) || code[j+1].Kind != kotlin.Op || !assignOps[code[j+1].Text] {
		return false
	}
	p := code[j-1]
	stmt := p.Kind == kotlin.LBrace || p.Kind == kotlin.RBrace || p.Kind == kotlin.Op && (p.Text == ";" || p.Text == "->")
	if !stmt {
		stmt = f.Doc.Position(p.End).Line < f.Doc.Position(code[j].Start).Line &&
			(p.Kind == kotlin.Ident || p.Kind == kotlin.RParen || p.Kind == kotlin.RBracket || p.Kind == kotlin.IntLit ||
				p.Kind == kotlin.FloatLit || p.Kind == kotlin.StringEnd || p.Kind == kotlin.CharLit || p.Kind == kotlin.RBrace)
	}
	if !stmt {
		return false
	}
	// the innermost unmatched opener must be a `{` (not call parentheses: named arguments)
	depth := 0
	open := -1
	for k := j - 1; k >= 0 && open < 0; k-- {
		switch code[k].Kind {
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth++
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			if depth == 0 {
				open = k
			} else {
				depth--
			}
		}
	}
	if open < 0 || code[open].Kind != kotlin.LBrace {
		return false
	}
	chain := Enclosing(f, code[j].Start)
	if len(chain) == 0 {
		return false
	}
	// the name, and the Java accessors that make it a synthetic property
	name := strings.Trim(code[j].Text, "`")
	names := memberNames{name: name}
	if name[0] >= 'a' && name[0] <= 'z' {
		names.getter = "get" + strings.ToUpper(name[:1]) + name[1:] // a Java `getX()` makes the synthetic property x
	}
	for _, d := range chain {
		if d.Name == "<script>" {
			return false
		}
		if d.Receiver != "" {
			// an extension: members of its receiver are in scope, which must be fully known
			cs := r.scopedClasses(f, BaseType(d.Receiver))
			if len(cs) == 0 || strings.Contains(d.Receiver, ".") && len(cs) > 1 {
				return false
			}
			for _, c := range cs {
				if !r.completeScoped(c, 0, map[*kotlin.Decl]bool{}) || r.scopedHasMember(c, names, 0, map[*kotlin.Decl]bool{}) {
					return false
				}
			}
		}
		if IsClassLike(d) {
			if d.BodyStart == code[open].Start {
				return false // class body: a property declaration or syntax error, not an assignment
			}
			c := Target{d, f}
			if !r.completeScoped(c, 0, map[*kotlin.Decl]bool{}) || r.scopedHasMember(c, names, 0, map[*kotlin.Decl]bool{}) {
				return false
			}
		}
	}
	for _, im := range f.AST.Imports {
		if im.Star && !r.idx.hasPackage(im.Path) {
			return false // members of an object / statics of a class
		}
	}
	return true
}

// scopedHasMember reports whether the class t, one of its supertypes (resolved the way the
// declaring file sees them) or a companion object of those declares a member in names; also
// true when a supertype is unknown.
func (r *Resolver) scopedHasMember(t Target, names memberNames, depth int, seen map[*kotlin.Decl]bool) bool {
	if depth > maxDepth {
		return true
	}
	if seen[t.Decl] {
		return true
	}
	seen[t.Decl] = true
	defer delete(seen, t.Decl)
	for _, c := range t.Decl.Children {
		if names.match(c) {
			return true
		}
		if c.Kind == kotlin.KindObject && c.HasModifier("companion") {
			for _, m := range c.Children {
				if names.match(m) {
					return true
				}
			}
		}
	}
	for _, p := range t.Decl.Params {
		if p.Kind == kotlin.KindProperty && names.match(p) {
			return true
		}
	}
	for _, s := range t.Decl.Supertypes {
		name := BaseType(s)
		if name == "Any" {
			continue
		}
		cands := r.scopedClasses(t.File, name)
		for _, c := range cands {
			if seen[c.Decl] {
				// a supertype resolving back to a class on the path (`ComponentActivity : ComponentActivity`
				// of another package): every class of that name is a possible supertype
				cands = nil
				for _, o := range r.idx.typesOf(name) {
					if IsClassLike(o.Decl) && !seen[o.Decl] {
						cands = append(cands, o)
					}
				}
				break
			}
		}
		if len(cands) == 0 {
			return true
		}
		for _, c := range cands {
			if r.scopedHasMember(c, names, depth+1, seen) {
				return true
			}
		}
	}
	return false
}

// memberNames is what a member must be called to be the target of an assignment to name.
type memberNames struct{ name, getter string }

func (n memberNames) match(d *kotlin.Decl) bool {
	return d.Name == n.name || n.getter != "" && d.Name == n.getter && d.Kind == kotlin.KindFunction && len(d.Params) == 0
}

var assignOps = map[string]bool{"=": true, "+=": true, "-=": true, "*=": true, "/=": true, "%=": true}

// topLevelOnlyElsewhere reports whether every declaration of name is a top-level declaration
// in a known package that f neither is in nor imports: Kotlin cannot see it unqualified.
func (r *Resolver) topLevelOnlyElsewhere(f *File, name string) bool {
	ts := r.idx.byNameAll(name)
	if len(ts) == 0 {
		return false
	}
	for _, t := range ts {
		if t.Decl.Parent != nil || t.File == nil || r.W.IsBuiltin(t.File) {
			return false
		}
		if !r.W.IsLibrary(t.File) && !r.W.FileVisible(f, t.File) {
			continue // another KMP source set's code (androidMain seen from commonMain)
		}
		pkg := r.W.PackageOf(t.File)
		if pkg == "" || pkg == r.W.PackageOf(f) || isDefaultImport(pkg) {
			return false
		}
		for _, im := range f.AST.Imports {
			if im.Star && im.Path == pkg || !im.Star && strings.HasSuffix(im.Path, "."+name) {
				return false
			}
		}
	}
	return true
}

// inReceiverLambda reports whether code token j sits inside a lambda whose implicit receiver
// is not fully known (see lambdaReceivers): unqualified names there can be members of that
// receiver. Lambdas whose function type is known are modelled by Lookup instead.
func (r *Resolver) inReceiverLambda(f *File, j int) bool {
	_, unknown := r.lambdaReceivers(f, f.Code()[j].Start)
	return unknown
}

// ImportsResolved reports whether every import of f names something the index knows.
// When one does not, the classpath is incomplete for this file and unresolved-reference
// checks would be guesses.
func (r *Resolver) ImportsResolved(f *File) bool {
	for _, im := range f.AST.Imports {
		if im.Path == "" || !r.importResolved(im) {
			return false
		}
	}
	return true
}

// NamesCertain is the gate of the unresolved-name checks: only an unknown star import makes
// every unqualified name uncertain. An unresolved single-name import introduces just that name
// (which UnresolvedName never reports) and is reported itself (UnresolvedImport), so one typo in
// the imports of a new file does not silence the rest of it.
func (r *Resolver) NamesCertain(f *File) bool {
	for _, im := range f.AST.Imports {
		if im.Star && im.Path != "" && !r.importResolved(im) {
			return false
		}
	}
	return true
}

// javaLangMapped are java.lang classes Kotlin maps onto its own types; no stub declares them.
var javaLangMapped = map[string]bool{"Object": true, "String": true, "CharSequence": true, "Comparable": true,
	"Enum": true, "Number": true, "Throwable": true, "Integer": true, "Long": true, "Short": true, "Byte": true,
	"Double": true, "Float": true, "Boolean": true, "Character": true, "Iterable": true, "Cloneable": true, "Void": true}

// javaLangAll lists the public java.lang classes (implicitly imported on the JVM) for use when no
// JDK is indexed.
var javaLangAll = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`AbstractMethodError Appendable ArithmeticException ArrayIndexOutOfBoundsException
		ArrayStoreException AssertionError AutoCloseable Boolean BootstrapMethodError Byte CharSequence Character Class
		ClassCastException ClassCircularityError ClassFormatError ClassLoader ClassNotFoundException ClassValue
		CloneNotSupportedException Cloneable Comparable Compiler Deprecated Double Enum EnumConstantNotPresentException
		Error Exception ExceptionInInitializerError Float FunctionalInterface IllegalAccessError IllegalAccessException
		IllegalArgumentException IllegalCallerException IllegalMonitorStateException IllegalStateException
		IllegalThreadStateException IncompatibleClassChangeError IndexOutOfBoundsException InheritableThreadLocal
		InstantiationError InstantiationException Integer InternalError InterruptedException Iterable LayerInstantiationException
		LinkageError Long MatchException Math Module ModuleLayer NegativeArraySizeException NoClassDefFoundError
		NoSuchFieldError NoSuchFieldException NoSuchMethodError NoSuchMethodException NullPointerException Number
		NumberFormatException Object OutOfMemoryError Override Package Process ProcessBuilder ProcessHandle Readable Record
		ReflectiveOperationException Runnable Runtime RuntimeException RuntimePermission SafeVarargs ScopedValue
		SecurityException SecurityManager Short StackOverflowError StackTraceElement StackWalker StrictMath String
		StringBuffer StringBuilder StringIndexOutOfBoundsException StringTemplate SuppressWarnings System Thread
		ThreadDeath ThreadGroup ThreadLocal Throwable TypeNotPresentException UnknownError UnsatisfiedLinkError
		UnsupportedClassVersionError UnsupportedOperationException VerifyError VirtualMachineError Void WrongThreadException`) {
		m[w] = true
	}
	return m
}()

func (r *Resolver) importResolved(im kotlin.Import) bool {
	path := im.Path
	if im.Star {
		if r.idx.hasPackage(path) {
			return true
		}
		name := path[strings.LastIndexByte(path, '.')+1:]
		for _, t := range r.idx.declTypes(name) {
			if r.QualifiedName(t) == path {
				return true
			}
		}
		return false
	}
	pkg, name := "", path
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		pkg, name = path[:i], path[i+1:]
	}
	if generatedName(name) {
		return true
	}
	if len(r.idx.topLevelOf(pkg, name)) > 0 || r.W.hasJavaQN(path) {
		return true
	}
	for _, t := range r.idx.declTypes(name) {
		if r.QualifiedName(t) == path {
			return true
		}
	}
	// member of a class or object: a.b.Outer.member / a.b.Enum.ENTRY
	outer := pkg[strings.LastIndexByte(pkg, '.')+1:]
	for _, t := range r.idx.declTypes(outer) {
		if r.QualifiedName(t) == pkg && (r.idx.hasName(name) || r.W.IsGenerated(t.File)) {
			return true
		}
	}
	return false
}

// ImportResolvedPublic reports whether a single import names something the index knows.
func (r *Resolver) ImportResolvedPublic(im kotlin.Import) bool {
	return im.Path == "" || r.importResolved(im)
}

// mostSpecificExts drops, among extensions applicable to recv, those another extension of the
// same name overrides by having a more specific receiver (`String.trim` over `CharSequence.trim`,
// any concrete receiver over a generic `T.foo`). Other targets are kept.
func (r *Resolver) mostSpecificExts(targets []Target, recv Type) []Target {
	type ext struct {
		i       int
		recv    string // "" for a type-parameter receiver
		generic bool
	}
	var exts []ext
	for i, tg := range targets {
		d := tg.Decl
		if d.Receiver == "" || d.Kind != kotlin.KindFunction && d.Kind != kotlin.KindProperty {
			continue
		}
		pat := r.declReceiver(tg)
		switch {
		case pat.Param:
			exts = append(exts, ext{i: i, generic: true})
		case pat.Known() && r.recvCompatible(pat, recv) && pat.Name != "Any":
			exts = append(exts, ext{i: i, recv: pat.Name})
		default:
			return targets // receiver not understood: keep everything
		}
	}
	if len(exts) < 2 {
		return targets
	}
	drop := map[int]bool{}
	for _, a := range exts {
		for _, b := range exts {
			if a.i == b.i || b.generic {
				continue
			}
			if a.generic || a.recv != b.recv && r.isStrictSub(b.recv, a.recv) {
				drop[a.i] = true
			}
		}
	}
	var out []Target
	for i, tg := range targets {
		if !drop[i] {
			out = append(out, tg)
		}
	}
	return out
}

// isStrictSub reports whether class sub is a proper subtype of super (and not the other way round).
func (r *Resolver) isStrictSub(sub, super string) bool {
	if sub == super {
		return false
	}
	if _, ok := r.AsSuper(Type{Name: sub}, super); !ok {
		return false
	}
	_, back := r.AsSuper(Type{Name: super}, sub)
	return !back
}

// certainFromStartingAt is certainFrom that also requires the expression to start at code index first.
func (r *Resolver) certainFromStartingAt(f *File, j, first, depth int) (TypeRef, int, bool) {
	ref, start, ok := r.certainFrom(f, j, depth+1)
	if !ok || start != first {
		return TypeRef{}, -1, false
	}
	return ref, start, true
}

// inTypeChain reports whether the dotted name ending at code token k is the type of an
// `is` / `as` / `!is` check.
func inTypeChain(code []kotlin.Token, k int) bool {
	for k >= 2 && code[k-1].Kind == kotlin.Op && (code[k-1].Text == "." || code[k-1].Text == "?.") && code[k-2].Kind == kotlin.Ident {
		k -= 2
	}
	if k == 0 {
		return false
	}
	p := code[k-1]
	return p.Kind == kotlin.Keyword && (p.Text == "is" || p.Text == "as" || p.Text == "as?" || p.Text == "!is") ||
		p.Kind == kotlin.Op && p.Text == "!is"
}

// iterableElem maps iterable collection classes to their element type.
func (r *Resolver) iterableElem(t Type) (Type, bool) {
	if t.Nullable || !t.Known() {
		return Type{}, false
	}
	switch t.Name {
	case "IntRange", "IntProgression":
		return Type{Name: "Int"}, true
	case "LongRange", "LongProgression":
		return Type{Name: "Long"}, true
	case "CharRange", "CharProgression":
		return Type{Name: "Char"}, true
	case "Array":
		if len(t.Args) == 1 && t.Args[0].Known() {
			return t.Args[0], true
		}
		return Type{}, false
	}
	sup, ok := r.AsSuper(t, "Iterable")
	if !ok || len(sup.Args) != 1 || !sup.Args[0].Known() {
		return Type{}, false
	}
	return sup.Args[0], true
}

// certainForVar types the variable of `for (x in expr)` from the element type of expr.
func (r *Resolver) certainForVar(t Target, depth int) (TypeRef, bool) {
	f, d := t.File, t.Decl
	code := f.Code()
	idx := f.CodeIndex(d.NameStart)
	if idx < 2 || idx+2 >= len(code) || code[idx-1].Kind != kotlin.LParen || code[idx-2].Kind != kotlin.Keyword ||
		code[idx-2].Text != "for" || code[idx+1].Kind != kotlin.Keyword || code[idx+1].Text != "in" {
		return TypeRef{}, false
	}
	close := matchFwd(code, idx-1)
	if close < idx+3 {
		return TypeRef{}, false
	}
	first, last := idx+2, close-1
	// `a until b`, `a..b`, `a downTo b`: an Int range when both ends are certainly Int
	for i := first + 1; i < last; i++ {
		tk := code[i]
		rng := tk.Kind == kotlin.Op && (tk.Text == ".." || tk.Text == "..<") ||
			tk.Kind == kotlin.Ident && (tk.Text == "until" || tk.Text == "downTo")
		if !rng || r.nestedAt(code, first, i) != 0 {
			continue
		}
		lo, _, ok1 := r.certainFromStartingAt(f, i-1, first, depth)
		hi, _, ok2 := r.certainFromStartingAt(f, last, i+1, depth)
		if ok1 && ok2 && lo.Full.String() == "Int" && hi.Full.String() == "Int" {
			return TypeRef{Name: "Int", Full: Type{Name: "Int"}}, true
		}
		return TypeRef{}, false
	}
	ref, _, ok := r.certainFromStartingAt(f, last, first, depth)
	if !ok || ref.Static != nil {
		return TypeRef{}, false
	}
	el, ok := r.iterableElem(ref.Full)
	if !ok {
		return TypeRef{}, false
	}
	return TypeRef{Name: el.Name, Full: el}, true
}

// nestedAt returns the bracket nesting depth of code token i relative to token from.
func (r *Resolver) nestedAt(code []kotlin.Token, from, i int) int {
	n := 0
	for k := from; k < i; k++ {
		switch code[k].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			n++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			n--
		}
	}
	return n
}

func sameTargets(a, b []Target) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Decl != b[i].Decl {
			return false
		}
	}
	return true
}

// realClasses replaces bundled builtin stubs among ts (`class StringBuilder`) by the
// standard library's / platform's real declarations of the same name when those are indexed.
func (r *Resolver) realClasses(ts []Target) []Target {
	has := false
	for _, t := range ts {
		has = has || t.File == r.W.builtins
	}
	if !has {
		return ts
	}
	var out []Target
	for _, t := range ts {
		if t.File != r.W.builtins {
			out = append(out, t)
			continue
		}
		cc, ok := r.classCandidates(t.Decl.Name)
		if !ok {
			return ts
		}
		for _, c := range cc {
			if c.File == r.W.builtins {
				return ts
			}
		}
		out = append(out, cc...)
	}
	return out
}

// ImportableExtensions returns top-level extensions named like the identifier at code token j
// that are not visible from f but would apply to its receiver once imported (all of them when
// the receiver type is not known).
func (r *Resolver) ImportableExtensions(f *File, j int) []Target {
	code := f.Code()
	if j < 0 || j >= len(code) || !IsQualified(code, j) {
		return nil
	}
	name := strings.Trim(code[j].Text, "`")
	var closure map[string]bool
	if j >= 2 {
		if ref, ok := r.certain(f, j-2, 0); ok && ref.Name != "" {
			closure = r.typeClosure(f, ref.Name)
		}
	}
	var out []Target
	for _, t := range r.idx.extsOf(name) {
		if r.extensionVisible(f, t) {
			continue
		}
		recv := BaseType(t.Decl.Receiver)
		if closure != nil && !(closure[recv] || recv == "Any" || isTypeParam(t.Decl, recv)) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// annotationName reports whether code token j, preceded by `@`, is the name of an annotation
// (`@Composable`, `@field:Json`'s `Json` is not: only the use-site target precedes `:`), not a
// label reference (`return@forEach`, `this@Outer`).
func annotationName(f *File, code []kotlin.Token, j int) bool {
	at := code[j-1]
	if at.End != code[j].Start {
		return false
	}
	if j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == ":" && code[j+1].Start == code[j].End {
		return false // use-site target: @get:Foo
	}
	if j >= 2 && code[j-2].End == at.Start {
		return false // glued to the previous token: return@label, this@Outer, super@Outer
	}
	return true
}

// receiverDeclMismatch reports whether extension t certainly does not apply to a receiver of the
// given classes: t's receiver type resolves (in t's file) to declarations none of which is any of
// the classes or one of their supertypes. False whenever something is not pinned down.
func (r *Resolver) receiverDeclMismatch(t Target, recvClasses []Target) bool {
	if len(recvClasses) == 0 || t.File == nil {
		return false
	}
	want := r.scopedTypeClasses(t.File, t.Decl.Receiver)
	if len(want) == 0 {
		return false
	}
	wantSet := map[*kotlin.Decl]bool{}
	for _, w := range want {
		wantSet[w.Decl] = true
	}
	for _, c := range recvClasses {
		match, known := r.inheritsDecl(c, wantSet, 0, map[*kotlin.Decl]bool{})
		if match || !known {
			return false
		}
	}
	return true
}

// inheritsDecl reports whether class c is, or inherits from, one of the declarations in want;
// known is false when some supertype could not be resolved.
func (r *Resolver) inheritsDecl(c Target, want map[*kotlin.Decl]bool, depth int, seen map[*kotlin.Decl]bool) (match, known bool) {
	if want[c.Decl] {
		return true, true
	}
	if depth > maxDepth || c.File == nil {
		return false, false
	}
	if seen[c.Decl] {
		return false, true
	}
	seen[c.Decl] = true
	for _, s := range c.Decl.Supertypes {
		if BaseType(s) == "Any" {
			continue
		}
		sup := r.scopedTypeClasses(c.File, s)
		if len(sup) == 0 {
			return false, false
		}
		for _, st := range sup {
			m, k := r.inheritsDecl(st, want, depth+1, seen)
			if m {
				return true, true
			}
			if !k {
				return false, false
			}
		}
	}
	return false, true
}
