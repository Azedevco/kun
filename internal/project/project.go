// Package project finds the Gradle root, the Android application modules and the Android
// SDK. Everything is read from the build scripts as text: asking Gradle itself would cost
// seconds on every start.
package project

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Module is one Gradle module.
type Module struct {
	Path  string // Gradle path without the leading ':' ("app", "app:androidApp"); "" = root project
	Dir   string // directory relative to the root, '/'-separated ("app/androidApp", "." for the root)
	AppID string // applicationId (or namespace) found in the build script; may be ""
}

// Task is a task of this module (":androidApp:installDebug"); bare for the root project.
func (m Module) Task(task string) string {
	if m.Path == "" {
		return task
	}
	return ":" + m.Path + ":" + task
}

// Label is the module's Gradle path for people.
func (m Module) Label() string {
	if m.Path == "" {
		return "root"
	}
	return ":" + m.Path
}

// Project is a Gradle build.
type Project struct {
	Root     string
	Name     string
	Modules  []Module // everything settings.gradle includes
	Apps     []Module // the Android application modules
	Included []string // directories of includeBuild(...) builds, relative to the root
}

var settingsNames = []string{"settings.gradle.kts", "settings.gradle"}
var buildNames = []string{"build.gradle.kts", "build.gradle"}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func firstFile(dir string, names []string) string {
	for _, n := range names {
		if p := filepath.Join(dir, n); exists(p) {
			return p
		}
	}
	return ""
}

// FindRoot walks up from dir to the directory with settings.gradle(.kts); a directory with
// only a build script counts when nothing above it has settings.
func FindRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	if fi, err := os.Stat(abs); err != nil {
		return "", err
	} else if !fi.IsDir() {
		abs = filepath.Dir(abs)
	}
	only := ""
	for d := abs; ; d = filepath.Dir(d) {
		if firstFile(d, settingsNames) != "" {
			return d, nil
		}
		if only == "" && firstFile(d, buildNames) != "" {
			only = d
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if only != "" {
		return only, nil
	}
	return "", fmt.Errorf("no Gradle project (settings.gradle or settings.gradle.kts) in %s or above it", abs)
}

var (
	reIncludeCall  = regexp.MustCompile(`(?m)^\s*include\s*\(([^)]*)\)`)
	reIncludeBare  = regexp.MustCompile(`(?m)^\s*include\s+((?:['"][^'"]*['"]\s*,?\s*)+)`)
	reIncludeBuild = regexp.MustCompile(`(?m)^\s*includeBuild\s*\(?\s*['"]([^'"]+)['"]`)
	reProjectDir   = regexp.MustCompile(`project\(\s*['"]:?([^'"]+)['"]\s*\)\.projectDir\s*=\s*(?:new\s+File\([^,'"]*,\s*|file\(\s*|File\([^,'"]*,?\s*)['"]([^'"]+)['"]`)
	reRootName     = regexp.MustCompile(`(?m)^\s*rootProject\.name\s*=\s*['"]([^'"]+)['"]`)
	reQuoted       = regexp.MustCompile(`['"]([^'"]*)['"]`)
	reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

func readScript(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := reBlockComment.ReplaceAllString(string(b), "")
	var out strings.Builder
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "//") {
			continue
		}
		if i := strings.Index(l, " //"); i >= 0 {
			l = l[:i]
		}
		out.WriteString(l)
		out.WriteByte('\n')
	}
	return out.String()
}

// Load reads the settings and the build scripts of the project at root.
func Load(root string) (*Project, error) {
	p := &Project{Root: root, Name: filepath.Base(root)}
	seen := map[string]bool{}
	dirs := map[string]string{}
	var paths []string
	if f := firstFile(root, settingsNames); f != "" {
		s := readScript(f)
		if m := reRootName.FindStringSubmatch(s); m != nil {
			p.Name = m[1]
		}
		for _, m := range reProjectDir.FindAllStringSubmatch(s, -1) {
			dirs[m[1]] = filepath.ToSlash(filepath.Clean(m[2]))
		}
		for _, m := range reIncludeBuild.FindAllStringSubmatch(s, -1) {
			p.Included = append(p.Included, filepath.ToSlash(filepath.Clean(m[1])))
		}
		blocks := reIncludeCall.FindAllStringSubmatch(s, -1)
		blocks = append(blocks, reIncludeBare.FindAllStringSubmatch(s, -1)...)
		for _, b := range blocks {
			for _, q := range reQuoted.FindAllStringSubmatch(b[1], -1) {
				m := strings.TrimLeft(q[1], ":")
				if m != "" && !seen[m] {
					seen[m] = true
					paths = append(paths, m)
				}
			}
		}
	}
	if len(paths) == 0 {
		// single-module project: the root itself, or a conventional app/ module
		paths = append(paths, "")
		if firstFile(filepath.Join(root, "app"), buildNames) != "" {
			paths = append(paths, "app")
		}
	}
	for _, m := range paths {
		dir := dirs[m]
		if dir == "" {
			dir = strings.ReplaceAll(m, ":", "/")
		}
		if dir == "" {
			dir = "."
		}
		mod := Module{Path: m, Dir: dir}
		s := p.BuildScript(mod)
		mod.AppID = gradleString(s, "applicationId")
		app := isAndroidApp(s)
		if mod.AppID == "" && app {
			mod.AppID = gradleString(s, "namespace")
		}
		p.Modules = append(p.Modules, mod)
		if app {
			p.Apps = append(p.Apps, mod)
		}
	}
	return p, nil
}

