package analysis

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

// Construction of the synthetic declarations modelled from an androidScan.

// rTypes are the nested classes of an Android R class.
var rTypes = []string{"anim", "animator", "array", "attr", "bool", "color", "dimen", "drawable", "font", "fraction",
	"id", "integer", "interpolator", "layout", "menu", "mipmap", "navigation", "plurals", "raw", "string", "style",
	"styleable", "transition", "xml"}

// SetLibraryResources provides the resource names of the project's library dependencies (the R.txt
// of the AARs on its classpath). Until it is called (or when libs.Complete is false) the R classes
// are modelled as opaque.
func (w *Workspace) SetLibraryResources(libs *LibResources) {
	w.mu.Lock()
	if w.gs.scan != nil {
		w.gs.scan.lib = libs
	} else {
		w.gs.pendingLib = libs
	}
	w.mu.Unlock()
	w.rebuildGenerated()
}

// ScanAndroid scans root for Gradle scripts and Android resources and (re)builds the resource-derived
// synthetic declarations. LoadDir calls it for every project root it loads.
func (w *Workspace) ScanAndroid(root string) {
	w.mu.Lock()
	if w.gs.scan == nil {
		w.gs.scan = newAndroidScan()
		w.gs.scan.lib = w.gs.pendingLib
	}
	scan := w.gs.scan
	abs, _ := filepath.Abs(root)
	have := false
	for _, r := range w.gs.roots {
		if r == abs {
			have = true
		}
	}
	if !have {
		w.gs.roots = append(w.gs.roots, abs)
	}
	w.mu.Unlock()
	// rescanning replaces the previous model of the same root
	fresh := newAndroidScan()
	fresh.scanRoot(root)
	w.mu.Lock()
	for dir, m := range scan.modules {
		if rel, err := filepath.Rel(abs, dir); err == nil && !strings.HasPrefix(rel, "..") {
			delete(scan.modules, dir)
			_ = m
		}
	}
	for dir, m := range fresh.modules {
		scan.modules[dir] = m
	}
	scan.propViewBinding = scan.propViewBinding || fresh.propViewBinding
	scan.propDataBinding = scan.propDataBinding || fresh.propDataBinding
	scan.nonTransitive = scan.nonTransitive || fresh.nonTransitive
	scan.transitiveSet = scan.transitiveSet || fresh.transitiveSet
	if fresh.agpMajor > scan.agpMajor {
		scan.agpMajor = fresh.agpMajor
	}
	if fresh.convPlugins != nil {
		scan.convPlugins = fresh.convPlugins
	}
	scan.orphanRes = scan.orphanRes || fresh.orphanRes
	if fresh.conv.present {
		scan.conv = fresh.conv
	}
	for k := range fresh.localPlugins {
		scan.localPlugins[k] = true
	}
	w.mu.Unlock()
	w.rebuildGenerated()
}

func (w *Workspace) rebuildGenerated() {
	w.mu.RLock()
	scan := w.gs.scan
	roots := append([]string(nil), w.gs.roots...)
	w.mu.RUnlock()
	var files []*File
	if scan != nil {
		files = w.buildAndroidFiles(scan, roots)
	}
	w.mu.Lock()
	w.gs.files = files
	w.gen++
	w.mu.Unlock()
}

func mkFile(key, pkg string, decls []*kotlin.Decl, src string) *File {
	uri := genScheme + escapeGenKey(key)
	ast := &kotlin.File{Package: pkg, Decls: decls, Src: src}
	for _, d := range decls {
		d.Parent = nil
	}
	return &File{URI: uri, Doc: text.New(uri, 0, src), AST: ast}
}

func (w *Workspace) textFile(key, pkg, src string) *File {
	uri := genScheme + escapeGenKey(key)
	ast := kotlin.Parse(src, false)
	ast.Tokens = nil
	markImplicit(ast.Decls)
	return &File{URI: uri, Doc: text.New(uri, 0, src), AST: ast}
}

