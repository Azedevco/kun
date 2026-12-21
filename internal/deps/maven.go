package deps

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Fetcher downloads files from Maven repositories into a local cache.
type Fetcher struct {
	Repos    []string
	CacheDir string // <cache>/maven
	Offline  bool
	Client   *http.Client
	Log      func(format string, args ...any)

	mu      sync.Mutex
	repoFor map[string]string // "g:a:v" -> repository that has it
	dead    map[string]bool   // repositories that cannot be reached (unknown host, refused, ...)
	online  bool              // some repository answered with an HTTP response
}

var errNotFound = errors.New("not found")

// errUnreachable marks a failure that retrying will not fix soon: the host name does not
// resolve or the connection is refused.
type errUnreachable struct{ err error }

func (e errUnreachable) Error() string { return e.err.Error() }
func (e errUnreachable) Unwrap() error { return e.err }

// unreachable reports whether err means the server cannot be reached at all (as opposed to a
// timeout or a reset, which may be transient).
func unreachable(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) && dns.IsNotFound {
		return true
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" && !op.Timeout() {
		return strings.Contains(op.Err.Error(), "refused")
	}
	return false
}

func (f *Fetcher) isDead(repo string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dead[repo]
}

// markDead stops further requests to repo for the rest of this Fetcher's life. A repository
// that no longer exists (e.g. a decommissioned host) would otherwise cost a failed lookup plus
// retries for every single artifact.
func (f *Fetcher) markDead(repo string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dead == nil {
		f.dead = map[string]bool{}
	}
	if !f.dead[repo] {
		f.dead[repo] = true
		f.logf("repository %s is not reachable (%v); skipping it", repo, err)
	}
}

func (f *Fetcher) logf(format string, args ...any) {
	if f.Log != nil {
		f.Log(format, args...)
	}
}

func (f *Fetcher) client() *http.Client {
	if f.Client == nil {
		f.Client = &http.Client{Timeout: 5 * time.Minute}
	}
	return f.Client
}

func repoPath(c Coord, file string) string {
	return strings.ReplaceAll(c.Group, ".", "/") + "/" + c.Artifact + "/" + c.Version + "/" + file
}

// Get returns the local path of file belonging to c, downloading it if needed.
// A missing file is remembered (".missing" marker) so it is not requested again.
func (f *Fetcher) Get(c Coord, file string) (string, error) {
	rel := repoPath(c, file)
	local := filepath.Join(f.CacheDir, filepath.FromSlash(rel))
	if _, err := os.Stat(local); err == nil {
		return local, nil
	}
	if _, err := os.Stat(local + ".missing"); err == nil {
		return "", errNotFound
	}
	if f.Offline {
		return "", errNotFound
	}
	f.mu.Lock()
	if f.repoFor == nil {
		f.repoFor = map[string]string{}
	}
	preferred := f.repoFor[c.String()]
	f.mu.Unlock()
	repos := f.Repos
	if !googleHosted(c.Group) {
		// avoid a pointless 404 round trip to Google's repository for everything else
		var rest []string
		for _, r := range repos {
			if r != GoogleMaven {
				rest = append(rest, r)
			}
		}
		repos = append(rest, GoogleMaven)
	}
	if preferred != "" {
		repos = append([]string{preferred}, repos...)
	}
	tried := map[string]bool{}
	var netErr error // a transient failure: the file may exist, so it is not marked missing
	skipped := false // a repository was skipped because it cannot be reached
	for _, repo := range repos {
		if tried[repo] {
			continue
		}
		tried[repo] = true
		if f.isDead(repo) {
			skipped = true
			continue
		}
		err := f.download(repo+rel, local)
		if err == nil {
			f.mu.Lock()
			f.repoFor[c.String()] = repo
			f.mu.Unlock()
			return local, nil
		}
		if err == errNotFound {
			continue
		}
		// network trouble: try the other repositories, but do not mark the file as missing
		var u errUnreachable
		if errors.As(err, &u) {
			f.markDead(repo, err)
			skipped = true
			continue
		}
		if ne := net.Error(nil); errors.As(err, &ne) {
			// the connection kept failing through all retries: do not stall every other artifact
			f.markDead(repo, err)
		}
		if netErr == nil {
			netErr = err
		}
	}
	if netErr != nil {
		return "", netErr
	}
	if skipped {
		f.mu.Lock()
		online := f.online
		f.mu.Unlock()
		if !online {
			// no repository answered at all: probably offline, so nothing is known to be missing
			return "", errors.New("no repository reachable")
		}
	}
	os.MkdirAll(filepath.Dir(local), 0o755)
	os.WriteFile(local+".missing", nil, 0o644)
	return "", errNotFound
}

