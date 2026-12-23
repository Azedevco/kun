package analysis

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Android project scan: Gradle build scripts, resources (res/, composeResources/), layouts and
// navigation graphs are read from disk (never running Gradle/AAPT) so that the code AGP and the
// resource plugins generate from them (R, BuildConfig, view/data binding classes, safe-args
// Directions/Args, Compose Multiplatform `Res`) can be modelled as synthetic declarations. See
// generated.go for how the model is injected and android_gen.go for the stub construction.
//
// Everything here errs on the side of "unknown": whenever the scan sees something it cannot model
// (an unrecognised Gradle plugin, custom resource source sets, resValue with computed names, ...)
// the affected generated classes are declared as opaque, i.e. they exist but nothing is reported
// about their members.

// androidScan is the result of scanning one or more project roots.
type androidScan struct {
	modules map[string]*androidModule // module dir -> module
	// project-wide facts
	propViewBinding, propDataBinding bool // gradle.properties android.defaults.buildfeatures.*
	nonTransitive, transitiveSet     bool // gradle.properties android.nonTransitiveRClass
	agpMajor                         int  // Android Gradle plugin major version, 0 if unknown
	convPlugins                      map[string]*convPlugin
	conv                             convInfo // convention plugins (build-logic, buildSrc, root allprojects)
	localPlugins                     map[string]bool
	orphanRes                        bool // resource directories outside any module
	lib                              *LibResources
}

// LibResources are the resource names of the project's library dependencies (the R.txt of every
// AAR on the classpath). Complete is false when some AAR could not be read.
type LibResources struct {
	Complete bool
	Names    map[string]map[string]bool // type -> names
}

// convInfo summarises what build-logic/buildSrc and root-level allprojects/subprojects blocks do.
type convInfo struct {
	present        bool
	appliesFrom    bool // `apply(from = ...)` in build logic
	viewBinding    bool
	dataBinding    bool
	resInexact     bool
	flavors        bool
	bcFields       map[string]string // name -> kotlin type ("" unknown)
	bcInexact      bool
	resValues      map[string]map[string]bool
	resValueUnsure bool
}

type androidModule struct {
	dir       string
	manifest  string // package attribute of the main manifest
	gradle    gradleInfo
	hasBuild  bool
	res       map[string]map[string]bool // R type -> names
	layouts   map[string]*layoutInfo     // layout file stem -> merged info
	navGraphs []*navGraph
	compose   *composeRes
	resFiles  int
}

func (m *androidModule) ns() string {
	if m.gradle.namespace != "" {
		return m.gradle.namespace
	}
	return m.manifest
}

type gradleInfo struct {
	namespace         string
	viewBinding       bool
	dataBinding       bool
	safeArgs          bool
	usesLocalPlugin   bool
	customResDirs     bool
	flavors           bool
	appliesFrom       bool
	isApplication     bool
	projectDeps       []string
	bcFields          map[string]string
	bcInexact         bool
	resValues         map[string]map[string]bool
	resValueUnsure    bool
	composeResources  bool
	composeResCustom  bool
	buildConfigOff    bool
	plugins           []string
	aliases           []string
	kotlinSerializ    bool
	text              string
	hasAndroidPlugins bool
}

// ---- Gradle text -------------------------------------------------------------------------

// stripGradleComments removes // and /* */ comments while leaving string literals intact.
func stripGradleComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return b.String()
			}
			i += end + 4
		case c == '"' && strings.HasPrefix(s[i:], `"""`):
			end := strings.Index(s[i+3:], `"""`)
			if end < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(s[i : i+end+6])
			i += end + 6
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(s) && s[j] != c && s[j] != '\n' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				j = len(s) - 1
			}
			b.WriteString(s[i : j+1])
			i = j + 1
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

