package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/text"
)

const appDir = "file:///proj/app/src/main/java/com/example/app/"

// newFileServer is a server whose libraries hold a small Compose-like API (main classpath) and an
// androidx.test API that is only on the test classpaths.
func newFileServer(t *testing.T) *Server {
	t.Helper()
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	s.ws.SetLibraries([]analysis.LibSource{
		{Path: "/stubs/runtime/androidx.compose.runtime.kt", Source: "package androidx.compose.runtime\n" +
			"annotation class Composable\nannotation class Stable\n"},
		{Path: "/stubs/layout/androidx.compose.foundation.layout.kt", Source: "package androidx.compose.foundation.layout\n" +
			"interface RowScope\ninterface ColumnScope\n" +
			"fun Row(modifier: Any? = null, horizontalArrangement: Any? = null, verticalAlignment: Any? = null, content: RowScope.() -> Unit) {}\n" +
			"fun Column(modifier: Any? = null, content: ColumnScope.() -> Unit) {}\n" +
			"object Arrangement { val SpaceBetween: Any = Any() }\n"},
		{Path: "/stubs/ui/androidx.compose.ui.kt", Source: "package androidx.compose.ui\n" +
			"interface Alignment { companion object { val CenterVertically: Any = Any() } }\n"},
		{Path: "/stubs/material3/androidx.compose.material3.kt", Source: "package androidx.compose.material3\n" +
			"fun Card(modifier: Any? = null, colors: Any? = null, content: () -> Unit) {}\n" +
			"fun Icon(imageVector: Any, contentDescription: String?) {}\n" +
			"fun Text(text: String) {}\n" +
			"class Typography { val titleLarge: Any = Any() }\n" +
			"object MaterialTheme { val typography: Typography = Typography() }\n" +
			"object CardDefaults { fun cardColors(): Any = Any() }\n"},
		{Path: "/stubs/icons/androidx.compose.material.icons.kt", Source: "package androidx.compose.material.icons\n" +
			"object Icons { object Filled }\n"},
		{Path: "/stubs/icons/androidx.compose.material.icons.filled.kt", Source: "package androidx.compose.material.icons.filled\n" +
			"import androidx.compose.material.icons.Icons\nval Icons.Filled.Settings: Any get() = Any()\n"},
		{Path: "/stubs/test/androidx.test.services.storage.file.kt", Test: true, Source: "package androidx.test.services.storage.file\n" +
			"class PropertyFile { enum class Column { NAME } }\n"},
	})
	s.ws.Update(text.New(appDir+"MainActivity.kt", 1, "package com.example.app\n\nfun existingFunction() {}\n"), true)
	return s
}

func unresolved(s *Server, f *analysis.File) []string {
	var out []string
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNRESOLVED_REFERENCE" {
			out = append(out, f.Doc.Text[f.Doc.Offset(d.Range.Start):f.Doc.Offset(d.Range.End)])
		}
	}
	return out
}

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// 1A: a library on the test classpaths only is not visible from src/main.
func TestUnresolvedImportTestOnlyLibrary(t *testing.T) {
	s := newFileServer(t)
	src := "package com.example.app.ui\n\nimport androidx.test.services.storage.file.PropertyFile.Column\n\nfun f() {}\n"
	f := s.ws.Update(text.New(appDir+"ui/HomeScreen.kt", 1, src), true)
	got := unresolved(s, f)
	if len(got) != 1 || got[0] != "test" {
		t.Fatalf("want Unresolved reference 'test', got %q", got)
	}
	// the same import in an instrumented test is fine
	f = s.ws.Update(text.New("file:///proj/app/src/androidTest/java/com/example/app/T.kt", 1, src), true)
	if got := unresolved(s, f); len(got) != 0 {
		t.Fatalf("androidTest: want nothing, got %q", got)
	}
}

// 1B: an import of a declaration that does not exist in a known package.
func TestUnresolvedImportMissingWorkspaceSymbol(t *testing.T) {
	s := newFileServer(t)
	src := "package com.example.app.ui\n\nimport com.example.app.existingFunction\nimport com.example.app.nonExistentFunction\n\n" +
		"fun f() { existingFunction(); nonExistentFunction() }\n"
	f := s.ws.Update(text.New(appDir+"ui/HomeScreen.kt", 1, src), true)
	got := unresolved(s, f)
	if len(got) != 1 || got[0] != "nonExistentFunction" {
		t.Fatalf("want one diagnostic on the import, got %q", got)
	}
	ds := s.diagnostics(f)
	for _, d := range ds {
		if d.Code == "UNRESOLVED_REFERENCE" && d.Range.Start.Line != 3 {
			t.Errorf("diagnostic not on the import line: %+v", d)
		}
	}
}

// 2: annotations are resolved like other names, with an import quick fix.
func TestUnresolvedAnnotation(t *testing.T) {
	s := newFileServer(t)
	src := "package com.example.app.ui\n\n@Composable\nfun HomeScreen() {}\n\n@Suppress(\"x\") @Deprecated(\"d\") fun g() {}\n"
	f := s.ws.Update(text.New(appDir+"ui/HomeScreen.kt", 1, src), true)
	got := unresolved(s, f)
	if len(got) != 1 || got[0] != "Composable" {
		t.Fatalf("want Unresolved reference 'Composable', got %q", got)
	}
	var d Diagnostic
	for _, x := range s.diagnostics(f) {
		if x.Code == "UNRESOLVED_REFERENCE" {
			d = x
		}
	}
	p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: d.Range}
	p.Context.Diagnostics = []Diagnostic{d}
	if _, ok := findAction(s.codeAction(p), "Import 'androidx.compose.runtime.Composable'"); !ok {
		t.Errorf("no import quick fix: %+v", s.codeAction(p))
	}
	// imported: nothing
	src = "package com.example.app.ui\n\nimport androidx.compose.runtime.Composable\n\n@Composable\nfun HomeScreen() {}\n"
	f = s.ws.Update(text.New(appDir+"ui/HomeScreen.kt", 1, src), true)
	if got := unresolved(s, f); len(got) != 0 {
		t.Fatalf("want nothing, got %q", got)
	}
}

