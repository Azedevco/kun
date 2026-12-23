package deps

import (
	"path/filepath"
	"testing"
)

func TestCoordOfJar(t *testing.T) {
	t.Setenv("KOTLIN_LSP_CACHE", "/c")
	jar := filepath.Join("/c", "maven", "androidx", "compose", "material3", "material3-android", "1.4.0", "material3-android-1.4.0.classes.jar")
	c, ok := CoordOfJar(jar)
	if !ok || c != (Coord{"androidx.compose.material3", "material3-android", "1.4.0"}) {
		t.Errorf("got %+v %v", c, ok)
	}
	if _, ok := CoordOfJar("/elsewhere/x.jar"); ok {
		t.Error("non-cache path accepted")
	}
	// sources of a non-cached jar are simply absent
	if p, found, err := FetchSources("/elsewhere/x.jar", true, nil); p != "" || found || err != nil {
		t.Errorf("FetchSources: %q %v %v", p, found, err)
	}
}
