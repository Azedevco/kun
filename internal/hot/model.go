package hot

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Azedevco/kun/internal/helper"
	"github.com/Azedevco/kun/internal/project"
)

//go:embed model.init.gradle
var modelScript []byte

// buildModel is what model.init.gradle writes: how Gradle calls the compilers.
type buildModel struct {
	Tasks          []modelTask       `json:"tasks"`
	Kotlin         []*kotlinTask     `json:"kotlin"` // in the order Gradle runs them
	Dex            helper.DexOptions `json:"dex"`
	D8             string            `json:"d8"`
	ProjectClasses []string          `json:"projectClasses"` // what the app's own dex is made of
}

type modelTask struct {
	Project string `json:"project"`
	Path    string `json:"path"`
	Type    string `json:"type"`
}

// kotlinTask is one compile task of a module.
type kotlinTask struct {
	Task        string   `json:"task"`
	Project     string   `json:"project"` // the module's directory
	Args        []string `json:"args"`    // complete kotlinc arguments, sources included
	Sources     []string `json:"sources"`
	Java        []string `json:"java"`
	Destination string   `json:"destination"`
	Compiler    []string `json:"compiler"` // the jars of the compiler
}

type storedModel struct {
	Key   string
	Model *buildModel
}

func modelPath(p *project.Project, app project.Module, cache string) string {
	return filepath.Join(cache, "models", Key(p.Root+"\x00"+app.Path)+".json")
}

// cachedModel is the model that an earlier session wrote if it is still right.
func cachedModel(p *project.Project, app project.Module, cache string) *buildModel {
	var s storedModel
	if b, err := os.ReadFile(modelPath(p, app, cache)); err != nil || json.Unmarshal(b, &s) != nil || s.Model == nil || s.Key != modelKey(p) || !s.Model.filesExist() {
		return nil
	}
	return s.Model
}

// loadModel returns the project's model: from cache if no build file changed since it was
// written, else from Gradle (one configuration without the cache, a few seconds).
func loadModel(ctx context.Context, g *Gradle, p *project.Project, app project.Module, cache string) (*buildModel, error) {
	if m := cachedModel(p, app, cache); m != nil {
		return m, nil
	}
	key, path := modelKey(p), modelPath(p, app, cache)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	script := filepath.Join(cache, "model.init.gradle")
	if err := os.WriteFile(script, modelScript, 0o644); err != nil {
		return nil, err
	}
	raw := path + ".raw"
	defer os.Remove(raw)
	one := *g
	one.Env = append(slices.Clone(g.Env), "KUN_MODEL="+raw, "KUN_MODULE=:"+app.Path)
	// a build script that is stored in the configuration cache may not look at other tasks
	if _, err := one.Run(ctx, app.Task("kunModel"), "-I", script, "--no-configuration-cache"); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(raw)
	if err != nil {
		return nil, err
	}
	m := &buildModel{}
	if err := json.Unmarshal(b, m); err != nil {
		return nil, err
	}
	if b, err = json.Marshal(storedModel{key, m}); err == nil {
		_ = os.WriteFile(path, b, 0o644) // only a cache
	}
	return m, nil
}

