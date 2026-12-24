// Package deps discovers a Gradle project's library dependencies and downloads them
// (jar/aar files, the Android platform jar) without needing Gradle or a JVM.
package deps

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Coord is a Maven coordinate.
type Coord struct {
	Group, Artifact, Version string
}

// Key returns "group:artifact".
func (c Coord) Key() string { return c.Group + ":" + c.Artifact }

func (c Coord) String() string {
	if c.Version == "" {
		return c.Key()
	}
	return c.Key() + ":" + c.Version
}

// ParseCoord parses "g:a[:v]" (a classifier or @ext suffix is dropped).
func ParseCoord(s string) (Coord, bool) {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return Coord{}, false
	}
	c := Coord{Group: parts[0], Artifact: parts[1]}
	if len(parts) >= 3 {
		c.Version = parts[2]
	}
	return c, true
}

// Project is what was learned from a Gradle build.
type Project struct {
	Root string
	Deps []Coord // direct dependencies (version may be empty when managed by a BOM)
	// TestDeps holds the keys (Coord.String) of the Deps declared only in test configurations
	// (testImplementation, androidTestImplementation, ...): not on the main compile classpath
	TestDeps   map[string]bool
	Platforms  []Coord  // BOMs: platform(...) / enforcedPlatform(...)
	LocalJars  []string // files(...) / fileTree(...) jars and aars
	Repos      []string // repository base URLs, in priority order
	CompileSdk int      // Android compileSdk, 0 if not an Android project
	Kotlin     string   // Kotlin Gradle plugin version, "" if unknown
	BuildFiles []string // the files that were read (for cache invalidation)
}

// Default repositories (used in addition to declared ones).
const (
	GoogleMaven  = "https://dl.google.com/dl/android/maven2/"
	MavenCentral = "https://repo.maven.apache.org/maven2/"
)

