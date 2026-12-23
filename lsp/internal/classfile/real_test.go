package classfile

import (
	"archive/zip"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/deps"
	"testing"
)

func load(t *testing.T, jar, entry string) *Class {
	zr, err := zip.OpenReader(jar)
	if err != nil {
		t.Skip(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == entry {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			c, err := Parse(b)
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
	}
	t.Fatalf("no %s", entry)
	return nil
}
func ts(t *Type) string {
	if t == nil {
		return "<nil>"
	}
	s := t.Class
	if t.IsParam {
		s = fmt.Sprintf("T#%d%s", t.TypeParam, t.ParamName)
	}
	if len(t.Args) > 0 {
		s += "<"
		for _, a := range t.Args {
			if a.Star {
				s += "*,"
			} else {
				s += ts(a.Type) + ","
			}
		}
		s += ">"
	}
	if t.Nullable {
		s += "?"
	}
	if t.Alias != "" {
		s += "(alias " + t.Alias + ")"
	}
	if t.ExtFun {
		s += "[ext]"
	}
	if t.Suspend {
		s += "[suspend]"
	}
	return s
}

// cachedJar returns the newest jar in the kotlin-lsp cache matching the glob (relative to the
// cache dir), or skips the test when it is not cached.
func cachedJar(t *testing.T, pattern string) string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(deps.CacheDir(), filepath.FromSlash(pattern)))
	sort.Strings(m)
	if len(m) == 0 {
		t.Skipf("jar %s not in cache %s", pattern, deps.CacheDir())
	}
	// prefer release versions over pre-releases
	for i := len(m) - 1; i >= 0; i-- {
		l := strings.ToLower(m[i])
		if !strings.Contains(l, "alpha") && !strings.Contains(l, "beta") && !strings.Contains(l, "-rc") {
			return m[i]
		}
	}
	return m[len(m)-1]
}

const (
	m3Glob     = "maven/androidx/compose/material3/material3-android/*/*.classes.jar"
	layoutGlob = "maven/androidx/compose/foundation/foundation-layout-android/*/*.classes.jar"
	stdlibGlob = "maven/org/jetbrains/kotlin/kotlin-stdlib/2.*/kotlin-stdlib-*[0-9].jar"
	androidJar = "android/android-*.jar"
)

func TestReal(t *testing.T) {
	m3 := cachedJar(t, m3Glob)
	for _, e := range []string{"androidx/compose/material3/MaterialTheme.class", "androidx/compose/material3/Shapes.class"} {
		c := load(t, m3, e)
		k, err := DecodeClass(c.Kotlin)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s flags=%d kind=%d comp=%q supers=%d", k.Name, k.Flags, k.Flags.ClassKind(), k.Companion, len(k.Supertypes))
		for _, p := range k.Properties {
			t.Logf("  val %s: %s vis=%d", p.Name, ts(p.Return), p.Flags.Visibility())
		}
		for _, f := range k.Functions {
			t.Logf("  fun %s(%d) : %s", f.Name, len(f.Params), ts(f.Return))
		}
	}
	c := load(t, m3, "androidx/compose/material3/ButtonKt.class")
	p, err := DecodePackage(c.Kotlin)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) == 0 {
		t.Fatal("ButtonKt has no functions")
	}
	a := cachedJar(t, androidJar)
	b := load(t, a, "android/os/Bundle.class")
	t.Logf("Bundle super=%s ifaces=%v methods=%d", b.Super, b.Interfaces, len(b.Methods))
}

func TestBuiltins(t *testing.T) {
	js := cachedJar(t, stdlibGlob)
	zr, err := zip.OpenReader(js)
	if err != nil {
		t.Skip(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "kotlin/kotlin.kotlin_builtins" && f.Name != "kotlin/collections/collections.kotlin_builtins" {
			continue
		}
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		cs, p, err := DecodeBuiltins(b)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d classes, pkg funcs %d", f.Name, len(cs), len(p.Functions))
	}
}