var (
	reNamespace   = regexp.MustCompile(`\bnamespace\s*(?:=\s*)?["']([\w.]+)["']`)
	reViewBinding = regexp.MustCompile(`\bviewBinding\s*(?:=\s*|\s+)true\b|\bviewBinding\s*\{\s*(?:is)?[eE]nabled\s*=?\s*true|\bviewBinding\.(?:is)?[eE]nabled\s*=?\s*true|\bisViewBindingEnabled\s*=\s*true`)
	reDataBinding = regexp.MustCompile(`\bdataBinding\s*(?:=\s*|\s+)true\b|\bdataBinding\s*\{\s*(?:is)?[eE]nabled\s*=?\s*true|\bdataBinding\.(?:is)?[eE]nabled\s*=?\s*true|\bisDataBindingEnabled\s*=\s*true`)
	reBCFOff      = regexp.MustCompile(`\bbuildConfig\s*(?:=\s*|\s+)false\b`)
	reCustomRes   = regexp.MustCompile(`\bres\s*\.\s*(?:srcDirs?|setSrcDirs)\b|\bres\s*\{\s*srcDirs?\b|\bres\.srcDirs`)
	reFlavors     = regexp.MustCompile(`\bproductFlavors\b|\bflavorDimensions\b`)
	reApplyFrom   = regexp.MustCompile(`\bapply\s*\(?\s*(?:from\s*[:=]|from\s*=)`)
	reProjectDep  = regexp.MustCompile(`\bproject\s*\(\s*(?:path\s*[:=]\s*)?["']:?([\w:.\-]+)["']`)
	reTypeSafeDep = regexp.MustCompile(`\bprojects\.([A-Za-z][\w.]*)`)
	rePluginID    = regexp.MustCompile("(?:\\bid\\s*\\(?\\s*[\"']([\\w.\\-]+)[\"']|\\bkotlin\\s*\\(\\s*[\"']([\\w.\\-]+)[\"']\\s*\\)|\\bapply\\s+plugin\\s*:\\s*[\"']([\\w.\\-]+)[\"']|\\bapply\\s*\\(\\s*plugin\\s*=\\s*[\"']([\\w.\\-]+)[\"']|\\bapply\\s*\\(\\s*[\"']([\\w.\\-]+)[\"']\\s*\\)|`([\\w\\-]+)`)")
	rePluginAlias = regexp.MustCompile(`\balias\s*\(\s*([\w.\-]+)\s*\)`)
	reBCField     = regexp.MustCompile(`\bbuildConfigField\s*\(?\s*["']?([\w.]+)["']?\s*,\s*["']([A-Za-z_]\w*)["']`)
	reBCFieldAny  = regexp.MustCompile(`\bbuildConfigField\b`)
	reResValue    = regexp.MustCompile(`\bresValue\s*\(?\s*["'](\w+)["']\s*,\s*["']([\w.]+)["']`)
	reResValueAny = regexp.MustCompile(`\bresValue\b`)
	reCompRes     = regexp.MustCompile(`\bcompose\.resources\b|\borg\.jetbrains\.compose\.resources\b`)
	reCompResCfg  = regexp.MustCompile(`\bcompose\.resources\s*\{|\bresources\s*\{\s*(?:publicResClass|packageOfResClass|nameOfResClass|customDirectory|generateResClass)`)
	reApplication = regexp.MustCompile(`com\.android\.application|android\.application|\bapplicationId\b`)
)

// plugin ids/aliases that do not affect resources, generated classes or build features beyond what
// the scan models itself.
var knownPluginPrefixes = []string{"com.android.", "org.jetbrains.kotlin", "kotlin", "com.google.devtools.ksp", "ksp",
	"dagger.hilt", "com.google.dagger.hilt", "androidx.navigation.safeargs", "org.jetbrains.compose", "java", "application",
	"idea", "jacoco", "maven-publish", "signing", "base", "androidx.room", "com.google.protobuf", "io.gitlab.arturbosch.detekt",
	"com.diffplug.spotless", "org.jlleitschuh.gradle.ktlint", "com.github.ben-manes.versions", "org.jetbrains.kotlinx.kover",
	"app.cash.sqldelight", "com.squareup.sqldelight", "com.apollographql", "kotlinx-serialization", "kotlin-", "org.gradle.",
	"com.github.johnrengelman.shadow", "com.gradleup.shadow", "io.ktor.plugin", "org.jetbrains.dokka", "checkstyle", "pmd",
	"war", "distribution", "groovy", "scala", "eclipse", "ear", "org.jetbrains.intellij", "dev.icerock.mobile.multiplatform-resources"}

var knownAliasTokens = []string{"android.application", "android.library", "android.test", "android.dynamic", "android.kotlin",
	"kotlin.", "kotlin-", "ksp", "hilt", "parcelize", "serialization", "safeargs", "safe.args", "room", "kapt", "jvm", "multiplatform",
	"protobuf", "detekt", "spotless", "ktlint", "kover", "jacoco", "sqldelight", "compose", "dokka", "ktor", "android.junit"}

func knownPluginID(id string) bool {
	for _, p := range knownPluginPrefixes {
		if id == p || strings.HasPrefix(id, p) && (strings.HasSuffix(p, ".") || strings.HasSuffix(p, "-") || id[len(p)] == '.' || id[len(p)] == '-') {
			return true
		}
	}
	return false
}

func knownAlias(a string) bool {
	a = strings.ToLower(strings.TrimPrefix(a, "libs.plugins."))
	for _, t := range knownAliasTokens {
		if strings.Contains(a, t) {
			return true
		}
	}
	return false
}

func parseGradle(src string) gradleInfo {
	t := stripGradleComments(src)
	g := gradleInfo{text: t}
	if m := reNamespace.FindStringSubmatch(t); m != nil {
		g.namespace = m[1]
	}
	g.viewBinding = reViewBinding.MatchString(t)
	g.dataBinding = reDataBinding.MatchString(t)
	g.buildConfigOff = reBCFOff.MatchString(t)
	g.customResDirs = reCustomRes.MatchString(t)
	g.flavors = reFlavors.MatchString(t)
	g.appliesFrom = reApplyFrom.MatchString(t)
	g.isApplication = reApplication.MatchString(t)
	g.composeResources = reCompRes.MatchString(t)
	g.composeResCustom = reCompResCfg.MatchString(t)
	lower := strings.ToLower(t)
	g.safeArgs = strings.Contains(lower, "androidx.navigation.safeargs") || strings.Contains(lower, "navigation-safe-args") ||
		strings.Contains(lower, "safeargs") || strings.Contains(lower, "safe-args") || strings.Contains(lower, "safe.args")
	g.kotlinSerializ = strings.Contains(lower, "serialization")
	g.hasAndroidPlugins = strings.Contains(t, "com.android.") || strings.Contains(lower, "android.application") ||
		strings.Contains(lower, "android.library") || g.namespace != ""
	for _, m := range rePluginID.FindAllStringSubmatch(t, -1) {
		for i, id := range m[1:] {
			if id == "" {
				continue
			}
			if i == 1 { // kotlin("jvm")
				id = "org.jetbrains.kotlin." + id
			}
			g.plugins = append(g.plugins, id)
		}
	}
	for _, m := range rePluginAlias.FindAllStringSubmatch(t, -1) {
		g.aliases = append(g.aliases, m[1])
	}
	for _, m := range reProjectDep.FindAllStringSubmatch(t, -1) {
		g.projectDeps = append(g.projectDeps, normModule(m[1]))
	}
	for _, m := range reTypeSafeDep.FindAllStringSubmatch(t, -1) {
		g.projectDeps = append(g.projectDeps, normModule(m[1]))
	}
	g.bcFields = map[string]string{}
	all := reBCFieldAny.FindAllStringIndex(t, -1)
	got := reBCField.FindAllStringSubmatch(t, -1)
	for _, m := range got {
		g.bcFields[m[2]] = kotlinTypeOfBC(m[1])
	}
	if len(all) != len(got) {
		g.bcInexact = true
	}
	g.resValues = map[string]map[string]bool{}
	allRV := reResValueAny.FindAllStringIndex(t, -1)
	gotRV := reResValue.FindAllStringSubmatch(t, -1)
	for _, m := range gotRV {
		ty := m[1]
		if g.resValues[ty] == nil {
			g.resValues[ty] = map[string]bool{}
		}
		g.resValues[ty][m[2]] = true
	}
	if len(allRV) != len(gotRV) {
		g.resValueUnsure = true
	}
	return g
}