// googleHosted reports whether group is published to Google's Maven repository.
func googleHosted(group string) bool {
	for _, p := range []string{"androidx.", "com.android.", "com.google.android.", "com.google.firebase", "com.google.gms",
		"com.google.mlkit", "com.google.ar", "com.google.testing.platform", "android.arch.", "com.crashlytics."} {
		if strings.HasPrefix(group, p) {
			return true
		}
	}
	return false
}

// download fetches url to dest, retrying on rate limiting and server errors.
func (f *Fetcher) download(url, dest string) error {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		var retry time.Duration
		retry, err = f.downloadOnce(url, dest)
		if retry == 0 {
			return err
		}
		f.logf("%v; retrying in %v", err, retry)
		time.Sleep(retry)
	}
	return err
}

func (f *Fetcher) downloadOnce(url, dest string) (time.Duration, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "kotlin-lsp (dependency resolver)")
	resp, err := f.client().Do(req)
	if err != nil {
		if unreachable(err) {
			return 0, errUnreachable{err}
		}
		return 2 * time.Second, err
	}
	defer resp.Body.Close()
	f.mu.Lock()
	f.online = true
	f.mu.Unlock()
	if resp.StatusCode == 404 || resp.StatusCode == 403 || resp.StatusCode == 410 {
		return 0, errNotFound
	}
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		wait := 3 * time.Second
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s < 120 {
			wait = time.Duration(s) * time.Second
		}
		return wait, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return 0, f.save(resp.Body, dest)
}

func (f *Fetcher) save(body io.Reader, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".dl-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, body); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	return os.Rename(tmp.Name(), dest)
}

// ---------------------------------------------------------------- POM

type pomDep struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Scope      string `xml:"scope"`
	Type       string `xml:"type"`
	Optional   string `xml:"optional"`
}

type pomXML struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Packaging  string `xml:"packaging"`
	Parent     struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"parent"`
	Properties struct {
		Entries []struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"properties"`
	DepMgmt struct {
		Deps []pomDep `xml:"dependencies>dependency"`
	} `xml:"dependencyManagement"`
	Deps []pomDep `xml:"dependencies>dependency"`
}

// pom is an effective (parent-merged, property-expanded) POM.
type pom struct {
	coord     Coord
	packaging string
	props     map[string]string
	managed   map[string]string // g:a -> version
	deps      []Coord           // compile/runtime, non-optional
}

var reProp = regexp.MustCompile(`\$\{([^}]+)\}`)

func (p *pom) expand(s string) string {
	for i := 0; i < 5 && strings.Contains(s, "${"); i++ {
		s = reProp.ReplaceAllStringFunc(s, func(m string) string {
			k := m[2 : len(m)-1]
			if v, ok := p.props[k]; ok {
				return v
			}
			return m
		})
	}
	return s
}

// Resolver resolves transitive dependencies.
type Resolver struct {
	F *Fetcher

	mu    sync.Mutex
	poms  map[string]*pom
	mods  map[string]*moduleInfo
	boms  map[string]map[string]string
	pomIn map[string]bool
}

func (r *Resolver) loadPOM(c Coord, depth int) (*pom, error) {
	key := c.String()
	r.mu.Lock()
	if r.poms == nil {
		r.poms = map[string]*pom{}
	}
	if p, ok := r.poms[key]; ok {
		r.mu.Unlock()
		if p == nil {
			return nil, errNotFound
		}
		return p, nil
	}
	r.mu.Unlock()
	p, err := r.readPOM(c, depth)
	if err == errNotFound || err == nil {
		r.mu.Lock()
		r.poms[key] = p
		r.mu.Unlock()
	}
	return p, err
}

