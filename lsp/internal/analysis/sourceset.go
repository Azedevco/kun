package analysis

// Kotlin Multiplatform source sets.
//
// A KMP module keeps its code in src/<set>/kotlin (commonMain, androidMain, iosMain, ...). Code in
// a source set sees only its own declarations and those of the sets it depends on (commonMain for
// every platform set, iosMain/appleMain/nativeMain for the iOS targets, custom sets declared with
// `dependsOn`), and its platform APIs: commonMain of a module that also targets iOS or JS sees no
// java.* or android.* API.
//
// The model is built from the module's build file (targets, `dependsOn` edges, a custom
// `applyHierarchyTemplate`) and the source directories that exist. Whatever it cannot tell is
// treated permissively: an unknown source set sees everything and is seen by everything, so the
// filtering can only drop candidates that certainly are not visible.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

// SourceSetInfo describes the KMP source set of a file.
type SourceSetInfo struct {
	Module    string   // module directory
	Name      string   // e.g. "commonMain", "iosMain"
	Platforms []string // target families the set is compiled for ("android", "jvm", "js", "wasmJs", "iosArm64", ...); "?" for an unknown target
}

type ssModule struct {
	dir     string
	kmp     bool
	parents map[string][]string // set -> sets it depends on (build file + default hierarchy)
	known   map[string]bool     // sets whose dependencies are known
	leaves  map[string]string   // compilation set ("<target>Main") -> target family ("" unknown)
	closure map[string]map[string]bool
	plats   map[string]map[string]bool
	hasDeps map[string]bool // sets that some known set depends on
}

type fileSet struct {
	mod   *ssModule
	name  string          // the set's name ("commonTest", ...)
	main  string          // the main set it belongs to ("commonMain" for "commonTest")
	vis   map[string]bool // sets visible from this one (nil: unknown, everything)
	plats map[string]bool // target families (nil/empty: unknown)
}

type ssCache struct {
	mu      sync.Mutex
	dirty   bool
	modules map[string]*ssModule // module dir -> model
	files   map[string]*fileSet  // file URI -> set (nil entry: not in a KMP source set)
	// kmp: some indexed file lies in a KMP source set (valid while kmpKnown)
	kmp, kmpKnown bool
}

func (w *Workspace) ssInvalidate() {
	w.ss.mu.Lock()
	w.ss.dirty = true
	w.ss.mu.Unlock()
}

// isBuildFile reports whether uri names a Gradle build script.
func isBuildFile(uri string) bool {
	return strings.HasSuffix(uri, "/build.gradle.kts") || strings.HasSuffix(uri, "/build.gradle")
}

var srcSetRE = regexp.MustCompile(`^[a-z][A-Za-z0-9]*$`)

// splitSetPath returns the module directory and source set name of a path .../<module>/src/<set>/<kotlin|java>/...
func splitSetPath(path string) (module, set string, ok bool) {
	p := filepath.ToSlash(path)
	i := strings.LastIndex(p, "/src/")
	for i >= 0 {
		rest := p[i+5:]
		if j := strings.IndexByte(rest, '/'); j > 0 {
			set = rest[:j]
			after := rest[j+1:]
			if (strings.HasPrefix(after, "kotlin/") || strings.HasPrefix(after, "java/")) && srcSetRE.MatchString(set) {
				return p[:i], set, true
			}
		}
		i = strings.LastIndex(p[:i], "/src/")
	}
	return "", "", false
}

