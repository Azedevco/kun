package kdoc

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const ktSrc = `package demo.ui

/**
 * A button.
 *
 * @param onClick called on click
 */
class Button(val onClick: () -> Unit) {
    /** The label. */
    val label: String = ""

    /** Clicks it. */
    fun click() {}

    /** Click with count. */
    fun click(times: Int) {}

    /** Inner doc. */
    class Inner {
        /** Deep. */
        fun deep() {}
    }

    /** Companion doc. */
    companion object {
        /** Creates one. */
        fun create(): Button = TODO()
    }

    /** private */
    private fun hidden() {}
}

/** Pads it. */
fun Modifier.padding(all: Dp): Modifier = this

/** Pads horizontally and vertically. */
fun Modifier.padding(horizontal: Dp, vertical: Dp): Modifier = this

/** Pads a PaddingValues. */
fun Modifier.padding(values: PaddingValues): Modifier = this

/** Colors. */
enum class Color {
    /** Red one. */
    RED,
    GREEN
}

/** Alias doc. */
typealias Handler = (Int) -> Unit

fun undocumented() {}
`

func TestExtractKotlin(t *testing.T) {
	ix := ExtractKotlinSource(ktSrc)
	cases := []struct {
		kind   byte
		path   []string
		name   string
		params []string
		want   string
	}{
		{KClass, nil, "Button", nil, "A button.\n\n@param onClick called on click"},
		{KProperty, []string{"Button"}, "label", nil, "The label."},
		{KFunction, []string{"Button"}, "click", nil, "Clicks it."},
		{KFunction, []string{"Button"}, "click", []string{"Int"}, "Click with count."},
		{KFunction, []string{"Button"}, "click", []string{"kotlin.Int"}, "Click with count."},
		{KClass, []string{"Button"}, "Inner", nil, "Inner doc."},
		{KFunction, []string{"Button", "Inner"}, "deep", nil, "Deep."},
		{KFunction, []string{"Button", "Companion"}, "create", nil, "Creates one."},
		{KFunction, nil, "padding", []string{"Dp"}, "Pads it."},
		{KFunction, nil, "padding", []string{"Dp", "Dp"}, "Pads horizontally and vertically."},
		{KFunction, nil, "padding", []string{"PaddingValues?"}, "Pads a PaddingValues."},
		{KFunction, nil, "padding", []string{"Foo"}, "Pads it."}, // falls back to the first overload
		{KProperty, []string{"Color"}, "RED", nil, "Red one."},
		{KClass, nil, "Handler", nil, "Alias doc."},
		{KFunction, nil, "undocumented", nil, ""},
		{KFunction, []string{"Button"}, "hidden", nil, ""},
	}
	for _, c := range cases {
		if got := ix.Lookup(c.kind, "demo.ui", c.path, c.name, c.params); got != c.want {
			t.Errorf("%c %v.%s%v: got %q, want %q", c.kind, c.path, c.name, c.params, got, c.want)
		}
	}
	if ix.Lookup(KClass, "other", nil, "Button", nil) != "" {
		t.Error("package must match")
	}
}

const javaSrc = `package com.example.util;

import java.util.List;

/**
 * Utility class.
 * <p>Does {@code things}.
 */
public final class Strings<T extends Comparable<T>> {
    /** The empty string. */
    public static final String EMPTY = "";

    private int plain = {1, 2}.length;

    /** Creates it. */
    public Strings() { }

    /**
     * Joins items.
     * @param items the items
     */
    public static String join(List<String> items, char sep) {
        if (items == null) { return ""; }
        /** not a declaration doc */
        return "x";
    }

    /** Joins varargs. */
    public static String join(@NonNull String... parts);

    /** Count of chars. */
    public int count(final int[] values, Map<String, List<Integer>> m) { return 0; }

    /** Nested type. */
    public enum Mode {
        /** Fast mode. */
        FAST,
        SLOW(2),
        /** Auto mode. */
        AUTO { int x() { return 1; } };

        Mode() {}
        Mode(int n) {}
        /** Mode name. */
        public String label() { return ""; }
    }

    /** An annotation. */
    public @interface Marker {
        /** Value doc. */
        int value() default 1;
    }
}
`

