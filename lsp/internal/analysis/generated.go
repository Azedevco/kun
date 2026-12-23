package analysis

import (
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

// Generated-code model. Code produced by annotation processors, compiler plugins and Android
// build tooling never appears in sources or jars, so references to it used to be either silenced
// (see generatedName) or made the whole file skipped by the imports gate. Here the generator outputs
// are reconstructed from their inputs, without running any generator:
//
//   - annotation-driven (this file): kotlinx.serialization and Parcelize add members to the
//     annotated class (grafted into its AST as Implicit declarations, see graftGenerated); Moshi,
//     Room, Dagger and Hilt add new top-level classes (synthetic stub files, see annotationStubs);
//   - resource-driven (android_res.go scans, android_gen.go builds): R, BuildConfig, view/data
//     binding classes, navigation safe-args, Compose Multiplatform resources.
//
// Synthetic declarations live in "generated" files (see Workspace.IsLibrary): they are indexed like
// library stubs and never diagnosed. A stub is only trusted to be complete (so that unknown members
// of it are reported) when the model is certain; otherwise it carries an unresolvable supertype
// (genOpaqueSuper), which makes every member check on it stay silent while still letting
// references and imports to the class resolve.

// genOpaqueSuper is a supertype that never resolves: classes declaring it have an unknown hierarchy.
const genOpaqueSuper = "KlsGeneratedOpaque"

const genScheme = "kls-generated:///"

// genState is the workspace's generated-code model (guarded by Workspace.mu).
type genState struct {
	scan    *androidScan
	files   []*File          // resource-derived stub files
	byURI   map[string]*File // every synthetic file of the current index
	cache   map[string]*File // stub source -> parsed file
	javaQN  map[string]bool  // "pkg.Name" of project .java sources
	javaPkg map[string]bool
	javaAnn map[string]bool // annotation names seen in .java sources (Component, Database, ...)
	proto   map[string]bool // "pkg.Name" top-level types of project .proto files
	roots   []string

	pendingLib *LibResources // library resources provided before the first scan
}

func newGenState() genState {
	return genState{byURI: map[string]*File{}, cache: map[string]*File{}, javaQN: map[string]bool{},
		javaPkg: map[string]bool{}, javaAnn: map[string]bool{}, proto: map[string]bool{}}
}

// ---- declaration builders ---------------------------------------------------------------------

func gDecl(kind kotlin.DeclKind, name string) *kotlin.Decl {
	return &kotlin.Decl{Kind: kind, Name: name, Implicit: true, BodyStart: -1, BodyEnd: -1}
}

func gProp(name, typ string) *kotlin.Decl {
	d := gDecl(kotlin.KindProperty, name)
	d.Type = typ
	return d
}

func gObject(name string, supers []string, kids []*kotlin.Decl) *kotlin.Decl {
	d := gDecl(kotlin.KindObject, name)
	d.ClassWord = "object"
	d.Supertypes = supers
	d.Children = kids
	for _, k := range kids {
		k.Parent = d
	}
	return d
}

// normalizeGenerated marks parsed declarations as synthetic: Implicit, without source positions
// (they belong to no real file), parented under parent.
func normalizeGenerated(ds []*kotlin.Decl, parent *kotlin.Decl) {
	for _, d := range ds {
		d.Implicit = true
		d.Start, d.End, d.NameStart, d.NameEnd, d.SigStart, d.SigEnd = 0, 0, 0, 0, 0, 0
		d.ScopeStart, d.ScopeEnd = 0, 0
		d.BodyStart, d.BodyEnd = -1, -1
		d.Parent = parent
		d.Locals = nil
		normalizeGenerated(d.Children, d)
		normalizeGenerated(d.Params, d)
		normalizeGenerated(d.TypeParams, d)
	}
}

// markImplicit flags every declaration of a parsed stub file as synthetic (call checks skip those).
func markImplicit(ds []*kotlin.Decl) {
	for _, d := range ds {
		d.Implicit = true
		markImplicit(d.Children)
		markImplicit(d.Params)
		markImplicit(d.TypeParams)
	}
}

// synthMembers parses member declarations (Kotlin source for a class body) into synthetic children.
func synthMembers(members string, parent *kotlin.Decl) []*kotlin.Decl {
	f := kotlin.Parse("class K__ {\n"+members+"\n}", false)
	if len(f.Decls) == 0 {
		return nil
	}
	kids := f.Decls[0].Children
	normalizeGenerated(kids, parent)
	return kids
}

// ---- annotations ---------------------------------------------------------------------------------

// annotName returns the simple name of an annotation entry (`@kotlinx.serialization.Serializable(x)` ->
// Serializable); use-site targets are skipped (`@field:Foo` -> Foo).
func annotName(a string) string {
	a = strings.TrimPrefix(strings.TrimSpace(a), "@")
	if i := strings.IndexByte(a, '('); i >= 0 {
		a = a[:i]
	}
	if i := strings.IndexByte(a, ':'); i >= 0 {
		a = a[i+1:]
	}
	a = strings.TrimSpace(a)
	if i := strings.LastIndexByte(a, '.'); i >= 0 {
		// `Component.Builder` must not count as `Component`
		qual := a[:i]
		if qual != "" && qual[0] >= 'A' && qual[0] <= 'Z' {
			return a
		}
		a = a[i+1:]
	}
	return a
}

func declAnnots(d *kotlin.Decl) map[string]string {
	if len(d.Annotations) == 0 {
		return nil
	}
	m := make(map[string]string, len(d.Annotations))
	for _, a := range d.Annotations {
		m[annotName(a)] = a
	}
	return m
}

func isClassDecl(d *kotlin.Decl) bool {
	return d.Kind == kotlin.KindClass || d.Kind == kotlin.KindInterface || d.Kind == kotlin.KindObject
}

func companionOf(d *kotlin.Decl) *kotlin.Decl {
	for _, c := range d.Children {
		if c.Kind == kotlin.KindObject && c.HasModifier("companion") {
			return c
		}
	}
	return nil
}

func ensureCompanion(d *kotlin.Decl) *kotlin.Decl {
	if c := companionOf(d); c != nil {
		return c
	}
	c := gDecl(kotlin.KindObject, "Companion")
	c.ClassWord = "companion object"
	c.Modifiers = []string{"companion"}
	c.Parent = d
	d.Children = append(d.Children, c)
	return c
}

// graftGenerated adds the members the Kotlin compiler plugins generate into the annotated
// classes of a freshly parsed file.
func graftGenerated(ast *kotlin.File) {
	var walk func(ds []*kotlin.Decl)
	walk = func(ds []*kotlin.Decl) {
		for _, d := range ds {
			if !isClassDecl(d) || d.Name == "" || d.IsLocal() {
				continue
			}
			if len(d.Annotations) > 0 {
				ann := declAnnots(d)
				if _, ok := ann["Serializable"]; ok {
					graftSerializable(d)
				}
				if _, ok := ann["Parcelize"]; ok {
					graftParcelize(d)
				}
			}
			walk(d.Children)
		}
	}
	walk(ast.Decls)
}

// kotlinx.serialization: `@Serializable class X` gets `X.serializer()` (and `X.Companion`); an explicit
// companion receives the function. Objects declare it directly. A generic X takes the serializers of
// its type arguments, hence the vararg.
func graftSerializable(d *kotlin.Decl) {
	typ := d.Name
	if len(d.TypeParams) > 0 {
		typ += "<*"
		for i := 1; i < len(d.TypeParams); i++ {
			typ += ", *"
		}
		typ += ">"
	}
	body := "fun serializer(vararg typeSerial0: KSerializer<*>): KSerializer<" + typ + ">\n"
	if d.Kind == kotlin.KindObject && !d.HasModifier("companion") {
		d.Children = append(d.Children, synthMembers(body, d)...)
		return
	}
	c := ensureCompanion(d)
	c.Children = append(c.Children, synthMembers(body, c)...)
}

// Parcelize: the class implements Parcelable (writeToParcel/describeContents) and has a static CREATOR.
func graftParcelize(d *kotlin.Decl) {
	if d.Kind != kotlin.KindClass {
		return
	}
	d.Children = append(d.Children, synthMembers("fun writeToParcel(parcel: Parcel, flags: Int)\nfun describeContents(): Int\n", d)...)
	c := ensureCompanion(d)
	c.Children = append(c.Children, synthMembers("val CREATOR: Parcelable.Creator<"+d.Name+">\n", c)...)
}

// ---- annotation-driven top-level stubs ---------------------------------------------------------------

var reGenerateAdapter = regexp.MustCompile(`generateAdapter\s*=\s*true`)

// annotationStubs computes synthetic top-level classes for the annotated declarations of files:
// Moshi adapters, Room implementations, Dagger components, Hilt base classes.
func (w *Workspace) annotationStubs(files []*File, javaAnn map[string]bool, javaQN map[string]bool) []genStubSrc {
	existing := map[string]bool{}
	for _, f := range files {
		for _, d := range f.AST.Decls {
			if d.Name != "" {
				existing[f.AST.Package+"."+d.Name] = true
			}
		}
	}
	var out []genStubSrc
	add := func(pkg, name, src string) {
		qn := pkg + "." + name
		if pkg == "" {
			qn = name
		}
		if existing[qn] || javaQN[qn] {
			return // the real class is on disk
		}
		existing[qn] = true
		out = append(out, genStubSrc{pkg: pkg, name: name, src: src})
	}
	for _, f := range files {
		if f == w.builtins {
			continue
		}
		pkg := f.AST.Package
		header := ""
		if pkg != "" {
			header = "package " + pkg + "\n"
		}
		var walk func(ds []*kotlin.Decl, chain []string)
		walk = func(ds []*kotlin.Decl, chain []string) {
			for _, d := range ds {
				if !isClassDecl(d) || d.Name == "" || d.IsLocal() || d.HasModifier("companion") {
					continue
				}
				chain2 := append(append([]string(nil), chain...), d.Name)
				flat := strings.Join(chain2, "_")
				dotted := strings.Join(chain2, ".")
				ann := declAnnots(d)
				if len(ann) > 0 {
					if a, ok := ann["JsonClass"]; ok && reGenerateAdapter.MatchString(a) {
						add(pkg, flat+"JsonAdapter", header+"class "+flat+"JsonAdapter(vararg a: Any?) : JsonAdapter<"+dotted+">()\n")
					}
					if _, ok := ann["Database"]; ok {
						add(pkg, flat+"_Impl", header+"class "+flat+"_Impl(vararg a: Any?) : "+dotted+"()\n")
					}
					if _, ok := ann["Dao"]; ok {
						add(pkg, flat+"_Impl", header+"class "+flat+"_Impl(vararg a: Any?) : "+dotted+"()\n")
					}
					if _, ok := ann["Component"]; ok {
						add(pkg, "Dagger"+flat, header+daggerStub("Dagger"+flat, dotted))
					}
					if len(chain) == 0 {
						_, app := ann["HiltAndroidApp"]
						_, ent := ann["AndroidEntryPoint"]
						if app || ent {
							supers := hiltSupers(d)
							add(pkg, "Hilt_"+d.Name, header+hiltStub(d.Name, supers))
						}
					}
				}
				walk(d.Children, chain2)
			}
		}
		walk(f.AST.Decls, nil)
	}
	return out
}

type genStubSrc struct{ pkg, name, src string }

func daggerStub(name, component string) string {
	return "object " + name + " {\n" +
		"  fun builder(): Builder\n" +
		"  fun create(): " + component + "\n" +
		"  fun factory(): " + genOpaqueSuper + "\n" +
		"  class Builder(vararg a: Any?) : " + genOpaqueSuper + "()\n" +
		"}\n"
}

// hiltSupers returns the supertypes Hilt_X inherits: those X declares (except Hilt_X itself, in
// which case the real base is unknown).
func hiltSupers(d *kotlin.Decl) []string {
	var out []string
	for _, s := range d.Supertypes {
		b := BaseType(s)
		if b == "" || strings.HasPrefix(b, "Hilt_") {
			return []string{genOpaqueSuper}
		}
		out = append(out, strings.TrimSpace(s))
	}
	if len(out) == 0 {
		return []string{genOpaqueSuper}
	}
	return out
}

func hiltStub(name string, supers []string) string {
	supers = append(append([]string(nil), supers...), "GeneratedComponentManagerHolder")
	return "abstract class Hilt_" + name + " : " + strings.Join(supers, ", ") + " {\n" +
		"  fun componentManager(): Any?\n" +
		"  fun generatedComponent(): Any?\n" +
		"  protected fun inject()\n" +
		"  protected fun hiltInternalInject()\n" +
		"}\n"
}

// ---- stub files ---------------------------------------------------------------------------------------

// stubFile parses (with caching) a synthetic source into a library-like file.
func (w *Workspace) stubFile(key, pkg, src string) *File {
	ck := key + "\x00" + src
	w.mu.RLock()
	if f, ok := w.gs.cache[ck]; ok {
		w.mu.RUnlock()
		return f
	}
	w.mu.RUnlock()
	uri := genScheme + escapeGenKey(key)
	ast := kotlin.Parse(src, false)
	ast.Tokens = nil
	markImplicit(ast.Decls)
	f := &File{URI: uri, Doc: text.New(uri, 0, src), AST: ast}
	w.mu.Lock()
	if len(w.gs.cache) > 20000 {
		w.gs.cache = map[string]*File{}
	}
	w.gs.cache[ck] = f
	w.mu.Unlock()
	return f
}

func escapeGenKey(k string) string {
	return strings.NewReplacer(" ", "_", "\\", "/", "#", "_", "?", "_", "%", "_").Replace(k)
}

// generatedFiles returns every synthetic file for the current set of workspace files.
func (w *Workspace) generatedFiles(files []*File) []*File {
	w.mu.RLock()
	res := append([]*File(nil), w.gs.files...)
	javaAnn, javaQN, proto := copySet(w.gs.javaAnn), copySet(w.gs.javaQN), copySet(w.gs.proto)
	w.mu.RUnlock()
	var out []*File
	// resource-derived stubs yield to the real class when it is on disk (generated sources) or written by hand
	real := map[string]bool{}
	for _, f := range files {
		for _, d := range f.AST.Decls {
			if d.Name != "" && IsClassLike(d) {
				real[f.AST.Package+"."+d.Name] = true
			}
		}
	}
	for _, f := range append(res, w.composeResFiles(files)...) {
		clash := false
		for _, d := range f.AST.Decls {
			if d.Name == "" || !IsClassLike(d) {
				continue
			}
			qn := f.AST.Package + "." + d.Name
			if real[qn] || javaQN[qn] {
				clash = true
			}
		}
		if !clash {
			out = append(out, f)
		}
	}
	for _, s := range w.annotationStubs(files, javaAnn, javaQN) {
		out = append(out, w.stubFile("annot/"+s.pkg+"/"+s.name, s.pkg, s.src))
	}
	// protobuf types: they exist, nothing is known of their members
	protoKeys := make([]string, 0, len(proto))
	for qn := range proto {
		protoKeys = append(protoKeys, qn)
	}
	sort.Strings(protoKeys)
	for _, qn := range protoKeys {
		pkg, name := "", qn
		if i := strings.LastIndexByte(qn, '.'); i >= 0 {
			pkg, name = qn[:i], qn[i+1:]
		}
		header := ""
		if pkg != "" {
			header = "package " + pkg + "\n"
		}
		out = append(out, w.stubFile("proto/"+qn, pkg, header+"open class "+name+" : "+genOpaqueSuper+"()\n"))
	}
	return out
}

func copySet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// IsGenerated reports whether f is a synthetic file of the generated-code model.
func (w *Workspace) IsGenerated(f *File) bool {
	if f == nil {
		return false
	}
	return strings.HasPrefix(f.URI, genScheme)
}

// IsGeneratedPath reports whether a path is build-tool output (build/generated/...): such files are
// indexed but never diagnosed.
func IsGeneratedPath(path string) bool {
	p := strings.ReplaceAll(path, "\\", "/")
	return strings.Contains(p, "/build/generated/")
}

// ---- scope gates ----------------------------------------------------------------------------------------

// genTopLevelSynthetic returns the qualified names of the synthetic top-level classes called name.
func (r *Resolver) genSyntheticQNs(name string) map[string]bool {
	var qns map[string]bool
	for _, t := range r.idx.typesOf(name) {
		if t.Decl.Parent == nil && r.W.IsGenerated(t.File) && IsClassLike(t.Decl) {
			if qns == nil {
				qns = map[string]bool{}
			}
			qns[r.QualifiedName(t)] = true
		}
	}
	return qns
}

// genScopeOK reports whether the simple type name as written in f denotes a synthetic class: the
// import (or, without one, the package / a star import) must lead to one of them. When the name
// is not synthetic at all, it is trivially fine.
func (r *Resolver) genScopeOK(f *File, name string) bool {
	qns := r.genSyntheticQNs(name)
	if qns == nil {
		return true
	}
	for _, im := range f.AST.Imports {
		if im.Alias == name {
			return false
		}
		if !im.Star && im.Alias == "" && im.Name() == name {
			return qns[im.Path]
		}
	}
	pkg := r.W.PackageOf(f)
	if pkg != "" && qns[pkg+"."+name] || pkg == "" && qns[name] {
		return true
	}
	for _, im := range f.AST.Imports {
		if im.Star && qns[im.Path+"."+name] {
			return true
		}
	}
	return false
}

// genOpaque reports whether member checks on a receiver of type name tn (as seen from f) must stay
// silent because tn names generated code we do not model exactly.
func (r *Resolver) genOpaque(f *File, tn string) bool {
	if !generatedName(tn) {
		return false
	}
	if r.genSyntheticQNs(tn) == nil {
		return true
	}
	return !r.genScopeOK(f, tn)
}

// genChainOpaque: the receiver chain ending at code token k mentions a synthetic top-level class whose
// scope in f is not that synthetic class (e.g. `R` imported from a library): silent.
func (r *Resolver) genChainOpaque(f *File, k int, recv string) bool {
	code := f.Code()
	// leftmost identifier of the chain
	root := k
	for root >= 2 && code[root-1].Kind == kotlin.Op && (code[root-1].Text == "." || code[root-1].Text == "?.") && code[root-2].Kind == kotlin.Ident {
		root -= 2
	}
	if code[root].Kind == kotlin.Ident {
		if !r.genScopeOK(f, strings.Trim(code[root].Text, "`")) {
			return true
		}
	}
	if recv != "" && fileMentions(f, recv) && !r.genScopeOK(f, recv) {
		return true
	}
	return false
}

func fileMentions(f *File, name string) bool {
	for _, t := range f.Code() {
		if t.Kind == kotlin.Ident && strings.Trim(t.Text, "`") == name {
			return true
		}
	}
	return false
}

// genNameExact reports whether the unqualified name (which looks like generated code) is certain to
// be absent: the generator family it belongs to is fully modelled and no synthetic or real declaration
// carries it. Only consulted for names that generatedName would otherwise silence.
func (r *Resolver) genNameExact(name string) bool {
	w := r.W
	w.mu.RLock()
	defer w.mu.RUnlock()
	switch {
	case strings.HasPrefix(name, "Dagger"):
		if strings.Contains(name, "Hilt") || w.gs.javaAnn["Component"] || w.gs.javaAnn["Subcomponent"] || w.gs.javaAnn["MergeComponent"] {
			return false
		}
		// components generated from annotations the model does not follow (Anvil, ...)
		return !r.idx.daggerOpaque
	}
	return false
}

// daggerOpaque reports whether some workspace declaration carries an annotation that may generate a
// Dagger component other than plain @Component (Anvil @MergeComponent, ...).
func (w *Workspace) daggerOpaque(files []*File) bool {
	for _, f := range files {
		opaque := false
		f.AST.Walk(func(d *kotlin.Decl) bool {
			for _, a := range d.Annotations {
				switch annotName(a) {
				case "MergeComponent", "MergeSubcomponent", "MergeInterfaces", "ContributesSubcomponent", "DefineComponent",
					"MergeModules", "ContributesTo", "ContributesBinding":
					opaque = true
				}
			}
			return !opaque
		})
		if opaque {
			return true
		}
	}
	return false
}

// ---- java sources -----------------------------------------------------------------------------------------

var rePkgLine = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)
var javaAnnotRe = regexp.MustCompile(`@(Component|Subcomponent|MergeComponent|Database|Dao|JsonClass|AndroidEntryPoint|HiltAndroidApp)\b`)

