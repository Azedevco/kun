package classfile

import (
	"archive/zip"
	"io"
	"testing"
)

func decodeCls(t *testing.T, jar, entry string) *KClass {
	t.Helper()
	c := load(t, jar, entry)
	if c.Kotlin == nil {
		t.Fatalf("%s has no Kotlin metadata", entry)
	}
	k, err := DecodeClass(c.Kotlin)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func propNamed(k *KClass, name string) *Property {
	for i := range k.Properties {
		if k.Properties[i].Name == name {
			return &k.Properties[i]
		}
	}
	return nil
}

func TestDecodeMaterialTheme(t *testing.T) {
	jar := cachedJar(t, m3Glob)
	k := decodeCls(t, jar, "androidx/compose/material3/MaterialTheme.class")
	if k.Name != "androidx/compose/material3/MaterialTheme" {
		t.Errorf("name = %q", k.Name)
	}
	if k.Flags.ClassKind() != CKObject {
		t.Errorf("kind = %d, want object", k.Flags.ClassKind())
	}
	want := map[string]string{
		"colorScheme": "androidx/compose/material3/ColorScheme",
		"typography":  "androidx/compose/material3/Typography",
		"shapes":      "androidx/compose/material3/Shapes",
	}
	for name, typ := range want {
		p := propNamed(k, name)
		if p == nil {
			t.Errorf("missing property %s", name)
			continue
		}
		if p.Return == nil || p.Return.Class != typ || p.Return.Nullable {
			t.Errorf("%s: type %s, want %s", name, ts(p.Return), typ)
		}
		if p.Flags.Visibility() != VisPublic {
			t.Errorf("%s: visibility %d", name, p.Flags.Visibility())
		}
	}
}

func TestDecodeShapes(t *testing.T) {
	jar := cachedJar(t, m3Glob)
	k := decodeCls(t, jar, "androidx/compose/material3/Shapes.class")
	if k.Flags.ClassKind() != CKClass {
		t.Errorf("kind = %d", k.Flags.ClassKind())
	}
	for _, n := range []string{"extraSmall", "small", "medium", "large", "extraLarge"} {
		p := propNamed(k, n)
		if p == nil {
			t.Errorf("missing %s", n)
			continue
		}
		if p.Return == nil || p.Return.Class != "androidx/compose/foundation/shape/CornerBasedShape" {
			t.Errorf("%s: %s", n, ts(p.Return))
		}
	}
	if len(k.Constructors) == 0 {
		t.Error("no constructors")
	}
}

func TestDecodeRowScope(t *testing.T) {
	jar := cachedJar(t, layoutGlob)
	k := decodeCls(t, jar, "androidx/compose/foundation/layout/RowScope.class")
	if k.Flags.ClassKind() != CKInterface {
		t.Errorf("kind = %d, want interface", k.Flags.ClassKind())
	}
	found := map[string]bool{}
	for _, f := range k.Functions {
		if f.Receiver != nil && f.Receiver.Class == "androidx/compose/ui/Modifier" {
			found[f.Name] = true
		}
	}
	if !found["weight"] {
		t.Errorf("RowScope.weight with Modifier receiver not found: %v", found)
	}
	for _, f := range k.Functions {
		if f.Name == "weight" {
			if len(f.Params) < 1 || f.Params[0].Name != "weight" || f.Params[0].Type.Class != "kotlin/Float" {
				t.Errorf("weight params: %+v", f.Params)
			}
			if f.Return == nil || f.Return.Class != "androidx/compose/ui/Modifier" {
				t.Errorf("weight return %s", ts(f.Return))
			}
		}
	}
}

func TestDecodeBuiltinsStringList(t *testing.T) {
	jar := cachedJar(t, stdlibGlob)
	zr, err := zip.OpenReader(jar)
	if err != nil {
		t.Skip(err)
	}
	defer zr.Close()
	classes := map[string]*KClass{}
	for _, f := range zr.File {
		if f.Name != "kotlin/kotlin.kotlin_builtins" && f.Name != "kotlin/collections/collections.kotlin_builtins" {
			continue
		}
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		cs, _, err := DecodeBuiltins(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cs {
			classes[c.Name] = c
		}
	}
	s := classes["kotlin/String"]
	if s == nil {
		t.Fatal("kotlin/String missing")
	}
	hasFun := func(k *KClass, n string) bool {
		for _, f := range k.Functions {
			if f.Name == n {
				return true
			}
		}
		return false
	}
	for _, n := range []string{"plus", "compareTo", "get"} {
		if !hasFun(s, n) {
			t.Errorf("String.%s missing", n)
		}
	}
	if p := propNamed(s, "length"); p == nil || p.Return.Class != "kotlin/Int" {
		t.Errorf("String.length: %+v", p)
	}
	l := classes["kotlin/collections/List"]
	if l == nil {
		t.Fatal("kotlin/collections/List missing")
	}
	if l.Flags.ClassKind() != CKInterface || len(l.TypeParams) != 1 || l.TypeParams[0].Name != "E" || l.TypeParams[0].Variance != 1 {
		t.Errorf("List: kind=%d tps=%+v", l.Flags.ClassKind(), l.TypeParams)
	}
	if len(l.Supertypes) == 0 || l.Supertypes[0].Class != "kotlin/collections/Collection" {
		t.Errorf("List supers: %v", l.Supertypes)
	}
	for _, n := range []string{"get", "indexOf", "subList", "listIterator"} {
		if !hasFun(l, n) {
			t.Errorf("List.%s missing", n)
		}
	}
}
