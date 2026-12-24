// Package analysis indexes Kotlin files and resolves names.
package analysis

import (
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/Azedevco/kun/lsp/internal/kotlin"
	"github.com/Azedevco/kun/lsp/internal/text"
)

//go:embed builtins.kt
var builtinsSrc string

// BuiltinsURI is the pseudo URI of the bundled stdlib stubs.
const BuiltinsURI = "kotlin-builtins:///kotlin/builtins.kt"

// DefaultImports are packages implicitly imported into every Kotlin file.
var DefaultImports = []string{"kotlin", "kotlin.annotation", "kotlin.collections", "kotlin.comparisons",
	"kotlin.io", "kotlin.ranges", "kotlin.sequences", "kotlin.text", "kotlin.jvm", "java.lang"}

// File is an indexed file.
type File struct {
	URI  string
	Doc  *text.Document
	AST  *kotlin.File
	Open bool

	code   []kotlin.Token
	declAt map[int]*kotlin.Decl
}

// Workspace holds all known files.
type Workspace struct {
	mu        sync.RWMutex
	files     map[string]*File
	builtins  *File
	javaNames map[string]bool // class names of the project's .java sources (not parsed)
	gen       int
	idx       *index

	lib      *index           // library stubs (immutable once built)
	libFiles map[string]*File // uri -> library stub file
	testLibs map[string]bool  // uris of library stubs from test-only jars
	// package names and all their prefixes ("a", "a.b", "a.b.c") of the library stubs: of the
	// jars on the main classpath, and of all of them
	libPkgsMain, libPkgsAll map[string]bool

	gs genState // generated-code model (generated.go)

	optIn optInConfig // project-wide opt-ins from the build (optin.go)

	ss ssCache // KMP source sets (sourceset.go)
}

type index struct {
	gen      int
	types    map[string][]Target // simple name -> class-like declarations (all nesting levels)
	topLevel map[string][]Target // "pkg\x00name" -> top-level declarations
	byName   map[string][]Target // simple name -> all top-level declarations
	exts     map[string][]Target // name -> extension functions/properties
	// memberExts: name -> extensions declared inside a class (`fun Modifier.weight()` in RowScope),
	// usable only with that class as an implicit receiver.
	memberExts map[string][]Target
	// names: every declared (non-local) name, for "does this name exist at all" checks.
	names map[string]bool
	// inner: names declared other than at top level (members, parameters), package segments
	// and Java names; a name only declared top-level is visible only through imports.
	inner map[string]bool
	// funcs: name -> every function declared with that name (top level, member, member extension);
	// nonFunc: names that are also declared as something other than a function (property, class,
	// parameter, enum entry, ...), which may be invoked with a trailing lambda too.
	funcs   map[string][]Target
	nonFunc map[string]bool
	pkgs    map[string]bool // every package with declarations

	daggerOpaque bool // some annotation may generate Dagger components we do not model (generated.go)

	lib *index // library declarations, consulted after the workspace's own
}

func newIndex(gen int) *index {
	return &index{gen: gen, types: map[string][]Target{}, topLevel: map[string][]Target{},
		byName: map[string][]Target{}, exts: map[string][]Target{}, memberExts: map[string][]Target{}, names: map[string]bool{}, inner: map[string]bool{}, funcs: map[string][]Target{}, nonFunc: map[string]bool{},
		pkgs: map[string]bool{}}
}

func join(a, b []Target) []Target {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]Target, 0, len(a)+len(b))
	return append(append(out, a...), b...)
}

func (x *index) typesOf(name string) []Target {
	if x.lib == nil {
		return x.types[name]
	}
	return join(x.types[name], x.lib.types[name])
}

// declTypes is typesOf without the classes declared inside function bodies (which can be neither
// imported nor named from another file).
func (x *index) declTypes(name string) []Target {
	ts := x.typesOf(name)
	var out []Target
	for _, t := range ts {
		if !localDecl(t.Decl) {
			out = append(out, t)
		}
	}
	return out
}

// localDecl reports whether d is declared (at any depth) inside a function body or initializer.
func localDecl(d *kotlin.Decl) bool {
	for p := d.Parent; p != nil; p = p.Parent {
		if !IsClassLike(p) && p.Kind != kotlin.KindTypeParameter {
			return true
		}
	}
	return false
}