// noteJava records the qualified name and relevant annotations of a Java source.
func (w *Workspace) noteJava(path, base string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	src := string(data)
	pkg := ""
	if m := rePkgLine.FindStringSubmatch(src); m != nil {
		pkg = m[1]
	}
	name := strings.TrimSuffix(base, ".java")
	w.mu.Lock()
	if pkg != "" {
		w.gs.javaQN[pkg+"."+name] = true
		w.gs.javaPkg[pkg] = true
	} else {
		w.gs.javaQN[name] = true
	}
	for _, m := range javaAnnotRe.FindAllStringSubmatch(src, -1) {
		w.gs.javaAnn[m[1]] = true
	}
	w.gen++
	w.mu.Unlock()
}

// hasJavaQN reports whether path (or a prefix naming an outer class) is a project Java class.
func (w *Workspace) hasJavaQN(path string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	for p := path; p != ""; {
		if w.gs.javaQN[p] {
			return true
		}
		i := strings.LastIndexByte(p, '.')
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return false
}

// ---- protobuf ----------------------------------------------------------------------------------------------

var (
	reProtoPkg     = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)
	reProtoJavaPkg = regexp.MustCompile(`option\s+java_package\s*=\s*"([\w.]+)"`)
	reProtoOuter   = regexp.MustCompile(`option\s+java_outer_classname\s*=\s*"(\w+)"`)
	reProtoMulti   = regexp.MustCompile(`option\s+java_multiple_files\s*=\s*true`)
	reProtoTop     = regexp.MustCompile(`(?m)^(?:message|enum|service)\s+(\w+)`)
)