func lowerFirstRune(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

func upperFirstRune(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// camelVariants returns the lowerCamelCase spellings an id like `some_id` may have as a generated
// property/method name; several, because the generators differ in how they treat case and digits.
func camelVariants(id string) []string {
	set := map[string]bool{}
	add := func(s string) {
		if s != "" {
			set[s] = true
		}
	}
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '_' || r == '.' || r == '-' })
	var a, b strings.Builder
	for i, p := range parts {
		if i == 0 {
			a.WriteString(lowerFirstRune(p))
			b.WriteString(strings.ToLower(p))
		} else {
			a.WriteString(upperFirstRune(p))
			b.WriteString(upperFirstRune(strings.ToLower(p)))
		}
	}
	add(a.String())
	add(b.String())
	add(id)
	add(lowerFirstRune(id))
	add(strings.NewReplacer(".", "_", "-", "_").Replace(id))
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// classCamel: `activity_main` -> ActivityMain (digits and existing capitals kept).
func classCamel(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '.' || r == '-' })
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(upperFirstRune(p))
	}
	return b.String()
}

// ---- building ------------------------------------------------------------------------------------

func (w *Workspace) buildAndroidFiles(scan *androidScan, roots []string) []*File {
	var out []*File
	mods := scan.sortedModules()
	// module key index for project() dependencies
	byKey := map[string][]*androidModule{}
	for _, m := range mods {
		for _, k := range moduleKeys(m, roots) {
			byKey[k] = append(byKey[k], m)
		}
	}
	bindExact := true
	for _, m := range mods {
		if len(m.layouts) > 0 && m.ns() == "" {
			bindExact = false
		}
	}
	cache := map[string]map[string][]*kotlin.Decl{}
	nsCount := map[string]int{}
	for _, m := range mods {
		if m.isAndroid() && m.ns() != "" {
			nsCount[m.ns()]++
		}
	}
	for _, m := range mods {
		ns := m.ns()
		if ns == "" || !m.isAndroid() {
			continue
		}
		// two modules sharing a namespace would share one R / BuildConfig / databinding package
		unknown := scan.pluginsUnknown(m) || nsCount[ns] > 1
		// R
		res, rExact := w.rExactFor(scan, m, byKey)
		if nsCount[ns] > 1 {
			rExact = false
		}
		if !rExact {
			res = nil
		}
		out = append(out, buildR(ns, res, rExact, cache))
		// BuildConfig
		out = append(out, buildBuildConfig(scan, m, unknown))
		// binding classes
		out = append(out, buildBindings(scan, m, unknown, bindExact)...)
		// navigation
		out = append(out, buildNav(scan, m, unknown)...)
	}
	return dedupGenFiles(out)
}

func dedupGenFiles(fs []*File) []*File {
	seen := map[string]bool{}
	var out []*File
	for _, f := range fs {
		if f == nil || seen[f.URI] {
			continue
		}
		seen[f.URI] = true
		out = append(out, f)
	}
	return out
}

func unionRes(into map[string]map[string]bool, from ...map[string]map[string]bool) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for ty, ns := range into {
		out[ty] = map[string]bool{}
		for n := range ns {
			out[ty][n] = true
		}
	}
	for _, f := range from {
		for ty, ns := range f {
			if out[ty] == nil {
				out[ty] = map[string]bool{}
			}
			for n := range ns {
				out[ty][n] = true
			}
		}
	}
	return out
}

// nonTransitiveR reports whether R classes hold only their own module's resources.
func (scan *androidScan) nonTransitiveR() bool {
	if scan.transitiveSet {
		return false
	}
	return scan.nonTransitive || scan.agpMajor >= 8
}

// moduleResExact: the scan sees every resource module m itself contributes.
func (w *Workspace) moduleResExact(scan *androidScan, m *androidModule) bool {
	if m.ns() == "" || m.gradle.customResDirs || m.gradle.resValueUnsure || scan.pluginsUnknown(m) {
		return false
	}
	if _, err := os.Stat(filepath.Join(m.dir, "build", "generated", "res")); err == nil {
		return false // build output of resValue / google-services: not scanned
	}
	return true
}

