package analysis

import (
	"sort"
	"strings"

	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

// Code returns the file's non-comment, non-newline tokens.
func (f *File) Code() []kotlin.Token {
	if f.code == nil {
		f.code = make([]kotlin.Token, 0, len(f.AST.Tokens))
		for _, t := range f.AST.Tokens {
			if t.Kind != kotlin.Newline && !t.IsComment() {
				f.code = append(f.code, t)
			}
		}
		f.declAt = map[int]*kotlin.Decl{}
		f.AST.Walk(func(d *kotlin.Decl) bool {
			if d.Name != "" && !d.Implicit && d.NameEnd > d.NameStart {
				if _, ok := f.declAt[d.NameStart]; !ok {
					f.declAt[d.NameStart] = d
				}
			}
			return true
		})
	}
	return f.code
}

// DeclAtName returns the declaration whose name starts at off.
func (f *File) DeclAtName(off int) *kotlin.Decl {
	f.Code()
	return f.declAt[off]
}

// CodeIndex returns the index of the code token containing (or ending at) off.
func (f *File) CodeIndex(off int) int {
	code := f.Code()
	lo, hi := 0, len(code)-1
	for lo <= hi {
		m := (lo + hi) / 2
		if off < code[m].Start {
			hi = m - 1
		} else if off >= code[m].End {
			lo = m + 1
		} else {
			return m
		}
	}
	if hi >= 0 && code[hi].End == off {
		return hi
	}
	return -1
}

// IsClassLike reports whether d declares a class, interface or object.
func IsClassLike(d *kotlin.Decl) bool {
	return d.Kind == kotlin.KindClass || d.Kind == kotlin.KindInterface || d.Kind == kotlin.KindObject || d.Kind == kotlin.KindEnumEntry
}

// Enclosing returns the chain of declarations containing off (outermost first).
func Enclosing(f *File, off int) []*kotlin.Decl {
	var chain []*kotlin.Decl
	ds := f.AST.Decls
	for {
		var found *kotlin.Decl
		for _, d := range ds {
			if d.Kind == kotlin.KindInit && d.Name == "<script>" {
				continue
			}
			if d.Start <= off && off <= d.End && d.End > d.Start {
				found = d
			}
		}
		if found == nil {
			// script container
			if len(chain) == 0 {
				for _, d := range f.AST.Decls {
					if d.Name == "<script>" {
						found = d
					}
				}
				if found == nil {
					return chain
				}
			} else {
				return chain
			}
		}
		chain = append(chain, found)
		var next []*kotlin.Decl
		next = append(next, found.Children...)
		for _, l := range found.Locals {
			if l.Kind == kotlin.KindFunction || IsClassLike(l) || l.Kind == kotlin.KindProperty {
				next = append(next, l)
			}
		}
		if found.Name == "<script>" {
			ds = next
			continue
		}
		ds = next
		if len(ds) == 0 {
			return chain
		}
	}
}

// BaseType extracts a simple class name from a type expression: `List<Int>?` -> List, `a.b.C` -> C.
func BaseType(t string) string {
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
		return "" // function type
	}
	if i := strings.IndexByte(t, '<'); i >= 0 {
		t = t[:i]
	}
	if i := strings.IndexAny(t, "?& "); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		t = t[i+1:]
	}
	return strings.Trim(t, "`")
}

const maxDepth = 12

// Resolver resolves names within a workspace.
type Resolver struct {
	W       *Workspace
	idx     *index
	depth   int
	lam     map[*File]*fileLam         // per-file lambda model (see lambda.go)
	noSuper map[string]bool            // memo of failed supertype views (see types.go)
	scoped  map[scopedKey][]Target     // memo of scopedClasses
	compl   map[*kotlin.Decl]bool      // memo of complete
	bodies  map[*kotlin.Decl]*bodyMemo // memo of certainBodyRef
	synth   map[synKey]*kotlin.Decl    // memo of syntheticMembers
	tmOrig  map[string]tmClass         // memo of classOrigin
	selfSup map[*kotlin.Decl][]Target  // memo of selfNamedSupers
	// wantAlts asks certainNameSite to leave the per-declaration results of a call whose
	// overloads disagree on the result type in alts (see UnresolvedMember).
	wantAlts   bool
	impMembers map[string][]Target // memo of importedMembers
	alts       []TypeRef
	altsAt     int // code index of the callee the alts belong to
}

// NewResolver creates a resolver bound to the current index.
func (w *Workspace) NewResolver() *Resolver { return &Resolver{W: w, idx: w.index()} }