const homeScreenBody = `@Composable
fun HomeScreen() {
    Card(colors = CardDefaults.cardColors()) {
        Row(horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
            Column {
                Text("Settings")
            }
            Icon(Icons.Filled.Settings, contentDescription = null)
            val s = MaterialTheme.typography
        }
    }
}
`

// 3: calls and qualified receivers that are not imported, also when the file has an unresolved
// import, or no package header at all.
func TestUnresolvedInNewFile(t *testing.T) {
	want := []string{"Composable", "Card", "CardDefaults", "Row", "Arrangement", "Alignment", "Column", "Text", "Icon", "Icons", "MaterialTheme"}
	for name, header := range map[string]string{
		"package":           "package com.example.app.ui\n\n",
		"no package":        "",
		"unresolved import": "package com.example.app.ui\n\nimport com.example.app.nonExistentFunction\n\n",
	} {
		s := newFileServer(t)
		f := s.ws.Update(text.New(appDir+"ui/HomeScreen.kt", 1, header+homeScreenBody), true)
		got := unresolved(s, f)
		for _, w := range want {
			if !has(got, w) {
				t.Errorf("%s: missing Unresolved reference '%s' (got %q)", name, w, got)
			}
		}
	}
	// with the imports: clean
	s := newFileServer(t)
	imports := "package com.example.app.ui\n\nimport androidx.compose.foundation.layout.Arrangement\nimport androidx.compose.foundation.layout.Column\n" +
		"import androidx.compose.foundation.layout.Row\nimport androidx.compose.material.icons.Icons\nimport androidx.compose.material.icons.filled.Settings\n" +
		"import androidx.compose.material3.Card\nimport androidx.compose.material3.CardDefaults\nimport androidx.compose.material3.Icon\n" +
		"import androidx.compose.material3.MaterialTheme\nimport androidx.compose.material3.Text\nimport androidx.compose.runtime.Composable\n" +
		"import androidx.compose.ui.Alignment\n\n"
	f := s.ws.Update(text.New(appDir+"ui/HomeScreen.kt", 1, imports+homeScreenBody), true)
	if got := unresolved(s, f); len(got) != 0 {
		t.Fatalf("imported: want nothing, got %q", got)
	}
}

// 4: a missing or mismatched package header (detailed in defaultpkg_test.go)
func TestPackageDirectoryMismatch(t *testing.T) {
	s := newFileServer(t)
	check := func(uri, src, code, want string) {
		t.Helper()
		f := s.ws.Update(text.New(uri, 1, src), true)
		var got []string
		for _, d := range s.diagnostics(f) {
			if d.Code == "MISSING_PACKAGE" || d.Code == "PACKAGE_DIRECTORY_MISMATCH" {
				if d.Severity != SevWarning || d.Code != code {
					t.Errorf("%s: %+v", uri, d)
				}
				got = append(got, d.Message)
			}
		}
		if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0] != want) {
			t.Errorf("%s: want %q, got %q", uri, want, got)
		}
	}
	check(appDir+"ui/HomeScreen.kt", "fun f() {}\n", "MISSING_PACKAGE", "Missing package declaration: expected 'package com.example.app.ui'")
	check(appDir+"ui/HomeScreen.kt", "package com.foo\n\nfun f() {}\n", "PACKAGE_DIRECTORY_MISMATCH",
		"Package directive 'com.foo' does not match file location 'com.example.app.ui'")
	check(appDir+"ui/HomeScreen.kt", "package com.example.app\n\nfun f() {}\n", "PACKAGE_DIRECTORY_MISMATCH",
		"Package directive 'com.example.app' does not match file location 'com.example.app.ui'")
	check(appDir+"ui/HomeScreen.kt", "package com.example.app.ui\n\nfun f() {}\n", "", "")
	check("file:///proj/app/src/main/kotlin/ui/A.kt", "package com.example.app.ui\n", "", "") // common root package left out
	check("file:///proj/app/src/main/kotlin/A.kt", "package com.example.app\n", "", "")
	check("file:///proj/app/src/main/kotlin/A.kt", "fun f() {}\n", "", "") // the source root itself: default package
	check("file:///proj/shared/src/commonMain/kotlin/com/x/A.kt", "package com.x\n", "", "")
	check("file:///scratch/A.kt", "fun f() {}\n", "", "") // not under a source root
}

// labels, label references and use-site targets are not annotation names
func TestAnnotationLikeNamesNotReported(t *testing.T) {
	s := newFileServer(t)
	src := "package com.example.app.ui\n\nclass Outer {\n    @get:JvmName(\"x\") val v: Int get() = 1\n" +
		"    inner class In { fun o() = this@Outer }\n    fun f(xs: List<Int>) {\n" +
		"        loop@ for (x in xs) { if (x > 0) break@loop }\n        xs.forEach { if (it > 0) return@forEach }\n    }\n}\n"
	f := s.ws.Update(text.New(appDir+"ui/Outer.kt", 1, src), true)
	if got := unresolved(s, f); len(got) != 0 {
		t.Fatalf("want nothing, got %q", got)
	}
}
