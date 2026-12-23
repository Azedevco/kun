package lsp

import (
	"archive/zip"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/deps"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestGeneratedCodeDiagnostics(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"app/build.gradle.kts": `plugins { id("com.android.application") }
android { namespace = "com.example.app"; buildFeatures { viewBinding = true } }`,
		"app/src/main/res/values/strings.xml":   `<resources><string name="app_name">x</string></resources>`,
		"app/src/main/res/layout/main_view.xml": `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android"><TextView android:id="@+id/greeting"/></LinearLayout>`,
		"app/src/main/kotlin/A.kt": `package com.example.app
import com.example.app.databinding.MainViewBinding
class A {
    fun f(b: MainViewBinding) {
        R.string.app_name
        R.string.app_nameQz
        b.greeting
        b.greetingQz
    }
}
`,
		"app/build/generated/ksp/debug/kotlin/com/example/app/Gen.kt": `package com.example.app
class Gen { fun f() { totallyUnknown() } }
`,
	})
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	s.ws.SetLibraryResources(&analysis.LibResources{Complete: true, Names: map[string]map[string]bool{}})
	s.ws.LoadDir(dir, 1<<30)
	var msgs []string
	f := s.ws.Get(analysis.PathToURI(filepath.Join(dir, "app/src/main/kotlin/A.kt")))
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNRESOLVED_REFERENCE" {
			msgs = append(msgs, d.Message)
		}
	}
	if got := strings.Join(msgs, "|"); got != "Unresolved reference 'app_nameQz'.|Unresolved reference 'greetingQz'." {
		t.Errorf("diagnostics: %q", got)
	}
	g := s.ws.Get(analysis.PathToURI(filepath.Join(dir, "app/build/generated/ksp/debug/kotlin/com/example/app/Gen.kt")))
	if g == nil {
		t.Fatal("generated source not indexed")
	}
	if d := s.diagnostics(g); len(d) != 0 {
		t.Errorf("build/generated files must not be diagnosed: %v", d)
	}
}

func TestLibraryResourcesFromAars(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cache)
	dir := filepath.Join(cache, "maven", "com", "acme", "widgets", "1.0")
	os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, "widgets-1.0.aar"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("R.txt")
	io.WriteString(w, "int attr widgetColor 0x7f010000\nint string widget_label 0x7f020000\nint[] styleable Widget { 0x7f010000 }\nint styleable Widget_widgetColor 0\n")
	zw.Close()
	f.Close()
	cp := &deps.Classpath{Libraries: []string{"com.acme:widgets:1.0"}}
	res := libraryResources(cp)
	if !res.Complete || !res.Names["attr"]["widgetColor"] || !res.Names["string"]["widget_label"] || !res.Names["styleable"]["Widget_widgetColor"] {
		t.Errorf("resources: %+v", res)
	}
	// a library that never resolved leaves the model incomplete
	cp.Libraries = append(cp.Libraries, "com.acme:missing:2.0")
	if libraryResources(cp).Complete {
		t.Errorf("missing library must make the resource model incomplete")
	}
}

func TestSerializableDiagnostic(t *testing.T) {
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.libsReady = true
	src := `package p
annotation class Serializable
@Serializable class X(val a: Int)
fun f() {
    X.serializer()
    X.serializerQz()
}
`
	f := s.ws.Update(text.New("file:///work/s.kt", 1, src), true)
	var got []string
	for _, d := range s.diagnostics(f) {
		if d.Code == "UNRESOLVED_REFERENCE" {
			got = append(got, d.Message)
		}
	}
	if len(got) != 1 || got[0] != "Unresolved reference 'serializerQz'." {
		t.Errorf("got %v", got)
	}
}