// LookupType finds class-like declarations (and typealiases) by simple name, preferring nearby files.
func (r *Resolver) LookupType(from *File, name string) []Target {
	if name == "" {
		return nil
	}
	ts := r.visibleFrom(from, r.idx.typesOf(name))
	// a class declared inside a function body is nameable only from its own file; when some other
	// declaration shares the name, which one is meant depends on the use site: all of them
	local := false
	for _, t := range ts {
		local = local || localDecl(t.Decl)
	}
	if local {
		var keep []Target
		other := false
		for _, t := range ts {
			if localDecl(t.Decl) {
				if t.File == from {
					keep = append(keep, t)
				}
			} else {
				other = true
				keep = append(keep, t)
			}
		}
		if other {
			return r.followAliases(keep)
		}
		ts = keep
	}
	if len(ts) <= 1 || from == nil {
		return r.followAliases(ts)
	}
	// rank: same file, same package, imported, builtins, others
	pkg := r.W.PackageOf(from)
	var same, pkgs, imported, builtin, defaults, other, nested []Target
	for _, t := range ts {
		// a nested class is nameable by its simple name only inside its outer class (and
		// subclasses) or when imported by name; where that is depends on the use site
		isNested := t.Decl.Parent != nil && IsClassLike(t.Decl.Parent) && !r.importsByName(from, t)
		switch {
		case isNested && (t.File == from || r.W.PackageOf(t.File) == pkg):
			nested = append(nested, t)
		case t.File == from:
			same = append(same, t)
		case r.W.PackageOf(t.File) == pkg:
			pkgs = append(pkgs, t)
		case r.isImported(from, t):
			imported = append(imported, t)
		case t.File == r.W.builtins:
			builtin = append(builtin, t)
		case isDefaultImport(r.W.PackageOf(t.File)):
			defaults = append(defaults, t)
		default:
			other = append(other, t)
		}
	}
	// the standard library's own declarations (when indexed) are complete; the bundled stubs are not
	for _, group := range [][]Target{same, pkgs, imported, defaults, builtin} {
		if len(group) > 0 {
			// with a nested class of that name nearby, either may be meant
			return r.followAliases(append(group, nested...))
		}
	}
	if len(nested) > 0 {
		return r.followAliases(nested)
	}
	return r.followAliases(other)
}

// importsByName reports whether from imports the declaration t by its own name (`import
// a.Outer.Inner`), not just its package.
func (r *Resolver) importsByName(from *File, t Target) bool {
	q := r.QualifiedName(t)
	for _, im := range from.AST.Imports {
		if !im.Star && im.Path == q || im.Star && t.Decl.Parent != nil && im.Path+"."+t.Decl.Name == q {
			return true
		}
	}
	return false
}

func (r *Resolver) followAliases(ts []Target) []Target {
	var out []Target
	for _, t := range ts {
		if t.Decl.Kind == kotlin.KindTypeAlias && BaseType(t.Decl.Type) == t.Decl.Name {
			// `typealias ArrayList<E> = ArrayList<E>`: the same-named platform class (java.util.ArrayList)
			var real, stub []Target
			for _, c := range r.idx.typesOf(t.Decl.Name) {
				switch {
				case !IsClassLike(c.Decl):
				case c.File == r.W.builtins:
					stub = append(stub, c)
				case r.W.PackageOf(c.File) == "java.util" || r.W.PackageOf(c.File) == "java.lang":
					real = append(real, c)
				}
			}
			if len(real) == 0 {
				real = stub
			}
			if len(real) > 0 {
				out = append(out, real...)
				continue
			}
		}
		if t.Decl.Kind == kotlin.KindTypeAlias && r.depth < maxDepth {
			r.depth++
			if real := r.LookupType(t.File, BaseType(t.Decl.Type)); len(real) > 0 {
				out = append(out, real...)
				r.depth--
				continue
			}
			r.depth--
		}
		out = append(out, t)
	}
	return out
}

func (r *Resolver) isImported(from *File, t Target) bool {
	pkg := r.W.PackageOf(t.File)
	for _, im := range from.AST.Imports {
		if im.Star && im.Path == pkg {
			return true
		}
		if n := t.Decl.Name; !im.Star && len(im.Path) > len(n) && im.Path[len(im.Path)-len(n)-1] == '.' && strings.HasSuffix(im.Path, n) {
			// the import must name this declaration (pkg.Name or pkg.Outer.Name)
			// (declarations of the default package cannot be imported)
			if pkg != "" && strings.HasPrefix(im.Path, pkg+".") {
				return true
			}
		}
	}
	return false
}

var defaultImportSet = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range DefaultImports {
		m[p] = true
	}
	return m
}()

func isDefaultImport(pkg string) bool { return defaultImportSet[pkg] }

// IsDefaultImportPkg reports whether pkg is implicitly imported into every Kotlin file.
func IsDefaultImportPkg(pkg string) bool { return defaultImportSet[pkg] }

// Members returns the members of a class-like declaration, including inherited ones.
func (r *Resolver) Members(t Target) []Target {
	var out []Target
	seen := map[*kotlin.Decl]bool{}
	var walk func(t Target, depth int)
	walk = func(t Target, depth int) {
		if seen[t.Decl] || depth > maxDepth {
			return
		}
		seen[t.Decl] = true
		for _, c := range t.Decl.Children {
			out = append(out, Target{c, t.File})
		}
		supers := t.Decl.Supertypes
		if t.Decl.Kind == kotlin.KindEnumEntry && t.Decl.Parent != nil {
			walk(Target{t.Decl.Parent, t.File}, depth+1)
		}
		for _, s := range supers {
			if strings.Contains(qualifiedTypeName(s), ".") {
				// `WorkRequest.Builder<…>`: resolve the qualified name, not just `Builder`
				var q []Target
				for _, st := range r.scopedTypeClasses(t.File, s) {
					if st.Decl != t.Decl {
						q = append(q, st)
					}
				}
				if len(q) > 0 {
					for _, st := range q {
						walk(st, depth+1)
					}
					continue
				}
			}
			sts := r.LookupType(t.File, BaseType(s))
			for _, st := range sts {
				if seen[st.Decl] && st.Decl != t.Decl {
					continue
				}
				if st.Decl == t.Decl && r.W.IsLibrary(t.File) {
					// `androidx.activity.ComponentActivity : androidx.core.app.ComponentActivity`: the simple
					// name resolves back to the class itself; the supertype is another class of that name
					sts = r.selfNamedSupers(t.Decl, BaseType(s))
					break
				}
			}
			for _, st := range sts {
				if IsClassLike(st.Decl) {
					walk(st, depth+1)
				}
			}
		}
	}
	walk(t, 0)
	if t.Decl.Name != "Any" {
		for _, a := range r.idx.typesOf("Any") {
			if a.File == r.W.builtins {
				for _, c := range a.Decl.Children {
					out = append(out, Target{c, a.File})
				}
			}
		}
	}
	return out
}

