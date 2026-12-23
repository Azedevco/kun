package create

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// testOptions returns valid options for a project in a fresh temporary directory.
func testOptions(t *testing.T, tmpl Template) Options {
	t.Helper()
	o := Defaults("Demo App")
	o.Template = tmpl
	o.Package = "com.example.demoapp"
	o.Dir = filepath.Join(t.TempDir(), "demo")
	o.MinSDK = 26
	o.SDKDir = "/sdk"
	return o
}

// snapshot maps every file below root to its contents.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		m[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func TestDerivedDefaults(t *testing.T) {
	t.Setenv("HOME", "/h")
	for name, want := range map[string]string{
		"My Application":           "com.example.myapplication",
		"":                         "com.example.app",
		"Class":                    "com.example.classapp",
		"__":                       "com.example.app",
		"Sınaq App":                "com.example.sinaqapp",
		"Şəhər Çiçəyi Göl Ölçü Üz": "com.example.seherciceyigololcuuz",
		"2048 Oyun":                "com.example.app2048oyun",
		"a-b.c_d":                  "com.example.abc_d",
		"Привет":                   "com.example.app",
		"İSTANBUL":                 "com.example.istanbul",
		"_x":                       "com.example.x",
	} {
		if got := DerivePackage(name); got != want {
			t.Errorf("DerivePackage(%q) = %q, want %q", name, got, want)
		} else if err := ValidatePackage(got); err != nil {
			t.Errorf("DerivePackage(%q) = %q: %v", name, got, err)
		}
	}
	sdk := t.TempDir()
	t.Setenv("ANDROID_HOME", sdk)
	o := Defaults("My  Cool App 2")
	want := Options{Compose, "My  Cool App 2", "com.example.mycoolapp2", "/h/AndroidStudioProjects/MyCoolApp2", 24, true, sdk}
	if o != want {
		t.Errorf("Defaults = %+v, want %+v", o, want)
	}
}

