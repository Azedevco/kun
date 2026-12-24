package deps

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// CacheDir returns the kotlin-lsp cache directory ($XDG_CACHE_HOME/kotlin-lsp).
func CacheDir() string {
	if d := os.Getenv("KOTLIN_LSP_CACHE"); d != "" {
		return d
	}
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "kotlin-lsp")
}

// Classpath is the result of a sync.
type Classpath struct {
	Root      string   `json:"root"`
	Hash      string   `json:"hash"`
	Jars      []string `json:"jars"`
	Libraries []string `json:"libraries"` // g:a:v of resolved libraries
	// TestJars are the Jars reached only from test-only dependencies (androidTestImplementation...)
	TestJars []string `json:"testJars,omitempty"`
	Android  string   `json:"android,omitempty"`
}

// Options controls Sync.
type Options struct {
	Offline bool // only use cached files
	Force   bool // ignore a cached classpath
	Log     func(format string, args ...any)
}

func projectHash(p *Project) string {
	h := sha256.New()
	fmt.Fprintln(h, "v4", p.Root)
	files := append([]string(nil), p.BuildFiles...)
	sort.Strings(files)
	for _, f := range files {
		data, _ := os.ReadFile(f)
		fmt.Fprintln(h, f, len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func classpathFile(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(CacheDir(), "projects", hex.EncodeToString(sum[:])[:16]+".json")
}

// Cached returns the last synced classpath for root, if its build files are unchanged
// and all jars still exist.
func Cached(root string) (*Classpath, bool) {
	p := LoadProject(root)
	data, err := os.ReadFile(classpathFile(root))
	if err != nil {
		return nil, false
	}
	var cp Classpath
	if json.Unmarshal(data, &cp) != nil {
		return nil, false
	}
	for _, j := range cp.Jars {
		if _, err := os.Stat(j); err != nil {
			return &cp, false
		}
	}
	return &cp, cp.Hash == projectHash(p)
}

// Sync resolves and downloads the dependencies of the Gradle build at root.
func Sync(root string, opt Options) (*Classpath, error) {
	logf := opt.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if !opt.Force {
		if cp, ok := Cached(root); ok {
			return cp, nil
		}
	}
	p := LoadProject(root)
	if len(p.BuildFiles) == 0 {
		return nil, fmt.Errorf("%s: no Gradle build files", root)
	}
	logf("gradle: %d dependencies, %d platforms, compileSdk %d, kotlin %s", len(p.Deps), len(p.Platforms), p.CompileSdk, p.Kotlin)
	f := &Fetcher{Repos: p.Repos, CacheDir: filepath.Join(CacheDir(), "maven"), Offline: opt.Offline, Log: logf}
	r := &Resolver{F: f}
	arts, err := r.Resolve(p)
	if err != nil {
		return nil, err
	}
	cp := &Classpath{Root: root, Hash: projectHash(p)}
	mainKeys := mainClosure(r, p, logf)
	for _, a := range arts {
		cp.Libraries = append(cp.Libraries, a.Coord.String())
		if a.File != "" {
			cp.Jars = append(cp.Jars, a.File)
			if mainKeys != nil && !mainKeys[a.Coord.Key()] {
				cp.TestJars = append(cp.TestJars, a.File)
			}
		}
	}
	for _, j := range p.LocalJars {
		if strings.HasSuffix(j, ".aar") {
			if jar, err := extractAAR(j); err == nil {
				j = jar
			} else {
				continue
			}
		}
		cp.Jars = append(cp.Jars, j)
	}
	if p.CompileSdk > 0 {
		if jar, err := AndroidJar(p.CompileSdk, opt.Offline, logf); err == nil {
			cp.Android = jar
			cp.Jars = append(cp.Jars, jar)
		} else {
			logf("android.jar: %v", err)
		}
	}
	logf("classpath: %d libraries, %d jars", len(cp.Libraries), len(cp.Jars))
	if data, err := json.MarshalIndent(cp, "", "  "); err == nil {
		os.MkdirAll(filepath.Dir(classpathFile(root)), 0o755)
		os.WriteFile(classpathFile(root), data, 0o644)
	}
	return cp, nil
}

// mainClosure returns the group:artifact keys of the libraries the main (non-test) dependencies
// reach, or nil when every dependency is a main one. The POMs are cached by the full resolve, so
// this second pass costs no downloads.
func mainClosure(r *Resolver, p *Project, logf func(string, ...any)) map[string]bool {
	if len(p.TestDeps) == 0 {
		return nil
	}
	main := *p
	main.Deps = nil
	for _, d := range p.Deps {
		if !p.TestDeps[d.String()] {
			main.Deps = append(main.Deps, d)
		}
	}
	arts, err := r.Resolve(&main)
	if err != nil {
		logf("resolve main classpath: %v", err)
		return nil
	}
	keys := map[string]bool{}
	for _, a := range arts {
		keys[a.Coord.Key()] = true
	}
	return keys
}

// AndroidJar returns the android.jar for API level api: from a local SDK
// (ANDROID_HOME / ANDROID_SDK_ROOT / ~/Android/Sdk) or downloaded from Google's SDK repository.
func AndroidJar(api int, offline bool, logf func(string, ...any)) (string, error) {
	var sdks []string
	for _, e := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(e); v != "" {
			sdks = append(sdks, v)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		sdks = append(sdks, filepath.Join(home, "Android", "Sdk"), filepath.Join(home, "Library", "Android", "sdk"))
	}
	for _, sdk := range sdks {
		for _, name := range []string{fmt.Sprintf("android-%d", api), fmt.Sprintf("android-%d.0", api)} {
			if j := filepath.Join(sdk, "platforms", name, "android.jar"); exists(j) {
				return j, nil
			}
		}
	}
	dir := filepath.Join(CacheDir(), "android")
	// any cached platform >= api is good enough, else the highest cached one when offline
	cached := map[int]string{}
	if es, err := os.ReadDir(dir); err == nil {
		for _, e := range es {
			if m := regexp.MustCompile(`^android-(\d+)\.jar$`).FindStringSubmatch(e.Name()); m != nil {
				n, _ := strconv.Atoi(m[1])
				cached[n] = filepath.Join(dir, e.Name())
			}
		}
	}
	if j, ok := cached[api]; ok {
		return j, nil
	}
	if offline {
		best := 0
		for n := range cached {
			if n > best {
				best = n
			}
		}
		if best > 0 {
			return cached[best], nil
		}
		return "", fmt.Errorf("API %d not cached", api)
	}
	const repo = "https://dl.google.com/android/repository/"
	f := &Fetcher{}
	idx := filepath.Join(dir, "repository2-3.xml")
	os.MkdirAll(dir, 0o755)
	if err := f.download(repo+"repository2-3.xml", idx); err != nil {
		if !exists(idx) {
			return "", err
		}
	}
	data, err := os.ReadFile(idx)
	if err != nil {
		return "", err
	}
	type plat struct {
		api   int
		minor int
		url   string
	}
	var plats []plat
	rePkg := regexp.MustCompile(`(?s)<remotePackage path="platforms;android-(\d+)(?:\.(\d+))?"[^>]*>(.*?)</remotePackage>`)
	reURL := regexp.MustCompile(`<url>([^<]+\.zip)</url>`)
	for _, m := range rePkg.FindAllStringSubmatch(string(data), -1) {
		n, _ := strconv.Atoi(m[1])
		minor, _ := strconv.Atoi(m[2])
		if u := reURL.FindStringSubmatch(m[3]); u != nil {
			plats = append(plats, plat{n, minor, u[1]})
		}
	}
	if len(plats) == 0 {
		return "", fmt.Errorf("no platforms in SDK repository index")
	}
	// exact API (highest minor), else the highest below, else the lowest above
	sort.Slice(plats, func(i, j int) bool {
		if plats[i].api != plats[j].api {
			return plats[i].api < plats[j].api
		}
		return plats[i].minor < plats[j].minor
	})
	choice := plats[0]
	for _, p := range plats {
		if p.api <= api {
			choice = p
		}
	}
	if choice.api != api {
		logf("android: API %d not published, using API %d", api, choice.api)
	}
	out := filepath.Join(dir, fmt.Sprintf("android-%d.jar", choice.api))
	if exists(out) {
		return out, nil
	}
	url := choice.url
	if !strings.HasPrefix(url, "http") {
		url = repo + url
	}
	logf("android: downloading %s", url)
	zipPath := filepath.Join(dir, filepath.Base(url))
	if err := f.download(url, zipPath); err != nil {
		return "", err
	}
	defer os.Remove(zipPath)
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if filepath.Base(zf.Name) != "android.jar" {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		tmp, err := os.CreateTemp(dir, ".android-*")
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(tmp, rc); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return "", err
		}
		tmp.Close()
		return out, os.Rename(tmp.Name(), out)
	}
	return "", fmt.Errorf("%s: no android.jar", url)
}
