package dex_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Azedevco/kun/internal/dex"
	"github.com/Azedevco/kun/internal/dex/dextest"
)

func TestClasses(t *testing.T) {
	b := dextest.Build(map[string]string{"Lcom/x/A;": "1", "Lcom/x/A$$ExternalSyntheticLambda0;": "2"})
	got, err := dex.Classes(b)
	if err != nil || !slices.Equal(got, []string{"Lcom/x/A$$ExternalSyntheticLambda0;", "Lcom/x/A;"}) {
		t.Fatal(got, err)
	}
	for i := range b { // must never panic
		_, _ = dex.Classes(b[:i])
		_, _ = dex.Code(b[:i])
	}
	if _, err := dex.Classes([]byte("PK\x03\x04")); err == nil {
		t.Error("a zip is not a dex")
	}
}

// With KUN_DEX_DIR pointing at real build outputs, reads every dex in there.
func TestRealFiles(t *testing.T) {
	dir := os.Getenv("KUN_DEX_DIR")
	if dir == "" {
		t.Skip("set KUN_DEX_DIR")
	}
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && filepath.Ext(p) == ".dex" {
			b, _ := os.ReadFile(p)
			c, err := dex.Classes(b)
			if err != nil || len(c) == 0 {
				t.Errorf("%s: %v %v", p, c, err)
			}
			full, err := dex.Code(b)
			if err != nil || len(full) != len(c) {
				t.Errorf("%s: %d classes, %v", p, len(full), err)
			}
			for i := 0; i < len(b); i += 1 + len(b)/200 { // must never panic
				_, _ = dex.Code(b[:i])
			}
			t.Log(filepath.Base(p), len(c))
		}
		return nil
	})
}
