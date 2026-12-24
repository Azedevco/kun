package deps

import "testing"

func TestTestOnlyDependencies(t *testing.T) {
	root := t.TempDir()
	write(t, root, "settings.gradle.kts", `include(":app")`)
	write(t, root, "app/build.gradle.kts", `
dependencies {
    implementation("androidx.compose.runtime:runtime:1.7.0")
    testImplementation("junit:junit:4.13.2")
    androidTestImplementation("androidx.test.services:storage:1.5.0")
    androidTestImplementation("androidx.compose.runtime:runtime:1.7.0")
    debugImplementation("androidx.compose.ui:ui-tooling:1.7.0")
    testImplementation("com.google.truth:truth:1.4.0")
    implementation("com.google.truth:truth:1.4.0")
}
`)
	p := LoadProject(root)
	want := map[string]bool{"junit:junit:4.13.2": true, "androidx.test.services:storage:1.5.0": true}
	if len(p.TestDeps) != len(want) {
		t.Fatalf("TestDeps = %v", p.TestDeps)
	}
	for k := range want {
		if !p.TestDeps[k] {
			t.Errorf("%s not marked test-only: %v", k, p.TestDeps)
		}
	}
	if len(p.Deps) != 5 {
		t.Errorf("Deps = %v", p.Deps)
	}
	for _, c := range []string{"testImplementation", "androidTestImplementation", "debugTestApi", "kaptTest", "testFixturesApi"} {
		if !isTestConfig(c) {
			t.Errorf("%s: want test configuration", c)
		}
	}
	for _, c := range []string{"implementation", "api", "debugImplementation", "compileOnly", "kapt"} {
		if isTestConfig(c) {
			t.Errorf("%s: not a test configuration", c)
		}
	}
}