// SourceSet returns the KMP source set of f.
func (w *Workspace) SourceSet(f *File) (SourceSetInfo, bool) {
	fs := w.fileSetOf(f)
	if fs == nil {
		return SourceSetInfo{}, false
	}
	var ps []string
	for p := range fs.plats {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return SourceSetInfo{Module: fs.mod.dir, Name: fs.name, Platforms: ps}, true
}

func (w *Workspace) fileSetOf(f *File) *fileSet {
	if f == nil || f == w.builtins || !strings.HasPrefix(f.URI, "file:") || strings.HasSuffix(f.URI, ".kts") {
		return nil
	}
	w.ss.mu.Lock()
	defer w.ss.mu.Unlock()
	if w.ss.dirty || w.ss.files == nil {
		w.ss.files = map[string]*fileSet{}
		w.ss.modules = map[string]*ssModule{}
		w.ss.dirty = false
		w.ss.kmpKnown = false
	}
	if fs, ok := w.ss.files[f.URI]; ok {
		return fs
	}
	var fs *fileSet
	if dir, set, ok := splitSetPath(URIToPath(f.URI)); ok {
		m := w.ss.modules[dir]
		if m == nil {
			m = w.loadModule(dir)
			w.ss.modules[dir] = m
		}
		// src/main, src/test, src/debug: the Android/JVM layout, not a KMP source set
		if m.kmp && (strings.HasSuffix(set, "Main") || strings.HasSuffix(set, "Test")) {
			fs = m.fileSet(set)
		}
	}
	w.ss.files[f.URI] = fs
	return fs
}

// buildText returns the module's build script: the indexed copy if any, else the file on disk.
func (w *Workspace) buildText(dir string) string {
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		p := filepath.Join(filepath.FromSlash(dir), name)
		w.mu.RLock()
		f := w.files[PathToURI(p)]
		w.mu.RUnlock()
		if f != nil {
			return f.Doc.Text
		}
		if data, err := os.ReadFile(p); err == nil {
			return string(data)
		}
	}
	return ""
}