func (r *Resolver) readPOM(c Coord, depth int) (*pom, error) {
	if depth > 10 {
		return nil, errNotFound
	}
	local, err := r.F.Get(c, c.Artifact+"-"+c.Version+".pom")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(local)
	if err != nil {
		return nil, err
	}
	var x pomXML
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
			raw, err := io.ReadAll(in)
			if err != nil {
				return nil, err
			}
			runes := make([]rune, len(raw))
			for i, b := range raw {
				runes[i] = rune(b)
			}
			return strings.NewReader(string(runes)), nil
		}
		return in, nil // ascii-compatible enough for the elements we read
	}
	if err := dec.Decode(&x); err != nil {
		r.F.logf("%s: %v", local, err)
		return nil, errNotFound
	}
	p := &pom{coord: c, packaging: x.Packaging, props: map[string]string{}, managed: map[string]string{}}
	if x.Parent.ArtifactID != "" {
		if parent, err := r.loadPOM(Coord{x.Parent.GroupID, x.Parent.ArtifactID, x.Parent.Version}, depth+1); err == nil {
			for k, v := range parent.props {
				p.props[k] = v
			}
			for k, v := range parent.managed {
				p.managed[k] = v
			}
			p.deps = append(p.deps, parent.deps...) // <dependencies> are inherited
		}
		p.props["project.parent.version"] = x.Parent.Version
		p.props["parent.version"] = x.Parent.Version
		p.props["project.parent.groupId"] = x.Parent.GroupID
	}
	for _, e := range x.Properties.Entries {
		p.props[e.XMLName.Local] = strings.TrimSpace(e.Value)
	}
	group := x.GroupID
	if group == "" {
		group = x.Parent.GroupID
	}
	version := x.Version
	if version == "" {
		version = x.Parent.Version
	}
	p.props["project.groupId"], p.props["pom.groupId"], p.props["groupId"] = group, group, group
	p.props["project.version"], p.props["pom.version"], p.props["version"] = version, version, version
	p.props["project.artifactId"] = x.ArtifactID
	for _, d := range x.DepMgmt.Deps {
		g, a, v := p.expand(d.GroupID), p.expand(d.ArtifactID), p.expand(d.Version)
		if d.Scope == "import" && d.Type == "pom" {
			if bom, err := r.loadPOM(Coord{g, a, v}, depth+1); err == nil {
				for k, mv := range bom.managed {
					if _, ok := p.managed[k]; !ok {
						p.managed[k] = mv
					}
				}
			}
			continue
		}
		p.managed[g+":"+a] = v
	}
	for _, d := range x.Deps {
		if d.Optional == "true" {
			continue
		}
		switch d.Scope {
		case "", "compile", "runtime":
		default:
			continue
		}
		g, a, v := p.expand(d.GroupID), p.expand(d.ArtifactID), p.expand(d.Version)
		if v == "" {
			v = p.managed[g+":"+a]
		}
		if g == "" || a == "" || strings.Contains(g+a, "${") {
			continue
		}
		p.deps = append(p.deps, Coord{g, a, cleanVersion(v)})
	}
	return p, nil
}

// cleanVersion picks a concrete version from a Maven version range.
func cleanVersion(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "[") || strings.HasPrefix(v, "(") {
		v = strings.Trim(v, "[]()")
		parts := strings.Split(v, ",")
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				return p
			}
		}
		return ""
	}
	if strings.Contains(v, "${") {
		return ""
	}
	return v
}

// ---------------------------------------------------------------- Gradle module metadata