func (x *index) topLevelOf(pkg, name string) []Target {
	key := pkg + "\x00" + name
	if x.lib == nil {
		return x.topLevel[key]
	}
	return join(x.topLevel[key], x.lib.topLevel[key])
}

func (x *index) extsOf(name string) []Target {
	if x.lib == nil {
		return x.exts[name]
	}
	return join(x.exts[name], x.lib.exts[name])
}

func (x *index) memberExtsOf(name string) []Target {
	if x.lib == nil {
		return x.memberExts[name]
	}
	return join(x.memberExts[name], x.lib.memberExts[name])
}

func (x *index) funcsOf(name string) []Target {
	if x.lib == nil {
		return x.funcs[name]
	}
	return join(x.funcs[name], x.lib.funcs[name])
}

func (x *index) nonFuncName(name string) bool {
	return x.nonFunc[name] || x.lib != nil && x.lib.nonFunc[name]
}

func (x *index) hasName(name string) bool {
	return x.names[name] || x.lib != nil && x.lib.names[name]
}

// hasInnerName reports whether name is declared anywhere other than only at top level.
func (x *index) hasInnerName(name string) bool {
	return x.inner[name] || x.lib != nil && x.lib.inner[name]
}

func (x *index) hasPackage(pkg string) bool {
	return x.pkgs[pkg] || x.lib != nil && x.lib.pkgs[pkg]
}

// parts returns the workspace index followed by the library index.
func (x *index) parts() []*index {
	if x.lib == nil {
		return []*index{x}
	}
	return []*index{x, x.lib}
}

// add indexes the declarations of f (package pkg).
func (x *index) add(f *File, pkg string) {
	var addTypes func(ds []*kotlin.Decl)
	addTypes = func(ds []*kotlin.Decl) {
		for _, d := range ds {
			if d.Kind == kotlin.KindClass || d.Kind == kotlin.KindInterface || d.Kind == kotlin.KindObject || d.Kind == kotlin.KindTypeAlias {
				if d.Name != "" {
					x.types[d.Name] = append(x.types[d.Name], Target{d, f})
				}
				addTypes(d.Children)
			}
		}
	}
	addTypes(f.AST.Decls)
	// classes and objects declared inside function bodies: found by name like any other class
	// (a same-named class elsewhere makes the name ambiguous, which keeps the checks silent)
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.Name != "" && (d.Kind == kotlin.KindClass || d.Kind == kotlin.KindInterface || d.Kind == kotlin.KindObject) &&
			d.Parent != nil && !IsClassLike(d.Parent) && d.Parent.Kind != kotlin.KindTypeParameter {
			x.types[d.Name] = append(x.types[d.Name], Target{d, f})
			addTypes(d.Children)
		}
		return true
	})
	for _, d := range f.AST.Decls {
		if d.Name == "" || d.Kind == kotlin.KindInit {
			continue
		}
		t := Target{d, f}
		x.topLevel[pkg+"\x00"+d.Name] = append(x.topLevel[pkg+"\x00"+d.Name], t)
		x.byName[d.Name] = append(x.byName[d.Name], t)
		if d.Receiver != "" {
			x.exts[d.Name] = append(x.exts[d.Name], t)
		}
	}
	var walk func(ds []*kotlin.Decl, inClass bool)
	walk = func(ds []*kotlin.Decl, inClass bool) {
		for _, d := range ds {
			if d.Name != "" {
				x.names[d.Name] = true
				// nested classes are reached unqualified only inside their outer class (which
				// Lookup models) or through an import, so they do not count as inner names
				// members of objects are reached unqualified only inside the object or a
				// lambda/with receiver, both modelled by Lookup / inReceiverLambda
				inObject := d.Parent != nil && d.Parent.Kind == kotlin.KindObject
				if (inClass || d.Parent != nil) && !IsClassLike(d) && !inObject || d.Kind == kotlin.KindTypeAlias {
					x.inner[d.Name] = true
				}
				if d.Kind == kotlin.KindFunction {
					x.funcs[d.Name] = append(x.funcs[d.Name], Target{d, f})
				} else {
					x.nonFunc[d.Name] = true
				}
			}
			if inClass && d.Receiver != "" && d.Name != "" {
				x.memberExts[d.Name] = append(x.memberExts[d.Name], Target{d, f})
			}
			for _, p := range d.Params {
				if p.Name != "" {
					x.names[p.Name] = true
					x.inner[p.Name] = true
					x.nonFunc[p.Name] = true
				}
			}
			if IsClassLike(d) || d.Name == "<script>" {
				walk(d.Children, IsClassLike(d))
			}
		}
	}
	walk(f.AST.Decls, false)
	x.pkgs[pkg] = true
	for _, seg := range strings.Split(pkg, ".") {
		if seg != "" {
			x.names[seg] = true // fully qualified references start with a package name
			x.inner[seg] = true
		}
	}
}