var (
	reInclude    = regexp.MustCompile(`include\s*\(?([^\n)]*)\)?`)
	reQuoted     = regexp.MustCompile(`["']([^"'$]+)["']`)
	reMavenURL   = regexp.MustCompile(`maven\s*(?:\(\s*(?:url\s*=\s*)?(?:uri\s*\()?\s*["']([^"']+)["']|\{[^}]*?url\s*(?:=|\()?\s*(?:uri\s*\()?\s*["']([^"']+)["'])`)
	reCompileSdk = regexp.MustCompile(`compileSdk(?:Version)?\s*(?:=|\(|\s)\s*(?:release\s*\(\s*)?(?:["']android-)?(\d+)`)
	reKotlinPlug = regexp.MustCompile(`(?:id\s*\(?\s*["']org\.jetbrains\.kotlin\.[a-z.]+["']\s*\)?|kotlin\s*\(\s*["'][a-z.]+["']\s*\))\s*version\s*["']([^"']+)["']`)
	reConfig     = regexp.MustCompile(`(?m)^\s*([a-zA-Z]*(?:[iI]mplementation|[aA]pi|[cC]ompileOnly|[rR]untimeOnly))\b\s*\(?`)
	reNamedDep   = regexp.MustCompile(`group\s*[=:]\s*["']([^"']+)["']\s*,\s*name\s*[=:]\s*["']([^"']+)["'](?:\s*,\s*version\s*[=:]\s*["']([^"']+)["'])?`)
	reLibsRef    = regexp.MustCompile(`\blibs\.([A-Za-z0-9_.]+)`)
	reProjectRef = regexp.MustCompile(`project\s*\(\s*(?:path\s*[=:]\s*)?["']([^"']+)["']`)
	reKotlinDep  = regexp.MustCompile(`kotlin\s*\(\s*["']([^"']+)["']\s*(?:,\s*["']([^"']+)["'])?\s*\)`)
	reFiles      = regexp.MustCompile(`files\s*\(([^)]*)\)`)
	reFileTree   = regexp.MustCompile(`fileTree\s*\(([^)]*)\)`)
	reGradleProp = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_.]*)\}?`)
)

// FindRoot walks up from dir to the outermost directory holding a settings.gradle(.kts),
// falling back to the nearest build.gradle(.kts). It returns "" when dir is not in a Gradle build.
func FindRoot(dir string) string {
	dir, _ = filepath.Abs(dir)
	settings, build := "", ""
	for d := dir; ; d = filepath.Dir(d) {
		if exists(filepath.Join(d, "settings.gradle.kts")) || exists(filepath.Join(d, "settings.gradle")) {
			settings = d
		}
		if build == "" && (exists(filepath.Join(d, "build.gradle.kts")) || exists(filepath.Join(d, "build.gradle"))) {
			build = d
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if settings != "" {
		return settings
	}
	return build
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func readFirst(paths ...string) (string, string) {
	for _, p := range paths {
		if data, err := os.ReadFile(p); err == nil {
			return string(data), p
		}
	}
	return "", ""
}

// stripComments removes // and /* */ comments (string-aware enough for build scripts).
func stripComments(s string) string {
	var b strings.Builder
	inStr := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			i += end + 3
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// LoadProject reads the Gradle build rooted at root.
func LoadProject(root string) *Project {
	p := &Project{Root: root}
	props := readProperties(filepath.Join(root, "gradle.properties"))
	settings, sp := readFirst(filepath.Join(root, "settings.gradle.kts"), filepath.Join(root, "settings.gradle"))
	if sp != "" {
		p.BuildFiles = append(p.BuildFiles, sp)
	}
	settings = stripComments(settings)
	cat := loadCatalog(filepath.Join(root, "gradle", "libs.versions.toml"))
	if cat != nil {
		p.BuildFiles = append(p.BuildFiles, filepath.Join(root, "gradle", "libs.versions.toml"))
	}

	modules := []string{""}
	for _, m := range reInclude.FindAllStringSubmatch(settings, -1) {
		for _, q := range reQuoted.FindAllStringSubmatch(m[1], -1) {
			modules = append(modules, strings.Trim(strings.ReplaceAll(q[1], ":", "/"), "/"))
		}
	}
	seenRepo := map[string]bool{}
	addRepo := func(u string) {
		if !strings.HasSuffix(u, "/") {
			u += "/"
		}
		if strings.HasPrefix(u, "http") && !seenRepo[u] {
			seenRepo[u] = true
			p.Repos = append(p.Repos, u)
		}
	}
	addRepo(GoogleMaven)
	addRepo(MavenCentral)
	scanRepos := func(src string) {
		for _, m := range reMavenURL.FindAllStringSubmatch(src, -1) {
			if m[1] != "" {
				addRepo(m[1])
			} else {
				addRepo(m[2])
			}
		}
	}
	scanRepos(settings)

	seenDep := map[string]bool{}
	testConfig := false // the configuration of the statement being read is a test one
	addDep := func(c Coord, platform bool) {
		c.Version = expandProps(c.Version, props)
		k := c.String()
		if platform {
			k = "platform:" + k
		}
		if !platform {
			if testConfig && !seenDep[k] {
				if p.TestDeps == nil {
					p.TestDeps = map[string]bool{}
				}
				p.TestDeps[c.String()] = true
			} else if !testConfig {
				delete(p.TestDeps, c.String()) // also a main dependency
			}
		}
		if seenDep[k] {
			return
		}
		seenDep[k] = true
		if platform {
			p.Platforms = append(p.Platforms, c)
		} else {
			p.Deps = append(p.Deps, c)
		}
	}
	for _, mod := range modules {
		dir := filepath.Join(root, filepath.FromSlash(mod))
		src, bp := readFirst(filepath.Join(dir, "build.gradle.kts"), filepath.Join(dir, "build.gradle"))
		if bp == "" {
			continue
		}
		p.BuildFiles = append(p.BuildFiles, bp)
		src = stripComments(src)
		scanRepos(src)
		if m := reCompileSdk.FindStringSubmatch(src); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > p.CompileSdk {
				p.CompileSdk = n
			}
		}
		if m := reKotlinPlug.FindStringSubmatch(src); m != nil && p.Kotlin == "" {
			p.Kotlin = expandProps(m[1], props)
		}
		if cat != nil && p.Kotlin == "" {
			for _, alias := range cat.pluginRefs(src) {
				if pl, ok := cat.plugins[alias]; ok && strings.HasPrefix(pl.Group, "org.jetbrains.kotlin") {
					p.Kotlin = pl.Version
				}
			}
		}
		for _, ds := range dependencyStatementsConfig(src) {
			stmt := ds.text
			testConfig = isTestConfig(ds.config)
			platform := strings.Contains(stmt, "platform(")
			if strings.Contains(stmt, "project(") && reProjectRef.MatchString(stmt) {
				continue // other modules' sources are indexed directly; their deps are scanned anyway
			}
			found := false
			for _, m := range reNamedDep.FindAllStringSubmatch(stmt, -1) {
				addDep(Coord{m[1], m[2], m[3]}, platform)
				found = true
			}
			if !found {
				for _, q := range reQuoted.FindAllStringSubmatch(stmt, -1) {
					if c, ok := ParseCoord(q[1]); ok && strings.Count(q[1], ":") >= 1 && !strings.ContainsAny(q[1], " /") {
						addDep(c, platform)
						found = true
					}
				}
			}
			// the regex skips strings containing `$`: handle "g:a:$version"
			if !found {
				for _, q := range regexp.MustCompile(`"([^"]*\$[^"]*)"`).FindAllStringSubmatch(stmt, -1) {
					if c, ok := ParseCoord(expandProps(q[1], props)); ok && !strings.Contains(c.Version, "$") {
						addDep(c, platform)
						found = true
					}
				}
			}
			for _, m := range reKotlinDep.FindAllStringSubmatch(stmt, -1) {
				addDep(Coord{"org.jetbrains.kotlin", "kotlin-" + m[1], m[2]}, false)
				found = true
			}
			if cat != nil {
				for _, m := range reLibsRef.FindAllStringSubmatch(stmt, -1) {
					ref := m[1]
					if strings.HasPrefix(ref, "bundles.") {
						for _, a := range cat.bundles[normAlias(strings.TrimPrefix(ref, "bundles."))] {
							if c, ok := cat.libs[a]; ok {
								addDep(c, false)
							}
						}
						continue
					}
					if c, ok := cat.libs[normAlias(ref)]; ok {
						addDep(c, platform)
					}
				}
			}
			for _, m := range reFiles.FindAllStringSubmatch(stmt, -1) {
				for _, q := range reQuoted.FindAllStringSubmatch(m[1], -1) {
					f := q[1]
					if !filepath.IsAbs(f) {
						f = filepath.Join(dir, f)
					}
					if strings.HasSuffix(f, ".jar") || strings.HasSuffix(f, ".aar") {
						p.LocalJars = append(p.LocalJars, f)
					}
				}
			}
			for _, m := range reFileTree.FindAllStringSubmatch(stmt, -1) {
				qs := reQuoted.FindAllStringSubmatch(m[1], -1)
				if len(qs) == 0 {
					continue
				}
				base := qs[0][1]
				if !filepath.IsAbs(base) {
					base = filepath.Join(dir, base)
				}
				filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
					if err == nil && !d.IsDir() && (strings.HasSuffix(path, ".jar") || strings.HasSuffix(path, ".aar")) {
						p.LocalJars = append(p.LocalJars, path)
					}
					return nil
				})
			}
		}
	}
	if cat != nil {
		for _, dir := range conventionDirs {
			filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if n := d.Name(); n == "build" || strings.HasPrefix(n, ".") {
						return filepath.SkipDir
					}
					return nil
				}
				if !strings.HasSuffix(path, ".kt") && !strings.HasSuffix(path, ".kts") {
					return nil
				}
				data, _ := os.ReadFile(path)
				p.BuildFiles = append(p.BuildFiles, path)
				for _, cd := range conventionDeps(stripComments(string(data)), cat) {
					addDep(cd.coord, cd.platform)
				}
				return nil
			})
		}
	}
	if p.CompileSdk == 0 && isAndroid(root, modules) {
		// set by a convention plugin: look in build-logic / buildSrc sources
		for _, dir := range conventionDirs {
			filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() || !(strings.HasSuffix(path, ".kt") || strings.HasSuffix(path, ".kts") || strings.HasSuffix(path, ".gradle")) {
					return nil
				}
				data, _ := os.ReadFile(path)
				if m := reCompileSdk.FindStringSubmatch(stripComments(string(data))); m != nil {
					if n, _ := strconv.Atoi(m[1]); n > p.CompileSdk {
						p.CompileSdk = n
					}
				}
				return nil
			})
		}
		if p.CompileSdk == 0 {
			p.CompileSdk = LatestAPI
		}
	}
	if p.Kotlin != "" {
		addDep(Coord{"org.jetbrains.kotlin", "kotlin-stdlib", p.Kotlin}, false)
	}
	sort.Strings(p.LocalJars)
	return p
}

// conventionDirs are the directories holding precompiled/convention plugin sources.
var conventionDirs = []string{"build-logic", "buildSrc", "gradle/build-logic", "convention-plugins"}

type conventionDep struct {
	coord    Coord
	platform bool
}

var (
	// "implementation"(...) or add("implementation", ...) inside plugin code
	reConvConfig = regexp.MustCompile(`(?:"([a-zA-Z]*(?:[iI]mplementation|[aA]pi|[cC]ompileOnly|[rR]untimeOnly))"\s*\(|\badd\s*\(\s*"([a-zA-Z]*(?:[iI]mplementation|[aA]pi|[cC]ompileOnly|[rR]untimeOnly))"\s*,)`)
	reFindLib    = regexp.MustCompile(`findLibrary\s*\(\s*"([^"]+)"\s*\)`)
	reLibVal     = regexp.MustCompile(`va[lr]\s+(\w+)\s*(?::[^=]+)?=\s*[A-Za-z0-9_.]*findLibrary\s*\(\s*"([^"]+)"\s*\)`)
)

// conventionDeps finds dependencies declared from plugin code, such as
// `"implementation"(libs.findLibrary("room.runtime").get())`, resolving them through the catalog.
func conventionDeps(src string, cat *catalog) []conventionDep {
	vars := map[string]string{}
	for _, m := range reLibVal.FindAllStringSubmatch(src, -1) {
		vars[m[1]] = m[2]
	}
	var out []conventionDep
	for _, loc := range reConvConfig.FindAllStringSubmatchIndex(src, -1) {
		start := loc[1]
		depth := 1
		end := start
		for end < len(src) && depth > 0 {
			switch src[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
			end++
		}
		stmt := src[start:end]
		platform := strings.Contains(stmt, "platform(")
		var aliases []string
		for _, m := range reFindLib.FindAllStringSubmatch(stmt, -1) {
			aliases = append(aliases, m[1])
		}
		for name, alias := range vars {
			if regexp.MustCompile(`\b` + name + `\b`).MatchString(stmt) {
				aliases = append(aliases, alias)
			}
		}
		for _, a := range aliases {
			if c, ok := cat.libs[normAlias(a)]; ok {
				out = append(out, conventionDep{c, platform})
			}
		}
		for _, q := range reQuoted.FindAllStringSubmatch(stmt, -1) {
			if c, ok := ParseCoord(q[1]); ok && c.Version != "" && !strings.ContainsAny(q[1], " /") {
				out = append(out, conventionDep{c, platform})
			}
		}
	}
	return out
}

// LatestAPI asks for the newest published Android platform.
const LatestAPI = 1000

// isAndroid reports whether some module is an Android module (it has an AndroidManifest.xml).
func isAndroid(root string, modules []string) bool {
	for _, mod := range modules {
		if exists(filepath.Join(root, filepath.FromSlash(mod), "src", "main", "AndroidManifest.xml")) {
			return true
		}
	}
	return false
}

// dependencyStatements returns the text of every `configuration(...)` statement inside
// dependencies { } blocks.
func dependencyStatements(src string) []string {
	var out []string
	for _, ds := range dependencyStatementsConfig(src) {
		out = append(out, ds.text)
	}
	return out
}

type depStatement struct{ config, text string }

// isTestConfig reports whether a dependency configuration only feeds test compilations
// (testImplementation, androidTestImplementation, debugTestApi, kaptTest, testFixturesApi, ...).
func isTestConfig(config string) bool {
	return strings.HasPrefix(config, "test") || strings.Contains(config, "Test")
}

// dependencyStatementsConfig is dependencyStatements with each statement's configuration name.
func dependencyStatementsConfig(src string) []depStatement {
	var out []depStatement
	for _, blk := range blocks(src, "dependencies") {
		for _, loc := range reConfig.FindAllStringSubmatchIndex(blk, -1) {
			start := loc[1]
			// statement ends at the end of the line, extended while parentheses are unbalanced
			depth := 0
			if start > 0 && blk[start-1] == '(' {
				depth = 1
			}
			end := start
			for end < len(blk) {
				c := blk[end]
				if c == '(' {
					depth++
				} else if c == ')' {
					depth--
					if depth < 0 {
						break
					}
				} else if c == '\n' && depth <= 0 {
					break
				} else if c == '{' && depth <= 0 {
					break // configuration closure: exclude(...) etc.
				}
				end++
			}
			out = append(out, depStatement{config: blk[loc[2]:loc[3]], text: blk[start:end]})
		}
	}
	return out
}

// blocks returns the bodies of every `name { ... }` block (not nested within another of the same name).
func blocks(src, name string) []string {
	var out []string
	re := regexp.MustCompile(`\b` + name + `\s*\{`)
	for _, loc := range re.FindAllStringIndex(src, -1) {
		depth := 0
		for i := loc[1] - 1; i < len(src); i++ {
			if src[i] == '{' {
				depth++
			} else if src[i] == '}' {
				depth--
				if depth == 0 {
					out = append(out, src[loc[1]:i])
					break
				}
			}
		}
	}
	return out
}

func readProperties(path string) map[string]string {
	m := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return m
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		if i := strings.IndexAny(line, "=:"); i > 0 {
			m[strings.TrimSpace(line[:i])] = strings.TrimSpace(line[i+1:])
		}
	}
	return m
}

func expandProps(s string, props map[string]string) string {
	return reGradleProp.ReplaceAllStringFunc(s, func(m string) string {
		k := strings.Trim(m, "${}")
		if v, ok := props[k]; ok {
			return v
		}
		return m
	})
}

func normAlias(s string) string {
	return strings.NewReplacer("-", ".", "_", ".").Replace(s)
}

// catalog is a parsed gradle/libs.versions.toml.
type catalog struct {
	libs    map[string]Coord
	plugins map[string]Coord // Group holds the plugin id
	bundles map[string][]string
}

var reLibsPlugin = regexp.MustCompile(`alias\s*\(\s*libs\.plugins\.([A-Za-z0-9_.]+)`)

func (c *catalog) pluginRefs(src string) []string {
	var out []string
	for _, m := range reLibsPlugin.FindAllStringSubmatch(src, -1) {
		out = append(out, normAlias(m[1]))
	}
	return out
}

// loadCatalog parses the subset of TOML used by Gradle version catalogs.
func loadCatalog(path string) *catalog {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	versions := map[string]string{}
	type entry struct{ section, key, val string }
	var entries []entry
	section := ""
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		line := stripTomlComment(lines[i])
		if line == "" {
			continue
		}
		if line[0] == '[' {
			section = strings.Trim(line, "[] ")
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(line[:eq]), `"`)
		val := strings.TrimSpace(line[eq+1:])
		// multi-line arrays / inline tables
		for tomlDepth(val) > 0 && i+1 < len(lines) {
			i++
			val += " " + stripTomlComment(lines[i])
		}
		if section == "versions" {
			if strings.HasPrefix(val, "{") {
				val = tomlField(val, "strictly", "require", "prefer")
			}
			versions[key] = strings.Trim(val, `"'`)
			continue
		}
		entries = append(entries, entry{section, key, val})
	}
	c := &catalog{libs: map[string]Coord{}, plugins: map[string]Coord{}, bundles: map[string][]string{}}
	version := func(val string) string {
		if ref := tomlField(val, "version.ref"); ref != "" {
			return versions[ref]
		}
		v := tomlField(val, "version")
		if strings.HasPrefix(v, "{") {
			if ref := tomlField(v, "ref"); ref != "" {
				return versions[ref]
			}
			return tomlField(v, "strictly", "require", "prefer")
		}
		return v
	}
	for _, e := range entries {
		switch e.section {
		case "libraries":
			var co Coord
			if strings.HasPrefix(e.val, "{") {
				if m := tomlField(e.val, "module"); m != "" {
					co, _ = ParseCoord(m)
				} else {
					co = Coord{Group: tomlField(e.val, "group"), Artifact: tomlField(e.val, "name")}
				}
				co.Version = version(e.val)
			} else {
				co, _ = ParseCoord(strings.Trim(e.val, `"'`))
			}
			if co.Group != "" {
				c.libs[normAlias(e.key)] = co
			}
		case "plugins":
			if strings.HasPrefix(e.val, "{") {
				c.plugins[normAlias(e.key)] = Coord{Group: tomlField(e.val, "id"), Version: version(e.val)}
			} else if id, v, ok := strings.Cut(strings.Trim(e.val, `"'`), ":"); ok {
				c.plugins[normAlias(e.key)] = Coord{Group: id, Version: v}
			}
		case "bundles":
			for _, q := range reQuoted.FindAllStringSubmatch(e.val, -1) {
				c.bundles[normAlias(e.key)] = append(c.bundles[normAlias(e.key)], normAlias(q[1]))
			}
		}
	}
	return c
}

// stripTomlComment trims a line and removes a trailing `# comment` that is outside quotes.
func stripTomlComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

// tomlDepth is the number of unclosed '[' and '{' in s, ignoring those inside quotes.
func tomlDepth(s string) int {
	var quote byte
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		}
	}
	return depth
}

// tomlField extracts `key = "value"` (or a nested inline table) from an inline table.
func tomlField(table string, keys ...string) string {
	for _, k := range keys {
		re := regexp.MustCompile(`(?:^|[{,\s])` + regexp.QuoteMeta(k) + `\s*=\s*("[^"]*"|'[^']*'|\{[^}]*\})`)
		if m := re.FindStringSubmatch(table); m != nil {
			return strings.Trim(m[1], `"'`)
		}
	}
	return ""
}