// rExactFor decides whether the model of m's R class can be trusted to be complete.
func (w *Workspace) rExactFor(scan *androidScan, m *androidModule, byKey map[string][]*androidModule) (map[string]map[string]bool, bool) {
	if scan.orphanRes || scan.conv.resInexact || scan.conv.resValueUnsure || scan.conv.appliesFrom {
		return nil, false
	}
	if !w.moduleResExact(scan, m) {
		return nil, false
	}
	if scan.nonTransitiveR() {
		return unionRes(nil, m.res, m.gradle.resValues, scan.conv.resValues), true
	}
	// a transitive R holds the resources of every library: needs all their R.txt, a trustworthy
	// dependency graph, and a classpath that no convention plugin extends behind our back
	if scan.lib == nil || !scan.lib.Complete || scan.conv.present && scan.usesLocalPlugin(m) {
		return nil, false
	}
	res, ok := w.closureRes(scan, m, byKey)
	if !ok {
		return nil, false
	}
	return res, true
}

// closureRes returns the resources visible to m: its own, those of the project modules it depends on
// (transitively) and the libraries'. ok is false when the dependency graph cannot be trusted (a
// convention plugin may add dependencies), in which case every module's resources are used.
func (w *Workspace) closureRes(scan *androidScan, m *androidModule, byKey map[string][]*androidModule) (map[string]map[string]bool, bool) {
	if len(m.gradle.plugins)+len(m.gradle.aliases) > 0 {
		for _, id := range m.gradle.plugins {
			if scan.localPlugins[id] {
				return nil, false
			}
		}
		for _, al := range m.gradle.aliases {
			if scan.localPlugins[normPlugin(strings.TrimPrefix(al, "libs.plugins."))] {
				return nil, false
			}
		}
	}
	seen := map[*androidModule]bool{}
	var visit func(x *androidModule) bool
	visit = func(x *androidModule) bool {
		if seen[x] {
			return true
		}
		seen[x] = true
		for _, d := range x.gradle.projectDeps {
			ms := byKey[d]
			if len(ms) == 0 {
				return false
			}
			for _, dm := range ms {
				if !visit(dm) {
					return false
				}
			}
		}
		return true
	}
	if !visit(m) {
		return nil, false
	}
	var sets []map[string]map[string]bool
	for x := range seen {
		sets = append(sets, x.res)
	}
	if scan.lib != nil {
		sets = append(sets, scan.lib.Names)
	}
	sets = append(sets, scan.conv.resValues)
	for x := range seen {
		sets = append(sets, x.gradle.resValues)
	}
	return unionRes(nil, sets...), true
}

func buildR(ns string, res map[string]map[string]bool, exact bool, cache map[string]map[string][]*kotlin.Decl) *File {
	var kids []*kotlin.Decl
	// one shared set of leaf declarations per distinct resource map
	key := resKey(res)
	leaves := cache[key]
	if leaves == nil {
		leaves = map[string][]*kotlin.Decl{}
		for _, ty := range rTypes {
			names := res[ty]
			ns := make([]string, 0, len(names))
			for n := range names {
				ns = append(ns, n)
			}
			sort.Strings(ns)
			typ := "Int"
			if ty == "styleable" {
				typ = genOpaqueSuper // IntArray and Int fields share the class
			}
			ds := make([]*kotlin.Decl, 0, len(ns))
			for _, n := range ns {
				ds = append(ds, gProp(n, typ))
			}
			leaves[ty] = ds
		}
		cache[key] = leaves
	}
	for _, ty := range rTypes {
		if exact && len(leaves[ty]) == 0 {
			continue
		}
		var supers []string
		if !exact {
			supers = []string{genOpaqueSuper}
		}
		o := gObject(ty, supers, nil)
		if exact {
			o.Children = leaves[ty]
			if len(leaves[ty]) > 0 && leaves[ty][0].Parent == nil {
				for _, l := range leaves[ty] {
					l.Parent = o
				}
			}
		}
		kids = append(kids, o)
	}
	var supers []string
	if !exact {
		supers = []string{genOpaqueSuper}
	}
	r := gObject("R", supers, kids)
	return mkFile("r/"+ns, ns, []*kotlin.Decl{r}, "")
}