// setDirs lists the source sets present in the module: directories under src/ and sets of
// indexed files.
func (w *Workspace) setDirs(dir string) []string {
	seen := map[string]bool{}
	if ents, err := os.ReadDir(filepath.Join(filepath.FromSlash(dir), "src")); err == nil {
		for _, e := range ents {
			if e.IsDir() && srcSetRE.MatchString(e.Name()) {
				seen[e.Name()] = true
			}
		}
	}
	prefix := PathToURI(filepath.FromSlash(dir)) + "/src/"
	w.mu.RLock()
	for uri := range w.files {
		if strings.HasPrefix(uri, prefix) {
			if _, set, ok := splitSetPath(URIToPath(uri)); ok {
				seen[set] = true
			}
		}
	}
	w.mu.RUnlock()
	var out []string
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// target presets: the family of each target kind
var targetPresets = map[string]string{
	"androidTarget": "android", "android": "android", "androidLibrary": "android",
	"jvm": "jvm", "js": "js", "wasmJs": "wasmJs", "wasmWasi": "wasmWasi",
	"iosX64": "iosX64", "iosArm64": "iosArm64", "iosSimulatorArm64": "iosSimulatorArm64",
	"macosX64": "macosX64", "macosArm64": "macosArm64",
	"tvosX64": "tvosX64", "tvosArm64": "tvosArm64", "tvosSimulatorArm64": "tvosSimulatorArm64",
	"watchosX64": "watchosX64", "watchosArm32": "watchosArm32", "watchosArm64": "watchosArm64",
	"watchosSimulatorArm64": "watchosSimulatorArm64", "watchosDeviceArm64": "watchosDeviceArm64",
	"linuxX64": "linuxX64", "linuxArm64": "linuxArm64", "mingwX64": "mingwX64",
	"androidNativeArm32": "androidNativeArm32", "androidNativeArm64": "androidNativeArm64",
	"androidNativeX86": "androidNativeX86", "androidNativeX64": "androidNativeX64",
}

// defaultParents is Kotlin's default hierarchy template (plus the web group of Kotlin 2.2.20).
func defaultParents(set string) ([]string, bool) {
	switch set {
	case "commonMain":
		return nil, true
	case "jvmMain", "androidMain", "nativeMain", "webMain", "wasmWasiMain":
		return []string{"commonMain"}, true
	case "jsMain", "wasmJsMain":
		return []string{"webMain", "commonMain"}, true
	case "appleMain", "linuxMain", "mingwMain", "androidNativeMain":
		return []string{"nativeMain"}, true
	case "iosMain", "macosMain", "tvosMain", "watchosMain":
		return []string{"appleMain"}, true
	}
	if !strings.HasSuffix(set, "Main") {
		return nil, false
	}
	target := strings.TrimSuffix(set, "Main")
	if _, ok := targetPresets[target]; !ok {
		return nil, false
	}
	for _, g := range []string{"ios", "macos", "tvos", "watchos", "linux", "mingw", "androidNative"} {
		if strings.HasPrefix(target, g) && len(target) > len(g) {
			return []string{g + "Main"}, true
		}
	}
	return []string{"commonMain"}, true
}

var (
	reTarget    = regexp.MustCompile(`\b(androidTarget|androidLibrary|android|jvm|js|wasmJs|wasmWasi|ios|iosX64|iosArm64|iosSimulatorArm64|macosX64|macosArm64|tvosX64|tvosArm64|tvosSimulatorArm64|watchosX64|watchosArm32|watchosArm64|watchosSimulatorArm64|watchosDeviceArm64|linuxX64|linuxArm64|mingwX64|androidNativeArm32|androidNativeArm64|androidNativeX86|androidNativeX64)\s*(\(\s*(?:name\s*=\s*)?(?:"(\w+)")?|\{)`)
	reDependsOn = regexp.MustCompile(`\bdependsOn\s*(\(|\s+\w)`)
	reQuoted    = regexp.MustCompile(`"(\w+)"`)
	reIdent     = regexp.MustCompile(`[A-Za-z_]\w*`)
	reGroup     = regexp.MustCompile(`\bgroup\s*\(\s*"(\w+)"\s*\)\s*\{`)
	reWith      = regexp.MustCompile(`\bwith(\w+)\s*\(\s*\)`)
)

func (w *Workspace) loadModule(dir string) *ssModule {
	m := &ssModule{dir: dir, parents: map[string][]string{}, known: map[string]bool{}, leaves: map[string]string{},
		closure: map[string]map[string]bool{}, plats: map[string]map[string]bool{}, hasDeps: map[string]bool{}}
	src := stripGradleComments(w.buildText(dir))
	dirs := w.setDirs(dir)
	for _, d := range dirs {
		if d == "commonMain" || d == "commonTest" {
			m.kmp = true
		}
	}
	if strings.Contains(strings.ToLower(src), "multiplatform") {
		m.kmp = true
	}
	if !m.kmp {
		return m
	}
	// targets
	for _, mt := range reTarget.FindAllStringSubmatchIndex(src, -1) {
		kind := src[mt[2]:mt[3]]
		if mt[2] > 0 && (src[mt[2]-1] == '.' || src[mt[2]-1] == '"') {
			continue // `libs.plugins.android...`, `id("android")`
		}
		name := kind
		if mt[6] >= 0 {
			name = src[mt[6]:mt[7]]
		}
		switch kind {
		case "androidTarget", "androidLibrary":
			name = "android"
		case "ios": // deprecated shortcut: iosX64 + iosArm64 with an iosMain set
			m.leaves["iosX64Main"] = "iosX64"
			m.leaves["iosArm64Main"] = "iosArm64"
			continue
		case "android":
			if !strings.Contains(src[mt[0]:mt[1]], "(") {
				continue // `android { ... }`: the Android extension, not a target
			}
		}
		m.leaves[name+"Main"] = targetPresets[kind]
		if name != kind {
			// a custom-named target (`jvm("desktop")`) has no default parents of its own
			m.parents[name+"Main"] = append(m.parents[name+"Main"], "commonMain")
			m.known[name+"Main"] = true
		}
	}
	// source directories named after a target are compilations of it
	for _, d := range dirs {
		if !strings.HasSuffix(d, "Main") {
			continue
		}
		if fam, ok := targetPresets[strings.TrimSuffix(d, "Main")]; ok {
			if _, seen := m.leaves[d]; !seen {
				m.leaves[d] = fam
			}
		}
	}
	m.parseDependsOn(src)
	m.parseHierarchyTemplate(src)
	// default hierarchy
	all := map[string]bool{"commonMain": true}
	for _, d := range dirs {
		all[mainOf(d)] = true
	}
	for l := range m.leaves {
		all[l] = true
	}
	for s := range m.parents {
		all[s] = true
	}
	for s := range all {
		if ps, ok := defaultParents(s); ok {
			m.parents[s] = appendUniq(m.parents[s], ps...)
			m.known[s] = true
		}
	}
	// intermediate default sets (iosMain, appleMain, ...) are known even without a directory
	changed := true
	for changed {
		changed = false
		for s := range m.parents {
			for _, p := range m.parents[s] {
				if _, ok := m.parents[p]; !ok {
					if ps, ok := defaultParents(p); ok {
						m.parents[p] = ps
						m.known[p] = true
						changed = true
					}
				}
			}
		}
	}
	for s, ps := range m.parents {
		if m.known[s] {
			for _, p := range ps {
				m.hasDeps[p] = true
			}
		}
	}
	// a directory that is a compilation of an unknown target (custom name declared somewhere we
	// cannot see): its platform is unknown
	for _, d := range dirs {
		if strings.HasSuffix(d, "Main") && !m.known[d] {
			if _, ok := m.leaves[d]; !ok {
				m.leaves[d] = ""
			}
		}
	}
	return m
}

func appendUniq(xs []string, ys ...string) []string {
	for _, y := range ys {
		found := false
		for _, x := range xs {
			found = found || x == y
		}
		if !found {
			xs = append(xs, y)
		}
	}
	return xs
}

// setNameOf extracts a source set name from an expression: `commonMain`, `commonMain.get()`,
// `getByName("commonMain")`, `sourceSets["commonMain"]`, `sourceSets.commonMain.get()`.
func setNameOf(expr string) string {
	expr = strings.TrimSpace(expr)
	if q := reQuoted.FindStringSubmatch(expr); q != nil {
		return q[1]
	}
	ids := reIdent.FindAllString(expr, -1)
	for i := len(ids) - 1; i >= 0; i-- {
		switch ids[i] {
		case "get", "getting", "getByName", "named", "sourceSets", "kotlin", "by", "creating", "value":
			continue
		}
		return ids[i]
	}
	return ""
}

// enclosingBlockSets returns the source sets configured by the innermost `{` block around off:
// `val iosMain by creating {`, `iosMain {`, `getByName("iosMain") {`,
// `configure(listOf(iosMain, jvmMain)) {`, `listOf(iosX64Main, iosArm64Main).forEach {`.
func enclosingBlockSets(src string, off int) []string {
	depth := 0
	for i := off - 1; i >= 0; i-- {
		switch src[i] {
		case '}':
			depth++
		case '{':
			if depth > 0 {
				depth--
				continue
			}
			return blockSubjects(strings.TrimRight(src[:i], " \t\r\n"))
		}
	}
	return nil
}

var reByDelegate = regexp.MustCompile(`val\s+(\w+)\s+by\s+(?:creating|getting)$`)

// blockSubjects returns the source sets named by the text before a configuration block's `{`.
func blockSubjects(head string) []string {
	for _, suf := range []string{".forEach", ".configureEach", ".all", ".apply", ".configure", ".invoke", ".run", ".with"} {
		if strings.HasSuffix(head, suf) {
			head = strings.TrimSuffix(head, suf)
			break
		}
	}
	if strings.HasSuffix(head, ")") {
		// the call before the block: find its `(`
		depth := 0
		open := -1
		for k := len(head) - 1; k >= 0; k-- {
			if head[k] == ')' {
				depth++
			} else if head[k] == '(' {
				depth--
				if depth == 0 {
					open = k
					break
				}
			}
		}
		if open < 0 {
			return nil
		}
		k := open
		for k > 0 && isIdentByte(head[k-1]) {
			k--
		}
		fn, inner := head[k:open], head[open+1:len(head)-1]
		switch fn {
		case "listOf", "setOf", "arrayOf", "configure":
			if fn == "configure" {
				if i := strings.Index(inner, "("); i >= 0 && strings.HasSuffix(strings.TrimSpace(inner), ")") {
					inner = strings.TrimSpace(inner)[i+1 : len(strings.TrimSpace(inner))-1]
				}
			}
			var out []string
			for _, part := range splitTopLevel(inner) {
				if n := setNameOf(part); n != "" {
					out = append(out, n)
				}
			}
			return out
		}
		if q := reQuoted.FindStringSubmatch(head[open:]); q != nil {
			return []string{q[1]} // getByName("x") / create("x") / named("x") / maybeCreate("x")
		}
		return nil
	}
	k := len(head)
	for k > 0 && isIdentByte(head[k-1]) {
		k--
	}
	word := head[k:]
	if word == "creating" || word == "getting" {
		if mm := reByDelegate.FindStringSubmatch(head); mm != nil {
			return []string{mm[1]}
		}
		return nil
	}
	if srcSetRE.MatchString(word) && (strings.HasSuffix(word, "Main") || strings.HasSuffix(word, "Test")) {
		return []string{word}
	}
	return nil
}

// splitTopLevel splits s at commas outside brackets.
func splitTopLevel(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

func (m *ssModule) parseDependsOn(src string) {
	for _, mt := range reDependsOn.FindAllStringSubmatchIndex(src, -1) {
		// the argument
		argStart := mt[2]
		var arg string
		if src[argStart] == '(' {
			depth := 0
			end := -1
			for k := argStart; k < len(src); k++ {
				if src[k] == '(' {
					depth++
				} else if src[k] == ')' {
					depth--
					if depth == 0 {
						end = k
						break
					}
				}
			}
			if end < 0 {
				continue
			}
			arg = src[argStart+1 : end]
		} else {
			// Groovy: dependsOn commonMain
			e := argStart
			for e < len(src) && src[e] != '\n' && src[e] != ';' && src[e] != '}' {
				e++
			}
			arg = src[argStart:e]
		}
		// the subjects: `x.dependsOn(`, `this/it/get().dependsOn(` or a bare call: the enclosing block
		var subjects []string
		head := strings.TrimRight(src[:mt[0]], " \t")
		if strings.HasSuffix(head, ".") {
			head = strings.TrimSuffix(head, ".")
			k := len(head)
			for k > 0 && (isIdentByte(head[k-1]) || strings.IndexByte(`"()[].`, head[k-1]) >= 0) {
				k--
			}
			expr := strings.TrimPrefix(head[k:], ".")
			switch strings.TrimSuffix(expr, ".get()") {
			case "this", "it", "get()", "":
				subjects = enclosingBlockSets(src, mt[0])
			default:
				if n := setNameOf(expr); n != "" {
					subjects = []string{n}
				}
			}
		} else {
			subjects = enclosingBlockSets(src, mt[0])
		}
		var dep string
		switch a := strings.TrimSpace(arg); a {
		case "this", "it", "get()":
			if ss := enclosingBlockSets(src, mt[0]); len(ss) == 1 {
				dep = ss[0]
			}
		default:
			dep = setNameOf(a)
		}
		for _, subject := range subjects {
			if subject == "" || dep == "" || subject == dep {
				continue
			}
			m.parents[subject] = appendUniq(m.parents[subject], dep)
			m.known[subject] = true
		}
	}
}

func isIdentBefore(s string, i int) bool { return i > 0 && isIdentByte(s[i-1]) }

// parseHierarchyTemplate reads `applyHierarchyTemplate { common { group("x") { withJvm() } } }`.
func (m *ssModule) parseHierarchyTemplate(src string) {
	i := strings.Index(src, "applyHierarchyTemplate")
	if i < 0 {
		return
	}
	open := strings.IndexByte(src[i:], '{')
	if open < 0 {
		return
	}
	open += i
	// walk the block, tracking the group stack
	type frame struct{ group string }
	var stack []frame
	depth := 0
	cur := func() string {
		for k := len(stack) - 1; k >= 0; k-- {
			if stack[k].group != "" {
				return stack[k].group
			}
		}
		return "common"
	}
	for k := open; k < len(src); k++ {
		switch src[k] {
		case '{':
			g := ""
			if mm := reGroup.FindStringSubmatchIndex(src[max(open, k-80) : k+1]); mm != nil && max(open, k-80)+mm[1] == k+1 {
				g = src[max(open, k-80)+mm[2] : max(open, k-80)+mm[3]]
				parent := cur()
				m.parents[g+"Main"] = appendUniq(m.parents[g+"Main"], parent+"Main")
				m.known[g+"Main"] = true
			}
			stack = append(stack, frame{g})
			depth++
		case '}':
			depth--
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if depth == 0 {
				return
			}
		case 'w':
			if mm := reWith.FindStringSubmatch(src[k:min(len(src), k+40)]); mm != nil && strings.HasPrefix(src[k:], mm[0]) && !isIdentBefore(src, k) {
				g := cur()
				if g == "common" {
					continue
				}
				for _, leaf := range templateLeaves(mm[1]) {
					m.parents[leaf] = appendUniq(m.parents[leaf], g+"Main")
				}
			}
		}
	}
}

// templateLeaves maps a hierarchy template predicate (withJvm, withIos, ...) to source sets.
func templateLeaves(what string) []string {
	switch what {
	case "AndroidTarget", "Android":
		return []string{"androidMain"}
	case "Jvm":
		return []string{"jvmMain"}
	case "Js":
		return []string{"jsMain"}
	case "WasmJs":
		return []string{"wasmJsMain"}
	case "WasmWasi":
		return []string{"wasmWasiMain"}
	case "Ios":
		return []string{"iosMain"}
	case "Macos":
		return []string{"macosMain"}
	case "Tvos":
		return []string{"tvosMain"}
	case "Watchos":
		return []string{"watchosMain"}
	case "Apple":
		return []string{"appleMain"}
	case "Native":
		return []string{"nativeMain"}
	case "Linux":
		return []string{"linuxMain"}
	case "Mingw":
		return []string{"mingwMain"}
	}
	t := strings.ToLower(what[:1]) + what[1:]
	if _, ok := targetPresets[t]; ok {
		return []string{t + "Main"}
	}
	return nil
}

// mainOf maps a test set to its main set: commonTest -> commonMain, androidUnitTest -> androidMain.
func mainOf(set string) string {
	switch set {
	case "androidUnitTest", "androidInstrumentedTest", "androidTest", "androidHostTest", "androidDeviceTest":
		return "androidMain"
	}
	if strings.HasSuffix(set, "Test") {
		return strings.TrimSuffix(set, "Test") + "Main"
	}
	return set
}

// closureOf returns the sets visible from the main set s (itself and its transitive
// dependencies), or nil when some of them are unknown.
func (m *ssModule) closureOf(s string) map[string]bool {
	if c, ok := m.closure[s]; ok {
		return c
	}
	m.closure[s] = nil // cycle guard
	if !m.known[s] {
		return nil
	}
	c := map[string]bool{s: true}
	for _, p := range m.parents[s] {
		pc := m.closureOf(p)
		if pc == nil {
			if m.known[p] {
				return nil
			}
			c[p] = true // an unknown parent: visible, its own parents unknown (permissive: see visibleSet)
			continue
		}
		for k := range pc {
			c[k] = true
		}
	}
	m.closure[s] = c
	return c
}

// platformsOf returns the target families the main set s is compiled for (nil when unknown).
func (m *ssModule) platformsOf(s string) map[string]bool {
	if p, ok := m.plats[s]; ok {
		return p
	}
	out := map[string]bool{}
	for leaf, fam := range m.leaves {
		c := m.closureOf(leaf)
		switch {
		case leaf == s:
		case c == nil && s == "commonMain":
			// every compilation sees commonMain
		case c == nil || !c[s]:
			continue
		}
		if fam == "" {
			fam = "?"
		}
		out[fam] = true
	}
	if len(out) == 0 {
		out = nil
	}
	m.plats[s] = out
	return out
}

func (m *ssModule) fileSet(set string) *fileSet {
	main := mainOf(set)
	fs := &fileSet{mod: m, name: set, main: main}
	if c := m.closureOf(main); c != nil {
		fs.vis = map[string]bool{set: true}
		for k := range c {
			fs.vis[k] = true
			if set != main {
				fs.vis[strings.TrimSuffix(k, "Main")+"Test"] = true
			}
		}
		if set != main && main == "androidMain" {
			fs.vis["androidUnitTest"], fs.vis["androidInstrumentedTest"], fs.vis["androidTest"] = true, true, true
		}
	}
	fs.plats = m.platformsOf(main)
	return fs
}

// orphan reports whether no known set of the module depends on s while s is not a compilation:
// some edge to it was not understood, so it must not be hidden.
func (m *ssModule) orphan(s string) bool {
	main := mainOf(s)
	if _, leaf := m.leaves[main]; leaf {
		return false
	}
	return !m.hasDeps[main]
}

// visibleSet reports whether code in source set from may use declarations of source set to.
func visibleSet(from, to *fileSet) bool {
	if from == nil || to == nil || from == to {
		return true
	}
	if from.mod == to.mod && from.vis != nil {
		if from.vis[to.name] {
			return true
		}
		m := to.mod
		if !m.known[mainOf(to.name)] || m.orphan(to.name) {
			return true // a set we do not understand: never hide it
		}
		if strings.HasSuffix(to.name, "Test") && !strings.HasSuffix(from.name, "Test") && to.name != from.name {
			return false // main code never sees test code
		}
		return false
	}
	// across modules: Gradle matches the source sets of a dependency by name (commonMain sees the
	// dependency's commonMain, iosMain its iosMain, ...); only well-known set names are judged
	if strings.HasSuffix(to.name, "Test") && !strings.HasSuffix(from.name, "Test") {
		return from.mod != to.mod // another module's tests are never visible, but stay permissive
	}
	if from.vis == nil || from.vis[to.name] {
		return true
	}
	if _, std := defaultParents(mainOf(to.name)); !std || to.plats["?"] || len(to.plats) == 0 {
		return true
	}
	if len(from.plats) == 1 && from.plats["android"] && to.plats["jvm"] {
		return true // Android code may consume a dependency's JVM variant
	}
	return false
}

// jvmOnly reports whether every platform of the set is JVM-based (Android or JVM).
func (fs *fileSet) jvmFree() bool {
	if fs == nil || len(fs.plats) == 0 {
		return false
	}
	for p := range fs.plats {
		if p != "android" && p != "jvm" && p != "?" {
			return true
		}
	}
	return false
}

// platformPackage reports whether pkg belongs to the JVM or Android platform API.
func platformPackage(pkg string) bool {
	for _, p := range []string{"java.", "javax.", "android.", "dalvik.", "sun.", "jdk."} {
		if strings.HasPrefix(pkg, p) {
			return true
		}
	}
	return pkg == "java" || pkg == "android"
}

// PlatformImport reports whether an import path names the JVM or Android platform API.
func PlatformImport(path string) bool { return platformPackage(path) }

// FileVisible reports whether code in from may refer to the declarations of file to: KMP source
// set visibility, and no JVM/Android API in sets compiled for other platforms too.
func (w *Workspace) FileVisible(from, to *File) bool {
	if from == nil || to == nil || from == to || to == w.builtins {
		return true
	}
	if w.isTestLib(to) && !IsTestSourcePath(from.URI) {
		return false // a test-only dependency: not on the main compile classpath
	}
	fs := w.fileSetOf(from)
	if fs == nil {
		// non-KMP code (an Android app module): sees KMP sets that are compiled for the JVM
		ts := w.fileSetOf(to)
		if ts == nil || len(ts.plats) == 0 || ts.plats["?"] {
			return true
		}
		return ts.plats["android"] || ts.plats["jvm"]
	}
	if w.isLibFile(to) {
		return !fs.jvmFree() || !platformPackage(to.AST.Package)
	}
	return visibleSet(fs, w.fileSetOf(to))
}

func (w *Workspace) isLibFile(f *File) bool {
	if strings.HasPrefix(f.URI, genScheme) {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	_, ok := w.libFiles[f.URI]
	return ok
}

// PlatformLibsApply reports whether the indexed libraries (JVM/Android variants) describe the API
// that f is compiled against. They do not for a source set compiled only for non-JVM targets
// (iosMain, jsMain, ...): there the library-dependent checks must stay silent.
func (w *Workspace) PlatformLibsApply(f *File) bool {
	fs := w.fileSetOf(f)
	if fs == nil {
		return true
	}
	if fs.plats == nil {
		// unknown targets: commonMain code only uses API that every platform has
		return fs.main == "commonMain"
	}
	return fs.plats["android"] || fs.plats["jvm"]
}

// PlatformAPIHidden reports whether java.*/android.* packages are unavailable in f (a KMP source
// set that is compiled for a non-JVM target too).
func (w *Workspace) PlatformAPIHidden(f *File) bool { return w.fileSetOf(f).jvmFree() }

// visibleFrom filters ts to the declarations that code in from can see, and where both an
// `expect` declaration and its `actual` are visible (platform code) keeps the actual.
func (r *Resolver) visibleFrom(from *File, ts []Target) []Target {
	if from == nil || len(ts) == 0 {
		return ts
	}
	if r.W.fileSetOf(from) == nil {
		// non-KMP code: only KMP sets of other platforms can be hidden
		if !r.W.hasKMP() && !r.W.hasTestLibs() {
			return ts
		}
	}
	var out []Target
	for _, t := range ts {
		if r.W.FileVisible(from, t.File) {
			out = append(out, t)
		}
	}
	return preferActual(out)
}

// preferActual drops `expect` declarations whose `actual` counterpart is also in ts.
func preferActual(ts []Target) []Target {
	if len(ts) < 2 {
		return ts
	}
	hasActual := map[string]bool{}
	for _, t := range ts {
		if t.Decl.HasModifier("actual") {
			hasActual[expectKey(t)] = true
		}
	}
	if len(hasActual) == 0 {
		return ts
	}
	var out []Target
	for _, t := range ts {
		if t.Decl.HasModifier("expect") && hasActual[expectKey(t)] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// expectKey identifies an expect/actual pair: package, enclosing classes, name and kind.
func expectKey(t Target) string {
	k := t.Decl.Name
	for p := t.Decl.Parent; p != nil; p = p.Parent {
		k = p.Name + "." + k
	}
	kind := "v"
	switch {
	case t.Decl.Kind == kotlin.KindFunction:
		kind = "f" + itoa(len(t.Decl.Params))
	case IsClassLike(t.Decl) || t.Decl.Kind == kotlin.KindTypeAlias:
		kind = "c"
	}
	pkg := ""
	if t.File != nil && t.File.AST != nil {
		pkg = t.File.AST.Package
	}
	return pkg + ":" + k + ":" + kind
}

// hasKMP reports whether some indexed file lies in a KMP source set (cached per index generation).
func (w *Workspace) hasKMP() bool {
	w.ss.mu.Lock()
	if !w.ss.dirty && w.ss.kmpKnown {
		v := w.ss.kmp
		w.ss.mu.Unlock()
		return v
	}
	w.ss.mu.Unlock()
	kmp := false
	for _, f := range w.Files() {
		if w.fileSetOf(f) != nil {
			kmp = true
			break
		}
	}
	w.ss.mu.Lock()
	w.ss.kmp, w.ss.kmpKnown = kmp, true
	w.ss.mu.Unlock()
	return kmp
}

// ExpectActualCounterparts returns, for an `expect` declaration, its `actual` declarations in the
// workspace, and for an `actual` one, the `expect` declaration(s).
func (r *Resolver) ExpectActualCounterparts(t Target) []Target {
	d := t.Decl
	want := ""
	switch {
	case d.HasModifier("expect") || d.Parent != nil && hasModifierUp(d.Parent, "expect"):
		want = "actual"
	case d.HasModifier("actual"):
		want = "expect"
	default:
		return nil
	}
	key := expectKey(t)
	var out []Target
	for _, f := range r.W.Files() {
		if f.AST.Package != t.File.AST.Package {
			continue
		}
		f.AST.Walk(func(c *kotlin.Decl) bool {
			if c.Name != d.Name || c == d {
				return true
			}
			ct := Target{c, f}
			if expectKey(ct) != key {
				return true
			}
			if c.HasModifier(want) || want == "actual" && c.Parent != nil && hasModifierUp(c.Parent, "actual") ||
				want == "expect" && c.Parent != nil && hasModifierUp(c.Parent, "expect") {
				out = append(out, ct)
			}
			return true
		})
	}
	return out
}

func hasModifierUp(d *kotlin.Decl, m string) bool {
	for ; d != nil; d = d.Parent {
		if d.HasModifier(m) {
			return true
		}
	}
	return false
}
