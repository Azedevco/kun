package helper

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/project"
)

// TestLiteralRules runs java/Rules.java with the newest Kotlin compiler in Gradle's cache,
// with KUN_ALL_KOTLIN=1 with every one.
func TestLiteralRules(t *testing.T) {
	home := os.Getenv("GRADLE_USER_HOME")
	if home == "" {
		u, _ := os.UserHomeDir()
		home = filepath.Join(u, ".gradle")
	}
	jar := func(module, version string) string {
		l, _ := filepath.Glob(filepath.Join(home, "caches/modules-2/files-2.1", module, version, "*/*.jar"))
		for _, f := range l {
			if !strings.HasSuffix(f, "-sources.jar") {
				return f
			}
		}
		return ""
	}
	dirs, _ := filepath.Glob(filepath.Join(home, "caches/modules-2/files-2.1/org.jetbrains.kotlin/kotlin-compiler-embeddable/*"))
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	javac := filepath.Join(filepath.Dir(project.FindJava()), "javac")
	if _, err := os.Stat(javac); err != nil {
		t.Skip("no JDK")
	}
	ran := false
	for _, d := range dirs {
		v := filepath.Base(d)
		stdlib := jar("org.jetbrains.kotlin/kotlin-stdlib", v)
		cp := []string{jar("org.jetbrains.kotlin/kotlin-compiler-embeddable", v), stdlib, jar("org.jetbrains.kotlin/kotlin-script-runtime", v),
			jar("org.jetbrains.kotlinx/kotlinx-coroutines-core-jvm", "*"), jar("org.jetbrains.intellij.deps/trove4j", "*"), jar("org.jetbrains.kotlin/kotlin-reflect", "*"), jar("org.jetbrains/annotations", "*")}
		if cp[0] == "" || stdlib == "" || cp[2] == "" || cp[3] == "" {
			continue
		}
		if ran && os.Getenv("KUN_ALL_KOTLIN") == "" {
			break
		}
		ran = true
		t.Run(v, func(t *testing.T) {
			out := t.TempDir()
			path := strings.Join(cp, string(filepath.ListSeparator))
			if b, err := exec.Command(javac, "-proc:none", "-nowarn", "-cp", path, "-d", out, "java/Literals.java", "java/Rules.java").CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, b)
			}
			b, err := exec.Command(project.FindJava(), "-Xss4m", "-cp", out+string(filepath.ListSeparator)+path, "Rules", stdlib, out).CombinedOutput()
			if err != nil || !strings.Contains(string(b), "RULES OK") {
				t.Errorf("%v\n%s", err, b)
			}
		})
	}
	if !ran {
		t.Skip("no Kotlin compiler in Gradle's cache")
	}
}