func resKey(res map[string]map[string]bool) string {
	// identity of the map contents; cheap hash over sizes and a few sampled names
	var b strings.Builder
	for _, ty := range rTypes {
		ns := res[ty]
		b.WriteString(ty)
		b.WriteByte(':')
		b.WriteString(itoa(len(ns)))
		if len(ns) > 0 {
			var min, max string
			first := true
			for n := range ns {
				if first || n < min {
					min = n
				}
				if first || n > max {
					max = n
				}
				first = false
			}
			b.WriteString(min)
			b.WriteByte('~')
			b.WriteString(max)
		}
		b.WriteByte(';')
	}
	return b.String()
}

func buildBuildConfig(scan *androidScan, m *androidModule, unknown bool) *File {
	exact := !unknown && !m.gradle.bcInexact && !scan.conv.bcInexact && !m.gradle.flavors && !scan.conv.flavors
	fields := map[string]string{"DEBUG": "Boolean", "APPLICATION_ID": "String", "BUILD_TYPE": "String", "FLAVOR": "String",
		"VERSION_CODE": "Int", "VERSION_NAME": "String", "LIBRARY_PACKAGE_NAME": "String"}
	for k, v := range m.gradle.bcFields {
		fields[k] = v
	}
	for k, v := range scan.conv.bcFields {
		fields[k] = v
	}
	// fields declared by any module's script (build types may be shared through convention code)
	for _, o := range scan.modules {
		for k, v := range o.gradle.bcFields {
			if _, ok := fields[k]; !ok {
				fields[k] = v
			}
		}
	}
	names := make([]string, 0, len(fields))
	for n := range fields {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("package " + m.ns() + "\nobject BuildConfig")
	if !exact {
		b.WriteString(" : " + genOpaqueSuper + "()")
	}
	b.WriteString(" {\n")
	for _, n := range names {
		t := fields[n]
		if t == "" {
			t = genOpaqueSuper
		}
		b.WriteString("  val " + n + ": " + t + "\n")
	}
	b.WriteString("}\n")
	return newTextFile("buildconfig/"+m.ns(), b.String())
}

func newTextFile(key, src string) *File {
	uri := genScheme + escapeGenKey(key)
	ast := kotlin.Parse(src, false)
	ast.Tokens = nil
	markImplicit(ast.Decls)
	return &File{URI: uri, Doc: text.New(uri, 0, src), AST: ast}
}

// ---- view / data binding -------------------------------------------------------------------------------

func buildBindings(scan *androidScan, m *androidModule, unknown, bindExact bool) []*File {
	vb := m.gradle.viewBinding || scan.propViewBinding || scan.conv.viewBinding
	db := m.gradle.dataBinding || scan.propDataBinding || scan.conv.dataBinding
	enabled := vb || db
	if !enabled && !unknown {
		return nil
	}
	if len(m.layouts) == 0 {
		return nil
	}
	exact := enabled && !unknown && bindExact
	pkg := m.ns() + ".databinding"
	stems := make([]string, 0, len(m.layouts))
	for s := range m.layouts {
		stems = append(stems, s)
	}
	sort.Strings(stems)
	var out []*File
	for _, stem := range stems {
		li := m.layouts[stem]
		out = append(out, buildBinding(pkg, stem, li, m, exact, db))
		// data binding also generates the implementation class
		for _, v := range li.variants {
			if v.dataBound {
				cls := bindingClassName(stem, li)
				out = append(out, newTextFile("binding/"+pkg+"/"+cls+"Impl", "package "+pkg+"\nclass "+cls+"Impl(vararg a: Any?) : "+cls+"()\n"))
				break
			}
		}
	}
	if db {
		out = append(out, newTextFile("binding/"+pkg+"/BR", "package "+m.ns()+"\nobject BR : "+genOpaqueSuper+"()\n"))
		out = append(out, newTextFile("binding/"+pkg+"/DataBinderMapperImpl", "package "+m.ns()+"\nclass DataBinderMapperImpl(vararg a: Any?) : "+genOpaqueSuper+"()\n"))
	}
	return out
}

func bindingClassName(stem string, li *layoutInfo) string {
	for _, v := range li.variants {
		if v.dataBound && v.custom != "" {
			c := v.custom
			if i := strings.LastIndexByte(c, '.'); i >= 0 {
				c = c[i+1:]
			}
			if c != "" {
				return c
			}
		}
	}
	return classCamel(stem) + "Binding"
}

func buildBinding(pkg, stem string, li *layoutInfo, m *androidModule, exact, dataBinding bool) *File {
	cls := bindingClassName(stem, li)
	key := "binding/" + pkg + "/" + cls
	// custom data class in another package: keep the default package (names are what matter)
	var b strings.Builder
	b.WriteString("package " + pkg + "\n")
	isDB := false
	for _, v := range li.variants {
		if v.dataBound {
			isDB = true
		}
	}
	rootType := "android.view.View"
	if len(li.variants) > 0 {
		root := qualifyViewTag(li.variants[0].root)
		same := true
		for _, v := range li.variants {
			if qualifyViewTag(v.root) != root || v.root == "" {
				same = false
			}
		}
		if same && !li.variants[0].mergeRoot && li.variants[0].root != "include" {
			rootType = root
		}
	}
	supers := ""
	switch {
	case !exact:
		supers = " : " + genOpaqueSuper + "()"
	case isDB:
		supers = " : ViewDataBinding()"
	}
	if isDB {
		b.WriteString("abstract class " + cls + supers + " {\n")
	} else {
		b.WriteString("class " + cls + supers + " {\n")
	}
	b.WriteString("  val root: " + rootType + "\n  fun getRoot(): " + rootType + "\n")
	// ids: union over variants; a conflicting tag falls back to View
	type fieldInfo struct {
		tag, include string
	}
	fields := map[string]fieldInfo{}
	var order []string
	for _, v := range li.variants {
		for _, iv := range v.ids {
			prev, ok := fields[iv.id]
			if !ok {
				fields[iv.id] = fieldInfo{iv.tag, iv.include}
				order = append(order, iv.id)
				continue
			}
			if prev.tag != iv.tag || prev.include != iv.include {
				fields[iv.id] = fieldInfo{"android.view.View", ""}
			}
		}
	}
	sort.Strings(order)
	emitted := map[string]bool{"root": true, "getRoot": true}
	for _, id := range order {
		fi := fields[id]
		typ := fi.tag
		if fi.include != "" {
			if inc := m.layouts[fi.include]; inc != nil {
				typ = bindingClassName(fi.include, inc)
			} else {
				typ = genOpaqueSuper
			}
		}
		if typ == "" {
			typ = "android.view.View"
		}
		for _, n := range camelVariants(id) {
			if emitted[n] || !isKotlinIdent(n) {
				continue
			}
			emitted[n] = true
			b.WriteString("  val " + n + ": " + typ + "\n")
			// the class is Java: the getter is callable as well
			if g := "get" + upperFirstRune(n); !emitted[g] {
				emitted[g] = true
				b.WriteString("  fun " + g + "(): " + typ + "\n")
			}
		}
	}
	// data binding variables
	for _, v := range li.variants {
		imports := v.imports
		for _, vr := range v.vars {
			typ := dbTypeText(vr.typ, imports)
			for _, n := range camelVariants(vr.name) {
				if !isKotlinIdent(n) {
					continue
				}
				up := upperFirstRune(n)
				if !emitted[n] {
					emitted[n] = true
					b.WriteString("  var " + n + ": " + typ + "\n")
				}
				if !emitted["get"+up] {
					emitted["get"+up] = true
					b.WriteString("  fun get" + up + "(): " + typ + "\n")
					b.WriteString("  fun set" + up + "(value: " + typ + ")\n")
				}
			}
		}
	}
	b.WriteString("  companion object {\n")
	b.WriteString("    fun inflate(vararg a: Any?): " + cls + "\n")
	b.WriteString("    fun bind(vararg a: Any?): " + cls + "\n")
	b.WriteString("  }\n}\n")
	_ = dataBinding
	return newTextFile(key, b.String())
}

func isKotlinIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || unicode.IsLetter(r) || i > 0 && unicode.IsDigit(r)) {
			return false
		}
	}
	switch s {
	case "class", "fun", "val", "var", "object", "in", "is", "as", "if", "else", "for", "while", "do", "when", "return",
		"typealias", "interface", "this", "super", "null", "true", "false", "try", "throw", "package", "break", "continue":
		return false
	}
	return true
}

