package hot

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/dex"
)

// With KUN_ONCE=<project_dex_archive directory>, lists what is computed once there.
func TestOnceReal(t *testing.T) {
	dir := os.Getenv("KUN_ONCE")
	if dir == "" {
		t.Skip("set KUN_ONCE")
	}
	var all []dex.Class
	start := time.Now()
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".dex") {
			b, _ := os.ReadFile(p)
			c, err := dex.Code(b)
			if err != nil {
				t.Error(p, err)
			}
			all = append(all, c...)
		}
		return nil
	})
	read := time.Since(start)
	o := newOnce(all)
	n, plain := 0, 0
	for _, c := range all {
		for _, m := range c.Methods {
			if n++; !composable(m.Desc) {
				plain++
			}
		}
	}
	list := func(name string, m map[string]bool) {
		l := []string{}
		for k := range m {
			if !strings.Contains(k, "<clinit>") {
				l = append(l, k)
			}
		}
		sort.Strings(l)
		t.Logf("%s: %d\n%s", name, len(l), strings.Join(l, "\n"))
	}
	list("inits", o.inits)
	list("objects", o.objects)
	t.Logf("%d classes, %d methods (%d not composable), read in %v, searched in %v", len(all), n, plain, read, time.Since(start)-read)
	_ = slices.Sort[[]string]
}