// selfNamedSupers returns the classes named name other than d (a supertype of d that shares d's
// simple name), cached per class.
func (r *Resolver) selfNamedSupers(d *kotlin.Decl, name string) []Target {
	if v, ok := r.selfSup[d]; ok {
		return v
	}
	var out []Target
	for _, o := range r.idx.typesOf(name) {
		if IsClassLike(o.Decl) && o.Decl != d {
			out = append(out, o)
		}
	}
	if len(out) > 4 {
		out = nil
	}
	if r.selfSup == nil {
		r.selfSup = map[*kotlin.Decl][]Target{}
	}
	r.selfSup[d] = out
	return out
}

// StaticMembers returns what `Type.x` can access: nested types, enum entries, companion members,
// or all members for objects.
func (r *Resolver) StaticMembers(t Target) []Target {
	if t.Decl.Kind == kotlin.KindObject {
		return r.Members(t)
	}
	var out []Target
	for _, c := range t.Decl.Children {
		switch {
		case c.Kind == kotlin.KindEnumEntry || IsClassLike(c) || c.Kind == kotlin.KindTypeAlias:
			out = append(out, Target{c, t.File})
			if c.Kind == kotlin.KindObject && c.HasModifier("companion") {
				for _, m := range r.Members(Target{c, t.File}) {
					out = append(out, m)
				}
			}
		}
	}
	if t.Decl.HasModifier("enum") {
		for _, n := range []string{"entries", "valueOf", "values"} {
			out = append(out, Target{synthetic(n, t.Decl), t.File})
		}
	}
	if r.W.IsLibrary(t.File) {
		// Java statics (stubbed as companion members) are reachable through a subclass or an
		// implementing class: `FrameLayout.LayoutParams.WRAP_CONTENT`, `AlertDialog.BUTTON_POSITIVE`
		out = append(out, r.inheritedStatics(t, 0, map[*kotlin.Decl]bool{t.Decl: true})...)
	}
	return out
}

func (r *Resolver) inheritedStatics(t Target, depth int, seen map[*kotlin.Decl]bool) []Target {
	if depth > maxDepth {
		return nil
	}
	var out []Target
	for _, s := range t.Decl.Supertypes {
		for _, c := range r.scopedTypeClasses(t.File, s) {
			if seen[c.Decl] || !r.W.IsLibrary(c.File) {
				continue
			}
			seen[c.Decl] = true
			for _, ch := range c.Decl.Children {
				if ch.Kind == kotlin.KindObject && ch.HasModifier("companion") {
					out = append(out, r.Members(Target{ch, c.File})...)
				}
			}
			out = append(out, r.inheritedStatics(c, depth+1, seen)...)
		}
	}
	return out
}

var synthetics = map[string]*kotlin.Decl{}

func synthetic(name string, enum *kotlin.Decl) *kotlin.Decl {
	key := name + "\x00" + enum.Name
	if d, ok := synthetics[key]; ok {
		return d
	}
	d := &kotlin.Decl{Name: name, Kind: kotlin.KindProperty, Implicit: true, BodyStart: -1, BodyEnd: -1, Parent: enum}
	switch name {
	case "entries":
		d.Type = "EnumEntries<" + enum.Name + ">"
		d.Doc = "Returns an immutable list of all enum entries, in the order they're declared (Kotlin 1.9+)."
	case "valueOf":
		d.Kind = kotlin.KindFunction
		d.Type = enum.Name
		d.Params = []*kotlin.Decl{{Name: "value", Kind: kotlin.KindParameter, Type: "String", Parent: d, BodyStart: -1, BodyEnd: -1}}
		d.Doc = "Returns the enum constant with the specified name."
	case "values":
		d.Kind = kotlin.KindFunction
		d.Type = "Array<" + enum.Name + ">"
		d.Doc = "Returns an array of the enum constants. Prefer `entries`."
	}
	synthetics[key] = d
	return d
}

// Extensions returns extension declarations applicable to a type (by name, with supertypes).
func (r *Resolver) Extensions(from *File, typeName string, name string) []Target {
	types := r.typeClosure(from, typeName)
	var out []Target
	consider := func(t Target) {
		recv := BaseType(t.Decl.Receiver)
		generic := false
		for _, tp := range t.Decl.TypeParams {
			if tp.Name == recv {
				generic = true
			}
		}
		if generic || types[recv] {
			out = append(out, t)
		}
	}
	if name != "" {
		for _, t := range r.visibleFrom(from, r.idx.extsOf(name)) {
			consider(t)
		}
		return out
	}
	for _, part := range r.idx.parts() {
		for _, ts := range part.exts {
			for _, t := range ts {
				consider(t)
			}
		}
	}
	return byName(out)
}

// byName puts targets that were collected from a map of names into an order that is the same in
// every run: by name, and those of one name as the index has them (project first, then by file).
func byName(ts []Target) []Target {
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].Decl.Name < ts[j].Decl.Name })
	return ts
}