func kotlinTypeOfBC(t string) string {
	switch strings.ToLower(t) {
	case "string":
		return "String"
	case "int", "integer":
		return "Int"
	case "boolean", "bool":
		return "Boolean"
	case "long":
		return "Long"
	case "float":
		return "Float"
	case "double":
		return "Double"
	}
	return ""
}

// normModule normalises `:core:ui`, `core.ui`, `coreUi`, `core-ui` to one comparable key.
func normModule(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// ---- layouts -------------------------------------------------------------------------------

type layoutView struct {
	id      string // raw id
	tag     string // qualified view class ("" unknown)
	include string // layout name when the element is an <include>
}

type layoutVariant struct {
	root      string // root element (qualified)
	dataBound bool   // root is <layout>
	ids       []layoutView
	vars      []dbVariable
	imports   map[string]string // alias/simple -> qualified type
	custom    string            // <data class="...">
	ignore    bool              // tools:viewBindingIgnore
	mergeRoot bool
}

type dbVariable struct{ name, typ string }

type layoutInfo struct {
	name     string
	variants []layoutVariant
}

func parseLayout(data []byte) layoutVariant {
	v := layoutVariant{imports: map[string]string{}}
	d := xml.NewDecoder(strings.NewReader(string(data)))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	depth, dataDepth := 0, -1
	var stack []string
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			name := e.Name.Local
			stack = append(stack, name)
			depth++
			attr := func(local string) string {
				for _, a := range e.Attr {
					if a.Name.Local == local {
						return a.Value
					}
				}
				return ""
			}
			if depth == 1 {
				v.root = name
				if name == "layout" {
					v.dataBound = true
				}
				if name == "merge" {
					v.mergeRoot = true
				}
				for _, a := range e.Attr {
					if a.Name.Local == "viewBindingIgnore" && a.Value == "true" {
						v.ignore = true
					}
				}
			}
			if v.dataBound && depth == 2 && name == "data" {
				dataDepth = depth
				v.custom = attr("class")
				continue
			}
			if dataDepth >= 0 && depth == dataDepth+1 {
				switch name {
				case "variable":
					v.vars = append(v.vars, dbVariable{attr("name"), attr("type")})
				case "import":
					t := attr("type")
					key := attr("alias")
					if key == "" && t != "" {
						key = t[strings.LastIndexByte(t, '.')+1:]
					}
					if key != "" {
						v.imports[key] = t
					}
				}
				continue
			}
			if dataDepth >= 0 && depth > dataDepth {
				continue
			}
			if depth == 1 && v.dataBound {
				continue
			}
			if depth == 2 && v.dataBound && v.root == "layout" && name != "data" {
				v.root = name
				v.mergeRoot = name == "merge"
			}
			id := ""
			for _, a := range e.Attr {
				if a.Name.Local == "id" && (a.Name.Space == "android" || strings.Contains(a.Name.Space, "android")) {
					id = a.Value
				}
			}
			if strings.HasPrefix(id, "@+id/") || strings.HasPrefix(id, "@id/") {
				id = id[strings.IndexByte(id, '/')+1:]
				lv := layoutView{id: id, tag: qualifyViewTag(name)}
				if name == "include" {
					lv.tag = ""
					if l := attr("layout"); strings.HasPrefix(l, "@layout/") {
						lv.include = strings.TrimPrefix(l, "@layout/")
					}
				}
				v.ids = append(v.ids, lv)
			}
		case xml.EndElement:
			if dataDepth >= 0 && depth == dataDepth {
				dataDepth = -1
			}
			depth--
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return v
}

func qualifyViewTag(name string) string {
	if strings.Contains(name, ".") {
		return name
	}
	switch name {
	case "View", "ViewStub", "SurfaceView", "TextureView", "ViewGroup":
		return "android.view." + name
	case "WebView":
		return "android.webkit.WebView"
	case "fragment", "include", "merge", "requestFocus", "tag", "layout":
		if name == "fragment" {
			return "android.view.View"
		}
		return "android.view.View"
	}
	return "android.widget." + name
}

// ---- navigation ------------------------------------------------------------------------------

type navDest struct {
	id, name string // android:id (without @+id/), android:name (class)
	isGraph  bool
	args     []navArg
	actions  []navAction
}

type navArg struct{ name, typ string }

type navAction struct{ id string }

type navGraph struct {
	file  string
	dests []*navDest
	// globals are actions declared directly in a graph (inherited by every destination below it)
	globalsOf map[*navDest][]navAction
	root      *navDest
}

func parseNav(data []byte, file string) *navGraph {
	g := &navGraph{file: file, globalsOf: map[*navDest][]navAction{}}
	d := xml.NewDecoder(strings.NewReader(string(data)))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	var stack []*navDest
	var cur *navDest
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			attr := func(local string) string {
				for _, a := range e.Attr {
					if a.Name.Local == local {
						return a.Value
					}
				}
				return ""
			}
			stripID := func(s string) string {
				if i := strings.IndexByte(s, '/'); i >= 0 && strings.HasPrefix(s, "@") {
					return s[i+1:]
				}
				return s
			}
			switch e.Name.Local {
			case "navigation", "fragment", "dialog", "activity", "include":
				dest := &navDest{id: stripID(attr("id")), name: attr("name"), isGraph: e.Name.Local == "navigation"}
				if e.Name.Local == "include" {
					dest.id = ""
				}
				g.dests = append(g.dests, dest)
				if g.root == nil {
					g.root = dest
				}
				stack = append(stack, dest)
				cur = dest
			case "action":
				if cur != nil {
					a := navAction{id: stripID(attr("id"))}
					if cur.isGraph {
						g.globalsOf[cur] = append(g.globalsOf[cur], a)
					}
					cur.actions = append(cur.actions, a)
				}
			case "argument":
				if cur != nil {
					cur.args = append(cur.args, navArg{name: attr("name"), typ: attr("argType")})
				}
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "navigation", "fragment", "dialog", "activity", "include":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				cur = nil
				if len(stack) > 0 {
					cur = stack[len(stack)-1]
				}
			}
		}
	}
	return g
}

