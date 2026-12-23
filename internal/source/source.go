// Package source finds the project files that stack frames talk about.
package source

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Frame is one line of a stack trace.
type Frame struct {
	Class string // com.example.MainActivity$onCreate$1
	File  string // MainActivity.kt
	Line  int
}

var reFrame = regexp.MustCompile(`\bat (?:[^\s()]*/)?([^\s()/]+)\.[^()]*\(([^():/\\]+\.(?:kt|kts|java)):(\d+)\)`)

// ParseFrame reads "at com.example.MainActivity.onCreate(MainActivity.kt:12)", also in the
// middle of a line.
func ParseFrame(s string) (Frame, bool) {
	m := reFrame.FindStringSubmatch(s)
	if m == nil {
		return Frame{}, false
	}
	n, err := strconv.Atoi(m[3])
	return Frame{Class: m[1], File: m[2], Line: n}, err == nil && n > 0
}

// SkipDir reports directories without sources that a person wrote.
func SkipDir(name string) bool {
	return name == "build" || name == "node_modules" || len(name) > 1 && strings.HasPrefix(name, ".")
}

// Index knows the Kotlin and Java files below a directory. It is read on first use.
type Index struct {
	Root string

	mu    sync.Mutex
	files map[string][]string // base name → absolute paths
}

func (x *Index) load() {
	x.files = map[string][]string{}
	_ = filepath.WalkDir(x.Root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.IsDir():
			if p != x.Root && SkipDir(d.Name()) {
				return filepath.SkipDir
			}
		case strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".java"):
			x.files[d.Name()] = append(x.files[d.Name()], p)
		}
		return nil
	})
}

// Find is the absolute path of the file that a frame belongs to; ok is false for frames of
// libraries. A library file with the name of a project file is told apart by its package.
func (x *Index) Find(f Frame) (path string, ok bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.files == nil {
		x.load()
	}
	pkg := ""
	if i := strings.LastIndexByte(f.Class, '.'); i >= 0 {
		pkg = f.Class[:i]
	}
	for _, p := range x.files[f.File] {
		// the directory need not follow the package in Kotlin
		if packageOf(p) == pkg {
			return p, true
		}
	}
	return "", false
}

var rePackage = regexp.MustCompile(`^\s*package\s+([\w.` + "`" + `]+)`)

func packageOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "\x00"
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if m := rePackage.FindStringSubmatch(sc.Text()); m != nil {
			return strings.ReplaceAll(m[1], "`", "")
		}
	}
	return ""
}
