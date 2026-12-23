package lsp

import (
	"strings"
	"testing"
)

// KMP: expect/actual navigation, hover marks, and java.* imports in commonMain of a module that
// also targets iOS.
func TestKMPExpectActual(t *testing.T) {
	c := startServer(t)
	c.request("initialize", map[string]any{"rootUri": nil, "capabilities": map[string]any{}}, nil)
	c.notify("initialized", map[string]any{})
	build := "plugins { kotlin(\"multiplatform\") }\nkotlin { androidTarget(); iosArm64(); iosX64() }\n"
	common := "package a\n\nimport java.io.File\n\nexpect fun platform(): String\n\nfun use() = platform()\n"
	android := "package a\n\nimport java.io.File\n\nactual fun platform(): String = File(\"x\").name\n"
	ios := "package a\n\nactual fun platform(): String = \"ios\"\n"
	files := map[string]string{
		"file:///kmp/shared/build.gradle.kts":                     build,
		"file:///kmp/shared/src/commonMain/kotlin/a/Platform.kt":  common,
		"file:///kmp/shared/src/androidMain/kotlin/a/Platform.kt": android,
		"file:///kmp/shared/src/iosMain/kotlin/a/Platform.kt":     ios,
	}
	for _, uri := range []string{"file:///kmp/shared/build.gradle.kts", "file:///kmp/shared/src/androidMain/kotlin/a/Platform.kt",
		"file:///kmp/shared/src/iosMain/kotlin/a/Platform.kt", "file:///kmp/shared/src/commonMain/kotlin/a/Platform.kt"} {
		c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: files[uri]}})
	}
	commonURI := "file:///kmp/shared/src/commonMain/kotlin/a/Platform.kt"
	td := TextDocumentIdentifier{URI: commonURI}

	// the call in commonMain goes to the expect declaration only
	var locs []Location
	c.request("textDocument/definition", TextDocumentPositionParams{td, pos(common, "= platform()", 3)}, &locs)
	if len(locs) != 1 || locs[0].URI != commonURI {
		t.Errorf("definition of the call: %+v", locs)
	}
	// from the expect declaration to the actuals, and back
	c.request("textDocument/definition", TextDocumentPositionParams{td, pos(common, "fun platform", 5)}, &locs)
	if len(locs) != 2 {
		t.Errorf("expect -> actuals: %+v", locs)
	}
	c.request("textDocument/implementation", TextDocumentPositionParams{td, pos(common, "= platform()", 3)}, &locs)
	if len(locs) != 2 {
		t.Errorf("implementation of expect: %+v", locs)
	}
	iosTD := TextDocumentIdentifier{URI: "file:///kmp/shared/src/iosMain/kotlin/a/Platform.kt"}
	c.request("textDocument/definition", TextDocumentPositionParams{iosTD, pos(ios, "fun platform", 5)}, &locs)
	if len(locs) != 1 || locs[0].URI != commonURI {
		t.Errorf("actual -> expect: %+v", locs)
	}
	var h Hover
	c.request("textDocument/hover", TextDocumentPositionParams{td, pos(common, "= platform()", 3)}, &h)
	if !strings.Contains(h.Contents.Value, "`expect` · actual: androidMain, iosMain") || !strings.Contains(h.Contents.Value, "source set `commonMain`") {
		t.Errorf("hover: %q", h.Contents.Value)
	}

	// java.io in commonMain (compiled for iOS too) cannot resolve; in androidMain it can
	var found bool
	for _, d := range c.diags[commonURI] {
		if d.Code == "UNRESOLVED_REFERENCE" && d.Message == "Unresolved reference 'java'." {
			found = true
		}
	}
	if !found {
		t.Errorf("commonMain diagnostics: %+v", c.diags[commonURI])
	}
	for _, d := range c.diags["file:///kmp/shared/src/androidMain/kotlin/a/Platform.kt"] {
		if d.Severity == SevError {
			t.Errorf("androidMain: %+v", d)
		}
	}
}