type moduleJSON struct {
	Component struct {
		Group, Module, Version string
	} `json:"component"`
	Variants []struct {
		Name         string                                   `json:"name"`
		Attributes   map[string]any                           `json:"attributes"`
		AvailableAt  *struct{ Group, Module, Version string } `json:"available-at"`
		Dependencies []struct {
			Group, Module string
			Version       map[string]any `json:"version"`
			Attributes    map[string]any `json:"attributes"`
		} `json:"dependencies"`
		Constraints []struct {
			Group, Module string
			Version       map[string]any `json:"version"`
		} `json:"dependencyConstraints"`
		Files []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"files"`
	} `json:"variants"`
}

type moduleInfo struct {
	redirect    *Coord
	deps        []Coord
	platforms   []Coord
	constraints []Coord
	files       []string
}

func attr(m map[string]any, k string) string {
	if v, ok := m[k]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

func versionOf(m map[string]any) string {
	for _, k := range []string{"strictly", "requires", "prefer"} {
		if v, ok := m[k]; ok {
			return cleanVersion(fmt.Sprint(v))
		}
	}
	return ""
}

// variantScore ranks a variant for an Android/JVM compile classpath; <0 means unusable.
func variantScore(a map[string]any) int {
	switch attr(a, "org.gradle.category") {
	case "", "library":
	default:
		return -1
	}
	score := 0
	switch attr(a, "org.gradle.usage") {
	case "java-api", "java-api-jars", "kotlin-api":
		score += 4
	case "java-runtime", "java-runtime-jars", "kotlin-runtime":
		score += 2
	default:
		return -1
	}
	switch attr(a, "org.jetbrains.kotlin.platform.type") {
	case "androidJvm":
		score += 40
	case "jvm":
		score += 30
	case "":
		score += 20
	default:
		return -1 // common, native, js, wasm
	}
	switch attr(a, "org.gradle.jvm.environment") {
	case "android":
		score += 5
	case "standard-jvm", "":
		score += 3
	}
	if bt := attr(a, "com.android.build.api.attributes.BuildTypeAttr"); bt == "release" {
		score += 2
	} else if bt != "" {
		score -= 2
	}
	if attr(a, "org.gradle.docstype") != "" {
		return -1
	}
	return score
}

func (r *Resolver) loadModule(c Coord) (*moduleInfo, error) {
	key := c.String()
	r.mu.Lock()
	if r.mods == nil {
		r.mods = map[string]*moduleInfo{}
	}
	if m, ok := r.mods[key]; ok {
		r.mu.Unlock()
		if m == nil {
			return nil, errNotFound
		}
		return m, nil
	}
	r.mu.Unlock()
	m, err := r.readModule(c)
	if err == nil || err == errNotFound {
		r.mu.Lock()
		r.mods[key] = m
		r.mu.Unlock()
	}
	return m, err
}

func (r *Resolver) readModule(c Coord) (*moduleInfo, error) {
	local, err := r.F.Get(c, c.Artifact+"-"+c.Version+".module")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(local)
	if err != nil {
		return nil, err
	}
	var mj moduleJSON
	if err := json.Unmarshal(data, &mj); err != nil {
		return nil, errNotFound
	}
	best, bestScore := -1, -1
	for i, v := range mj.Variants {
		if s := variantScore(v.Attributes); s > bestScore {
			best, bestScore = i, s
		}
	}
	m := &moduleInfo{}
	if best < 0 {
		// a platform/BOM published as a module: its constraints are its managed versions
		for _, v := range mj.Variants {
			if attr(v.Attributes, "org.gradle.category") == "platform" {
				for _, k := range v.Constraints {
					m.constraints = append(m.constraints, Coord{k.Group, k.Module, versionOf(k.Version)})
				}
				break
			}
		}
		return m, nil
	}
	v := mj.Variants[best]
	if v.AvailableAt != nil {
		m.redirect = &Coord{v.AvailableAt.Group, v.AvailableAt.Module, v.AvailableAt.Version}
		return m, nil
	}
	for _, d := range v.Dependencies {
		dc := Coord{d.Group, d.Module, versionOf(d.Version)}
		if cat := attr(d.Attributes, "org.gradle.category"); cat == "platform" || cat == "enforced-platform" {
			m.platforms = append(m.platforms, dc)
			continue
		}
		m.deps = append(m.deps, dc)
	}
	for _, k := range v.Constraints {
		m.constraints = append(m.constraints, Coord{k.Group, k.Module, versionOf(k.Version)})
	}
	for _, f := range v.Files {
		m.files = append(m.files, f.URL)
	}
	return m, nil
}

// ---------------------------------------------------------------- versions

// CompareVersions compares Maven/Gradle versions (Gradle's ordering, simplified).
func CompareVersions(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		if i >= len(pa) {
			if s := extraSign(pb[i]); s != 0 {
				return -s
			}
			continue
		}
		if i >= len(pb) {
			if s := extraSign(pa[i]); s != 0 {
				return s
			}
			continue
		}
		x, y := pa[i], pb[i]
		xn, yn := isNumeric(x), isNumeric(y)
		switch {
		case xn && yn:
			if c := compareNumeric(x, y); c != 0 {
				return c
			}
		case xn:
			return 1 // numeric > qualifier
		case yn:
			return -1
		default:
			if c := qualifierRank(x) - qualifierRank(y); c != 0 {
				if c < 0 {
					return -1
				}
				return 1
			}
			if c := strings.Compare(x, y); c != 0 {
				return c
			}
		}
	}
	return 0
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// compareNumeric compares digit strings of any length.
func compareNumeric(x, y string) int {
	x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
	if len(x) != len(y) {
		if len(x) < len(y) {
			return -1
		}
		return 1
	}
	return strings.Compare(x, y)
}

// extraSign is the effect of an extra trailing part on the longer version: 0 for a zero
// (1.0 == 1.0.0), 1 if the longer version is newer, -1 for pre-release qualifiers (1.0-rc1 < 1.0).
func extraSign(p string) int {
	if isNumeric(p) {
		if strings.TrimLeft(p, "0") == "" {
			return 0
		}
		return 1
	}
	if qualifierRank(p) >= qualifierRank("release") {
		return 1
	}
	return -1
}

func versionParts(v string) []string {
	var parts []string
	cur := ""
	digit := false
	flush := func() {
		if cur != "" {
			parts = append(parts, strings.ToLower(cur))
		}
		cur = ""
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == '.' || c == '-' || c == '_' || c == '+' {
			flush()
			continue
		}
		isDigit := c >= '0' && c <= '9'
		if cur != "" && isDigit != digit {
			flush()
		}
		digit = isDigit
		cur += string(c)
	}
	flush()
	return parts
}

func qualifierRank(q string) int {
	switch {
	case q == "dev":
		return 0
	case strings.HasPrefix(q, "snapshot"):
		return 1
	case q == "a" || strings.HasPrefix(q, "alpha"):
		return 2
	case q == "b" || strings.HasPrefix(q, "beta"):
		return 3
	case q == "m" || strings.HasPrefix(q, "milestone"):
		return 4
	case q == "rc" || q == "cr" || strings.HasPrefix(q, "rc"):
		return 5
	case q == "release" || q == "final" || q == "ga":
		return 7
	case q == "sp":
		return 8
	}
	return 6
}

// ---------------------------------------------------------------- resolution

// Artifact is a resolved library.
type Artifact struct {
	Coord Coord
	File  string // local .jar (aars are unpacked); "" when it has no binary (BOM, pom-only)
}

// Resolve computes the transitive closure of p's dependencies (highest version wins)
// and downloads every artifact. Errors for individual artifacts are logged, not fatal.
func (r *Resolver) Resolve(p *Project) ([]Artifact, error) {
	managed := map[string]string{}
	addManaged := func(cs []Coord) {
		for _, c := range cs {
			if c.Version == "" {
				continue
			}
			if old, ok := managed[c.Key()]; !ok || CompareVersions(c.Version, old) > 0 {
				managed[c.Key()] = c.Version
			}
		}
	}
	importBOM := func(c Coord) {
		if bom, err := r.loadPOM(c, 0); err == nil {
			var cs []Coord
			for k, v := range bom.managed {
				g, a, _ := strings.Cut(k, ":")
				cs = append(cs, Coord{g, a, v})
			}
			addManaged(cs)
		} else if m, err := r.loadModule(c); err == nil {
			addManaged(m.constraints)
		}
	}
	for _, b := range p.Platforms {
		importBOM(b)
	}

	selected := map[string]string{}   // g:a -> version
	constraint := map[string]string{} // g:a -> highest constrained version
	done := map[string]bool{}         // g:a:v processed
	var frontier []Coord
	request := func(c Coord) {
		if c.Version == "" {
			c.Version = managed[c.Key()]
		}
		if v, ok := constraint[c.Key()]; ok && (c.Version == "" || CompareVersions(v, c.Version) > 0) {
			c.Version = v
		}
		if c.Version == "" {
			return
		}
		if old, ok := selected[c.Key()]; ok && CompareVersions(old, c.Version) >= 0 {
			return
		}
		selected[c.Key()] = c.Version
		frontier = append(frontier, c)
	}
	for _, d := range p.Deps {
		request(d)
	}
	if p.Kotlin != "" {
		// keep the stdlib aligned with the compiler plugin
		constraint["org.jetbrains.kotlin:kotlin-stdlib"] = p.Kotlin
	}

	type result struct {
		c           Coord
		deps        []Coord
		platforms   []Coord
		constraints []Coord
		redirect    *Coord
	}
	for len(frontier) > 0 {
		batch := frontier
		frontier = nil
		var todo []Coord
		for _, c := range batch {
			if !done[c.String()] && selected[c.Key()] == c.Version {
				done[c.String()] = true
				todo = append(todo, c)
			}
		}
		results := make([]result, len(todo))
		parallel(len(todo), 4, func(i int) {
			c := todo[i]
			res := result{c: c}
			if m, err := r.loadModule(c); err == nil && (m.redirect != nil || len(m.files) > 0 || len(m.deps) > 0) {
				res.deps, res.platforms, res.constraints, res.redirect = m.deps, m.platforms, m.constraints, m.redirect
			} else if pm, err := r.loadPOM(c, 0); err == nil {
				res.deps = pm.deps
			} else if err != errNotFound {
				r.F.logf("resolve %s: %v", c, err)
			} else {
				r.F.logf("resolve %s: not found in any repository", c)
			}
			results[i] = res
		})
		for _, res := range results {
			for _, b := range res.platforms {
				importBOM(b)
			}
			for _, k := range res.constraints {
				if k.Version == "" {
					continue
				}
				if old, ok := constraint[k.Key()]; !ok || CompareVersions(k.Version, old) > 0 {
					constraint[k.Key()] = k.Version
				}
				if sel, ok := selected[k.Key()]; ok && CompareVersions(k.Version, sel) > 0 {
					request(k)
				}
			}
			if res.redirect != nil {
				request(*res.redirect)
			}
			for _, d := range res.deps {
				request(d)
			}
		}
	}

	var coords []Coord
	for k, v := range selected {
		g, a, _ := strings.Cut(k, ":")
		coords = append(coords, Coord{g, a, v})
	}
	sort.Slice(coords, func(i, j int) bool { return coords[i].String() < coords[j].String() })
	arts := make([]Artifact, len(coords))
	parallel(len(coords), 4, func(i int) {
		arts[i] = Artifact{Coord: coords[i], File: r.binary(coords[i])}
	})
	return arts, nil
}

// binary downloads the jar/aar of c and returns a local jar path ("" if none).
func (r *Resolver) binary(c Coord) string {
	var names []string
	if m, err := r.loadModule(c); err == nil {
		if m.redirect != nil {
			return "" // the redirect target is resolved separately
		}
		names = append(names, m.files...)
	}
	if pm, err := r.loadPOM(c, 0); err == nil && pm.packaging == "pom" && len(names) == 0 {
		return ""
	}
	base := c.Artifact + "-" + c.Version
	names = append(names, base+".jar", base+".aar")
	for _, n := range names {
		if !strings.HasSuffix(n, ".jar") && !strings.HasSuffix(n, ".aar") {
			continue
		}
		if strings.Contains(n, "-sources") || strings.Contains(n, "-javadoc") {
			continue
		}
		local, err := r.F.Get(c, n)
		if err != nil {
			if err != errNotFound {
				r.F.logf("download %s: %v", c, err)
			}
			continue
		}
		if strings.HasSuffix(n, ".aar") {
			if jar, err := extractAAR(local); err == nil {
				return jar
			}
			continue
		}
		return local
	}
	return ""
}

// extractAAR unpacks classes.jar from an Android archive (next to it, cached).
func extractAAR(aar string) (string, error) {
	out := strings.TrimSuffix(aar, ".aar") + ".classes.jar"
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	zr, err := zip.OpenReader(aar)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "classes.jar" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		tmp, err := os.CreateTemp(filepath.Dir(out), ".aar-*")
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
	return "", fmt.Errorf("%s: no classes.jar", path.Base(aar))
}

func parallel(n, workers int, fn func(i int)) {
	var wg sync.WaitGroup
	ch := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				fn(i)
			}
		}()
	}
	for i := 0; i < n; i++ {
		ch <- i
	}
	close(ch)
	wg.Wait()
}