// dbTypeText turns a data-binding variable type into Kotlin type text; unknown shapes are opaque.
func dbTypeText(t string, imports map[string]string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return genOpaqueSuper
	}
	switch t {
	case "int":
		return "Int"
	case "boolean":
		return "Boolean"
	case "long":
		return "Long"
	case "float":
		return "Float"
	case "double":
		return "Double"
	case "short":
		return "Short"
	case "byte":
		return "Byte"
	case "char":
		return "Char"
	}
	for _, c := range t {
		if !(c == '.' || c == '_' || c == '$' || unicode.IsLetter(c) || unicode.IsDigit(c)) {
			return genOpaqueSuper // generics, arrays, ...
		}
	}
	if full, ok := imports[t]; ok && full != "" {
		t = full
	}
	return strings.ReplaceAll(t, "$", ".")
}

// ---- navigation safe args ---------------------------------------------------------------------------------

func buildNav(scan *androidScan, m *androidModule, unknown bool) []*File {
	if !m.gradle.safeArgs || unknown || len(m.navGraphs) == 0 {
		return nil
	}
	var out []*File
	ns := m.ns()
	for _, g := range m.navGraphs {
		// a graph with <include> pulls in actions of other graphs: not modelled
		opaque := false
		for _, d := range g.dests {
			if d.name == "" && !d.isGraph && d.id == "" {
				opaque = true
			}
		}
		var globals []navAction
		for _, acts := range g.globalsOf {
			globals = append(globals, acts...)
		}
		for _, d := range g.dests {
			var cls, pkg string
			switch {
			case d.isGraph:
				if d.id == "" {
					continue
				}
				cls, pkg = classCamel(d.id), ns
			case d.name != "":
				n := d.name
				if strings.ContainsAny(n, "$<>") {
					continue
				}
				if strings.HasPrefix(n, ".") {
					n = ns + n
				} else if !strings.Contains(n, ".") {
					n = ns + "." + n
				}
				i := strings.LastIndexByte(n, '.')
				pkg, cls = n[:i], n[i+1:]
			default:
				continue
			}
			var b strings.Builder
			b.WriteString("package " + pkg + "\n")
			supers := ""
			if opaque {
				supers = " : " + genOpaqueSuper + "()"
			}
			b.WriteString("object " + cls + "Directions" + supers + " {\n")
			seen := map[string]bool{}
			acts := append(append([]navAction(nil), d.actions...), globals...)
			for _, a := range acts {
				for _, n := range camelVariants(a.id) {
					if a.id == "" || seen[n] || !isKotlinIdent(n) {
						continue
					}
					seen[n] = true
					b.WriteString("  fun " + n + "(vararg a: Any?): NavDirections\n")
				}
			}
			b.WriteString("}\n")
			out = append(out, newTextFile("nav/"+pkg+"/"+cls+"Directions", b.String()))
			if d.isGraph {
				continue
			}
			var a strings.Builder
			a.WriteString("package " + pkg + "\n")
			a.WriteString("data class " + cls + "Args(vararg a: Any?)" + supers + " {\n")
			seenA := map[string]bool{}
			for _, ar := range d.args {
				typ := navArgType(ar.typ)
				for _, n := range camelVariants(ar.name) {
					if seenA[n] || !isKotlinIdent(n) {
						continue
					}
					seenA[n] = true
					a.WriteString("  val " + n + ": " + typ + "\n")
					up := upperFirstRune(n)
					a.WriteString("  fun get" + up + "(): " + typ + "\n")
				}
			}
			a.WriteString("  fun toBundle(): Bundle\n  fun toSavedStateHandle(): SavedStateHandle\n")
			a.WriteString("  class Builder(vararg a: Any?) : " + genOpaqueSuper + "()\n")
			a.WriteString("  companion object {\n    fun fromBundle(bundle: Bundle): " + cls + "Args\n")
			a.WriteString("    fun fromSavedStateHandle(handle: SavedStateHandle): " + cls + "Args\n  }\n}\n")
			out = append(out, newTextFile("nav/"+pkg+"/"+cls+"Args", a.String()))
		}
	}
	return out
}