// ---- values / resource directories ---------------------------------------------------------

// resTypeOfDir maps a resource directory name (`drawable-night-v21`) to its R type.
func resTypeOfDir(dir string) string {
	if i := strings.IndexByte(dir, '-'); i >= 0 {
		dir = dir[:i]
	}
	switch dir {
	case "anim", "animator", "color", "drawable", "font", "interpolator", "layout", "menu", "mipmap", "navigation",
		"raw", "transition", "xml":
		return dir
	}
	return ""
}

var reIDRef = regexp.MustCompile(`@\+id/([\w.]+)`)

func addRes(m map[string]map[string]bool, typ, name string) {
	if name == "" {
		return
	}
	if m[typ] == nil {
		m[typ] = map[string]bool{}
	}
	m[typ][name] = true
	if strings.ContainsAny(name, ".-") {
		m[typ][strings.NewReplacer(".", "_", "-", "_").Replace(name)] = true
	}
}

// resourceFileName returns the resource name of a file (`foo.9.png` -> foo).
func resourceFileName(base string) string {
	if i := strings.IndexByte(base, '.'); i > 0 {
		return base[:i]
	}
	return base
}

// parseValues extracts resource names from a values/*.xml file.
func parseValues(data []byte, into map[string]map[string]bool) {
	d := xml.NewDecoder(strings.NewReader(string(data)))
	d.Strict = false
	d.CharsetReader = func(_ string, in io.Reader) (io.Reader, error) { return in, nil }
	depth := 0
	styleable := ""
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			depth++
			name := ""
			typ := ""
			for _, a := range e.Attr {
				switch a.Name.Local {
				case "name":
					name = a.Value
				case "type":
					typ = a.Value
				}
			}
			switch {
			case depth == 2:
				switch e.Name.Local {
				case "string":
					addRes(into, "string", name)
				case "string-array", "array", "integer-array":
					addRes(into, "array", name)
				case "plurals":
					addRes(into, "plurals", name)
				case "color":
					addRes(into, "color", name)
				case "dimen":
					addRes(into, "dimen", name)
				case "bool":
					addRes(into, "bool", name)
				case "integer":
					addRes(into, "integer", name)
				case "fraction":
					addRes(into, "fraction", name)
				case "drawable":
					addRes(into, "drawable", name)
				case "style":
					addRes(into, "style", name)
				case "attr":
					addRes(into, "attr", name)
				case "id":
					addRes(into, "id", name)
				case "item":
					if typ != "" {
						addRes(into, typ, name)
					}
				case "declare-styleable":
					styleable = name
					addRes(into, "styleable", name)
				}
			case depth == 3 && styleable != "" && e.Name.Local == "attr":
				n := name
				if i := strings.IndexByte(n, ':'); i >= 0 {
					addRes(into, "styleable", styleable+"_"+n[:i]+"_"+n[i+1:])
				} else {
					addRes(into, "styleable", styleable+"_"+n)
					addRes(into, "attr", n)
				}
			}
		case xml.EndElement:
			if depth == 2 {
				styleable = ""
			}
			depth--
		}
	}
}

// ---- compose resources -------------------------------------------------------------------------

type composeRes struct {
	names   map[string]map[string]bool // string/drawable/font/plurals/array -> names
	inexact bool
}

