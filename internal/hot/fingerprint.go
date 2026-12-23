package hot

import (
	"crypto/sha256"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/project"
)

// fingerprinter hashes everything besides code that ends up in the APK: resources, assets,
// manifests, native sources and the build scripts. A change there needs a new APK. The
// contents count, not the times: undoing an edit undoes the need to reinstall.
type fingerprinter struct {
	project *project.Project
	module  project.Module
	cache   map[string]hashed
	extras  map[string]bool // files that only the build scripts read; keys as in sum
}

type hashed struct {
	size  int64
	mtime time.Time
	sum   [32]byte
	names []string // of a build script: what may be files that it reads
}

// reQuoted finds "app.properties" and "$rootDir/config/keys.json" in a build script.
var reQuoted = regexp.MustCompile(`["'](?:\$\{?[\w.]+\}?/)?([\w./-]*[\w-]\.\w+)["']`)

func quoted(script []byte) (names []string) {
	for _, m := range reQuoted.FindAllSubmatch(script, -1) {
		names = append(names, string(m[1]))
	}
	return
}

func isScript(path string) bool {
	return strings.HasSuffix(path, ".gradle.kts") || strings.HasSuffix(path, ".gradle")
}

// sum returns a fingerprint per file, keyed by path relative to the root.
func (f *fingerprinter) sum() map[string][32]byte {
	out := map[string][32]byte{}
	next := map[string]hashed{}
	f.extras = map[string]bool{}
	add := func(path string) {
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		rel, _ := filepath.Rel(f.project.Root, path)
		h, ok := f.cache[rel]
		if !ok || h.size != fi.Size() || !h.mtime.Equal(fi.ModTime()) {
			b, err := os.ReadFile(path)
			if err != nil {
				return
			}
			h = hashed{size: fi.Size(), mtime: fi.ModTime(), sum: sha256.Sum256(b)}
			if isScript(path) {
				h.names = quoted(b)
			}
		}
		next[rel] = h
		out[filepath.ToSlash(rel)] = h.sum
	}
	root := f.project.Root
	extra := func(path string) {
		rel, err := filepath.Rel(root, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return
		}
		if rel = filepath.ToSlash(rel); out[rel] == [32]byte{} {
			if add(path); out[rel] != [32]byte{} {
				f.extras[rel] = true
			}
		}
	}
	// what the scripts in dir read, as far as one can see
	reads := func(dir string) {
		list, _ := os.ReadDir(dir)
		for _, d := range list {
			n := d.Name()
			if isScript(n) || strings.HasSuffix(n, ".properties") || n == "google-services.json" {
				extra(filepath.Join(dir, n))
			}
		}
	}
	scripts := []string{"build.gradle.kts", "build.gradle", "proguard-rules.pro"}
	for _, n := range append([]string{"settings.gradle.kts", "settings.gradle", "gradle.properties"}, scripts...) {
		add(filepath.Join(root, n))
	}
	catalogs, _ := filepath.Glob(filepath.Join(root, "gradle", "*.versions.toml"))
	for _, p := range catalogs {
		add(p)
	}
	// the build's own code: any file in it can change the APK
	for _, d := range append([]string{"buildSrc"}, f.project.Included...) {
		walk(filepath.Join(root, d), map[string]bool{"build": true, ".gradle": true, ".kotlin": true}, add)
	}
	for _, m := range f.project.Modules {
		if !f.project.Contributes(m, f.module) {
			continue
		}
		dir := filepath.Join(root, m.Dir)
		for _, n := range scripts {
			add(filepath.Join(dir, n))
		}
		sets, _ := os.ReadDir(filepath.Join(dir, "src"))
		for _, s := range sets {
			if !s.IsDir() || !inDebugAPK(s.Name()) {
				continue
			}
			walk(filepath.Join(dir, "src", s.Name()), nil, func(p string) {
				if !IsCode(p) && !strings.HasPrefix(filepath.Base(p), ".") && !strings.HasSuffix(p, "~") {
					add(p)
				}
			})
		}
	}
	reads(root)
	reads(filepath.Join(root, "gradle"))
	dirs := []string{root}
	for _, m := range f.project.Modules {
		if m.Dir != "." && f.project.Contributes(m, f.module) {
			dirs = append(dirs, filepath.Join(root, m.Dir))
			reads(dirs[len(dirs)-1])
		}
	}
	// a script can apply another one, but that one is in the same directories
	for rel, h := range next {
		for _, n := range h.names {
			for _, d := range append(dirs, filepath.Dir(filepath.Join(root, rel))) {
				extra(filepath.Join(d, n))
			}
		}
	}
	f.cache = next
	return out
}