func (r *Resolver) typeClosure(from *File, typeName string) map[string]bool {
	set := map[string]bool{}
	var walk func(name string, depth int)
	walk = func(name string, depth int) {
		if name == "" || set[name] || depth > maxDepth {
			return
		}
		set[name] = true
		for _, t := range r.LookupType(from, name) {
			for _, s := range t.Decl.Supertypes {
				walk(BaseType(s), depth+1)
			}
		}
	}
	walk(typeName, 0)
	set["Any"] = true
	return set
}

// TypeOf returns the simple type name of a value declaration (best effort, "" if unknown).
func (r *Resolver) TypeOf(t Target) string {
	d := t.Decl
	switch {
	case d.Kind == kotlin.KindObject:
		return d.Name
	case d.Kind == kotlin.KindEnumEntry:
		if d.Parent != nil {
			return d.Parent.Name
		}
		return d.Type
	case IsClassLike(d):
		return d.Name
	}
	if d.Type != "" {
		bt := BaseType(d.Type)
		// a type parameter of the declaration or of an enclosing class is not a class name
		for p := d; p != nil; p = p.Parent {
			if isTypeParam(p, bt) {
				return ""
			}
		}
		return bt
	}
	if d.Kind == kotlin.KindFunction && d.Initializer == "" {
		if d.BodyStart >= 0 {
			return "Unit"
		}
		return ""
	}
	if d.Kind == kotlin.KindConstructor && d.Parent != nil {
		return d.Parent.Name
	}
	if r.depth > maxDepth || t.File == nil {
		return ""
	}
	if d.Delegated {
		return "" // `by` delegates: the type comes from getValue, which is not modelled
	}
	if d.Kind == kotlin.KindLocalVariable && strings.HasPrefix(d.Initializer, "for:") {
		return ""
	}
	if d.BodyStart >= 0 && d.BodyEnd > d.BodyStart {
		code := t.File.Code()
		j := t.File.CodeIndex(d.BodyEnd)
		if j >= 0 && code[j].End == d.BodyEnd {
			r.depth++
			defer func() { r.depth-- }()
			// `by lazy { ... }` delegate
			if strings.HasPrefix(d.Initializer, "lazy") {
				return ""
			}
			return r.ExprTypeEndingAt(t.File, j).Name
		}
	}
	return ""
}

// TypeRef describes the type of an expression.
type TypeRef struct {
	Name   string  // simple type name
	Static *Target // when the expression names a type itself (e.g. `Color` in `Color.RED`)
	Full   Type    // full type (type arguments, nullability) when the certain-typing could determine it
	// Scoped: the class declarations Name denotes as seen from the file that declared the
	// expression's type (nil when not determined); simple names are ambiguous across libraries.
	Scoped []Target
	// Declared: Full is exactly the type written in a declaration of the project (no type
	// parameter substituted, nothing inferred), so its type arguments are not subject to the
	// expected-type driven inference of generic calls.
	Declared bool
}

// ExprTypeEndingAt infers the type of the postfix expression ending at code token j.
func (r *Resolver) ExprTypeEndingAt(f *File, j int) TypeRef {
	code := f.Code()
	if j < 0 || j >= len(code) || r.depth > maxDepth {
		return TypeRef{}
	}
	r.depth++
	defer func() { r.depth-- }()
	t := code[j]
	switch t.Kind {
	case kotlin.StringEnd:
		return TypeRef{Name: "String"}
	case kotlin.IntLit:
		switch {
		case strings.HasSuffix(t.Text, "uL") || strings.HasSuffix(t.Text, "UL"):
			return TypeRef{Name: "ULong"}
		case strings.HasSuffix(t.Text, "L"):
			return TypeRef{Name: "Long"}
		case strings.ContainsAny(t.Text[len(t.Text)-1:], "uU"):
			return TypeRef{Name: "UInt"}
		}
		return TypeRef{Name: "Int"}
	case kotlin.FloatLit:
		if strings.HasSuffix(t.Text, "f") || strings.HasSuffix(t.Text, "F") {
			return TypeRef{Name: "Float"}
		}
		return TypeRef{Name: "Double"}
	case kotlin.CharLit:
		return TypeRef{Name: "Char"}
	case kotlin.Keyword:
		switch t.Text {
		case "true", "false":
			return TypeRef{Name: "Boolean"}
		case "this":
			return TypeRef{Name: r.thisType(f, t.Start)}
		case "null":
			return TypeRef{Name: "Nothing"}
		}
	case kotlin.Op:
		if t.Text == "!!" {
			return r.ExprTypeEndingAt(f, j-1)
		}
	case kotlin.RParen:
		open := matchBack(code, j)
		if open > 0 && code[open-1].Kind == kotlin.Ident {
			// call: resolve callee
			targets := r.resolveIdentAt(f, open-1)
			for _, tg := range targets {
				if IsClassLike(tg.Decl) {
					return TypeRef{Name: tg.Decl.Name}
				}
				if tg.Decl.Kind == kotlin.KindTypeAlias {
					return TypeRef{Name: BaseType(tg.Decl.Type)}
				}
				if tg.Decl.Kind == kotlin.KindFunction || tg.Decl.Kind == kotlin.KindConstructor {
					rt := r.TypeOf(tg)
					if isTypeParam(tg.Decl, rt) {
						return TypeRef{}
					}
					return TypeRef{Name: rt}
				}
			}
			if len(targets) == 0 && isUpper(code[open-1].Text) {
				return TypeRef{Name: code[open-1].Text}
			}
		}
		if open >= 0 && open > 0 && code[open-1].Kind == kotlin.Op && code[open-1].Text == ">" {
			// generic call foo<T>(...)
			lt := matchAngleBack(code, open-1)
			if lt > 0 && code[lt-1].Kind == kotlin.Ident {
				for _, tg := range r.resolveIdentAt(f, lt-1) {
					if IsClassLike(tg.Decl) {
						return TypeRef{Name: tg.Decl.Name}
					}
					return TypeRef{Name: r.TypeOf(tg)}
				}
			}
		}
		if open >= 0 && (open == 0 || code[open-1].Kind != kotlin.Ident) {
			// parenthesized expression
			return r.ExprTypeEndingAt(f, j-1)
		}
	case kotlin.Ident:
		targets := r.resolveIdentAt(f, j)
		for _, tg := range targets {
			if IsClassLike(tg.Decl) && tg.Decl.Kind != kotlin.KindEnumEntry && tg.Decl.Kind != kotlin.KindObject {
				tt := tg
				return TypeRef{Name: tg.Decl.Name, Static: &tt}
			}
			if tg.Decl.Kind == kotlin.KindObject {
				tt := tg
				return TypeRef{Name: tg.Decl.Name, Static: &tt}
			}
			if tg.Decl.Kind == kotlin.KindLambdaParam && tg.Decl.Type == "" {
				// `it` and untyped lambda parameters: from the lambda's function type
				if lt := r.lambdaParamType(tg.File, tg.Decl); lt.Known() {
					return TypeRef{Name: lt.Name, Full: lt}
				}
				return TypeRef{}
			}
			return TypeRef{Name: r.TypeOf(tg)}
		}
	}
	return TypeRef{}
}

