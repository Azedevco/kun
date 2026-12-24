package analysis

import (
	"strings"

	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

// WorkspacePkgPrefixes returns every package of the workspace (sources, generated code, project .java
// sources) with all its dotted prefixes.
func (r *Resolver) WorkspacePkgPrefixes() map[string]bool {
	set := map[string]bool{}
	for pkg := range r.idx.pkgs {
		addPrefixes(set, pkg)
	}
	r.W.mu.RLock()
	for qn := range r.W.gs.javaQN {
		if i := strings.LastIndexByte(qn, '.'); i > 0 {
			addPrefixes(set, qn[:i])
		}
	}
	for _, f := range r.W.gs.byURI {
		addPrefixes(set, f.AST.Package)
	}
	r.W.mu.RUnlock()
	return set
}

// UnresolvedImport reports the path segment of a single-name import that Kotlin cannot resolve
// from f: a package missing from the (visible) classpath, as `test` in
// `import androidx.test.Foo` from src/main when androidx.test is a test-only dependency, or a
// declaration missing from a known package (`import com.example.app.nonExistentFunction`).
// It returns the segment and its byte offset within im.Path; ok is false when the import
// resolves or the analysis cannot be sure (members of classes, unknown root packages, generated
// code, java.* without an indexed JDK).
func (r *Resolver) UnresolvedImport(f *File, im kotlin.Import, wsPkgs map[string]bool) (seg string, off int, ok bool) {
	if im.Path == "" || im.Star {
		return "", 0, false
	}
	segs := strings.Split(im.Path, ".")
	for _, s := range segs {
		if s == "" || generatedName(s) {
			return "", 0, false
		}
	}
	if platformPackage(im.Path) && !r.platformIndexed() {
		return "", 0, false
	}
	test := IsTestSourcePath(f.URI)
	r.W.mu.RLock()
	libVisible, libAll := r.W.libPkgsMain, r.W.libPkgsAll
	if test {
		libVisible = libAll
	}
	r.W.mu.RUnlock()
	pkgVisible := func(p string) bool { return wsPkgs[p] || libVisible[p] }
	visible := func(ts []Target) bool {
		for _, t := range ts {
			if r.W.FileVisible(f, t.File) {
				return true
			}
		}
		return false
	}
	classAt := func(qn string) (found, vis bool) {
		name := qn[strings.LastIndexByte(qn, '.')+1:]
		var ts []Target
		for _, t := range r.idx.declTypes(name) {
			if r.QualifiedName(t) == qn {
				ts = append(ts, t)
			}
		}
		return len(ts) > 0, visible(ts)
	}
	off = 0
	for i, s := range segs {
		p := strings.Join(segs[:i+1], ".")
		parent := strings.Join(segs[:i], ".")
		if found, vis := classAt(p); found {
			if !vis {
				return s, off, true // a class only a test-only dependency declares
			}
			return "", 0, false // nested classes and members: not judged here
		}
		if r.W.hasJavaQN(p) {
			return "", 0, false
		}
		if i == len(segs)-1 {
			ts := r.idx.topLevelOf(parent, s)
			if visible(ts) {
				return "", 0, false
			}
			if len(ts) > 0 || pkgVisible(parent) {
				return s, off, true
			}
			return "", 0, false
		}
		if !pkgVisible(p) {
			if i == 0 {
				return "", 0, false // an unknown root package: nothing on the classpath to judge by
			}
			if libAll[p] || pkgVisible(parent) {
				return s, off, true
			}
			return "", 0, false
		}
		off += len(s) + 1
	}
	return "", 0, false
}

// ExpectedPackage returns the package a file's directory implies below its source root
// (.../src/<set>/java/ or .../src/<set>/kotlin/); ok is false outside a source root.
func ExpectedPackage(path string) (string, bool) {
	p := strings.ReplaceAll(path, "\\", "/")
	best := -1
	for _, root := range []string{"/java/", "/kotlin/"} {
		for i := 0; ; {
			k := strings.Index(p[i:], root)
			if k < 0 {
				break
			}
			at := i + k
			// the root must be directly inside src/<set>/
			before := p[:at]
			if j := strings.LastIndexByte(before, '/'); j >= 0 && strings.HasSuffix(before[:j], "/src") {
				if best < 0 || at < best {
					best = at
				}
			}
			i = at + 1
		}
	}
	if best < 0 {
		return "", false
	}
	rest := p[best:]
	rest = rest[strings.IndexByte(rest[1:], '/')+2:]
	dir := ""
	if j := strings.LastIndexByte(rest, '/'); j >= 0 {
		dir = rest[:j]
	}
	for _, s := range strings.Split(dir, "/") {
		if s != "" && !validIdent(s) {
			return "", false
		}
	}
	return strings.ReplaceAll(dir, "/", "."), true
}

func validIdent(s string) bool {
	for i, c := range s {
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9' || c > 127 {
			continue
		}
		return false
	}
	return s != ""
}
