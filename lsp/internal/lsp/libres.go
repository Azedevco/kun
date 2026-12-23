package lsp

import (
	"archive/zip"
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/deps"
)

// libraryResources reads the R.txt of every Android archive on the classpath: the resources a
// transitive `R` class contains besides the project's own. complete is false when some library's
// archive is missing or unreadable, in which case the R model stays opaque.
func libraryResources(cp *deps.Classpath) *analysis.LibResources {
	out := &analysis.LibResources{Complete: true, Names: map[string]map[string]bool{}}
	maven := filepath.Join(deps.CacheDir(), "maven")
	seen := map[string]bool{}
	read := func(aar string) bool {
		if seen[aar] {
			return true
		}
		seen[aar] = true
		return readRTxt(aar, out.Names)
	}
	for _, lib := range cp.Libraries {
		parts := strings.Split(lib, ":")
		if len(parts) < 3 {
			continue
		}
		dir := filepath.Join(maven, filepath.FromSlash(strings.ReplaceAll(parts[0], ".", "/")), parts[1], parts[2])
		base := filepath.Join(dir, parts[1]+"-"+parts[2])
		if _, err := os.Stat(base + ".aar"); err == nil {
			if !read(base + ".aar") {
				out.Complete = false
			}
			continue
		}
		_, jarErr := os.Stat(base + ".jar")
		_, pomErr := os.Stat(base + ".pom")
		_, modErr := os.Stat(base + ".module")
		if jarErr != nil && pomErr != nil && modErr != nil {
			out.Complete = false // never resolved
		}
	}
	for _, j := range cp.Jars {
		if aar := strings.TrimSuffix(j, ".classes.jar"); aar != j {
			if _, err := os.Stat(aar + ".aar"); err == nil && !read(aar+".aar") {
				out.Complete = false
			}
		}
	}
	return out
}

// readRTxt adds the resource names of an AAR's R.txt (`int string app_name 0x7f...`).
func readRTxt(aar string, into map[string]map[string]bool) bool {
	zr, err := zip.OpenReader(aar)
	if err != nil {
		return false
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "R.txt" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return false
		}
		defer rc.Close()
		return parseRTxt(rc, into)
	}
	return false
}

func parseRTxt(r io.Reader, into map[string]map[string]bool) bool {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 3 || (fs[0] != "int" && fs[0] != "int[]") {
			continue
		}
		ty, name := fs[1], fs[2]
		if into[ty] == nil {
			into[ty] = map[string]bool{}
		}
		into[ty][name] = true
		if strings.Contains(name, ".") {
			into[ty][strings.ReplaceAll(name, ".", "_")] = true
		}
	}
	return sc.Err() == nil
}
