package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kdoc"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// docWait bounds how long a hover waits for a library's documentation index to be built
// (downloading and parsing its sources jar the first time).
const docWait = 2 * time.Second

// startDocs creates the documentation store and indexes the sources of jars in the background.
func (s *Server) startDocs(jars []string, logf func(string, ...any)) {
	st := s.docs.Load()
	if st == nil {
		st = kdoc.NewStore(s.offline, logf)
		s.docs.Store(st)
	}
	st.Prefetch(jars)
}

// docOf returns the documentation of a declaration: its own KDoc, or for library stubs the
// KDoc found in the library's sources jar.
func (s *Server) docOf(t analysis.Target) string {
	d := t.Decl
	if d.Doc != "" || t.File == nil || !s.ws.IsLibrary(t.File) {
		return d.Doc
	}
	st := s.docs.Load()
	if st == nil {
		return ""
	}
	jar := stubJar(analysis.URIToPath(t.File.URI))
	if jar == "" {
		return ""
	}
	ix := st.Index(jar, docWait)
	if ix == nil {
		return ""
	}
	return lookupDoc(ix, s.ws.PackageOf(t.File), d)
}

// lookupDoc finds the documentation of stub declaration d in ix.
func lookupDoc(ix *kdoc.Index, pkg string, d *kotlin.Decl) string {
	if d.Kind == kotlin.KindConstructor && d.Parent != nil {
		d = d.Parent
	}
	var path []string
	for p := d.Parent; p != nil; p = p.Parent {
		if p.Name != "" && p.Name != "<script>" {
			path = append([]string{p.Name}, path...)
		}
	}
	switch d.Kind {
	case kotlin.KindClass, kotlin.KindInterface, kotlin.KindObject, kotlin.KindTypeAlias:
		return ix.Lookup(kdoc.KClass, pkg, path, d.Name, nil)
	case kotlin.KindFunction:
		params := make([]string, len(d.Params))
		for i, p := range d.Params {
			params[i] = p.Type
		}
		return ix.Lookup(kdoc.KFunction, pkg, path, d.Name, params)
	case kotlin.KindProperty, kotlin.KindEnumEntry:
		return ix.Lookup(kdoc.KProperty, pkg, path, d.Name, nil)
	}
	return ""
}

// stubJar returns the jar a generated stub file was made from (recorded in the stub
// directory's ".complete" marker).
func stubJar(stubPath string) string {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(stubPath), ".complete"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
