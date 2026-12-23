package watch

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// next is the next complete batch; early ones have to announce a part of it.
func next(t *testing.T, ch <-chan Batch) Batch {
	t.Helper()
	var early []string
	for {
		select {
		case b := <-ch:
			if b.Early {
				early = append(early, b.Files...)
				continue
			}
			for _, f := range early {
				if !slices.Contains(b.Files, f) {
					t.Fatalf("%s came early, but not in %v", f, b.Files)
				}
			}
			return b
		case <-time.After(3 * time.Second):
			t.Fatal("no batch")
		}
	}
}

func TestEarly(t *testing.T) {
	root := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
	ch, err := Start(t.Context(), root, Options{Debounce: 2 * time.Second})
	must(t, err)
	f := filepath.Join(root, "src", "A.kt")
	t0 := time.Now()
	must(t, os.WriteFile(f, []byte("1"), 0o644))
	b := <-ch
	if !b.Early || !slices.Equal(b.Files, []string{f}) || time.Since(t0) > time.Second {
		t.Fatalf("%+v after %v", b, time.Since(t0))
	}
	if b := next(t, ch); time.Since(t0) < 2*time.Second || len(b.Files) != 1 {
		t.Fatalf("%+v after %v", b, time.Since(t0))
	}
}

func quiet(t *testing.T, ch <-chan Batch) {
	t.Helper()
	select {
	case b := <-ch:
		t.Fatalf("unexpected batch %v", b.Files)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestSaves(t *testing.T) {
	for _, poll := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "poll"}[poll], func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "app", "src", "main", "java")
			must(t, os.MkdirAll(src, 0o755))
			must(t, os.MkdirAll(filepath.Join(root, "app", "build", "src"), 0o755))
			f := filepath.Join(src, "A.kt")
			w := func(p, s string) { t.Helper(); must(t, os.WriteFile(p, []byte(s), 0o644)) }
			w(f, "1")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ch, err := Start(ctx, root, Options{ForcePoll: poll, Poll: 50 * time.Millisecond, Debounce: 120 * time.Millisecond})
			must(t, err)
			only := func(want string) {
				t.Helper()
				if b := next(t, ch); !slices.Equal(b.Files, []string{want}) || b.First.IsZero() {
					t.Fatalf("got %v, want only %s", b.Files, want)
				}
				quiet(t, ch)
			}

			w(f, "in place")
			only(f)

			// write a temporary file, rename it over the original
			w(f+".tmp", "renamed over")
			must(t, os.Rename(f+".tmp", f))
			only(f)

			// vim: probe with 4913, rename the original away, write a new file
			probe := filepath.Join(src, "4913")
			w(probe, "")
			must(t, os.Remove(probe))
			must(t, os.Rename(f, f+"~"))
			w(f, "vim with a backup")
			must(t, os.Remove(f+"~"))
			w(filepath.Join(src, ".A.kt.swp"), "swap")
			only(f)

			// a burst is one batch
			for i := range 5 {
				w(f, "burst"+string(rune('0'+i))+string(make([]byte, i)))
				time.Sleep(10 * time.Millisecond)
			}
			only(f)

			// directories created later, including files written before we could look
			deep := filepath.Join(src, "com", "x", "build")
			must(t, os.MkdirAll(deep, 0o755))
			g := filepath.Join(deep, "B.kt")
			w(g, "new")
			only(g)
			w(g, "again, longer")
			only(g)

			// a renamed package: old and new paths, and later saves report the new path
			moved := filepath.Join(src, "org")
			must(t, os.Rename(filepath.Join(src, "com"), moved))
			next(t, ch)
			g = filepath.Join(moved, "x", "build", "B.kt")
			w(g, "after the move, longer")
			only(g)

			must(t, os.Remove(f))
			only(f)

			// our own build output must not trigger anything
			w(filepath.Join(root, "app", "build", "src", "G.kt"), "generated")
			w(filepath.Join(root, "README.md"), "docs")
			quiet(t, ch)
		})
	}
}

func TestRelevant(t *testing.T) {
	for p, want := range map[string]bool{
		"app/src/main/java/A.kt":             true,
		"app/src/main/res/values/s.xml":      true,
		"app/src/main/AndroidManifest.xml":   true,
		"build.gradle.kts":                   true,
		"gradle/libs.versions.toml":          true,
		"app/proguard-rules.pro":             true,
		"app/src/main/res/values/4913":       false,
		"app/src/main/java/sedzGmMp5":        false,
		"app/google-services.json":           true,
		"package.json":                       false,
		"app/src/main/java/A.kt~":            false,
		"app/src/main/java/.#A.kt":           false,
		"app/src/main/java/A.kt___jb_tmp___": false,
		"notes.txt":                          false,
		"local.properties":                   true, // scripts read keys from it
	} {
		if got := Relevant("/p", filepath.Join("/p", p)); got != want {
			t.Errorf("%s: %v", p, got)
		}
	}
}