// Target is a declaration in a file.
type Target struct {
	Decl *kotlin.Decl
	File *File
}

// New creates a workspace.
func New() *Workspace {
	w := &Workspace{files: map[string]*File{}, javaNames: map[string]bool{}, gs: newGenState()}
	doc := text.New(BuiltinsURI, 0, builtinsSrc)
	w.builtins = &File{URI: BuiltinsURI, Doc: doc, AST: kotlin.Parse(builtinsSrc, false)}
	return w
}

// IsBuiltin reports whether f is the stdlib stub file.
func (w *Workspace) IsBuiltin(f *File) bool { return f == w.builtins }

// IsLibrary reports whether f is a generated library stub.
func (w *Workspace) IsLibrary(f *File) bool {
	if f == nil {
		return false
	}
	if strings.HasPrefix(f.URI, genScheme) {
		return true // synthetic generated-code declarations are indexed like library stubs
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	_, ok := w.libFiles[f.URI]
	return ok
}

// HasLibraries reports whether library stubs are loaded.
func (w *Workspace) HasLibraries() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.lib != nil
}

// LibSource is a library stub to index.
type LibSource struct {
	Path   string
	Source string
	Test   bool // from a jar on the test classpaths only (testImplementation, androidTestImplementation, ...)
}

// SetLibraries parses and indexes library stubs, replacing any previous ones.
func (w *Workspace) SetLibraries(srcs []LibSource) {
	files := make([]*File, len(srcs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.NumCPU())
	for i, s := range srcs {
		wg.Add(1)
		go func(i int, s LibSource) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			uri := PathToURI(s.Path)
			ast := kotlin.Parse(s.Source, false)
			ast.Tokens = nil // declarations only: keep memory low
			files[i] = &File{URI: uri, Doc: text.New(uri, 0, s.Source), AST: ast}
		}(i, s)
	}
	wg.Wait()
	lib := newIndex(0)
	byURI := make(map[string]*File, len(files))
	testLibs := map[string]bool{}
	mainPkgs, allPkgs := map[string]bool{}, map[string]bool{}
	for i, f := range files {
		lib.add(f, f.AST.Package)
		byURI[f.URI] = f
		addPrefixes(allPkgs, f.AST.Package)
		if srcs[i].Test {
			testLibs[f.URI] = true
		} else {
			addPrefixes(mainPkgs, f.AST.Package)
		}
	}
	w.mu.Lock()
	w.lib = lib
	w.libFiles = byURI
	w.testLibs = testLibs
	w.libPkgsMain, w.libPkgsAll = mainPkgs, allPkgs
	w.gen++
	w.mu.Unlock()
}

// Update sets file contents and reparses.
func (w *Workspace) Update(doc *text.Document, open bool) *File {
	ast := kotlin.Parse(doc.Text, strings.HasSuffix(doc.URI, ".kts"))
	graftGenerated(ast)
	f := &File{URI: doc.URI, Doc: doc, AST: ast, Open: open}
	w.mu.Lock()
	_, existed := w.files[doc.URI]
	w.files[doc.URI] = f
	w.gen++
	w.mu.Unlock()
	if !existed || isBuildFile(doc.URI) {
		w.ssInvalidate() // a new source set directory or a changed build script
	}
	return f
}

// Close marks a file closed and reloads it from disk (or removes it).
func (w *Workspace) Close(uri string) {
	path := URIToPath(uri)
	data, err := os.ReadFile(path)
	if err != nil {
		w.Remove(uri)
		return
	}
	w.Update(text.New(uri, 0, string(data)), false)
}

// Remove drops a file.
func (w *Workspace) Remove(uri string) {
	w.mu.Lock()
	delete(w.files, uri)
	w.gen++
	w.mu.Unlock()
	w.ssInvalidate()
}

