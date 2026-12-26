package hot

import (
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/Azedevco/kun/internal/classfile"
)

// The Compose compiler generates other code for a value whose class is stable than for one
// whose class is not. About a class it compiles it knows that. For a compiled one it leaves the
// question to the running app (`Foo.$stable`), even if it belongs to the same module. A build
// compiles a module as a whole, so a file compiled alone would come out different as soon as a
// composable in it takes, say, a data class of another file.
//
// Two things make up for that. Classes that the build found to be stable are named in a
// stability configuration file, which costs nothing. There is no way to say "not stable" there,
// so the files of the others are compiled along where it matters.
//
// An incremental build has the same problem and does not solve it: Gradle's classes may ask
// `Foo.$stable` in one file and not in another. What the current version of a file asks, its
// next version may ask, too: that keeps an edit from changing more than was edited. But not
// all of what such a build gives can be had from the compiler's command line, so those files
// are no proof for or against the fast compiler.

const (
	composeJarPrefix = "kotlin-compose-compiler-plugin"
	stabilityOption  = "plugin:androidx.compose.compiler.plugins.kotlin:stabilityConfigurationPath="
)

// compose reports whether the stability of classes needs this care.
func (u *unit) compose() bool {
	for _, p := range u.plugins() {
		if strings.HasPrefix(filepath.Base(p), composeJarPrefix) {
			return true
		}
	}
	return false
}

// stablePattern is the class's line in a stability configuration, "" if it is not stable.
func stablePattern(k *classfile.Class) string {
	if !k.Inferred || k.TypeParams > 30 || k.Stability&(1<<k.TypeParams) == 0 {
		return ""
	}
	name := strings.NewReplacer("/", ".", "$", ".").Replace(k.Name)
	if k.TypeParams == 0 {
		return name
	}
	l := make([]string, k.TypeParams)
	for i := range l {
		l[i] = "_" // the class is stable whatever this is
		if k.Stability&(1<<i) != 0 {
			l[i] = "*"
		}
	}
	return name + "<" + strings.Join(l, ",") + ">"
}

// asked lists the classes whose `$stable` the current classes of files read.
func (u *unit) asked(files map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, k := range u.classesOf(files) {
		for _, name := range k.StableRefs {
			out[name] = true
		}
	}
	return out
}

// incremental reports whether the current classes of a file come from an incremental build: only
// that makes them read the `$stable` of a class of their own module.
func (u *unit) incremental(file string) bool {
	for name := range u.asked(map[string]bool{file: true}) {
		if u.files[name+".class"] != nil {
			return true
		}
	}
	return false
}

// withStability adds a configuration file with the stable classes of the files that are not
// compiled. The project's own configuration goes into the same file: older versions of the
// plugin take only one.
func (u *unit) withStability(args, files []string, path string) []string {
	if !u.compose() {
		return args
	}
	own := map[string]bool{}
	for _, f := range files {
		own[f] = true
	}
	asked := u.asked(own)
	var b strings.Builder
	for _, k := range u.files {
		if p := stablePattern(k.class); p != "" && !own[k.owner] && !asked[k.class.Name] {
			b.WriteString(p + "\n")
		}
	}
	if b.Len() == 0 {
		return args
	}
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-P" && i+1 < len(args) && strings.HasPrefix(args[i+1], stabilityOption) && !strings.Contains(args[i+1], ",") {
			text, err := os.ReadFile(strings.TrimPrefix(args[i+1], stabilityOption))
			if err != nil {
				return args
			}
			b.Write(append(text, '\n'))
			i++
			continue
		}
		out = append(out, args[i])
	}
	if os.WriteFile(path, []byte(b.String()), 0o644) != nil {
		return args // the comparison with Gradle's classes decides
	}
	return append([]string{"-P", stabilityOption + path}, out...)
}

func (u *unit) classesOf(files map[string]bool) (out []*classfile.Class) {
	for _, k := range u.files {
		if files[k.owner] {
			out = append(out, k.class)
		}
	}
	return
}

// addUnstable adds to files the sources of the classes and interfaces that are not stable and
// whose stability matters to the code in classes, and what those need in turn.
func (u *unit) addUnstable(files map[string]bool, classes []*classfile.Class, now map[string]*source) {
	if !u.compose() {
		return
	}
	asked := u.asked(files)
	for len(classes) > 0 {
		k := classes[0]
		classes = classes[1:]
		for _, l := range [][]string{k.StableRefs, k.Composable} {
			for _, name := range l {
				x := u.files[name+".class"]
				if asked[name] || x == nil || !x.class.Inferred && !x.class.Interface || files[x.owner] || now[x.owner] == nil || stablePattern(x.class) != "" {
					continue
				}
				files[x.owner] = true
				added := map[string]bool{x.owner: true}
				classes = append(classes, u.classesOf(added)...)
				maps.Copy(asked, u.asked(added))
			}
		}
	}
}

// missing returns files and those that the classes compiled from them show to be needed, too.
func (u *unit) missing(files []string, compiled map[string][]byte, now map[string]*source) ([]string, error) {
	if !u.compose() {
		return files, nil
	}
	set := map[string]bool{}
	for _, f := range files {
		set[f] = true
	}
	var classes []*classfile.Class
	for _, b := range compiled {
		k, err := classfile.Parse(b)
		if err != nil {
			return nil, err
		}
		classes = append(classes, k)
	}
	u.addUnstable(set, classes, now)
	return u.inOrder(set), nil
}
