package project

import (
	"os"
	"path/filepath"
	"testing"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for p, s := range files {
		p = filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const app = "plugins { id(\"com.android.application\") }\nandroid {\n  namespace = \"com.x\"\n  defaultConfig {\n    applicationId = \"com.x.app\"\n    minSdk = 26\n  }\n}\n"

func TestLoad(t *testing.T) {
	root := tree(t, map[string]string{
		"settings.gradle.kts":          "rootProject.name = \"Demo\"\n// include(\":ghost\")\nincludeBuild(\"build-logic\")\ninclude(\n    \":shared\",\n    \":app:phone\",\n)\ninclude(\":tv\")\nproject(\":tv\").projectDir = file(\"apps/tv\")\n",
		"build.gradle.kts":             "plugins { \n id(\"com.android.application\") version \"9\" apply false\n}",
		"shared/build.gradle.kts":      "plugins { id(\"org.jetbrains.kotlin.multiplatform\") }",
		"app/phone/build.gradle.kts":   app,
		"apps/tv/build.gradle":         "apply plugin: 'com.android.application'\nandroid { \n defaultConfig {\n applicationId 'com.x.tv'\n minSdkVersion 23 } }",
		"app/phone/src/main/java/A.kt": "",
	})
	got, err := FindRoot(filepath.Join(root, "app/phone/src/main/java/A.kt"))
	if err != nil || got != root {
		t.Fatal(got, err)
	}
	p, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Demo" || len(p.Modules) != 3 || len(p.Apps) != 2 || len(p.Included) != 1 {
		t.Fatalf("%+v", p)
	}
	phone, tv := p.Apps[0], p.Apps[1]
	if phone != (Module{"app:phone", "app/phone", "com.x.app"}) || phone.Task("installDebug") != ":app:phone:installDebug" || p.MinSDK(phone) != 26 {
		t.Errorf("%+v", phone)
	}
	if tv != (Module{"tv", "apps/tv", "com.x.tv"}) || p.MinSDK(tv) != 23 {
		t.Errorf("%+v", tv)
	}
	if _, ok, err := p.Select(""); ok || err != nil {
		t.Error("two apps must be a question")
	}
	for _, n := range []string{":app:phone", "app/phone", "phone"} {
		if m, ok, err := p.Select(n); !ok || err != nil || m != phone {
			t.Errorf("Select(%q) = %v %v %v", n, m, ok, err)
		}
	}
	if _, _, err := p.Select("nope"); err == nil {
		t.Error("unknown module accepted")
	}
	if m, ok := p.Containing(filepath.Join(root, "app/phone/src")); !ok || m != phone {
		t.Error("Containing", m, ok)
	}
	if p.Contributes(tv, phone) || !p.Contributes(p.Modules[0], phone) {
		t.Error("Contributes")
	}
}

func TestSingleModule(t *testing.T) {
	p, err := Load(tree(t, map[string]string{"build.gradle.kts": app}))
	if err != nil || len(p.Apps) != 1 || p.Apps[0].Task("installDebug") != "installDebug" || p.Apps[0].Dir != "." {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := FindRoot(t.TempDir()); err == nil {
		t.Error("a directory without Gradle files is not a project")
	}
}

func TestVersionLess(t *testing.T) {
	if !versionLess("9.0.0", "36.0.0") || versionLess("36.0.0", "35.0.1") {
		t.Error("build-tools order")
	}
}
