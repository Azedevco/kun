package deps

import (
	"path/filepath"
	"strings"
)

// DefaultRepos are the repositories consulted for artifacts whose project repositories are unknown.
func DefaultRepos() []string { return []string{GoogleMaven, MavenCentral} }

// CoordOfJar derives the Maven coordinate of a jar inside the kotlin-lsp Maven cache
// (<cache>/maven/<group path>/<artifact>/<version>/<file>). ok is false for any other path.
func CoordOfJar(jar string) (c Coord, ok bool) {
	root := filepath.Join(CacheDir(), "maven") + string(filepath.Separator)
	if !strings.HasPrefix(jar, root) {
		return c, false
	}
	parts := strings.Split(filepath.ToSlash(strings.TrimPrefix(jar, root)), "/")
	if len(parts) < 4 {
		return c, false
	}
	n := len(parts)
	return Coord{Group: strings.Join(parts[:n-3], "."), Artifact: parts[n-3], Version: parts[n-2]}, true
}

// FetchSources returns the local path of the "-sources.jar" published next to jar, downloading
// it if needed. found is false when the artifact has no sources (or jar is not a cached Maven
// artifact); that is remembered on disk, so the repository is not asked again. A non-nil err
// means a transient failure (network), which is not remembered.
func FetchSources(jar string, offline bool, logf func(string, ...any)) (path string, found bool, err error) {
	c, ok := CoordOfJar(jar)
	if !ok {
		return "", false, nil
	}
	f := &Fetcher{Repos: DefaultRepos(), CacheDir: filepath.Join(CacheDir(), "maven"), Offline: offline, Log: logf}
	p, err := f.Get(c, c.Artifact+"-"+c.Version+"-sources.jar")
	if err == errNotFound {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return p, true, nil
}