// Get returns a file.
func (w *Workspace) Get(uri string) *File {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if uri == BuiltinsURI {
		return w.builtins
	}
	if f, ok := w.files[uri]; ok {
		return f
	}
	if f, ok := w.libFiles[uri]; ok {
		return f
	}
	return w.gs.byURI[uri]
}

// Files returns all workspace files sorted by URI.
func (w *Workspace) Files() []*File {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]*File, 0, len(w.files))
	for _, f := range w.files {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URI < out[j].URI })
	return out
}

// Indexed reports whether LoadDir(root) would index the Kotlin file at path: it lies under root,
// outside skipped and hidden directories, except for sources under build/generated.
func Indexed(root, path string) bool {
	if !strings.HasSuffix(path, ".kt") && !strings.HasSuffix(path, ".kts") {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, d := range parts[:len(parts)-1] {
		if d == "build" {
			return i+1 < len(parts)-1 && parts[i+1] == "generated"
		}
		if skipDirs[d] || strings.HasPrefix(d, ".") {
			return false
		}
	}
	return true
}

// RemoveDir drops every file that is not open under the directory dir (a deleted folder).
func (w *Workspace) RemoveDir(dir string) int {
	prefix := strings.TrimSuffix(dir, "/") + "/"
	w.mu.Lock()
	n := 0
	for uri, f := range w.files {
		if strings.HasPrefix(uri, prefix) && !f.Open {
			delete(w.files, uri)
			n++
		}
	}
	if n > 0 {
		w.gen++
	}
	w.mu.Unlock()
	if n > 0 {
		w.ssInvalidate() // (lock order: ss.mu is never taken while holding mu)
	}
	return n
}

// skipDirs are directories never scanned.
var skipDirs = map[string]bool{".git": true, "build": true, ".gradle": true, ".idea": true, "out": true,
	"node_modules": true, ".kotlin": true, "target": true}

// LoadDir indexes all .kt/.kts files below root (open files are kept) and models the code that
// Gradle/AGP/annotation processors generate from the project (see generated.go).
func (w *Workspace) LoadDir(root string, limit int) int {
	n := w.loadDir(root, limit)
	w.ScanAndroid(root)
	return n
}

func (w *Workspace) loadDir(root string, limit int) int {
	n := 0
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && d.Name() == "build" {
				// sources generated by KSP/kapt/etc. are referenced like normal code
				if gen := filepath.Join(path, "generated"); gen != path {
					if st, err := os.Stat(gen); err == nil && st.IsDir() {
						n += w.loadDir(gen, limit-n)
					}
				}
				return filepath.SkipDir
			}
			if path != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".java") {
			w.mu.Lock()
			w.javaNames[strings.TrimSuffix(d.Name(), ".java")] = true
			w.gen++
			w.mu.Unlock()
			w.noteJava(path, d.Name())
			return nil
		}
		if strings.HasSuffix(path, ".proto") {
			if data, err := os.ReadFile(path); err == nil {
				w.noteProto(path, string(data))
				w.mu.Lock()
				for _, name := range ProtoNames(string(data)) {
					w.javaNames[name] = true
				}
				w.gen++
				w.mu.Unlock()
			}
			return nil
		}
		if !strings.HasSuffix(path, ".kt") && !strings.HasSuffix(path, ".kts") {
			return nil
		}
		if n >= limit {
			return filepath.SkipAll
		}
		uri := PathToURI(path)
		if f := w.Get(uri); f != nil && f.Open {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		w.Update(text.New(uri, 0, string(data)), false)
		n++
		return nil
	})
	return n
}

// PathToURI converts a file path to a file:// URI.
func PathToURI(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + escapePath(p)
}

func escapePath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == ' ' || c == '%' || c == '#' || c == '?' {
			b.WriteString("%" + strings.ToUpper(hex2(c)))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func hex2(c byte) string {
	const h = "0123456789abcdef"
	return string([]byte{h[c>>4], h[c&15]})
}

// URIToPath converts a file:// URI to a path.
func URIToPath(uri string) string {
	p := strings.TrimPrefix(uri, "file://")
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		if p[i] == '%' && i+2 < len(p) {
			if v, ok := unhex(p[i+1 : i+3]); ok {
				b.WriteByte(v)
				i += 2
				continue
			}
		}
		b.WriteByte(p[i])
	}
	s := b.String()
	// windows: /C:/x -> C:/x
	if len(s) > 2 && s[0] == '/' && s[2] == ':' {
		s = s[1:]
	}
	return filepath.FromSlash(s)
}