func (c *composeRes) add(typ, name string) {
	if c.names == nil {
		c.names = map[string]map[string]bool{}
	}
	if c.names[typ] == nil {
		c.names[typ] = map[string]bool{}
	}
	c.names[typ][name] = true
	for _, v := range composeIdentVariants(name) {
		c.names[typ][v] = true
	}
}

// composeIdentVariants: the Compose resource generator turns file names into identifiers.
func composeIdentVariants(name string) []string {
	var b strings.Builder
	for _, c := range name {
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	out := []string{s, strings.ToLower(s)}
	if s != "" && s[0] >= '0' && s[0] <= '9' {
		out = append(out, "_"+s)
	}
	return out
}

// ---- scanning ---------------------------------------------------------------------------------

func isGradleFile(name string) bool {
	return name == "build.gradle" || name == "build.gradle.kts"
}

var scanSkip = map[string]bool{".git": true, "build": true, ".gradle": true, ".idea": true, "out": true,
	"node_modules": true, ".kotlin": true, "target": true}

func newAndroidScan() *androidScan {
	return &androidScan{modules: map[string]*androidModule{}, localPlugins: map[string]bool{}}
}

// scanAndroid reads the Gradle/resource files below root and merges them into the scan.
func (a *androidScan) scanRoot(root string) {
	root, _ = filepath.Abs(root)
	var resFiles []string
	var navFiles, layoutFiles []string
	var buildLogic []string
	var tomls []string
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (scanSkip[name] || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case isGradleFile(name):
			dir := filepath.Dir(path)
			m := a.module(dir)
			if data, err := os.ReadFile(path); err == nil {
				m.gradle = mergeGradle(m.gradle, parseGradle(string(data)))
				m.hasBuild = true
				if am := reAGPPlugin.FindStringSubmatch(string(data)); am != nil {
					a.noteAGP(am[1])
				}
				if am := reAGPClasspath.FindStringSubmatch(string(data)); am != nil {
					a.noteAGP(am[1])
				}
			}
			if strings.Contains(path, string(filepath.Separator)+"build-logic"+string(filepath.Separator)) ||
				strings.Contains(path, string(filepath.Separator)+"buildSrc"+string(filepath.Separator)) {
				buildLogic = append(buildLogic, path)
			}
		case name == "AndroidManifest.xml":
			if data, err := os.ReadFile(path); err == nil {
				dir := filepath.Dir(path)
				// <module>/src/<set>/AndroidManifest.xml (or <module>/AndroidManifest.xml)
				if filepath.Base(filepath.Dir(dir)) == "src" {
					dir = filepath.Dir(filepath.Dir(dir))
				}
				if filepath.Base(dir) != "src" {
					m := a.module(dir)
					if m.manifest == "" {
						m.manifest = manifestPackage(data)
					}
				}
			}
		case name == "gradle.properties":
			if data, err := os.ReadFile(path); err == nil {
				s := string(data)
				if strings.Contains(s, "android.defaults.buildfeatures.viewbinding=true") {
					a.propViewBinding = true
				}
				if strings.Contains(s, "android.defaults.buildfeatures.databinding=true") {
					a.propDataBinding = true
				}
				if m := regexp.MustCompile(`(?m)^\s*android\.nonTransitiveRClass\s*=\s*(true|false)`).FindStringSubmatch(s); m != nil {
					if m[1] == "true" && !a.transitiveSet {
						a.nonTransitive = true
					} else if m[1] == "false" {
						a.nonTransitive, a.transitiveSet = false, true
					}
				}
			}
		case strings.HasSuffix(name, ".versions.toml"):
			tomls = append(tomls, path)
		case strings.HasSuffix(name, ".gradle.kts") || strings.HasSuffix(name, ".gradle"):
			// settings / script plugins: parsed for build-logic purposes only
			if strings.Contains(path, "build-logic") || strings.Contains(path, "buildSrc") {
				buildLogic = append(buildLogic, path)
			}
		case strings.HasSuffix(name, ".kt") || strings.HasSuffix(name, ".kts"):
			if strings.Contains(path, string(filepath.Separator)+"build-logic"+string(filepath.Separator)) ||
				strings.Contains(path, string(filepath.Separator)+"buildSrc"+string(filepath.Separator)) {
				buildLogic = append(buildLogic, path)
			}
		case strings.HasSuffix(name, ".xml"):
			parent := filepath.Base(filepath.Dir(path))
			grand := filepath.Base(filepath.Dir(filepath.Dir(path)))
			if grand == "res" || grand == "composeResources" {
				resFiles = append(resFiles, path)
				if grand == "res" {
					switch resTypeOfDir(parent) {
					case "layout":
						layoutFiles = append(layoutFiles, path)
					case "navigation":
						navFiles = append(navFiles, path)
					}
				}
			}
		default:
			parent := filepath.Base(filepath.Dir(path))
			grand := filepath.Base(filepath.Dir(filepath.Dir(path)))
			if grand == "res" || grand == "composeResources" {
				resFiles = append(resFiles, path)
			}
			if parent == "files" && grand == "composeResources" {
				// files/ entries have no generated accessors
				_ = parent
			}
		}
		return nil
	})
	for _, p := range tomls {
		a.scanToml(p)
	}
	a.scanBuildLogic(buildLogic)
	for _, p := range resFiles {
		a.addResFile(p)
	}
	for _, p := range layoutFiles {
		a.addLayout(p)
	}
	for _, p := range navFiles {
		if m := a.moduleOf(p); m != nil {
			if data, err := os.ReadFile(p); err == nil {
				m.navGraphs = append(m.navGraphs, parseNav(data, p))
			}
		}
	}
}