// settle is for a build that has just ended: the fingerprints were taken before it. A file
// that was written meanwhile and has its old contents again may be in the APK with others;
// it counts as changed.
func (f *fingerprinter) settle(sums map[string][32]byte, before map[string]hashed) {
	f.sum()
	for rel, h := range f.cache {
		if b, ok := before[rel]; ok && b.sum == h.sum && !b.mtime.Equal(h.mtime) {
			sums[filepath.ToSlash(rel)] = [32]byte{}
		}
	}
	// builds write some of these themselves, such as a counter in version.properties
	for rel := range f.extras {
		sums[rel] = f.cache[filepath.FromSlash(rel)].sum
	}
}

// Inputs returns a function that says whether the build scripts read a file. It looks at
// them again from time to time.
func Inputs(p *project.Project, app project.Module) func(path string) bool {
	var last time.Time
	f := fingerprinter{project: p, module: app}
	return func(path string) bool {
		if time.Since(last) > 5*time.Second {
			f.sum()
			last = time.Now()
		}
		rel, err := filepath.Rel(p.Root, path)
		return err == nil && f.extras[filepath.ToSlash(rel)]
	}
}

// inDebugAPK: source sets of tests, release builds and other platforms are not in it.
func inDebugAPK(set string) bool {
	l := strings.ToLower(set)
	if strings.Contains(l, "test") || l == "release" {
		return false
	}
	for _, p := range []string{"ios", "jvm", "desktop", "js", "wasm", "native", "macos", "linux", "mingw", "apple", "tvos", "watchos", "web"} {
		if strings.HasPrefix(l, p) && strings.HasSuffix(l, "main") {
			return false
		}
	}
	return true
}

func walk(dir string, skip map[string]bool, f func(string)) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		f(p)
		return nil
	})
}

// IsCode reports whether the file is source code of the app.
func IsCode(path string) bool {
	return strings.HasSuffix(path, ".kt") || strings.HasSuffix(path, ".java")
}

// changedFile names a file whose fingerprint differs, "" if none does.
func changedFile(old, now map[string][32]byte) string {
	var diff []string
	for k, v := range now {
		if o, ok := old[k]; !ok || o != v {
			diff = append(diff, k)
		}
	}
	for k := range old {
		if _, ok := now[k]; !ok {
			diff = append(diff, k)
		}
	}
	if len(diff) == 0 {
		return ""
	}
	sort.Strings(diff)
	return diff[0]
}

// WorkDir is a private directory for the snapshot of the project at root. Not inside
// build/: `gradlew clean` would delete it while the app still runs on the device.
func WorkDir(root string) (string, error) {
	c, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "kun", Key(root)), nil
}

// Key is a short stable name for a project directory.
func Key(root string) string {
	s := sha256.Sum256([]byte(root))
	const hex = "0123456789abcdef"
	v := binary.BigEndian.Uint64(s[:])
	b := make([]byte, 16)
	for i := range b {
		b[i] = hex[v>>60]
		v <<= 4
	}
	return string(b)
}

// Affects reports whether saving path can change the debug APK of module app: not tests,
// not other platforms' source sets, not modules the app cannot contain.
func Affects(p *project.Project, app project.Module, path string) bool {
	rel, err := filepath.Rel(p.Root, path)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	var owner *project.Module
	for i, m := range p.Modules {
		if m.Dir == "." || strings.HasPrefix(rel, m.Dir+"/") {
			if owner == nil || len(m.Dir) > len(owner.Dir) || owner.Dir == "." {
				owner = &p.Modules[i]
			}
		}
	}
	if owner == nil {
		return true // root scripts, buildSrc, included builds
	}
	if !p.Contributes(*owner, app) {
		return false
	}
	in := rel
	if owner.Dir != "." {
		in = strings.TrimPrefix(rel, owner.Dir+"/")
	}
	if set, ok := strings.CutPrefix(in, "src/"); ok {
		set, _, _ = strings.Cut(set, "/")
		return inDebugAPK(set)
	}
	return true
}