func unhex(s string) (byte, bool) {
	var v byte
	for i := 0; i < 2; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			v = v*16 + c - '0'
		case c >= 'a' && c <= 'f':
			v = v*16 + c - 'a' + 10
		case c >= 'A' && c <= 'F':
			v = v*16 + c - 'A' + 10
		default:
			return 0, false
		}
	}
	return v, true
}

// index returns the (lazily rebuilt) global index.
func (w *Workspace) index() *index {
	w.mu.RLock()
	if w.idx != nil && w.idx.gen == w.gen {
		idx := w.idx
		w.mu.RUnlock()
		return idx
	}
	gen := w.gen
	lib := w.lib
	files := make([]*File, 0, len(w.files)+1)
	files = append(files, w.builtins)
	for uri, f := range w.files {
		if _, isLib := w.libFiles[uri]; isLib {
			continue // a library stub opened in the editor is already indexed
		}
		files = append(files, f)
	}
	w.mu.RUnlock()
	sort.Slice(files[1:], func(i, j int) bool { return files[1+i].URI < files[1+j].URI })

	idx := newIndex(gen)
	idx.lib = lib
	w.mu.RLock()
	for n := range w.javaNames {
		idx.names[n] = true
		idx.inner[n] = true
	}
	w.mu.RUnlock()
	for _, f := range files {
		pkg := f.AST.Package
		if f == w.builtins {
			pkg = "kotlin"
		}
		idx.add(f, pkg)
	}
	genFiles := w.generatedFiles(files[1:])
	byURI := make(map[string]*File, len(genFiles))
	for _, f := range genFiles {
		idx.add(f, f.AST.Package)
		byURI[f.URI] = f
	}
	idx.daggerOpaque = w.daggerOpaque(files[1:])
	w.mu.RLock()
	for p := range w.gs.javaPkg {
		idx.pkgs[p] = true
	}
	w.mu.RUnlock()
	w.mu.Lock()
	if w.gen == gen {
		w.idx = idx
		w.gs.byURI = byURI
	}
	w.mu.Unlock()
	return idx
}

// AllTopLevel returns all top-level declarations of the workspace (excluding builtins and libraries).
func (w *Workspace) AllTopLevel() []Target {
	idx := w.index()
	var out []Target
	for _, ts := range idx.byName {
		for _, t := range ts {
			if t.File != w.builtins {
				out = append(out, t)
			}
		}
	}
	return out
}

// PackageOf returns the package of f.
func (w *Workspace) PackageOf(f *File) string {
	if f == w.builtins {
		return "kotlin"
	}
	if f == nil {
		return ""
	}
	return f.AST.Package
}

// byNameAll returns top-level declarations named name in the workspace and libraries.
func (x *index) byNameAll(name string) []Target {
	var out []Target
	for _, p := range x.parts() {
		out = append(out, p.byName[name]...)
	}
	return out
}

// addPrefixes adds pkg and every dotted prefix of it to set.
func addPrefixes(set map[string]bool, pkg string) {
	for pkg != "" {
		if set[pkg] {
			return
		}
		set[pkg] = true
		i := strings.LastIndexByte(pkg, '.')
		if i < 0 {
			return
		}
		pkg = pkg[:i]
	}
}

// IsTestSourcePath reports whether a file belongs to a test source set (src/test, src/androidTest,
// src/commonTest, src/jvmTest, src/androidUnitTest, src/testFixtures, ...), which sees the test
// classpaths.
func IsTestSourcePath(uri string) bool {
	p := strings.ReplaceAll(uri, "\\", "/")
	for {
		i := strings.Index(p, "/src/")
		if i < 0 {
			return false
		}
		p = p[i+len("/src/"):]
		set := p
		if j := strings.IndexByte(set, '/'); j >= 0 {
			set = set[:j]
		}
		if set == "test" || strings.HasSuffix(set, "Test") || strings.HasPrefix(set, "test") {
			return true
		}
	}
}

// isTestLib reports whether f is a library stub from a test-only jar.
func (w *Workspace) isTestLib(f *File) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.testLibs[f.URI]
}

func (w *Workspace) hasTestLibs() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return len(w.testLibs) > 0
}
