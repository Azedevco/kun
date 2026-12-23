package analysis

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

// cachedLib loads the newest cached stub directories whose artifact name is one of names
// (e.g. "foundation-layout-android") into a fresh workspace; the test is skipped when the
// kotlin-lsp library cache is not present.
func cachedLib(t *testing.T, names ...string) *Workspace {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	root := filepath.Join(home, ".cache", "kotlin-lsp", "stubs")
	ents, err := os.ReadDir(root)
	if err != nil {
		t.Skip("library cache not available")
	}
	var srcs []LibSource
	for _, n := range names {
		re := regexp.MustCompile(`^` + regexp.QuoteMeta(n) + `-\d[^-]*(-[^-]*)?-[0-9a-f]{12}$`)
		var dirs []string
		for _, e := range ents {
			if re.MatchString(e.Name()) {
				dirs = append(dirs, e.Name())
			}
		}
		if len(dirs) == 0 {
			t.Skip("library " + n + " not cached")
		}
		sort.Strings(dirs)
		dir := filepath.Join(root, dirs[len(dirs)-1])
		files, _ := filepath.Glob(filepath.Join(dir, "*.kt"))
		for _, fn := range files {
			data, err := os.ReadFile(fn)
			if err != nil {
				continue
			}
			srcs = append(srcs, LibSource{Path: fn, Source: string(data)})
		}
	}
	w := New()
	w.SetLibraries(srcs)
	return w
}

// loadSrc adds a source file to the workspace and returns it.
func loadSrc(w *Workspace, name, src string) *File {
	return w.Update(text.New("file:///"+name, 1, src), true)
}