func TestValidateName(t *testing.T) {
	for _, s := range []string{"My App", "2048", "Sınaq Tətbiqi", "日本", "a-b_c.d", "class"} {
		if err := ValidateName(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "  ", " a", "a ", "a\u00a0", "a/b", `a"b`, "a'b", "a&b", "a<b", "a\nb", "a{b", "a$b", "a\xffb", ".a", "a.", "a:b", "a\\b", "a?b", "a*b", "a|b", "a\u0085b", "a\u200eb"} {
		if ValidateName(s) == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestValidatePackage(t *testing.T) {
	for _, s := range []string{"com.example", "com.example.app2", "com.Class", "com.classes"} {
		if err := ValidatePackage(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for s, want := range map[string]string{
		"":                                "A package name is required",
		"com":                             "at least two segments",
		"com..x":                          "empty segment",
		"com.x.":                          "empty segment",
		"com.1abc":                        "must start with a letter",
		"com._":                           "must start with a letter",
		"com._x":                          "must start with a letter",
		"kotlin.demo":                     "are reserved",
		"java.demo":                       "are reserved",
		"com." + strings.Repeat("a", 300): "too long",
		"com.şəhər":                       "must start with a letter",
		"com.exa-mple":                    "invalid character",
		"com.a b":                         "invalid character",
		"com.example.a/..":                "invalid character",
	} {
		if err := ValidatePackage(s); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", s, err, want)
		}
	}
	// Kotlin hard keywords in any position, plus some Java ones.
	for _, k := range strings.Fields("as break class continue do else false for fun if in interface is null object package return super this throw true try typealias typeof val var when while int new static") {
		for _, p := range []string{k + ".example", "com." + k, "com." + k + ".app"} {
			if err := ValidatePackage(p); err == nil || err.Error() != "'"+k+"' is a reserved word" {
				t.Errorf("%q: %v", p, err)
			}
		}
	}
}

func TestValidateNamesTheField(t *testing.T) {
	err := Options{Template: "x", Name: "", Package: "com.class", Dir: "relative", MinSDK: 20}.Validate()
	var v ValidationError
	if !errors.As(err, &v) {
		t.Fatalf("%T %v", err, err)
	}
	var got []Field
	for _, e := range v {
		got = append(got, e.Field)
		if !strings.HasPrefix(e.Error(), string(e.Field)+": ") {
			t.Errorf("message %q does not name the field", e)
		}
	}
	if want := []Field{FieldTemplate, FieldName, FieldPackage, FieldDir, FieldMinSDK}; !slices.Equal(got, want) {
		t.Errorf("fields %v, want %v", got, want)
	}
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Field != FieldTemplate {
		t.Errorf("errors.As: %v", fe)
	}
	o := testOptions(t, Compose)
	o.MinSDK = MinSDKFloor
	if err := o.Validate(); err != nil {
		t.Error(err)
	}
}

var placeholders = []string{"{{NAME}}", "{{PKG}}", "{{MINSDK}}", "{{#", "{{^", "{{/", "{{"}

func TestEveryTemplate(t *testing.T) {
	jar, err := os.ReadFile("templates/common/gradle/wrapper/gradle-wrapper.jar")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, info := range Templates() {
		for _, shared := range []bool{true, false} {
			name := string(info.ID) + "/shared=" + strconv.FormatBool(shared)
			t.Run(name, func(t *testing.T) {
				o := testOptions(t, info.ID)
				o.SharedUI = shared
				res, err := Create(o)
				if err != nil {
					t.Fatal(err)
				}
				effective := o
				effective.SharedUI = shared && info.ID == KMP
				for _, f := range layout(effective) {
					used[f.src] = true
				}
				got := snapshot(t, res.Dir)
				want := slices.Sorted(slices.Values(res.Files))
				var have []string
				for p, s := range got {
					have = append(have, p)
					if strings.HasSuffix(p, ".jar") {
						continue
					}
					for _, m := range placeholders {
						if strings.Contains(s, m) {
							t.Errorf("%s: leftover %s", p, m)
						}
					}
				}
				slices.Sort(have)
				if !slices.Equal(have, want) {
					t.Errorf("files %v, Result %v", have, want)
				}
				if !bytes.Equal([]byte(got["gradle/wrapper/gradle-wrapper.jar"]), jar) || len(jar) < 1000 {
					t.Error("wrapper jar differs")
				}
				fi, err := os.Stat(filepath.Join(res.Dir, "gradlew"))
				if err != nil || fi.Mode().Perm() != 0o755 {
					t.Errorf("gradlew: %v %v", fi.Mode(), err)
				}
				if s := got["local.properties"]; s != "## Generated by kun. Do not commit this file.\nsdk.dir=/sdk\n" {
					t.Errorf("local.properties: %q", s)
				}
				if s := got["gradlew.bat"]; strings.Count(s, "\r\n") != strings.Count(s, "\n") || !strings.Contains(s, "gradle-wrapper.jar") {
					t.Error("gradlew.bat")
				}
				if !strings.Contains(got["settings.gradle.kts"], `rootProject.name = "Demo App"`) {
					t.Error("project name")
				}

				module := "app"
				if info.ID == KMP {
					module = "androidApp"
					_, app := got["shared/src/commonMain/kotlin/com/example/demoapp/App.kt"]
					if app != shared {
						t.Errorf("App.kt present: %v", app)
					}
					if strings.Contains(got["desktopApp/build.gradle.kts"], "compose") != shared {
						t.Error("compose blocks")
					}
				} else {
					_, main := got["app/src/main/java/com/example/demoapp/MainActivity.kt"]
					if main != (info.ID != None) {
						t.Errorf("MainActivity.kt present: %v", main)
					}
					_, xml := got["app/src/main/res/layout/activity_main.xml"]
					if xml != (info.ID == Views) {
						t.Errorf("layout present: %v", xml)
					}
				}
				gradle := got[module+"/build.gradle.kts"]
				if !strings.Contains(gradle, `namespace = "com.example.demoapp"`) || !strings.Contains(gradle, "minSdk = 26") {
					t.Error("build script not substituted:\n" + gradle)
				}
			})
		}
	}
	// No template file is left out of all projects.
	err = fs.WalkDir(templates, "templates", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !used[strings.TrimPrefix(p, "templates/")] {
			t.Errorf("unused template %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCondBlocks(t *testing.T) {
	const s = "a\n{{#X}}\nb\n{{/X}}\n  {{^X}}\r\nc\n{{/X}}\nd\n"
	if got := condBlocks(s, "X", true); got != "a\nb\nd\n" {
		t.Errorf("on: %q", got)
	}
	if got := condBlocks(s, "X", false); got != "a\nc\nd\n" {
		t.Errorf("off: %q", got)
	}
}

func TestNonASCIINameAndHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	o := Defaults("Sınaq Tətbiqi 2")
	o.Dir = "~/layihə qovluğu/Sınaq/"
	o.SDKDir = `C:\Sdk`
	res, err := Create(o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Dir != filepath.Join(home, "layihə qovluğu", "Sınaq") {
		t.Errorf("dir %q", res.Dir)
	}
	got := snapshot(t, res.Dir)
	if !strings.Contains(got["app/src/main/AndroidManifest.xml"], `android:label="Sınaq Tətbiqi 2"`) {
		t.Error("label")
	}
	if !strings.Contains(got["app/src/main/java/com/example/sinaqtetbiqi2/MainActivity.kt"], "package com.example.sinaqtetbiqi2\n") {
		t.Error("package")
	}
	if !strings.HasSuffix(got["local.properties"], "sdk.dir=C:\\\\Sdk\n") {
		t.Errorf("escaping: %q", got["local.properties"])
	}
}

func TestExistingPathIsNeverTouched(t *testing.T) {
	base := t.TempDir()
	full := filepath.Join(base, "full")
	plain := filepath.Join(base, "file")
	link := filepath.Join(base, "dangling")
	const (
		notEmpty = "This folder already exists and is not empty"
		notDir   = "This path already exists and is not a folder"
	)
	for _, err := range []error{
		os.Mkdir(full, 0o755),
		os.WriteFile(filepath.Join(full, "keep"), []byte("mine"), 0o644),
		os.WriteFile(plain, []byte("mine"), 0o644),
		os.Symlink(filepath.Join(base, "nowhere"), link),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	before := entries(t, base)
	for dir, want := range map[string]string{full: notEmpty, full + "/": notEmpty, plain: notDir, plain + "/": notDir, link: notDir, base: notEmpty, "/": notEmpty} {
		o := testOptions(t, Compose)
		o.Dir = dir
		_, err := Create(o)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != FieldDir || fe.Msg != want {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if got := entries(t, base); !slices.Equal(got, before) {
		t.Errorf("changed: %v", got)
	}
	if got := snapshot(t, full); len(got) != 1 || got["keep"] != "mine" {
		t.Errorf("changed: %v", got)
	}
}

// An empty directory is filled in place: a shell that stands in it keeps standing in it.
func TestEmptyDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "empty")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(dir)
	o := testOptions(t, KMP)
	o.Dir = dir
	defer func() { writeFile = os.WriteFile }()
	writeFile = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	if _, err := Create(o); err == nil || len(entries(t, dir)) != 0 {
		t.Errorf("%v, left behind: %v", err, entries(t, dir))
	}
	writeFile = os.WriteFile
	res, err := Create(o)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(dir); !os.SameFile(before, after) || after.Mode() != before.Mode() {
		t.Error("the directory was replaced")
	}
	want := slices.Sorted(slices.Values(res.Files))
	if got := slices.Sorted(maps.Keys(snapshot(t, dir))); !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	if got := entries(t, base); !slices.Equal(got, []string{"empty"}) {
		t.Errorf("left behind: %v", got)
	}
}

func TestNoSDK(t *testing.T) {
	o := testOptions(t, Compose)
	o.SDKDir = ""
	res, err := Create(o)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Files, "local.properties") || slices.Contains(entries(t, res.Dir), "local.properties") {
		t.Error("local.properties without an SDK")
	}
}

func TestFailureLeavesNothing(t *testing.T) {
	check := func(t *testing.T, base string, o Options) {
		t.Helper()
		if _, err := Create(o); err == nil {
			t.Fatal("no error")
		}
		if got := entries(t, base); len(got) != 0 {
			t.Errorf("left behind: %v", got)
		}
	}
	// Fail at each written file in turn, with parent directories that have to be created.
	n := len(layout(testOptions(t, KMP))) + 1 // and local.properties
	defer func() { writeFile = os.WriteFile }()
	for fail := range n {
		count := 0
		writeFile = func(p string, b []byte, m os.FileMode) error {
			if count == fail {
				return errors.New("disk full")
			}
			count++
			return os.WriteFile(p, b, m)
		}
		base := t.TempDir()
		o := testOptions(t, KMP)
		o.Dir = filepath.Join(base, "a", "b", "demo")
		check(t, base, o)
	}
	writeFile = os.WriteFile

	// A real failure of the system: a file name that is too long.
	base := t.TempDir()
	o := testOptions(t, Compose)
	o.Dir = filepath.Join(base, "demo")
	writeFile = func(p string, b []byte, m os.FileMode) error {
		return os.WriteFile(p+strings.Repeat("a", 300), b, m)
	}
	check(t, base, o)
	writeFile = os.WriteFile

	// A parent that is a file.
	plain := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(plain, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	o = testOptions(t, Compose)
	o.Dir = plain + "/sub/demo"
	if _, err := Create(o); err == nil {
		t.Error("no error")
	}
}

func TestParseTemplate(t *testing.T) {
	for s, want := range map[string]Template{"KMP": KMP, "empty activity": Compose, "views": Views, "No Activity": None} {
		if got, ok := ParseTemplate(s); !ok || got != want {
			t.Errorf("%q: %q %v", s, got, ok)
		}
	}
	if _, ok := ParseTemplate("flutter"); ok {
		t.Error("flutter")
	}
}