func navArgType(t string) string {
	switch t {
	case "integer":
		return "Int"
	case "long":
		return "Long"
	case "float":
		return "Float"
	case "boolean":
		return "Boolean"
	case "string":
		return "String"
	case "reference":
		return "Int"
	case "integer[]":
		return "IntArray"
	case "long[]":
		return "LongArray"
	case "float[]":
		return "FloatArray"
	case "boolean[]":
		return "BooleanArray"
	}
	return genOpaqueSuper
}

// ---- compose multiplatform resources -------------------------------------------------------------------------

// composeResFiles builds `Res` and its accessors for every package that the workspace's imports name
// as a generated resource package (`<pkg>.generated.resources`).
func (w *Workspace) composeResFiles(files []*File) []*File {
	w.mu.RLock()
	scan := w.gs.scan
	w.mu.RUnlock()
	if scan == nil {
		return nil
	}
	pkgs := map[string]bool{}
	for _, f := range files {
		for _, im := range f.AST.Imports {
			p := im.Path
			if !im.Star {
				if i := strings.LastIndexByte(p, '.'); i >= 0 {
					p = p[:i]
				}
			}
			if strings.HasSuffix(p, ".generated.resources") {
				pkgs[p] = true
			}
		}
		if strings.HasSuffix(f.AST.Package, ".generated.resources") {
			pkgs[f.AST.Package] = true
		}
	}
	if len(pkgs) == 0 {
		return nil
	}
	names := map[string]map[string]bool{}
	exact := true
	have := false
	for _, m := range scan.sortedModules() {
		if m.compose != nil {
			have = true
			for ty, ns := range m.compose.names {
				if names[ty] == nil {
					names[ty] = map[string]bool{}
				}
				for n := range ns {
					names[ty][n] = true
				}
			}
		}
		if m.gradle.composeResCustom || m.gradle.appliesFrom || scan.pluginsUnknown(m) {
			exact = false
		}
	}
	if !have {
		return nil
	}
	if scan.orphanRes {
		exact = false
	}
	sorted := make([]string, 0, len(pkgs))
	for p := range pkgs {
		sorted = append(sorted, p)
	}
	sort.Strings(sorted)
	var out []*File
	for _, pkg := range sorted {
		var b strings.Builder
		b.WriteString("package " + pkg + "\n")
		supers := ""
		if !exact {
			supers = " : " + genOpaqueSuper + "()"
		}
		b.WriteString("object Res" + supers + " {\n")
		b.WriteString("  fun getUri(path: String): String\n  suspend fun readBytes(path: String): ByteArray\n")
		var tops strings.Builder
		for _, ty := range []string{"string", "drawable", "font", "plurals", "array"} {
			b.WriteString("  object " + ty + supers + " {\n")
			ns := make([]string, 0, len(names[ty]))
			for n := range names[ty] {
				ns = append(ns, n)
			}
			sort.Strings(ns)
			for _, n := range ns {
				if !isKotlinIdent(n) {
					continue
				}
				b.WriteString("    val " + n + ": " + genOpaqueSuper + "\n")
				tops.WriteString("val Res." + ty + "." + n + ": " + genOpaqueSuper + "\n")
			}
			b.WriteString("  }\n")
		}
		b.WriteString("}\n")
		b.WriteString(tops.String())
		out = append(out, newTextFile("compose/"+pkg, b.String()))
	}
	return out
}