func isTypeParam(d *kotlin.Decl, name string) bool {
	for _, tp := range d.TypeParams {
		if tp.Name == name {
			return true
		}
	}
	return false
}

func isUpper(s string) bool { return s != "" && s[0] >= 'A' && s[0] <= 'Z' }

func matchBack(code []kotlin.Token, j int) int {
	depth := 0
	for k := j; k >= 0; k-- {
		switch code[k].Kind {
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth++
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
}

func matchAngleBack(code []kotlin.Token, j int) int {
	depth := 0
	for k := j; k >= 0; k-- {
		if code[k].Kind == kotlin.Op {
			switch code[k].Text {
			case ">":
				depth++
			case "<":
				depth--
				if depth == 0 {
					return k
				}
			}
		}
		if code[k].Kind == kotlin.LBrace || code[k].Kind == kotlin.RBrace {
			return -1
		}
	}
	return -1
}

// thisType returns the type `this` refers to at off ("" if unknown): the innermost implicit
// receiver among receiver lambdas, extension functions and classes.
func (r *Resolver) thisType(f *File, off int) string {
	if ts, _, lead := r.implicitThisesLead(f, off); lead {
		return ts[0].Name
	}
	return ""
}

// IsQualified reports whether code token j is preceded by `.`, `?.` or `X::`.
func IsQualified(code []kotlin.Token, j int) bool {
	if j <= 0 {
		return false
	}
	p := code[j-1]
	if p.Kind != kotlin.Op {
		return false
	}
	switch p.Text {
	case ".", "?.":
		return true
	case "::":
		return j >= 2 && (code[j-2].Kind == kotlin.Ident || code[j-2].Kind == kotlin.RParen || code[j-2].Kind == kotlin.Keyword && code[j-2].Text == "this")
	}
	return false
}

// resolveIdentAt resolves the identifier at code index j.
func (r *Resolver) resolveIdentAt(f *File, j int) []Target {
	code := f.Code()
	t := code[j]
	name := strings.Trim(t.Text, "`")
	if t.Kind == kotlin.TemplateShort {
		name = strings.Trim(strings.TrimLeft(t.Text, "$"), "`")
	}
	if d := f.DeclAtName(t.Start); d != nil && (t.Kind == kotlin.Ident) {
		return []Target{{d, f}}
	}
	if IsQualified(code, j) {
		return r.qualifiedTargets(f, j, r.ExprTypeEndingAt(f, j-2))
	}
	// named argument: foo(name = value)
	if j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == "=" && j > 0 &&
		(code[j-1].Kind == kotlin.LParen || code[j-1].Text == ",") {
		if open := enclosingParen(code, j); open > 0 && code[open-1].Kind == kotlin.Ident {
			for _, fn := range r.resolveIdentAt(f, open-1) {
				params := fn.Decl.Params
				if IsClassLike(fn.Decl) {
					params = fn.Decl.Params
				}
				for _, p := range params {
					if p.Name == name {
						return []Target{{p, fn.File}}
					}
				}
			}
		}
	}
	return r.Lookup(f, t.Start, name)
}

// qualifiedTargets resolves the name at code index j, qualified by an expression of type recv.
func (r *Resolver) qualifiedTargets(f *File, j int, recv TypeRef) []Target {
	code := f.Code()
	name := strings.Trim(code[j].Text, "`")
	out := r.MemberLookup(f, recv, name)
	if len(out) == 0 || onlyGeneric(out) {
		if m := r.scopeMemberExts(f, j, recv, name); len(m) > 0 {
			return m
		}
	}
	if (len(out) == 0 || onlyGeneric(out)) && code[j-2].Kind == kotlin.Ident {
		// smart casts: look back for `is T` / `as T` checks in the enclosing body
		for _, typ := range r.smartCastTypes(f, j-2) {
			if m := r.MemberLookup(f, TypeRef{Name: typ}, name); len(m) > 0 && !onlyGeneric(m) {
				return m
			}
		}
	}
	return out
}

func enclosingParen(code []kotlin.Token, j int) int {
	depth := 0
	for k := j - 1; k >= 0; k-- {
		switch code[k].Kind {
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace:
			depth++
		case kotlin.LParen:
			if depth == 0 {
				return k
			}
			depth--
		case kotlin.LBracket, kotlin.LBrace:
			if depth == 0 {
				return -1
			}
			depth--
		}
	}
	return -1
}

// MemberLookup finds `name` as a member of the receiver type.
func (r *Resolver) MemberLookup(f *File, recv TypeRef, name string) []Target {
	var out []Target
	if recv.Static != nil {
		for _, m := range r.StaticMembers(*recv.Static) {
			if m.Decl.Name == name {
				out = append(out, m)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if recv.Name != "" {
		cts := recv.Scoped // the type as its declaring file sees it: simple names are ambiguous
		if len(cts) == 0 {
			cts = r.LookupType(f, recv.Name)
		}
		for _, ct := range cts {
			if !IsClassLike(ct.Decl) {
				continue
			}
			for _, m := range r.Members(ct) {
				if m.Decl.Name == name {
					out = append(out, m)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		// data class `copy`/`componentN`, enum `name`/`ordinal`
		if len(cts) == 1 && IsClassLike(cts[0].Decl) {
			if syn := r.syntheticOf(cts[0], name); len(syn) > 0 {
				return syn
			}
		}
		out = r.Extensions(f, recv.Name, name)
		if len(out) > 0 {
			return out
		}
	}
	// unknown receiver: fall back to generic extensions (let/apply/...) only
	for _, t := range r.idx.extsOf(name) {
		if isTypeParam(t.Decl, BaseType(t.Decl.Receiver)) {
			out = append(out, t)
		}
	}
	if recv.Name == "" && recv.Static == nil && len(out) == 0 {
		// last resort: extension with that name on anything
		out = append(out, r.idx.extsOf(name)...)
	}
	return out
}

// Lookup resolves an unqualified name visible at off.
func (r *Resolver) Lookup(f *File, off int, name string) []Target {
	chain := Enclosing(f, off)
	lrs, _ := r.lambdaReceivers(f, off)
	for k := len(chain) - 1; k >= 0; k-- {
		d := chain[k]
		var best *kotlin.Decl
		for _, l := range d.Locals {
			if l.Name == name && l.ScopeStart <= off && off <= l.ScopeEnd && l.ScopeEnd > l.ScopeStart {
				if best == nil || l.ScopeStart >= best.ScopeStart {
					best = l
				}
			}
		}
		if best != nil {
			return []Target{{best, f}}
		}
		// implicit receivers of lambdas inside this declaration (`Row { weight }`)
		for len(lrs) > 0 && lrs[0].pos >= declBodyPos(d) {
			if m := r.receiverMembers(f, lrs[0].T, name); len(m) > 0 {
				return dedup(m)
			}
			lrs = lrs[1:]
		}
		var out []Target
		for _, group := range [][]*kotlin.Decl{d.Params, d.ContextParams, d.TypeParams} {
			for _, p := range group {
				if p.Name == name {
					out = append(out, Target{p, f})
				}
			}
		}
		if len(out) > 0 {
			return out
		}
		// class members are only in scope inside the body (not in supertype arguments)
		if IsClassLike(d) && d.BodyStart >= 0 && off > d.BodyStart {
			for _, m := range r.Members(Target{d, f}) {
				if m.Decl.Name == name {
					out = append(out, m)
				}
			}
			for _, m := range r.StaticMembers(Target{d, f}) {
				if m.Decl.Name == name {
					out = append(out, m)
				}
			}
			if len(out) > 0 {
				return dedup(out)
			}
		}
		if d.Receiver != "" {
			if out = r.MemberLookup(f, TypeRef{Name: BaseType(d.Receiver)}, name); len(out) > 0 && !onlyGeneric(out) {
				return out
			}
			out = nil
		}
	}
	for _, lr := range lrs {
		if m := r.receiverMembers(f, lr.T, name); len(m) > 0 {
			return dedup(m)
		}
	}
	return r.lookupTopLevel(f, name)
}

// declBodyPos is the offset from which d's body (and its lambdas) starts.
func declBodyPos(d *kotlin.Decl) int {
	if d.BodyStart >= 0 {
		return d.BodyStart
	}
	return d.Start
}

func onlyGeneric(ts []Target) bool {
	for _, t := range ts {
		if !isTypeParam(t.Decl, BaseType(t.Decl.Receiver)) {
			return false
		}
	}
	return true
}

func dedup(ts []Target) []Target {
	seen := map[*kotlin.Decl]bool{}
	out := ts[:0]
	for _, t := range ts {
		if !seen[t.Decl] {
			seen[t.Decl] = true
			out = append(out, t)
		}
	}
	return out
}

// importedMembers resolves `import a.b.Outer.member`: the functions and properties of the class or
// object Outer (or its companion) named member.
func (r *Resolver) importedMembers(path string) []Target {
	if v, ok := r.impMembers[path]; ok {
		return v
	}
	var out []Target
	i := strings.LastIndexByte(path, '.')
	if i > 0 {
		owner, orig := path[:i], path[i+1:]
		outer := owner[strings.LastIndexByte(owner, '.')+1:]
		for _, t := range r.idx.declTypes(outer) {
			if !IsClassLike(t.Decl) || r.QualifiedName(t) != owner {
				continue
			}
			for _, m := range r.StaticMembers(t) {
				if m.Decl.Name == orig && (m.Decl.Kind == kotlin.KindFunction || m.Decl.Kind == kotlin.KindProperty) {
					out = append(out, m)
				}
			}
		}
	}
	if r.impMembers == nil {
		r.impMembers = map[string][]Target{}
	}
	r.impMembers[path] = out
	return out
}

func (r *Resolver) lookupTopLevel(f *File, name string) []Target {
	var out []Target
	for _, d := range f.AST.Decls {
		if d.Name == name {
			out = append(out, Target{d, f})
		}
	}
	if len(out) > 0 {
		return out
	}
	// explicit imports (incl. aliases)
	for _, im := range f.AST.Imports {
		if im.Star || im.Name() != name {
			continue
		}
		orig := im.Path[strings.LastIndexByte(im.Path, '.')+1:]
		pkg := ""
		if i := strings.LastIndexByte(im.Path, '.'); i >= 0 {
			pkg = im.Path[:i]
		}
		out = append(out, r.visibleFrom(f, r.idx.topLevelOf(pkg, orig))...)
		if len(out) == 0 {
			// nested class import: a.b.Outer.Inner
			for _, t := range r.idx.declTypes(orig) {
				if strings.HasSuffix(r.QualifiedName(t), "."+orig) && strings.HasPrefix(im.Path, r.W.PackageOf(t.File)) {
					out = append(out, t)
				}
			}
		}
		if len(out) == 0 && pkg != "" {
			out = r.importedMembers(im.Path)
		}
		if len(out) > 0 {
			return out
		}
	}
	pkg := r.W.PackageOf(f)
	for _, t := range r.visibleFrom(f, r.idx.topLevelOf(pkg, name)) {
		if t.File != f {
			out = append(out, t)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, im := range f.AST.Imports {
		if im.Star {
			out = append(out, r.visibleFrom(f, r.idx.topLevelOf(im.Path, name))...)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, p := range DefaultImports {
		for _, t := range r.visibleFrom(f, r.idx.topLevelOf(p, name)) {
			if t.Decl.Receiver == "" {
				out = append(out, t)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return out
}

// Visible returns all declarations visible (unqualified) at off. Inner scopes come first.
func (r *Resolver) Visible(f *File, off int) []Target {
	var out []Target
	seen := map[string]bool{}
	add := func(t Target) {
		if t.Decl.Name == "" || t.Decl.Name == "<script>" || t.Decl.Kind == kotlin.KindInit {
			return
		}
		key := t.Decl.Name + "\x00" + t.Decl.Signature()
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, t)
	}
	chain := Enclosing(f, off)
	lrs, _ := r.lambdaReceivers(f, off)
	for k := len(chain) - 1; k >= 0; k-- {
		d := chain[k]
		for i := len(d.Locals) - 1; i >= 0; i-- {
			l := d.Locals[i]
			if l.ScopeStart <= off && off <= l.ScopeEnd && l.ScopeEnd > l.ScopeStart {
				add(Target{l, f})
			}
		}
		for len(lrs) > 0 && lrs[0].pos >= declBodyPos(d) {
			for _, m := range r.receiverMembers(f, lrs[0].T, "") {
				add(m)
			}
			lrs = lrs[1:]
		}
		for _, group := range [][]*kotlin.Decl{d.Params, d.ContextParams, d.TypeParams} {
			for _, p := range group {
				add(Target{p, f})
			}
		}
		if IsClassLike(d) && d.BodyStart >= 0 && off > d.BodyStart {
			for _, m := range r.Members(Target{d, f}) {
				add(m)
			}
			for _, m := range r.StaticMembers(Target{d, f}) {
				add(m)
			}
		}
		if d.Receiver != "" {
			for _, ct := range r.LookupType(f, BaseType(d.Receiver)) {
				if IsClassLike(ct.Decl) {
					for _, m := range r.Members(ct) {
						add(m)
					}
				}
			}
		}
	}
	for _, lr := range lrs {
		for _, m := range r.receiverMembers(f, lr.T, "") {
			add(m)
		}
	}
	for _, d := range f.AST.Decls {
		add(Target{d, f})
	}
	pkg := r.W.PackageOf(f)
	starred := map[string]bool{pkg: true}
	for p := range defaultImportSet {
		starred[p] = true
	}
	for _, im := range f.AST.Imports {
		if im.Star {
			starred[im.Path] = true
		}
	}
	for _, part := range r.idx.parts() {
		var keys []string
		for key := range part.topLevel {
			if p, _, _ := strings.Cut(key, "\x00"); starred[p] {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys) // of two equal signatures, always the same one is kept
		var ts []Target
		for _, key := range keys {
			for _, t := range r.visibleFrom(f, part.topLevel[key]) {
				if t.Decl.Receiver == "" {
					ts = append(ts, t)
				}
			}
		}
		for _, t := range byName(ts) {
			add(t)
		}
	}
	for _, im := range f.AST.Imports {
		if im.Star {
			continue
		}
		for _, t := range r.lookupTopLevel(f, im.Name()) {
			add(t)
		}
	}
	return out
}

// ResolveAt resolves the identifier at byte offset off.
// It returns the identifier token (if any) and the declarations it refers to.
func (r *Resolver) ResolveAt(f *File, off int) (kotlin.Token, []Target) {
	j := f.CodeIndex(off)
	if j < 0 {
		return kotlin.Token{}, nil
	}
	code := f.Code()
	t := code[j]
	if t.Kind != kotlin.Ident && t.Kind != kotlin.TemplateShort {
		// cursor right after an identifier followed by another token
		if j > 0 && code[j-1].End == off && (code[j-1].Kind == kotlin.Ident || code[j-1].Kind == kotlin.TemplateShort) {
			j--
			t = code[j]
		} else {
			return kotlin.Token{}, nil
		}
	}
	// package/import directives
	for _, im := range f.AST.Imports {
		if t.Start >= im.PathStart && t.End <= im.PathEnd {
			return t, r.resolveImportSegment(im, t)
		}
	}
	if t.Start >= f.AST.PackageStart && t.End <= f.AST.PackageEnd && f.AST.PackageEnd > 0 {
		return t, nil
	}
	return t, r.resolveIdentAt(f, j)
}

func (r *Resolver) resolveImportSegment(im kotlin.Import, t kotlin.Token) []Target {
	if t.End != im.PathEnd {
		return nil
	}
	name := strings.Trim(t.Text, "`")
	pkg := ""
	if i := strings.LastIndexByte(im.Path, '.'); i >= 0 {
		pkg = im.Path[:i]
	}
	if ts := r.idx.topLevelOf(pkg, name); len(ts) > 0 {
		return ts
	}
	var out []Target
	for _, t := range r.idx.declTypes(name) {
		if r.QualifiedName(t) == im.Path {
			out = append(out, t)
		}
	}
	if len(out) > 0 {
		return out
	}
	return r.idx.declTypes(name)
}

// TypesNamedPrefix returns all class-like declarations whose name starts with prefix.
func (r *Resolver) TypesNamedPrefix(prefix string) []Target {
	var out []Target
	for _, part := range r.idx.parts() {
		for n, ts := range part.types {
			if strings.HasPrefix(n, prefix) {
				for _, t := range ts {
					if !localDecl(t.Decl) { // not importable
						out = append(out, t)
					}
				}
			}
		}
	}
	return byName(out)
}

// TopLevelNamedPrefix returns top-level functions/properties (non-extension) whose name starts with prefix.
func (r *Resolver) TopLevelNamedPrefix(prefix string) []Target {
	var out []Target
	for _, part := range r.idx.parts() {
		for n, ts := range part.byName {
			if !strings.HasPrefix(n, prefix) {
				continue
			}
			for _, t := range ts {
				if t.Decl.Receiver == "" && !IsClassLike(t.Decl) && t.Decl.Kind != kotlin.KindTypeAlias {
					out = append(out, t)
				}
			}
		}
	}
	return byName(out)
}

// QualifiedName returns pkg.Outer.Name for a declaration.
func (r *Resolver) QualifiedName(t Target) string {
	var parts []string
	for d := t.Decl; d != nil; d = d.Parent {
		if d.Name != "" && !d.IsLocal() {
			parts = append([]string{d.Name}, parts...)
		}
		if d.IsLocal() {
			break
		}
	}
	if pkg := r.W.PackageOf(t.File); pkg != "" {
		parts = append([]string{pkg}, parts...)
	}
	return strings.Join(parts, ".")
}

// smartCastTypes collects types from `is T`, `!is T`, `as T` and `as? T` occurring before code token j
// within the same top-level declaration (best-effort smart cast support).
func (r *Resolver) smartCastTypes(f *File, j int) []string {
	code := f.Code()
	chain := Enclosing(f, code[j].Start)
	if len(chain) == 0 {
		return nil
	}
	start := chain[len(chain)-1].Start
	var out []string
	for k := j - 1; k >= 0 && code[k].Start >= start; k-- {
		t := code[k]
		// `assertIs<T>(x)`, `check<T>(x)`: contracts that cast x to the explicit type argument
		if t.Kind == kotlin.Ident && t.Text == code[j].Text && k >= 3 && code[k-1].Kind == kotlin.LParen &&
			code[k-2].Kind == kotlin.Op && code[k-2].Text == ">" {
			if lt := matchAngleBack(code, k-2); lt > 0 {
				for _, ta := range r.parseTypeArgs(f, lt, k-2) {
					if ta.Name != "" {
						out = append(out, ta.Name)
					}
				}
			}
		}
		// `!is T` counts too: after `if (x !is T) return` (or continue/throw) x is a T
		if (t.Kind == kotlin.Keyword || t.Kind == kotlin.Op) && (t.Text == "is" || t.Text == "!is" || t.Text == "as" || t.Text == "as?") && k+1 < len(code) {
			// collect dotted type name
			var b strings.Builder
			for m := k + 1; m < len(code) && m < k+20; m++ {
				if code[m].Kind == kotlin.Ident {
					b.WriteString(code[m].Text)
					if m+1 < len(code) && code[m+1].Text == "." && code[m+1].Kind == kotlin.Op {
						b.WriteString(".")
						m++
						continue
					}
				}
				break
			}
			if typ := BaseType(b.String()); typ != "" {
				out = append(out, typ)
			}
		}
	}
	return out
}
