package source

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseFrame(t *testing.T) {
	for s, want := range map[string]Frame{
		"\tat com.x.MainActivity.onCreate(MainActivity.kt:12)":            {"com.x.MainActivity", "MainActivity.kt", 12},
		"at com.x.AKt$App$1$2.invoke(A.kt:3) [x]":                         {"com.x.AKt$App$1$2", "A.kt", 3},
		"at app//com.x.FooTest.adds two numbers(FooTest.kt:9)":            {"com.x.FooTest", "FooTest.kt", 9},
		"at java.base/java.util.ArrayList.get(ArrayList.java:427)":        {"java.util.ArrayList", "ArrayList.java", 427},
		"E AndroidRuntime: \tat com.x.Main.<init>(Main.java:1) ~[a.jar:]": {"com.x.Main", "Main.java", 1},
	} {
		if got, ok := ParseFrame(s); !ok || got != want {
			t.Errorf("%q: %+v %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "at com.x.A.b(Native Method)", "at com.x.A.b(Unknown Source:3)", "look at this (a.kt:3)", "Caused by: x"} {
		if f, ok := ParseFrame(s); ok {
			t.Errorf("%q: %+v", s, f)
		}
	}
}

func TestFind(t *testing.T) {
	root := t.TempDir()
	put := func(rel, text string) string {
		p := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := put("app/src/main/java/A.kt", "// c\n@file:Suppress(\"x\")\n\npackage com.x.ui\n")
	b := put("lib/src/A.kt", "package com.y\n")
	put("app/build/generated/A.kt", "package com.gen\n")
	x := &Index{Root: root}
	for class, want := range map[string]string{"com.x.ui.AKt": a, "com.y.AKt$b$1": b, "com.gen.AKt": "", "org.lib.A": ""} {
		if got, ok := x.Find(Frame{class, "A.kt", 1}); got != want || ok != (want != "") {
			t.Errorf("%s: %q %v", class, got, ok)
		}
	}
}
