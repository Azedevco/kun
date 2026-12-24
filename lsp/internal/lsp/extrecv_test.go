package lsp

import (
	"io"
	"log"
	"testing"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/text"
)

func extRecvServer() *Server {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	s.ws.SetLibraries([]analysis.LibSource{
		{Path: "/stubs/icons/androidx.compose.material.icons.kt", Source: "package androidx.compose.material.icons\n" +
			"object Icons {\n    object Filled\n    object Outlined\n    object AutoMirrored {\n        object Filled\n        object Outlined\n    }\n}\n"},
		{Path: "/stubs/vector/androidx.compose.ui.graphics.vector.kt", Source: "package androidx.compose.ui.graphics.vector\nclass ImageVector\n"},
		{Path: "/stubs/icons/androidx.compose.material.icons.filled.kt", Source: "package androidx.compose.material.icons.filled\n" +
			"import androidx.compose.material.icons.Icons\nimport androidx.compose.ui.graphics.vector.ImageVector\n" +
			"val Icons.Filled.KeyboardArrowRight: ImageVector get() = ImageVector()\n" +
			"val Icons.Filled.Home: ImageVector get() = ImageVector()\n" +
			"fun Icons.Filled.tinted(alpha: Float): ImageVector = ImageVector()\n"},
		{Path: "/stubs/icons/androidx.compose.material.icons.automirrored.filled.kt", Source: "package androidx.compose.material.icons.automirrored.filled\n" +
			"import androidx.compose.material.icons.Icons\nimport androidx.compose.ui.graphics.vector.ImageVector\n" +
			"val Icons.AutoMirrored.Filled.KeyboardArrowRight: ImageVector get() = ImageVector()\n" +
			"fun Icons.AutoMirrored.Filled.tinted(alpha: Float): ImageVector = ImageVector()\n"},
	})
	return s
}

func extRecvDiags(s *Server, src string) (*analysis.File, []Diagnostic) {
	f := s.ws.Update(text.New("file:///proj/app/src/main/java/com/example/app/Icons.kt", 1, src), true)
	var ds []Diagnostic
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNRESOLVED_REFERENCE" {
			ds = append(ds, d)
		}
	}
	return f, ds
}

const iconsHeader = "package com.example.app\n\nimport androidx.compose.material.icons.Icons\n"

func TestExtensionReceiverMismatch(t *testing.T) {
	for name, tc := range map[string]struct{ src, want, fix string }{
		"property": {iconsHeader + "import androidx.compose.material.icons.filled.KeyboardArrowRight\n\n" +
			"val icon = Icons.AutoMirrored.Filled.KeyboardArrowRight\n",
			"KeyboardArrowRight", "androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight"},
		"function": {iconsHeader + "import androidx.compose.material.icons.filled.tinted\n\n" +
			"val icon = Icons.AutoMirrored.Filled.tinted(0.5f)\n",
			"tinted", "androidx.compose.material.icons.automirrored.filled.tinted"},
		"no alternative": {iconsHeader + "import androidx.compose.material.icons.filled.Home\n\n" +
			"val icon = Icons.Outlined.Home\n", "Home", ""},
	} {
		s := extRecvServer()
		f, ds := extRecvDiags(s, tc.src)
		if len(ds) != 1 || f.Doc.Text[f.Doc.Offset(ds[0].Range.Start):f.Doc.Offset(ds[0].Range.End)] != tc.want {
			t.Errorf("%s: want one diagnostic on %s, got %+v", name, tc.want, ds)
			continue
		}
		if ds[0].Range.Start.Line != 5 {
			t.Errorf("%s: diagnostic on line %d", name, ds[0].Range.Start.Line)
		}
		p := CodeActionParams{TextDocument: TextDocumentIdentifier{URI: f.URI}, Range: ds[0].Range}
		p.Context.Diagnostics = ds
		acts := s.codeAction(p)
		if tc.fix == "" {
			for _, a := range acts {
				if a.Title != "" && a.Kind == "quickfix" && len(a.Title) > 7 && a.Title[:7] == "Replace" {
					t.Errorf("%s: unexpected %q", name, a.Title)
				}
			}
			continue
		}
		a, ok := findAction(acts, "Replace import with '"+tc.fix+"'")
		if !ok {
			t.Errorf("%s: no replace quick fix: %+v", name, acts)
			continue
		}
		got := applyEdits(t, f, a)
		if _, ds := extRecvDiags(s, got); len(ds) != 0 {
			t.Errorf("%s: still unresolved after the fix:\n%s\n%+v", name, got, ds)
		}
	}
}

func TestExtensionReceiverMatches(t *testing.T) {
	for name, src := range map[string]string{
		"property": iconsHeader + "import androidx.compose.material.icons.filled.KeyboardArrowRight\n\nval icon = Icons.Filled.KeyboardArrowRight\n",
		"function": iconsHeader + "import androidx.compose.material.icons.filled.tinted\n\nval icon = Icons.Filled.tinted(0.5f)\n",
		"automirrored": iconsHeader + "import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight\n\n" +
			"val icon = Icons.AutoMirrored.Filled.KeyboardArrowRight\n",
		"both imported": iconsHeader + "import androidx.compose.material.icons.filled.KeyboardArrowRight\n" +
			"import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight as AutoArrow\n\n" +
			"val a = Icons.Filled.KeyboardArrowRight\nval b = Icons.AutoMirrored.Filled.AutoArrow\n",
		"star": iconsHeader + "import androidx.compose.material.icons.automirrored.filled.*\n\nval icon = Icons.AutoMirrored.Filled.KeyboardArrowRight\n",
	} {
		if _, ds := extRecvDiags(extRecvServer(), src); len(ds) != 0 {
			t.Errorf("%s: want nothing, got %+v", name, ds)
		}
	}
}

// an extension of a class applies to its subclasses, also when they share the simple name
func TestExtensionReceiverSubclassSameName(t *testing.T) {
	s := extRecvServer()
	s.ws.Update(text.New("file:///proj/app/src/main/java/com/example/a/A.kt", 1,
		"package com.example.a\nopen class Node\nval Node.label: String get() = \"\"\nfun Node.visit() {}\n"), true)
	s.ws.Update(text.New("file:///proj/app/src/main/java/com/example/b/B.kt", 1,
		"package com.example.b\nclass Node : com.example.a.Node()\nclass Other { class Node }\n"), true)
	src := "package com.example.app\n\nimport com.example.a.label\nimport com.example.a.visit\n\n" +
		"fun f(n: com.example.b.Node, o: com.example.b.Other.Node) {\n    n.label\n    n.visit()\n    o.label\n    o.visit()\n}\n"
	f, ds := extRecvDiags(s, src)
	var got []string
	for _, d := range ds {
		got = append(got, f.Doc.Text[f.Doc.Offset(d.Range.Start):f.Doc.Offset(d.Range.End)]+"@"+string(rune('0'+d.Range.Start.Line)))
	}
	if len(got) != 2 || got[0] != "label@8" || got[1] != "visit@9" {
		t.Fatalf("want label and visit on o only, got %q", got)
	}
}
