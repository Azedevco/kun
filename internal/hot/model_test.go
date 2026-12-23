package hot

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/project"
)

const composePlugin = "/c/kotlin-compose-compiler-plugin-embeddable-2.2.10.jar"

func TestPartial(t *testing.T) {
	sep := string(filepath.ListSeparator)
	k := &kotlinTask{
		Args:    []string{"-classpath", "/a.jar" + sep + "/b.jar", "-d", "/out", "-Xplugin=" + composePlugin, "-module-name", "app", "/s/A.kt", "/s/B.kt", "/s/J.java"},
		Sources: []string{"/s/A.kt", "/s/B.kt"},
		Java:    []string{"/s/J.java"},
	}
	want := []string{"-classpath", "/m" + sep + "/a.jar" + sep + "/b.jar", "-Xplugin=" + composePlugin, "-module-name", "app",
		"-Xfriend-paths=/m", "-d", "/new", "/s/B.kt", "/s/J.java"}
	if got := k.partial([]string{"/s/B.kt"}, "/m", "/new"); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	// multiplatform
	k = &kotlinTask{
		Args: []string{"-classpath", "/a.jar", "-Xfriend-paths=/f", "-Xfragments=common,android",
			"-Xfragment-sources=common:/s/A.kt,common:/s/with,comma.kt,android:/s/B.kt", "-Xfragment-refines=android:common", "-Xcommon-sources=/s/A.kt",
			"-d", "/out", "/s/A.kt", "/s/with,comma.kt", "/s/B.kt"},
		Sources: []string{"/s/A.kt", "/s/with,comma.kt", "/s/B.kt"},
	}
	want = []string{"-classpath", "/m" + sep + "/a.jar", "-Xfriend-paths=/f,/m", "-Xfragments=common,android",
		"-Xfragment-sources=common:/s/with,comma.kt", "-Xfragment-refines=android:common", "-d", "/new", "/s/with,comma.kt"}
	if got := k.partial([]string{"/s/with,comma.kt"}, "/m", "/new"); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	of, sees := k.fragments()
	if of["/s/with,comma.kt"] != "common" || of["/s/B.kt"] != "android" || len(of) != 3 {
		t.Errorf("%v", of)
	}
	if !sees["android"]["common"] || !sees["android"]["android"] || sees["common"]["android"] {
		t.Errorf("%v", sees)
	}
}

func TestUnsupported(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*buildModel, *kotlinTask)
		want   string
	}{
		{"plain", func(*buildModel, *kotlinTask) {}, ""},
		{"KSP", func(m *buildModel, k *kotlinTask) { m.Tasks[0].Type = "com.google.devtools.ksp.gradle.KspAATask" }, "KSP"},
		{"KSP in another module", func(m *buildModel, k *kotlinTask) { m.Tasks[0] = modelTask{"/lib", ":lib:ksp", "KspAATask"} }, ""},
		{"kapt", func(m *buildModel, k *kotlinTask) { m.Tasks[0].Type = "KaptGenerateStubsTask" }, "kapt"},
		{"ASM", func(m *buildModel, k *kotlinTask) { m.Tasks[0].Type = "TransformClassesWithAsmTask" }, "rewrites"},
		{"serialization", func(m *buildModel, k *kotlinTask) {
			k.Args = append(k.Args, "-Xplugin=/c/kotlin-serialization-compiler-plugin-embeddable-2.2.10.jar")
		}, ""},
		{"unknown plugin", func(m *buildModel, k *kotlinTask) { k.Args = append(k.Args, "-Xplugin=/c/metro-compiler-1.0.jar") }, "unknown compiler plugin metro-compiler-1.0.jar"},
		{"unknown plugin, new syntax", func(m *buildModel, k *kotlinTask) { k.Args = append(k.Args, "-Xcompiler-plugin=/c/di-1.0.jar=a=b") }, "di-1.0.jar"},
		{"argument file", func(m *buildModel, k *kotlinTask) { k.Args = append(k.Args, "@/x/args") }, "unexpected"},
		{"other directory is dexed", func(m *buildModel, k *kotlinTask) { m.ProjectClasses = []string{"/app/transformed"} }, "rewrites"},
		{"library's directory", func(m *buildModel, k *kotlinTask) { k.Project, m.ProjectClasses = "/lib", nil }, ""},
		{"other Kotlin", func(m *buildModel, k *kotlinTask) { k.Compiler = []string{"/c/kotlin-compiler-9.jar"} }, "another Kotlin version"},
	} {
		first := &kotlinTask{Task: ":lib:compile", Project: "/lib", Compiler: []string{"/c/kotlin-compiler-2.jar"}}
		k := &kotlinTask{Task: ":app:compile", Project: "/app", Destination: "/app/classes", Compiler: first.Compiler, Args: []string{"-Xplugin=" + composePlugin}}
		m := &buildModel{Tasks: []modelTask{{"/app", ":app:x", "DexArchiveBuilderTask"}}, Kotlin: []*kotlinTask{first, k}, ProjectClasses: []string{"/app/classes"}}
		c.change(m, k)
		if got := m.unsupported(k, "/app"); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestModelKey(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GRADLE_USER_HOME", filepath.Join(root, "home"))
	p := &project.Project{Root: root, Modules: []project.Module{{Path: "app", Dir: "app"}}, Included: []string{"build-logic"}}
	put := func(rel, s string) {
		f := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	last := modelKey(p)
	for _, f := range []string{"settings.gradle.kts", "app/build.gradle.kts", "gradle/libs.versions.toml", "build-logic/src/P.kt", "buildSrc/src/Q.kt", "gradle.properties", "home/init.d/x.gradle", "home/gradle.properties"} {
		put(f, "1")
		if k := modelKey(p); k == last {
			t.Errorf("%s does not count", f)
		} else {
			last = k
		}
	}
	put("app/src/main/java/A.kt", "1")
	put("buildSrc/build/x", "1")
	if modelKey(p) != last {
		t.Error("sources and build output count")
	}
}
