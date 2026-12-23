package build

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/project"
)

func TestTestTask(t *testing.T) {
	root := t.TempDir()
	put := func(rel, s string) {
		p := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		script, dir, want string
	}{
		{"plugins {\n    id(\"com.android.application\")\n}", "", "testDebugUnitTest"},
		{"plugins {\n    alias(libs.plugins.android.library)\n}", "", "testDebugUnitTest"},
		{"plugins {\n    alias(libs.plugins.androidLibrary)\n}", "", "testDebugUnitTest"},
		{"plugins {\n    kotlin(\"jvm\")\n    application\n}", "", "test"},
		{"plugins {\n    alias(libs.plugins.kotlin.jvm)\n}", "", "test"},
		{"plugins {\n    id(\"org.jetbrains.kotlin.jvm\")\n    alias(libs.plugins.composeMultiplatform)\n}", "", "test"},
		{"plugins {\n    `java-library`\n}", "", "test"},
		{"plugins {\n    kotlin(\"multiplatform\")\n}\nkotlin {\n    jvm()\n}", "", "jvmTest"},
		{"plugins {\n    alias(libs.plugins.kotlinMultiplatform)\n}\nkotlin {\n    jvm(\"desktop\")\n    androidTarget()\n}", "", "desktopTest"},
		{"plugins {\n    kotlin(\"multiplatform\")\n}\nkotlin {\n    jvm {\n    }\n    androidTarget {\n    }\n}", "androidUnitTest", "jvmTest testDebugUnitTest"},
		{"plugins {\n    kotlin(\"multiplatform\")\n}\nkotlin {\n    androidTarget()\n}", "", "testDebugUnitTest"},
		{"plugins {\n    kotlin(\"multiplatform\")\n}\nkotlin {\n    iosArm64()\n}", "", ""},
		{"plugins {\n    id(\"my.convention\")\n}", "", ""},
		{"plugins {\n    kotlin(\"jvm\") version \"2\" apply false\n}", "", ""},
	}
	for i, c := range cases {
		dir := string(rune('a' + i))
		put(dir+"/build.gradle.kts", c.script)
		if c.dir != "" {
			put(dir+"/src/"+c.dir+"/A.kt", "")
		}
		m := project.Module{Path: dir, Dir: dir}
		got, known := TestTask(&project.Project{Root: root}, m)
		var want []string
		for _, w := range strings.Fields(c.want) {
			want = append(want, ":"+dir+":"+w)
		}
		if !slices.Equal(got, want) || known != (c.want != "") {
			t.Errorf("%s\n%v %v, want %v", c.script, got, known, want)
		}
	}
	for dir, want := range map[string]bool{"test": true, "commonTest": true, "androidUnitTest": true, "testDebug": true, "androidTest": false, "main": false} {
		put("x"+dir+"/src/"+dir+"/A.kt", "")
		if HasTests(&project.Project{Root: root}, project.Module{Dir: "x" + dir}) != want {
			t.Errorf("%s: %v", dir, !want)
		}
	}
}

func TestAPKsOfFlavors(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"free/debug", "paid/debug", "free/release"} {
		p := filepath.Join(root, "app/build/outputs/apk", d)
		os.MkdirAll(p, 0o755)
		os.WriteFile(filepath.Join(p, "a.apk"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(p, "output-metadata.json"), []byte(`{"applicationId":"a.b","variantName":"v","elements":[{"outputFile":"a.apk"},{"outputFile":"gone.apk"}]}`), 0o644)
	}
	if got := APKs(&project.Project{Root: root}, project.Module{Path: "app", Dir: "app"}, "debug"); len(got) != 2 || got[0].AppID != "a.b" {
		t.Errorf("%+v", got)
	}
}
