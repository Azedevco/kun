package library

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// stubVersion invalidates cached stubs when the generator changes.
const stubVersion = "6"

// Stub is one generated stub file on disk.
type Stub struct {
	Path    string
	Package string
	Source  string
	Jar     string
}

func jarKey(jar string) string {
	st, err := os.Stat(jar)
	h := sha256.New()
	fmt.Fprintln(h, stubVersion, jar)
	if err == nil {
		fmt.Fprintln(h, st.Size(), st.ModTime().UnixNano())
	}
	base := strings.TrimSuffix(filepath.Base(jar), ".jar")
	base = strings.TrimSuffix(base, ".classes")
	return base + "-" + hex.EncodeToString(h.Sum(nil))[:12]
}

// Stubs returns the stub files of the given jars, generating (and caching under dir) as needed.
func Stubs(dir string, jars []string, logf func(string, ...any)) []Stub {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	results := make([][]Stub, len(jars))
	var wg sync.WaitGroup
	sem := make(chan struct{}, runtime.NumCPU())
	for i, jar := range jars {
		wg.Add(1)
		go func(i int, jar string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out := filepath.Join(dir, jarKey(jar))
			if stubs, ok := readCached(out, jar); ok {
				results[i] = stubs
				return
			}
			pkgs, err := Generate(jar)
			if err != nil {
				logf("stubs %s: %v", filepath.Base(jar), err)
				return
			}
			tmp := out + ".tmp"
			os.RemoveAll(tmp)
			if err := os.MkdirAll(tmp, 0o755); err != nil {
				logf("stubs: %v", err)
				return
			}
			var stubs []Stub
			for _, p := range pkgs {
				name := pkgFileName(p.Name)
				if err := os.WriteFile(filepath.Join(tmp, name), []byte(p.Source), 0o644); err != nil {
					logf("stubs: %v", err)
					return
				}
				stubs = append(stubs, Stub{Path: filepath.Join(out, name), Package: p.Name, Source: p.Source, Jar: jar})
			}
			os.WriteFile(filepath.Join(tmp, ".complete"), []byte(jar), 0o644)
			os.RemoveAll(out)
			if err := os.Rename(tmp, out); err != nil {
				logf("stubs: %v", err)
			}
			results[i] = stubs
		}(i, jar)
	}
	wg.Wait()
	var all []Stub
	for _, r := range results {
		all = append(all, r...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Path < all[j].Path })
	return all
}

func readCached(dir, jar string) ([]Stub, bool) {
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err != nil {
		return nil, false
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var out []Stub
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".kt") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, false
		}
		pkg := strings.TrimSuffix(e.Name(), ".kt")
		if pkg == "_root_" {
			pkg = ""
		}
		out = append(out, Stub{Path: filepath.Join(dir, e.Name()), Package: pkg, Source: string(data), Jar: jar})
	}
	return out, true
}