// noteProto records the top-level generated Java classes of a .proto file.
func (w *Workspace) noteProto(path, src string) {
	pkg := ""
	if m := reProtoJavaPkg.FindStringSubmatch(src); m != nil {
		pkg = m[1]
	} else if m := reProtoPkg.FindStringSubmatch(src); m != nil {
		pkg = m[1]
	}
	if !reProtoMulti.MatchString(src) {
		return // nested in the outer class: members only, imports go through it
	}
	w.mu.Lock()
	for _, m := range reProtoTop.FindAllStringSubmatch(src, -1) {
		if pkg != "" {
			w.gs.proto[pkg+"."+m[1]] = true
		} else {
			w.gs.proto[m[1]] = true
		}
	}
	w.gen++
	w.mu.Unlock()
}

// genObjectChain judges `Root.a.b.name` where Root is a synthetic top-level object (R, BuildConfig,
// Res, safe-args Directions, Dagger components) in scope of f: the chain is resolved inside that
// one object's tree, so modules whose generated classes share simple names are told apart.
// handled is false when the chain does not start at such an object; flagged is the verdict otherwise.
func (r *Resolver) genObjectChain(f *File, j int) (flagged, handled bool) {
	code := f.Code()
	// idents of the chain, ending at j
	var idents []int
	k := j
	for {
		if code[k].Kind != kotlin.Ident {
			return false, false
		}
		idents = append([]int{k}, idents...)
		if k >= 2 && code[k-1].Kind == kotlin.Op && code[k-1].Text == "." && code[k-2].Kind == kotlin.Ident {
			k -= 2
			continue
		}
		break
	}
	if len(idents) < 2 {
		return false, false
	}
	if k > 0 && code[k-1].Kind == kotlin.Op && (code[k-1].Text == "." || code[k-1].Text == "?.") {
		return false, false // the chain continues to the left of an expression
	}
	if k > 0 && code[k-1].Kind == kotlin.At {
		return false, false
	}
	rootName := strings.Trim(code[idents[0]].Text, "`")
	qns := r.genSyntheticQNs(rootName)
	if qns == nil {
		return false, false
	}
	for _, t := range r.Lookup(f, code[idents[0]].Start, rootName) {
		if !IsClassLike(t.Decl) {
			return false, false // a local, parameter or property named like the class
		}
	}
	root := r.genScopedRoot(f, rootName, qns)
	if root == nil {
		return false, true // the name is written in a scope we do not model: silent
	}
	if root.Decl.Kind != kotlin.KindObject {
		return false, false
	}
	cur := root.Decl
	for i := 1; i < len(idents); i++ {
		name := strings.Trim(code[idents[i]].Text, "`")
		if genIsOpaque(cur) {
			return false, true
		}
		if anyMembers[name] {
			return false, true
		}
		var next *kotlin.Decl
		for _, c := range cur.Children {
			if c.Name == name {
				next = c
				break
			}
		}
		if next == nil {
			return i == len(idents)-1, true
		}
		if !IsClassLike(next) {
			return false, true // a leaf (property, function): the rest is not modelled here
		}
		cur = next
	}
	return false, true
}