func TestExtractJava(t *testing.T) {
	ix := ExtractJavaSource(javaSrc)
	p := "com.example.util"
	cases := []struct {
		kind   byte
		path   []string
		name   string
		params []string
		want   string
	}{
		{KClass, nil, "Strings", nil, "Utility class.\n<p>Does {@code things}."},
		{KProperty, []string{"Strings"}, "EMPTY", nil, "The empty string."},
		{KFunction, []string{"Strings"}, "join", []string{"List", "char"}, "Joins items.\n@param items the items"},
		{KFunction, []string{"Strings"}, "join", []string{"String[]"}, "Joins varargs."},
		{KFunction, []string{"Strings"}, "count", []string{"int[]", "Map"}, "Count of chars."},
		{KClass, []string{"Strings"}, "Mode", nil, "Nested type."},
		{KProperty, []string{"Strings", "Mode"}, "FAST", nil, "Fast mode."},
		{KProperty, []string{"Strings", "Mode"}, "AUTO", nil, "Auto mode."},
		{KFunction, []string{"Strings", "Mode"}, "label", nil, "Mode name."},
		{KClass, []string{"Strings"}, "Marker", nil, "An annotation."},
		{KFunction, []string{"Strings", "Marker"}, "value", nil, "Value doc."},
	}
	for _, c := range cases {
		if got := ix.Lookup(c.kind, p, c.path, c.name, c.params); got != c.want {
			t.Errorf("%c %v.%s%v: got %q, want %q", c.kind, c.path, c.name, c.params, got, c.want)
		}
	}
	// constructors are not indexed as functions
	if got := ix.Lookup(KFunction, p, []string{"Strings"}, "Strings", nil); got != "" {
		t.Errorf("constructor indexed: %q", got)
	}
	if got := ix.Lookup(KProperty, p, []string{"Strings"}, "plain", nil); got != "" {
		t.Errorf("undocumented field: %q", got)
	}
}

func TestNormType(t *testing.T) {
	for in, want := range map[string]string{
		"String": "String", "String?": "String", "kotlin.collections.List<String>": "List", "@Composable () -> Unit": "Function",
		"(() -> Unit)?": "Function", "Modifier.() -> Unit": "Function", "int": "Int", "int[]": "IntArray", "String...": "Array",
		"Array<out T>": "Array", "Map<String, List<Int>>": "Map", "Object": "Any", "java.lang.String": "String",
	} {
		if got := NormType(in); got != want {
			t.Errorf("NormType(%q) = %q, want %q", in, got, want)
		}
	}
}

func writeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	f.Close()
}

func TestStoreBuildsAndCaches(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "lib-1.0-sources.jar")
	writeZip(t, src, map[string]string{"demo/ui/Button.kt": ktSrc, "com/example/util/Strings.java": javaSrc, "README.md": "x"})
	fetches := 0
	s := &Store{Dir: filepath.Join(dir, "kdoc"), Sources: func(jar string) (string, error) { fetches++; return src, nil }}
	jar := filepath.Join(dir, "lib-1.0.jar")
	ix := s.Index(jar, 10*time.Second)
	if ix == nil {
		t.Fatal("no index")
	}
	if got := ix.Lookup(KClass, "demo.ui", nil, "Button", nil); got == "" {
		t.Error("kotlin doc missing")
	}
	if got := ix.Lookup(KProperty, "com.example.util", []string{"Strings"}, "EMPTY", nil); got == "" {
		t.Error("java doc missing")
	}
	// a second store reads the cache without touching the sources
	s2 := &Store{Dir: s.Dir, Sources: func(string) (string, error) { t.Error("refetched"); return "", nil }}
	if s2.Index(jar, 10*time.Second) == nil {
		t.Fatal("cached index not loaded")
	}
	// missing sources are remembered
	s3 := &Store{Dir: s.Dir, Sources: func(string) (string, error) { fetches++; return "", nil }}
	other := filepath.Join(dir, "none-1.0.jar")
	if s3.Index(other, 10*time.Second) != nil {
		t.Error("expected no index")
	}
	before := fetches
	s4 := &Store{Dir: s.Dir, Sources: func(string) (string, error) { fetches++; return "", nil }}
	s4.Index(other, 10*time.Second)
	if fetches != before {
		t.Error("negative result not cached")
	}
}
