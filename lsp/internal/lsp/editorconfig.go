package lsp

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// editorConfigIndent returns the indentation unit .editorconfig files give path (`indent_style`,
// `indent_size`, `tab_width`), searching from the file's directory up to a `root = true` file.
// ok is false when no .editorconfig sets the indentation for the file.
func editorConfigIndent(path string) (unit string, ok bool) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	var configs []string // nearest first
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		ec := filepath.Join(dir, ".editorconfig")
		if _, err := os.Stat(ec); err == nil {
			configs = append(configs, ec)
			if ecIsRoot(ec) {
				break
			}
		}
		if parent := filepath.Dir(dir); parent == dir {
			break
		}
	}
	props := map[string]string{}
	// farthest first, so nearer files (and later sections) override
	for i := len(configs) - 1; i >= 0; i-- {
		ecApply(configs[i], abs, props)
	}
	style, size, tab := props["indent_style"], props["indent_size"], props["tab_width"]
	if style == "tab" {
		return "\t", true
	}
	if size == "tab" {
		size = tab
	}
	if n, err := strconv.Atoi(size); err == nil && n > 0 && n <= 16 {
		return strings.Repeat(" ", n), true
	}
	if style == "space" {
		return "    ", true
	}
	return "", false
}

func ecIsRoot(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") {
			return false
		}
		if k, v, ok := strings.Cut(l, "="); ok && strings.EqualFold(strings.TrimSpace(k), "root") {
			return strings.EqualFold(strings.TrimSpace(v), "true")
		}
	}
	return false
}

// ecApply sets the properties of the sections of the .editorconfig at path that match file.
func ecApply(path, file string, props map[string]string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	rel, err := filepath.Rel(filepath.Dir(path), file)
	if err != nil {
		return
	}
	rel = filepath.ToSlash(rel)
	match := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			match = ecMatch(l[1:len(l)-1], rel)
			continue
		}
		if !match {
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok {
			props[strings.ToLower(strings.TrimSpace(k))] = strings.ToLower(strings.TrimSpace(v))
		}
	}
}

// ecMatch matches an .editorconfig section glob (`*`, `*.kt`, `*.{kt,kts}`, `src/**.kt`)
// against a slash-separated path relative to the .editorconfig's directory.
func ecMatch(glob, rel string) bool {
	for _, g := range ecExpandBraces(glob) {
		if !strings.Contains(g, "/") {
			// no slash: matches the file name in any directory
			if ok, _ := filepath.Match(strings.ReplaceAll(g, "**", "*"), filepath.Base(rel)); ok {
				return true
			}
			continue
		}
		g = strings.TrimPrefix(g, "/")
		if ecMatchPath(g, rel) {
			return true
		}
	}
	return false
}

// ecMatchPath matches a glob where `**` spans directories and `*` does not.
func ecMatchPath(g, s string) bool {
	if i := strings.Index(g, "**"); i >= 0 {
		pre, post := g[:i], g[i+2:]
		if !strings.HasPrefix(s, pre) {
			// the prefix may itself hold wildcards
			for k := 0; k <= len(s); k++ {
				if ok, _ := filepath.Match(pre, s[:k]); ok && ecMatchSuffix(post, s[k:]) {
					return true
				}
			}
			return false
		}
		return ecMatchSuffix(post, s[len(pre):])
	}
	ok, _ := filepath.Match(g, s)
	return ok
}

func ecMatchSuffix(post, s string) bool {
	for k := 0; k <= len(s); k++ {
		if ecMatchPath(post, s[k:]) {
			return true
		}
	}
	return false
}

// ecExpandBraces expands `{a,b}` alternatives (not nested).
func ecExpandBraces(g string) []string {
	i := strings.IndexByte(g, '{')
	j := strings.IndexByte(g, '}')
	if i < 0 || j < i {
		return []string{g}
	}
	var out []string
	for _, alt := range strings.Split(g[i+1:j], ",") {
		out = append(out, ecExpandBraces(g[:i]+strings.TrimSpace(alt)+g[j+1:])...)
	}
	return out
}
