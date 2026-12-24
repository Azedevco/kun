package analysis

import "testing"

func TestExpectedPackage(t *testing.T) {
	for path, want := range map[string]string{
		"/p/app/src/main/java/com/example/app/ui/HomeScreen.kt": "com.example.app.ui",
		"/p/app/src/main/kotlin/A.kt":                           "",
		"/p/shared/src/commonMain/kotlin/com/x/A.kt":            "com.x",
		"/p/app/src/androidTest/java/com/example/T.kt":          "com.example",
	} {
		if got, ok := ExpectedPackage(path); !ok || got != want {
			t.Errorf("%s: got %q %v, want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"/scratch/A.kt", "/p/java/com/A.kt", "/p/src/main/java/com/my-dir/A.kt"} {
		if got, ok := ExpectedPackage(path); ok {
			t.Errorf("%s: want no source root, got %q", path, got)
		}
	}
}

func TestIsTestSourcePath(t *testing.T) {
	for p, want := range map[string]bool{
		"file:///p/app/src/test/java/A.kt":                 true,
		"file:///p/app/src/androidTest/java/A.kt":          true,
		"file:///p/shared/src/commonTest/kotlin/A.kt":      true,
		"file:///p/shared/src/androidUnitTest/kotlin/A.kt": true,
		"file:///p/app/src/testFixtures/kotlin/A.kt":       true,
		"file:///p/app/src/main/java/com/test/A.kt":        false,
		"file:///p/app/src/debug/java/A.kt":                false,
		"file:///p/shared/src/commonMain/kotlin/A.kt":      false,
	} {
		if got := IsTestSourcePath(p); got != want {
			t.Errorf("%s: got %v", p, got)
		}
	}
}