// BuildScript is the module's build script without comments ("" if it has none).
func (p *Project) BuildScript(m Module) string {
	if f := firstFile(filepath.Join(p.Root, m.Dir), buildNames); f != "" {
		return readScript(f)
	}
	return ""
}

func isAndroidApp(script string) bool {
	for _, l := range strings.Split(script, "\n") {
		// `id("com.android.application") version "…" apply false` in a root script only
		// puts the plugin on the classpath
		if strings.Contains(l, "apply false") {
			continue
		}
		for _, k := range []string{"android.application", "androidApplication", "android-application"} {
			if strings.Contains(l, k) {
				return true
			}
		}
	}
	// convention plugins hide the plugin id, but only applications have an applicationId
	return regexp.MustCompile(`(?m)^\s*applicationId\b`).MatchString(script)
}

// gradleString is the first string literal assigned to key: `key = "v"`, `key "v"`, `key 'v'`.
func gradleString(script, key string) string {
	m := regexp.MustCompile(`(?m)^\s*` + key + `\s*(?:=|\(|\s)\s*\(?\s*["']([^"'$]+)["']`).FindStringSubmatch(script)
	if m == nil {
		return ""
	}
	return m[1]
}

// MinSDK is the module's minSdk literal, 21 if it is not written as a number.
func (p *Project) MinSDK(m Module) int {
	r := regexp.MustCompile(`(?m)^\s*minSdk(?:Version)?\b[^0-9\n]*([0-9]+)`).FindStringSubmatch(p.BuildScript(m))
	if r == nil {
		return 21
	}
	n := 0
	fmt.Sscan(r[1], &n)
	return n
}

// Select picks the application module: by Gradle path or last path segment when name is
// given, else the only one. It returns ok=false when the user has to choose.
func (p *Project) Select(name string) (Module, bool, error) {
	if name != "" {
		want := strings.Trim(strings.ReplaceAll(name, "/", ":"), ":")
		for _, list := range [][]Module{p.Apps, p.Modules} {
			for _, m := range list {
				if m.Path == want {
					return m, true, nil
				}
			}
		}
		for _, m := range p.Apps {
			if strings.HasSuffix(":"+m.Path, ":"+want) {
				return m, true, nil
			}
		}
		return Module{}, false, fmt.Errorf("no module %q; Android app modules: %s", name, p.appLabels())
	}
	switch len(p.Apps) {
	case 0:
		return Module{}, false, fmt.Errorf("no Android application module found in %s (a module applying com.android.application); name it with --module", p.Root)
	case 1:
		return p.Apps[0], true, nil
	}
	return Module{}, false, nil
}

// Containing is the application module that contains dir, if any: starting inside
// androidApp/ means that module.
func (p *Project) Containing(dir string) (Module, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Module{}, false
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	for _, m := range p.Apps {
		md := filepath.Join(p.Root, m.Dir)
		if m.Dir != "." && (abs == md || strings.HasPrefix(abs, md+string(filepath.Separator))) {
			return m, true
		}
	}
	return Module{}, false
}

func (p *Project) appLabels() string {
	var s []string
	for _, m := range p.Apps {
		s = append(s, m.Label())
	}
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// Contributes reports whether the module's files can end up in the APK of app: everything
// except other applications and modules that only run on the desktop. When in doubt it says
// yes: an unnecessary reinstall is slow, a missed one shows stale resources.
func (p *Project) Contributes(m, app Module) bool {
	if m.Path == app.Path {
		return true
	}
	for _, a := range p.Apps {
		if a.Path == m.Path {
			return false
		}
	}
	s := p.BuildScript(m)
	return !(strings.Contains(s, "mainClass") && !strings.Contains(s, "android"))
}

// APKInfo is what AGP wrote about the APK it built.
type APKInfo struct {
	ApplicationID string `json:"applicationId"`
	VariantName   string `json:"variantName"`
	MinSDK        int    `json:"minSdkVersionForDexing"`
}

// ReadAPKInfo reads the output metadata of the debug APK. Unlike the build script it knows
// the final applicationId (applicationIdSuffix, values from version catalogs…).
func (p *Project) ReadAPKInfo(m Module) (APKInfo, bool) {
	var info APKInfo
	for _, d := range []string{"build/outputs/apk/debug", "build/intermediates/apk/debug"} {
		b, err := os.ReadFile(filepath.Join(p.Root, m.Dir, d, "output-metadata.json"))
		if err == nil && json.Unmarshal(b, &info) == nil && info.ApplicationID != "" {
			return info, true
		}
	}
	return APKInfo{}, false
}
