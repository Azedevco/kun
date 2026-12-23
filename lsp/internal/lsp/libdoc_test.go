package lsp

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/KotlineLSP/internal/deps"
)

// TestHoverLibraryKDoc hovers library symbols and expects KDoc from the -sources.jar
// artifacts. It needs a Gradle project with a populated dependency cache (default: the oxu
// sample, override with KOTLIN_LSP_DOC_PROJECT) and network access for the sources.
func TestHoverLibraryKDoc(t *testing.T) {
	root := os.Getenv("KOTLIN_LSP_DOC_PROJECT")
	if root == "" {
		root = "/home/user/prestgg1/oxu"
	}
	if _, err := os.Stat(root); err != nil {
		t.Skip("project not available:", root)
	}
	if cp, ok := deps.Cached(root); !ok || cp == nil {
		t.Skip("dependency cache not populated for", root)
	}
	if cache := filepath.Join(deps.CacheDir(), "kdoc"); !dirExists(cache) {
		// first run: the sources must be downloaded
		cl := http.Client{Timeout: 5 * time.Second}
		resp, err := cl.Head(deps.GoogleMaven)
		if err != nil {
			t.Skip("network unavailable:", err)
		}
		resp.Body.Close()
	}
	src := `package demo

import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun Demo() {
    Text("hi", modifier = Modifier.padding(8.dp), color = MaterialTheme.colorScheme.primary)
}
`
	uri := "file://" + root + "/app/src/main/java/demo/Demo.kt"
	c := startServer(t)
	var init map[string]any
	c.request("initialize", map[string]any{"rootUri": "file://" + root, "capabilities": map[string]any{
		"window": map[string]any{"workDoneProgress": false}}}, &init)
	c.notify("initialized", map[string]any{})
	c.notify("textDocument/didOpen", DidOpenParams{TextDocument: TextDocumentItem{URI: uri, LanguageID: "kotlin", Version: 1, Text: src}})
	td := TextDocumentIdentifier{URI: uri}

	hover := func(needle string, delta int, want string) string {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		var last string
		for {
			var h *Hover
			c.request("textDocument/hover", TextDocumentPositionParams{td, pos(src, needle, delta)}, &h)
			if h != nil {
				last = h.Contents.Value
				if strings.Contains(last, want) {
					return last
				}
			}
			if time.Now().After(deadline) {
				if !strings.Contains(last, "library") {
					t.Skip("libraries did not load (no network or cache?):", last)
				}
				t.Fatalf("hover %q: no %q in %q", needle, want, last)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	// Libraries load asynchronously; wait for the first signature, then expect docs.
	hover("Text(\"hi\"", 1, "High level element that displays text")
	hover("MaterialTheme.colorScheme", 3, "Contains functions to access the current theme")
	got := hover("padding(8.dp)", 2, "additional space")
	t.Logf("%s", got)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
