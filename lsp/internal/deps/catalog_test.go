package deps

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func catalogFrom(t *testing.T, toml string) *catalog {
	t.Helper()
	p := filepath.Join(t.TempDir(), "libs.versions.toml")
	if err := os.WriteFile(p, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	c := loadCatalog(p)
	if c == nil {
		t.Fatal("catalog not loaded")
	}
	return c
}

func TestVersionCatalog(t *testing.T) {
	c := catalogFrom(t, `
# comment
[versions]
kotlin = "2.3.0"  # trailing comment
compose-bom = "2025.10.00"
agp = { strictly = "8.5.0" }
room = '2.6.1'

[libraries]
core-ktx = { module = "androidx.core:core-ktx", version.ref = "room" }
compose-bom = { group = "androidx.compose", name = "compose-bom", version.ref = "compose-bom" }
material3 = { group = "androidx.compose.material3", name = "material3" }
okhttp = "com.squareup.okhttp3:okhttp:4.12.0"
lifecycle_runtime = { module = "androidx.lifecycle:lifecycle-runtime-ktx", version = "2.8.0" }
rich = { module = "a:rich", version = { ref = "kotlin" } }
strict = { module = "a:strict", version = { strictly = "[1.0,2.0)", prefer = "1.5" } }
"quoted.key" = { module = "q:q", version = "1" }

[bundles]
compose = ["material3", "core-ktx"]
multi = [
  "okhttp",   # first
  # "commented-out",
  "lifecycle_runtime"
]

[plugins]
kotlin-android = { id = "org.jetbrains.kotlin.android", version.ref = "kotlin" }
agp = { id = "com.android.application", version = "8.5.0" }
short = "my.plugin:1.2"
`)
	wantLibs := map[string]Coord{
		"core.ktx":          {"androidx.core", "core-ktx", "2.6.1"},
		"compose.bom":       {"androidx.compose", "compose-bom", "2025.10.00"},
		"material3":         {"androidx.compose.material3", "material3", ""},
		"okhttp":            {"com.squareup.okhttp3", "okhttp", "4.12.0"},
		"lifecycle.runtime": {"androidx.lifecycle", "lifecycle-runtime-ktx", "2.8.0"},
		"rich":              {"a", "rich", "2.3.0"},
		"strict":            {"a", "strict", "[1.0,2.0)"},
		"quoted.key":        {"q", "q", "1"},
	}
	for k, want := range wantLibs {
		if got, ok := c.libs[k]; !ok || got != want {
			t.Errorf("lib %s = %+v (%v), want %+v", k, got, ok, want)
		}
	}
	if len(c.libs) != len(wantLibs) {
		t.Errorf("libs: %v", c.libs)
	}
	if got := c.bundles["compose"]; !reflect.DeepEqual(got, []string{"material3", "core.ktx"}) {
		t.Errorf("bundle compose = %v", got)
	}
	if got := c.bundles["multi"]; !reflect.DeepEqual(got, []string{"okhttp", "lifecycle.runtime"}) {
		t.Errorf("bundle multi = %v", got)
	}
	wantPlugins := map[string]Coord{
		"kotlin.android": {Group: "org.jetbrains.kotlin.android", Version: "2.3.0"},
		"agp":            {Group: "com.android.application", Version: "8.5.0"},
		"short":          {Group: "my.plugin", Version: "1.2"},
	}
	if !reflect.DeepEqual(c.plugins, wantPlugins) {
		t.Errorf("plugins = %+v", c.plugins)
	}
}

// A '[' or ']' inside a quoted string (version ranges) must not swallow the lines after it.
func TestVersionCatalogRangeDoesNotSwallowFollowingEntries(t *testing.T) {
	c := catalogFrom(t, `
[versions]
ranged = { strictly = "[1.0,2.0)" }
after = "3.0"

[libraries]
a = { module = "g:a", version = { strictly = "[1.0,2.0)" } }
b = { module = "g:b", version.ref = "after" }
`)
	if got := c.libs["b"]; got != (Coord{"g", "b", "3.0"}) {
		t.Errorf("b = %+v", got)
	}
	if got := c.libs["a"]; got.Version != "[1.0,2.0)" {
		t.Errorf("a = %+v", got)
	}
}

func TestVersionCatalogMissing(t *testing.T) {
	if loadCatalog(filepath.Join(t.TempDir(), "nope.toml")) != nil {
		t.Error("expected nil")
	}
}

func TestConventionDeps(t *testing.T) {
	c := catalogFrom(t, `
[libraries]
room-runtime = { group = "androidx.room", name = "room-runtime", version = "2.8.3" }
room-compiler = { group = "androidx.room", name = "room-compiler", version = "2.8.3" }
compose-bom = { group = "androidx.compose", name = "compose-bom", version = "2025.10.00" }
ui-tooling = { group = "androidx.compose.ui", name = "ui-tooling" }
ui-tooling-preview = { group = "androidx.compose.ui", name = "ui-tooling-preview" }
`)
	src := `
dependencies {
    val bom = libs.findLibrary("compose-bom").get()
    "implementation"(platform(bom))
    "implementation"(libs.findLibrary("ui.tooling.preview").get())
    "debugImplementation"(libs.findLibrary("ui-tooling").get())
    "ksp"(libs.findLibrary("room.compiler").get())
    add("api", libs.findLibrary("room.runtime").get())
    "testImplementation"("junit:junit:4.13.2")
}`
	got := map[string]bool{}
	for _, d := range conventionDeps(src, c) {
		k := d.coord.Key()
		if d.platform {
			k = "platform:" + k
		}
		got[k] = true
	}
	want := []string{
		"platform:androidx.compose:compose-bom",
		"androidx.compose.ui:ui-tooling-preview",
		"androidx.compose.ui:ui-tooling",
		"androidx.room:room-runtime",
		"junit:junit",
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing %s in %v", w, got)
		}
	}
	if got["androidx.room:room-compiler"] || len(got) != len(want) {
		t.Errorf("unexpected deps: %v", got)
	}
}
