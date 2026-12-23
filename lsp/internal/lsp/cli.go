package lsp

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/deps"
	"github.com/Azedevco/kun/lsp/internal/text"
)

var sevNames = map[int]string{SevError: "error", SevWarning: "warning", SevInfo: "info", SevHint: "hint"}

// The commands below take the name that the program calls itself in messages.

// CheckFiles prints diagnostics for files (directories are scanned recursively) to out and progress
// to errOut. Returns 1 if any error was found and 2 if a path cannot be read.
func CheckFiles(name string, paths []string, out, errOut io.Writer) int {
	// a log.Logger, because the library download logs from several goroutines
	logf := log.New(errOut, name+": ", 0).Printf
	code := 0
	err := Check(paths, logf, func(path string, d Diagnostic) {
		if wd, err := os.Getwd(); err != nil {
		} else if rel, err := filepath.Rel(wd, path); err == nil {
			path = rel
		}
		fmt.Fprintf(out, "%s:%d:%d: %s: %s [%s]\n", path, d.Range.Start.Line+1, d.Range.Start.Character+1,
			SeverityName(d.Severity), d.Message, d.Code)
		if d.Severity == SevError {
			code = 1
		}
	})
	if err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	return code
}

// SeverityName returns the name of a Sev constant as the command line prints it.
func SeverityName(sev int) string { return sevNames[sev] }

// Check reports the diagnostics of files (directories are scanned recursively) with the absolute
// path of their file. Inside a Gradle project the whole project (generated sources included) is
// indexed, whatever subset of it is checked, so that the result for a file does not depend on which
// paths were named. logf may be called from several goroutines, report is not. The error is about
// a path that cannot be read; nothing is reported then.
func Check(paths []string, logf func(format string, args ...any), report func(path string, d Diagnostic)) error {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	root := ""
	if len(paths) > 0 {
		root = deps.FindRoot(paths[0])
		if root == "" {
			if st, err := os.Stat(paths[0]); err == nil && !st.IsDir() {
				root = deps.FindRoot(filepath.Dir(paths[0]))
			}
		}
	}
	if root != "" {
		s.ws.LoadDir(root, 1<<30)
	}
	var files []*analysis.File
	var dirs []string
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if st.IsDir() {
			if root == "" || !within(abs, root) {
				s.ws.LoadDir(abs, 1<<30)
			}
			dirs = append(dirs, abs)
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files = append(files, s.ws.Update(text.New(analysis.PathToURI(abs), 0, string(data)), false))
	}
	if len(dirs) > 0 {
		for _, f := range s.ws.Files() {
			path := analysis.URIToPath(f.URI)
			for _, d := range dirs {
				if within(path, d) {
					files = append(files, f)
					break
				}
			}
		}
	} else if len(paths) == 0 {
		files = s.ws.Files()
	}
	if len(paths) > 0 {
		if root == "" {
			logf("%s is not inside a Gradle project: library-dependent checks (unresolved references, types, null safety) are off", paths[0])
			if sub := gradleProjectsBelow(paths[0], 3); len(sub) > 0 {
				logf("Gradle projects below it: %s (check those directories for full diagnostics)", strings.Join(sub, ", "))
			}
		}
		s.loadLibrariesSync(paths[0], logf)
	}
	for _, f := range files {
		path := analysis.URIToPath(f.URI)
		for _, d := range s.diagnostics(f) {
			report(path, d)
		}
	}
	return nil
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// gradleProjectsBelow lists directories under dir (to the given depth) holding a Gradle settings
// file, skipping build output and dependency folders.
func gradleProjectsBelow(dir string, depth int) []string {
	var out []string
	var walk func(d string, n int)
	walk = func(d string, n int) {
		if n > depth {
			return
		}
		ents, err := os.ReadDir(d)
		if err != nil {
			return
		}
		for _, e := range ents {
			if !e.IsDir() {
				if n > 0 && (e.Name() == "settings.gradle.kts" || e.Name() == "settings.gradle") {
					out = append(out, d)
				}
				continue
			}
			switch name := e.Name(); {
			case strings.HasPrefix(name, "."), name == "build", name == "node_modules":
				continue
			}
			walk(filepath.Join(d, e.Name()), n+1)
		}
	}
	walk(dir, 0)
	sort.Strings(out)
	return out
}

// SyncDeps resolves and downloads the libraries of the Gradle project containing args[0]
// (default: the current directory). Flags: --offline, --force.
func SyncDeps(args []string, out io.Writer) int {
	dir, opt := ".", deps.Options{}
	for _, a := range args {
		switch a {
		case "--offline":
			opt.Offline = true
		case "--force", "-f":
			opt.Force = true
		default:
			dir = a
		}
	}
	root := deps.FindRoot(dir)
	if root == "" {
		fmt.Fprintf(out, "%s: not inside a Gradle project\n", dir)
		return 2
	}
	opt.Log = log.New(out, "", 0).Printf // called from several goroutines
	cp, err := deps.Sync(root, opt)
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	for _, j := range cp.Jars {
		fmt.Fprintln(out, j)
	}
	return 0
}

// FormatFiles formats files in place. The indentation is `--indent N` (spaces) or `--tabs` when
// given, else what the files' .editorconfig says, else 4 spaces (the Kotlin coding conventions).
func FormatFiles(name string, args []string, errOut io.Writer) int {
	code := 0
	forced := ""
	var paths []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--tabs":
			forced = "\t"
		case a == "--indent" || strings.HasPrefix(a, "--indent="):
			v, ok := strings.CutPrefix(a, "--indent=")
			if !ok {
				if i+1 >= len(args) {
					fmt.Fprintln(errOut, name+" fmt: --indent needs a number of spaces")
					return 2
				}
				i++
				v = args[i]
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 16 {
				fmt.Fprintln(errOut, name+" fmt: bad --indent "+v)
				return 2
			}
			forced = strings.Repeat(" ", n)
		default:
			paths = append(paths, a)
		}
	}
	for _, p := range paths {
		unit := forced
		if unit == "" {
			unit = IndentFor(p)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(errOut, err)
			code = 2
			continue
		}
		out := Format(string(data), unit, 0, 1<<30)
		if out != string(data) {
			if err := os.WriteFile(p, []byte(out), 0o644); err != nil {
				fmt.Fprintln(errOut, err)
				code = 2
			}
		}
	}
	return code
}

// IndentFor returns the indentation unit for the file at path (which need not exist): what its
// .editorconfig files say, else 4 spaces.
func IndentFor(path string) string {
	if u, ok := editorConfigIndent(path); ok {
		return u
	}
	return "    "
}