// genIsOpaque: the declaration has an unresolvable supertype, i.e. its members are not known.
func genIsOpaque(d *kotlin.Decl) bool {
	for _, s := range d.Supertypes {
		if BaseType(s) == genOpaqueSuper {
			return true
		}
	}
	return false
}

// genScopedRoot returns the synthetic top-level class that name denotes in f (nil if it denotes
// something else or the import/package situation is not understood).
func (r *Resolver) genScopedRoot(f *File, name string, qns map[string]bool) *Target {
	want := ""
	for _, im := range f.AST.Imports {
		if im.Alias == name {
			return nil
		}
		if !im.Star && im.Alias == "" && im.Name() == name {
			if !qns[im.Path] {
				return nil
			}
			want = im.Path
		}
	}
	if want == "" {
		pkg := r.W.PackageOf(f)
		switch {
		case pkg != "" && qns[pkg+"."+name]:
			want = pkg + "." + name
		case pkg == "" && qns[name]:
			want = name
		default:
			for _, im := range f.AST.Imports {
				if im.Star && qns[im.Path+"."+name] {
					if want != "" {
						return nil // ambiguous
					}
					want = im.Path + "." + name
				}
			}
		}
	}
	if want == "" {
		return nil
	}
	var found *Target
	for _, t := range r.idx.typesOf(name) {
		if t.Decl.Parent == nil && r.W.IsGenerated(t.File) && IsClassLike(t.Decl) && r.QualifiedName(t) == want {
			if found != nil {
				return nil
			}
			t := t
			found = &t
		}
	}
	return found
}