// modelKey covers everything the compiler arguments can depend on.
func modelKey(p *project.Project) string {
	h := sha256.New()
	h.Write(modelScript)
	add := func(path string) {
		if b, err := os.ReadFile(path); err == nil {
			fmt.Fprintf(h, "%s %d\n", path, len(b))
			h.Write(b)
		}
	}
	for _, n := range []string{"settings.gradle.kts", "settings.gradle", "gradle.properties", "local.properties", "gradle/wrapper/gradle-wrapper.properties"} {
		add(filepath.Join(p.Root, n))
	}
	catalogs, _ := filepath.Glob(filepath.Join(p.Root, "gradle", "*"))
	for _, f := range catalogs {
		add(f)
	}
	for _, d := range append([]string{"buildSrc"}, p.Included...) {
		walk(filepath.Join(p.Root, d), map[string]bool{"build": true, ".gradle": true, ".kotlin": true}, add)
	}
	dirs := []string{p.Root}
	for _, m := range p.Modules {
		dirs = append(dirs, filepath.Join(p.Root, m.Dir))
	}
	for _, d := range dirs {
		all, _ := filepath.Glob(filepath.Join(d, "*.gradle*"))
		for _, f := range append(all, filepath.Join(d, "gradle.properties")) {
			add(f)
		}
	}
	home := os.Getenv("GRADLE_USER_HOME")
	if home == "" {
		if u, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(u, ".gradle")
		}
	}
	inits, _ := filepath.Glob(filepath.Join(home, "init*", "*"))
	more, _ := filepath.Glob(filepath.Join(home, "init.gradle*"))
	for _, f := range append(append(inits, more...), filepath.Join(home, "gradle.properties")) {
		add(f)
	}
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "ORG_GRADLE_") || strings.HasPrefix(e, "GRADLE_") || strings.HasPrefix(e, "JAVA_HOME=") || strings.HasPrefix(e, "ANDROID_HOME=") {
			fmt.Fprintln(h, e)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// filesExist is false after the Gradle cache was cleaned or the project was.
func (m *buildModel) filesExist() bool {
	if !exists(m.D8) {
		return false
	}
	for _, k := range m.Kotlin {
		if !exists(k.Destination) {
			return false
		}
		for _, l := range [][]string{k.Compiler, k.classpath(), k.plugins()} {
			for _, f := range l {
				if strings.HasSuffix(f, ".jar") && !exists(f) {
					return false
				}
			}
		}
	}
	return true
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (k *kotlinTask) classpath() []string {
	for i, a := range k.Args {
		if (a == "-classpath" || a == "-cp") && i+1 < len(k.Args) {
			return filepath.SplitList(k.Args[i+1])
		}
	}
	return nil
}

func (k *kotlinTask) plugins() (out []string) {
	for _, a := range k.Args {
		if v, ok := strings.CutPrefix(a, "-Xplugin="); ok {
			out = append(out, strings.Split(v, ",")...)
		}
		// -Xcompiler-plugin=path,path=options
		if v, ok := strings.CutPrefix(a, "-Xcompiler-plugin="); ok {
			v, _, _ = strings.Cut(v, "=")
			out = append(out, strings.Split(v, ",")...)
		}
	}
	return
}

// Compiler plugins that look only at the file they compile and at declarations it uses, so
// that compiling a file alone gives what compiling the module does. Dependency injection
// plugins, for example, read the whole module.
var knownPlugins = regexp.MustCompile(`^(kotlin-)?(compose-compiler-plugin|serialization(-compiler-plugin|-compiler)?|parcelize-compiler|allopen(-compiler-plugin)?|noarg(-compiler-plugin)?|sam-with-receiver(-compiler-plugin)?|scripting-[a-z-]+|script-runtime|stdlib(-jdk[78]|-common)?|reflect|annotations|kotlinx-coroutines-core(-jvm)?)(-embeddable)?-[0-9][^/]*\.jar$`)

var (
	reKSP  = regexp.MustCompile(`(?i)ksp`)
	reKapt = regexp.MustCompile(`(?i)kapt`)
)

// unsupported says why a module has to be left to Gradle, "" if it need not be.
func (m *buildModel) unsupported(k *kotlinTask, app string) string {
	for _, t := range m.Tasks {
		if t.Project != k.Project {
			continue
		}
		switch {
		case reKSP.MatchString(t.Type):
			return "it uses KSP"
		case reKapt.MatchString(t.Type):
			return "it uses kapt"
		case strings.Contains(t.Type, "TransformClassesWithAsm"), strings.Contains(t.Type, "Jacoco"):
			return "a plugin rewrites its classes after the compilation (" + t.Path + ")"
		}
	}
	for _, p := range k.plugins() {
		if !knownPlugins.MatchString(filepath.Base(p)) {
			return "unknown compiler plugin " + filepath.Base(p)
		}
	}
	for _, a := range k.Args {
		if strings.HasPrefix(a, "-Xbuild-file") || strings.HasPrefix(a, "@") {
			return "unexpected compiler argument " + a
		}
	}
	if k.Project == app && !slices.Contains(m.ProjectClasses, k.Destination) {
		return "a plugin rewrites its classes after the compilation"
	}
	if !slices.Equal(k.Compiler, m.Kotlin[0].Compiler) {
		return "it uses another Kotlin version than " + m.Kotlin[0].Task
	}
	return ""
}

// partial is the argument list that compiles only files. classes has the current output of
// the rest of the module, which takes the place of the other sources: this is how Kotlin's
// own incremental compilation works.
func (k *kotlinTask) partial(files []string, classes, out string) []string {
	want := map[string]bool{}
	for _, f := range files {
		want[f] = true
	}
	drop := map[string]bool{}
	for _, f := range append(slices.Clone(k.Sources), k.Java...) {
		drop[f] = true
	}
	var args []string
	friends := false
	for i := 0; i < len(k.Args); i++ {
		a := k.Args[i]
		switch {
		case a == "-d":
			i++
		case (a == "-classpath" || a == "-cp") && i+1 < len(k.Args):
			i++
			args = append(args, a, classes+string(filepath.ListSeparator)+k.Args[i])
		case strings.HasPrefix(a, "-Xfriend-paths="):
			friends = true
			args = append(args, a+","+classes)
		case strings.HasPrefix(a, "-Xfragment-sources="):
			// "fragment:path,fragment:path"
			var l []string
			for _, e := range splitFragments(strings.TrimPrefix(a, "-Xfragment-sources=")) {
				if want[e.path] {
					l = append(l, e.name+":"+e.path)
				}
			}
			if len(l) > 0 {
				args = append(args, "-Xfragment-sources="+strings.Join(l, ","))
			}
		case strings.HasPrefix(a, "-Xcommon-sources="):
			var l []string
			for _, p := range strings.Split(strings.TrimPrefix(a, "-Xcommon-sources="), ",") {
				if want[p] {
					l = append(l, p)
				}
			}
			if len(l) > 0 {
				args = append(args, "-Xcommon-sources="+strings.Join(l, ","))
			}
		case drop[a]:
		default:
			args = append(args, a)
		}
	}
	if !friends { // `internal` declarations of the rest of the module
		args = append(args, "-Xfriend-paths="+classes)
	}
	args = append(args, "-d", out)
	return append(append(args, files...), k.Java...)
}

type fragmentSource struct{ name, path string }

// splitFragments parses "a:/x/A.kt,b:/x/B.kt"; a comma inside a path does not start a new entry.
func splitFragments(s string) (out []fragmentSource) {
	for _, e := range strings.Split(s, ",") {
		name, path, ok := strings.Cut(e, ":")
		if ok && !strings.ContainsAny(name, `/\`) {
			out = append(out, fragmentSource{name, path})
		} else if len(out) > 0 {
			out[len(out)-1].path += "," + e
		}
	}
	return
}

// fragments of a Kotlin Multiplatform task: the fragment of each source, and for each
// fragment the ones whose declarations it sees (itself and what it refines).
func (k *kotlinTask) fragments() (of map[string]string, sees map[string]map[string]bool) {
	of, sees = map[string]string{}, map[string]map[string]bool{}
	refines := map[string][]string{}
	for _, a := range k.Args {
		if v, ok := strings.CutPrefix(a, "-Xfragment-sources="); ok {
			for _, e := range splitFragments(v) {
				of[e.path] = e.name
			}
		}
		if v, ok := strings.CutPrefix(a, "-Xfragment-refines="); ok {
			for _, e := range strings.Split(v, ",") {
				if from, to, ok := strings.Cut(e, ":"); ok {
					refines[from] = append(refines[from], to)
				}
			}
		}
	}
	for _, name := range of {
		if sees[name] != nil {
			continue
		}
		set := map[string]bool{}
		var visit func(string)
		visit = func(n string) {
			if !set[n] {
				set[n] = true
				for _, r := range refines[n] {
					visit(r)
				}
			}
		}
		visit(name)
		sees[name] = set
	}
	return
}