func (a *androidScan) module(dir string) *androidModule {
	if m, ok := a.modules[dir]; ok {
		return m
	}
	m := &androidModule{dir: dir, res: map[string]map[string]bool{}, layouts: map[string]*layoutInfo{}}
	a.modules[dir] = m
	return m
}

// moduleOf returns the module owning path: the deepest directory with a build script.
func (a *androidScan) moduleOf(path string) *androidModule {
	dir := filepath.Dir(path)
	for {
		if m, ok := a.modules[dir]; ok && m.hasBuild {
			return m
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func mergeGradle(a, b gradleInfo) gradleInfo {
	if a.text == "" {
		return b
	}
	// both build.gradle and build.gradle.kts present: union (conservative)
	a.text += "\n" + b.text
	if a.namespace == "" {
		a.namespace = b.namespace
	}
	a.viewBinding = a.viewBinding || b.viewBinding
	a.dataBinding = a.dataBinding || b.dataBinding
	a.safeArgs = a.safeArgs || b.safeArgs
	a.customResDirs = a.customResDirs || b.customResDirs
	a.appliesFrom = a.appliesFrom || b.appliesFrom
	a.bcInexact = a.bcInexact || b.bcInexact
	a.resValueUnsure = a.resValueUnsure || b.resValueUnsure
	a.projectDeps = append(a.projectDeps, b.projectDeps...)
	a.plugins = append(a.plugins, b.plugins...)
	a.aliases = append(a.aliases, b.aliases...)
	for k, v := range b.bcFields {
		a.bcFields[k] = v
	}
	return a
}

func manifestPackage(data []byte) string {
	d := xml.NewDecoder(strings.NewReader(string(data)))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if e, ok := tok.(xml.StartElement); ok {
			if e.Name.Local == "manifest" {
				for _, at := range e.Attr {
					if at.Name.Local == "package" {
						return at.Value
					}
				}
			}
			return ""
		}
	}
}

var reTomlPlugin = regexp.MustCompile(`(?m)^\s*([\w\-]+)\s*=\s*\{([^}\n]*)\}`)

// scanToml records plugin aliases that are defined by the project itself (no real version).
func (a *androidScan) scanToml(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	s := string(data)
	a.noteTomlAGP(s)
	i := strings.Index(s, "[plugins]")
	if i < 0 {
		return
	}
	rest := s[i+len("[plugins]"):]
	if j := strings.Index(rest, "\n["); j >= 0 {
		rest = rest[:j]
	}
	for _, m := range reTomlPlugin.FindAllStringSubmatch(rest, -1) {
		body := m[2]
		if !strings.Contains(body, "id") {
			continue
		}
		if !strings.Contains(body, "version") || strings.Contains(body, `"unspecified"`) {
			a.localPlugins[normPlugin(m[1])] = true
		}
		if idm := regexp.MustCompile(`id\s*=\s*"([^"]+)"`).FindStringSubmatch(body); idm != nil && strings.Contains(body, `"unspecified"`) {
			a.localPlugins[normPlugin(idm[1])] = true
		}
	}
}

var (
	reTomlAGPPlugin = regexp.MustCompile(`id\s*=\s*"com\.android\.(?:application|library)"\s*,\s*version(?:\.ref)?\s*=\s*"([^"]+)"`)
	reTomlVersion   = regexp.MustCompile(`(?m)^\s*([\w\-]+)\s*=\s*"(\d+)\.[^"]*"`)
)

// noteTomlAGP finds the Android Gradle plugin version of a version catalog.
func (a *androidScan) noteTomlAGP(toml string) {
	m := reTomlAGPPlugin.FindStringSubmatch(toml)
	if m == nil {
		return
	}
	ref := m[1]
	if len(ref) > 0 && ref[0] >= '0' && ref[0] <= '9' {
		a.noteAGP(ref[:strings.IndexByte(ref+".", '.')])
		return
	}
	for _, v := range reTomlVersion.FindAllStringSubmatch(toml, -1) {
		if v[1] == ref {
			a.noteAGP(v[2])
		}
	}
}

func normPlugin(s string) string {
	return strings.ToLower(strings.NewReplacer("-", ".", "_", ".").Replace(s))
}

var reLocalPluginID = regexp.MustCompile(`\bid\s*=\s*"([\w.\-]+)"`)

var (
	reApplyCall    = regexp.MustCompile(`\bapply\s*\(([^()]*(?:\([^()]*\)[^()]*)*)\)`)
	reLiteralArg   = regexp.MustCompile(`^\s*(?:plugin\s*=\s*)?["']([\w.\-]+)["']\s*$`)
	reRegister     = regexp.MustCompile(`(?s)register\s*\(\s*"[^"]*"\s*\)\s*\{(.*?)\n\s*\}`)
	reRegID        = regexp.MustCompile(`\bid\s*=\s*(?:"([\w.\-]+)"|libs\.plugins\.([\w.]+?)(?:\.asProvider\(\))?\.get\(\)\.pluginId)`)
	reRegImpl      = regexp.MustCompile(`implementationClass\s*=\s*"([\w.]+)"`)
	reClassDecl    = regexp.MustCompile(`\bclass\s+(\w+)`)
	reAGPPlugin    = regexp.MustCompile(`com\.android\.(?:application|library)["')\s]*version\s*["'](\d+)\.`)
	reAGPClasspath = regexp.MustCompile(`com\.android\.tools\.build:gradle:(\d+)\.`)
)

// harmlessPluginIDs are external plugins known not to add resources, build config fields, dependencies
// that matter here, or generated classes.
var harmlessPlugins = []string{"com.dropbox.dependency-guard", "io.github.takahirom.roborazzi", "app.cash.paparazzi",
	"androidx.baselineprofile", "com.squareup.sort-dependencies", "com.autonomousapps.dependency-analysis",
	"org.jetbrains.kotlinx.binary-compatibility-validator", "com.vanniktech.maven.publish", "nl.littlerobots.version-catalog-update"}

func harmlessPlugin(id string) bool {
	id = strings.ToLower(id)
	for _, h := range harmlessPlugins {
		if id == h {
			return true
		}
	}
	return false
}

// convPlugin is a plugin defined by the project itself (build-logic / buildSrc).
type convPlugin struct {
	file    string
	unknown bool     // applies something we do not model, or applies plugins non-literally
	applies []string // local plugin keys it applies
}

func (a *androidScan) scanBuildLogic(files []string) {
	if len(files) == 0 {
		return
	}
	a.conv.present = true
	a.conv.bcFields = map[string]string{}
	a.conv.resValues = map[string]map[string]bool{}
	texts := map[string]string{}
	classFile := map[string]string{}
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		t := stripGradleComments(string(data))
		texts[p] = t
		g := parseGradle(t)
		for _, m := range reLocalPluginID.FindAllStringSubmatch(t, -1) {
			a.localPlugins[normPlugin(m[1])] = true
		}
		for _, m := range reClassDecl.FindAllStringSubmatch(t, -1) {
			classFile[m[1]] = p
		}
		a.conv.viewBinding = a.conv.viewBinding || g.viewBinding
		a.conv.dataBinding = a.conv.dataBinding || g.dataBinding
		a.conv.resInexact = a.conv.resInexact || g.customResDirs
		a.conv.flavors = a.conv.flavors || g.flavors
		a.conv.bcInexact = a.conv.bcInexact || g.bcInexact
		a.conv.resValueUnsure = a.conv.resValueUnsure || g.resValueUnsure
		a.conv.appliesFrom = a.conv.appliesFrom || g.appliesFrom
		for k, v := range g.bcFields {
			a.conv.bcFields[k] = v
		}
		for ty, names := range g.resValues {
			if a.conv.resValues[ty] == nil {
				a.conv.resValues[ty] = map[string]bool{}
			}
			for n := range names {
				a.conv.resValues[ty][n] = true
			}
		}
		if m := reAGPClasspath.FindStringSubmatch(t); m != nil {
			a.noteAGP(m[1])
		}
	}
	// plugin registrations: key (normalised id / alias) -> implementation file
	a.convPlugins = map[string]*convPlugin{}
	for p, t := range texts {
		for _, m := range reRegister.FindAllStringSubmatch(t, -1) {
			idm := reRegID.FindStringSubmatch(m[1])
			im := reRegImpl.FindStringSubmatch(m[1])
			if idm == nil || im == nil {
				continue
			}
			key := idm[1]
			if key == "" {
				key = idm[2]
			}
			cls := im[1]
			if i := strings.LastIndexByte(cls, '.'); i >= 0 {
				cls = cls[i+1:]
			}
			file := classFile[cls]
			a.convPlugins[normPlugin(key)] = &convPlugin{file: file}
			a.localPlugins[normPlugin(key)] = true
		}
		// precompiled script plugins: <name>.gradle.kts
		if base := filepath.Base(p); strings.HasSuffix(base, ".gradle.kts") && base != "build.gradle.kts" && base != "settings.gradle.kts" {
			key := normPlugin(strings.TrimSuffix(base, ".gradle.kts"))
			a.convPlugins[key] = &convPlugin{file: p}
			a.localPlugins[key] = true
		}
	}
	for _, cp := range a.convPlugins {
		t := texts[cp.file]
		if cp.file == "" || t == "" {
			cp.unknown = true
			continue
		}
		for _, loc := range reApplyCall.FindAllStringSubmatchIndex(t, -1) {
			if pre := strings.TrimRight(t[:loc[0]], " \t"); strings.HasSuffix(pre, "fun") {
				continue // `override fun apply(target: Project)`
			}
			m := []string{t[loc[0]:loc[1]], t[loc[2]:loc[3]]}
			lit := reLiteralArg.FindStringSubmatch(m[1])
			if lit == nil {
				if strings.TrimSpace(m[1]) != "" && !strings.Contains(m[1], "->") && !strings.HasPrefix(strings.TrimSpace(m[1]), "{") {
					cp.unknown = true // apply(libs.findPlugin(...)...), apply(Foo::class)
				}
				continue
			}
			id := lit[1]
			switch {
			case knownPluginID(id) || harmlessPlugin(id):
			case a.localPlugins[normPlugin(id)]:
				cp.applies = append(cp.applies, normPlugin(id))
			default:
				cp.unknown = true
			}
		}
		for _, m := range rePluginID.FindAllStringSubmatch(t, -1) {
			for i, id := range m[1:] {
				if id == "" || i == 1 || knownPluginID(id) || harmlessPlugin(id) {
					continue
				}
				if a.localPlugins[normPlugin(id)] {
					cp.applies = append(cp.applies, normPlugin(id))
				} else if i == 0 {
					cp.unknown = true
				}
			}
		}
	}
}

func (a *androidScan) noteAGP(major string) {
	n := 0
	for _, c := range major {
		n = n*10 + int(c-'0')
	}
	if n > a.agpMajor {
		a.agpMajor = n
	}
}

// localUnknown reports whether the project-defined plugin key (transitively) applies something the
// scan does not model.
func (a *androidScan) localUnknown(key string, seen map[string]bool) bool {
	cp := a.convPlugins[key]
	if cp == nil {
		return true
	}
	if seen[key] {
		return false
	}
	seen[key] = true
	if cp.unknown {
		return true
	}
	for _, o := range cp.applies {
		if a.localUnknown(o, seen) {
			return true
		}
	}
	return false
}

func (a *androidScan) addResFile(path string) {
	m := a.moduleOf(path)
	dir := filepath.Dir(path)
	typeDir := filepath.Base(dir)
	grand := filepath.Base(filepath.Dir(dir))
	base := filepath.Base(path)
	if grand == "composeResources" {
		if m == nil {
			return
		}
		if m.compose == nil {
			m.compose = &composeRes{}
		}
		a.addComposeRes(m.compose, typeDir, base, path)
		return
	}
	if m == nil {
		a.orphanRes = true
		return
	}
	m.resFiles++
	if t := resTypeOfDir(typeDir); t != "" {
		addRes(m.res, t, resourceFileName(base))
	}
	if !strings.HasSuffix(base, ".xml") {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if typeDir == "values" || strings.HasPrefix(typeDir, "values-") {
		parseValues(data, m.res)
	}
	for _, mm := range reIDRef.FindAllSubmatch(data, -1) {
		addRes(m.res, "id", string(mm[1]))
	}
}

func (a *androidScan) addComposeRes(c *composeRes, typeDir, base, path string) {
	switch {
	case typeDir == "values" || strings.HasPrefix(typeDir, "values-"):
		data, err := os.ReadFile(path)
		if err != nil || !strings.HasSuffix(base, ".xml") {
			return
		}
		tmp := map[string]map[string]bool{}
		parseValues(data, tmp)
		for ty, names := range tmp {
			switch ty {
			case "string", "plurals", "array":
				for n := range names {
					c.add(ty, n)
				}
			}
		}
	case typeDir == "drawable" || strings.HasPrefix(typeDir, "drawable-"):
		c.add("drawable", resourceFileName(base))
	case typeDir == "font" || strings.HasPrefix(typeDir, "font-"):
		c.add("font", resourceFileName(base))
	case typeDir == "files" || strings.HasPrefix(typeDir, "files-"):
	default:
		// other directories: the generator ignores them
	}
}

func (a *androidScan) addLayout(path string) {
	m := a.moduleOf(path)
	if m == nil {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	stem := strings.TrimSuffix(filepath.Base(path), ".xml")
	li := m.layouts[stem]
	if li == nil {
		li = &layoutInfo{name: stem}
		m.layouts[stem] = li
	}
	li.variants = append(li.variants, parseLayout(data))
}

// ---- derived facts -----------------------------------------------------------------------------

// pluginsUnknown reports whether module m applies a plugin whose effect on resources / generated
// classes the scan cannot see.
func (a *androidScan) pluginsUnknown(m *androidModule) bool {
	g := m.gradle
	if g.appliesFrom || a.conv.appliesFrom {
		return true
	}
	for _, id := range g.plugins {
		if knownPluginID(id) || harmlessPlugin(id) {
			continue
		}
		if k := normPlugin(id); a.localPlugins[k] {
			if a.localUnknown(k, map[string]bool{}) {
				return true
			}
			continue
		}
		return true
	}
	for _, al := range g.aliases {
		if knownAlias(al) {
			continue
		}
		if k := normPlugin(strings.TrimPrefix(al, "libs.plugins.")); a.localPlugins[k] {
			if a.localUnknown(k, map[string]bool{}) {
				return true
			}
			continue
		}
		return true
	}
	return false
}

// usesLocalPlugin reports whether the module applies a project-defined (convention) plugin.
func (a *androidScan) usesLocalPlugin(m *androidModule) bool {
	for _, id := range m.gradle.plugins {
		if a.localPlugins[normPlugin(id)] {
			return true
		}
	}
	for _, al := range m.gradle.aliases {
		if a.localPlugins[normPlugin(strings.TrimPrefix(al, "libs.plugins."))] {
			return true
		}
	}
	return false
}

func (a *androidScan) sortedModules() []*androidModule {
	out := make([]*androidModule, 0, len(a.modules))
	for _, m := range a.modules {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].dir < out[j].dir })
	return out
}

// isAndroid reports whether a module looks like an Android module.
func (m *androidModule) isAndroid() bool {
	return m.ns() != "" || m.resFiles > 0 || len(m.layouts) > 0
}

// moduleKey returns the comparable name of a module directory relative to the project (its last
// path segments are matched against `project(":a:b")` / `projects.a.b`).
func moduleKeys(m *androidModule, roots []string) []string {
	var keys []string
	for _, r := range roots {
		if rel, err := filepath.Rel(r, m.dir); err == nil && !strings.HasPrefix(rel, "..") {
			keys = append(keys, normModule(filepath.ToSlash(rel)))
		}
	}
	return keys
}
