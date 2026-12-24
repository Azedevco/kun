package lsp

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/text"
)

func posOf(src, needle string, delta int) Position {
	i := strings.Index(src, needle) + delta
	line := strings.Count(src[:i], "\n")
	col := i - strings.LastIndex(src[:i], "\n") - 1
	return Position{Line: line, Character: col}
}

// files without a package header are all in the default package and see each other
func TestDefinitionDefaultPackage(t *testing.T) {
	for _, libs := range []bool{false, true} {
		s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
		s.libsReady = libs
		root := "file:///proj/app/src/main/java/com/example/app/"
		home := "import androidx.compose.runtime.Composable\n\n@Composable\nfun HomeScreen(title: String) {}\n\nclass Repo { fun load() = 1 }\nval appName = \"x\"\n"
		s.ws.Update(text.New(root+"ui/HomeScreen.kt", 1, home), false)
		main := "class MainActivity {\n    fun onCreate() {\n        HomeScreen(appName)\n        Repo().load()\n    }\n}\n"
		s.ws.Update(text.New(root+"MainActivity.kt", 1, main), true)
		td := TextDocumentIdentifier{URI: root + "MainActivity.kt"}
		for _, c := range []struct{ at, want string }{{"HomeScreen(", "fun HomeScreen"}, {"appName)", "val appName"}, {"Repo()", "class Repo"}, {"load()", "fun load"}} {
			locs := s.definition(TextDocumentPositionParams{td, posOf(main, c.at, 1)})
			if len(locs) != 1 || locs[0].URI != root+"ui/HomeScreen.kt" || locs[0].Range.Start != posOf(home, c.want, strings.LastIndex(c.want, " ")+1) {
				t.Errorf("libs=%v %s: got %+v", libs, c.at, locs)
			}
		}
		if h := s.hover(TextDocumentPositionParams{td, posOf(main, "HomeScreen(", 1)}); h == nil || !strings.Contains(h.Contents.Value, "HomeScreen") {
			t.Errorf("libs=%v hover: %+v", libs, h)
		}
	}
}

// the same across files read from disk by the workspace scan, as a client sees it
func TestDefinitionDefaultPackageOnDisk(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "app", "src", "main", "java", "com", "example", "app")
	os.MkdirAll(filepath.Join(src, "ui"), 0o755)
	os.WriteFile(filepath.Join(dir, "settings.gradle.kts"), []byte("include(\":app\")\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "app", "build.gradle.kts"), []byte("plugins { id(\"com.android.application\") }\n"), 0o644)
	home := "import androidx.compose.runtime.Composable\n\n@Composable\nfun HomeScreen(title: String) {}\n"
	os.WriteFile(filepath.Join(src, "ui", "HomeScreen.kt"), []byte(home), 0o644)
	mainSrc := "class MainActivity {\n    fun onCreate() {\n        HomeScreen(\"x\")\n    }\n}\n"
	mainURI := analysis.PathToURI(filepath.Join(src, "MainActivity.kt"))
	os.WriteFile(analysis.URIToPath(mainURI), []byte(mainSrc), 0o644)

	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": analysis.PathToURI(dir), "initializationOptions": map[string]any{"dependencies": false}}, &init)
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: mainURI, LanguageID: "kotlin", Version: 1, Text: mainSrc}})
	var locs []Location
	c.request("textDocument/definition", TextDocumentPositionParams{TextDocumentIdentifier{mainURI}, posOf(mainSrc, "HomeScreen", 1)}, &locs)
	if len(locs) != 1 || !strings.HasSuffix(locs[0].URI, "/ui/HomeScreen.kt") || locs[0].Range.Start.Line != 3 {
		t.Fatalf("got %+v", locs)
	}
}

func packageAction(t *testing.T, s *Server, uri, src, title string) string {
	t.Helper()
	f := s.ws.Update(text.New(uri, 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "MISSING_PACKAGE" || d.Code == "PACKAGE_DIRECTORY_MISMATCH" {
			ds = append(ds, d)
		}
	}
	if len(ds) != 1 {
		t.Fatalf("want one package diagnostic, got %+v", ds)
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: uri}, Range: ds[0].Range}
	p.Context.Diagnostics = ds
	a, ok := findAction(s.codeAction(p), title)
	if !ok {
		t.Fatalf("no %q action: %+v", title, s.codeAction(p))
	}
	got := applyEdits(t, f, a)
	f = s.ws.Update(text.New(uri, 2, got), true)
	for _, d := range s.diagnostics(f) {
		if d.Code == "MISSING_PACKAGE" || d.Code == "PACKAGE_DIRECTORY_MISMATCH" || d.Code == "SYNTAX" {
			t.Errorf("after the fix: %+v\n%s", d, got)
		}
	}
	return got
}

func TestPackageQuickFixes(t *testing.T) {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	uri := "file:///proj/app/src/main/java/com/example/app/MainActivity.kt"
	for _, c := range []struct{ src, title, want string }{
		{"import android.os.Bundle\n\nclass MainActivity\n", "Add 'package com.example.app'",
			"package com.example.app\n\nimport android.os.Bundle\n\nclass MainActivity\n"},
		{"// header comment\nclass MainActivity\n", "Add 'package com.example.app'",
			"package com.example.app\n\n// header comment\nclass MainActivity\n"},
		{"@file:Suppress(\"unused\")\n@file:JvmName(\"Main\")\n\nclass MainActivity\n", "Add 'package com.example.app'",
			"@file:Suppress(\"unused\")\n@file:JvmName(\"Main\")\n\npackage com.example.app\n\nclass MainActivity\n"},
		{"package com.foo\n\nclass MainActivity\n", "Change package to 'com.example.app'",
			"package com.example.app\n\nclass MainActivity\n"},
	} {
		if got := packageAction(t, s, uri, c.src, c.title); got != c.want {
			t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
		}
	}
}

// a default-package declaration cannot be imported: `import x.HomeScreen` is not it
func TestDefaultPackageNotImportable(t *testing.T) {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.ws.Update(text.New("file:///proj/a/Ext.kt", 1, "fun String.shout() = this\n"), false)
	f := s.ws.Update(text.New("file:///proj/b/Use.kt", 1, "package b\n\nimport x.shout\n\nfun f() = \"a\".shout()\n"), true)
	r := s.ws.NewResolver()
	for _, t2 := range r.Lookup(f, 0, "shout") {
		t.Errorf("default-package extension seen from package b: %+v", t2.Decl.Name)
	}
	h := s.hover(TextDocumentPositionParams{TextDocumentIdentifier{"file:///proj/a/Ext.kt"}, Position{Line: 0, Character: 12}})
	if h == nil || !strings.Contains(h.Contents.Value, "Default package") {
		t.Errorf("hover: %+v", h)
	}
}
