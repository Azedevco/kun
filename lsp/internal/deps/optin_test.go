package deps

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindOptIns(t *testing.T) {
	root := t.TempDir()
	write(t, root, "settings.gradle.kts", `rootProject.name = "x"`)
	write(t, root, "app/build.gradle.kts", `
kotlin {
    compilerOptions {
        freeCompilerArgs.addAll("-opt-in=androidx.compose.material3.ExperimentalMaterial3Api,kotlin.time.ExperimentalTime", "-Xcontext-receivers")
    }
    sourceSets.all { languageSettings.optIn("kotlinx.coroutines.FlowPreview") }
}
// -opt-in=commented.Out
`)
	write(t, root, "build-logic/convention/src/main/kotlin/K.kt", `
import org.gradle.kotlin.dsl.assign
fun f() { freeCompilerArgs.add("-opt-in=kotlinx.coroutines.ExperimentalCoroutinesApi") ; "-opt-in=kotlin.RequiresOptIn" }
`)
	write(t, root, "app/src/main/kotlin/Other.kt", `val s = "-opt-in=not.A.BuildFile"`)
	got := FindOptIns(root)
	want := []string{"androidx.compose.material3.ExperimentalMaterial3Api", "kotlin.RequiresOptIn", "kotlin.time.ExperimentalTime",
		"kotlinx.coroutines.ExperimentalCoroutinesApi", "kotlinx.coroutines.FlowPreview"}
	if got.All || !reflect.DeepEqual(got.Markers, want) {
		t.Fatalf("got %+v, want %v", got, want)
	}
	if !got.Has("kotlinx.coroutines.FlowPreview") || got.Has("a.B") {
		t.Errorf("Has misbehaves")
	}
}

func TestFindOptInsUnsure(t *testing.T) {
	root := t.TempDir()
	write(t, root, "build.gradle.kts", `val m = "x.Y"
tasks.withType<KotlinCompile> { compilerOptions.freeCompilerArgs.add("-opt-in=$m") }`)
	if !FindOptIns(root).All {
		t.Errorf("computed opt-in must make everything opted in")
	}
	root = t.TempDir()
	write(t, root, "app/build.gradle", `android { }`)
	if o := FindOptIns(root); o.All || len(o.Markers) != 0 {
		t.Errorf("plain build: %+v", o)
	}
}
