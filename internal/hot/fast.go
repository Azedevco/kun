package hot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Azedevco/kun/internal/classfile"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/helper"
	"github.com/Azedevco/kun/internal/project"
)

// FastCompiler compiles only the saved Kotlin files, in a warm JVM with the project's own
// compiler, arguments and AGP's own D8. Everything it is not sure about goes to Gradle.
//
// How the result stays what Gradle would have built:
//
//   - The compiler arguments and D8 options come from Gradle's own tasks (loadModel), and
//     before a module is used, its classes are dexed and some of its files compiled this
//     way and compared byte for byte with what Gradle built (verify).
//   - A file is compiled against the classes of the rest of its module, which is what
//     Kotlin's incremental compilation does. That is only right while nothing changed that
//     other files were compiled against, so a changed declaration, constant or annotation
//     goes to Gradle, as do edits of files with inline functions.
//   - The classes are kept in a copy (mirror) of Gradle's output directory. Gradle's own
//     outputs are never written, so its next build sees all edits as not yet compiled.
type FastCompiler struct {
	G    *GradleCompiler
	Java string
	// Cache is a directory for the model and the helper's jar; it outlives the session.
	Cache string
	// Wait: wait for the JVM to be warm instead of using Gradle in the meantime.
	Wait bool
	Log  func(text string)
	// Debug gets details: helper output, verification results.
	Debug func(text string)

	mu     sync.Mutex // everything below; held during each helper call
	wanted atomic.Int32
	used   atomic.Int64 // when Compile was called last, unix nanoseconds
	// Close was called: the step that runs is the last one
	stopping atomic.Bool
	// the background work: cancelled by Close and when the model changes
	bg     context.Context
	cancel context.CancelFunc
	warm   chan struct{} // closed when it has checked all modules; nil if none was started

	off     string // why the fast path is not used at all
	key     string // modelKey the model belongs to
	model   *buildModel
	units   []*unit
	jvm     *helper.Client
	cold    bool // the JVM has not compiled anything yet, and its first time takes seconds
	crashes int

	scanCache map[string]*source
	before    map[string]*source // at BeginInstall
	began     time.Time
	compiled  map[string][32]byte // the sources the current classes were made of
	reported  map[string]Class    // every class that ever differed since the baseline
	must      bool                // only Gradle knows the current state: it runs next
	jars      map[string]localJar

	live *live // what the device runs; never nil after Live was called
}

// Live implements literalCompiler.
func (c *FastCompiler) Live() *live {
	if c.live == nil {
		c.live = &live{project: c.G.Project, module: c.G.Module}
	}
	return c.live
}

// source is what matters of a source file.
type source struct {
	size   int64
	mtime  time.Time
	sum    [32]byte
	text   string
	pkg    string   // as a directory, "com/x"
	consts []string // names of constants
	// declarations whose users cannot be found by comparing class files
	inline, multifile, expect, actual bool
}

// untouched reports whether nobody has written the file between two scans. Equal contents
// are not enough for that: an edit and its undo leave the same text, and a compiler that ran
// meanwhile may have read what was in between.
func untouched(before, after *source) bool {
	return before != nil && after != nil && before.sum == after.sum && before.mtime.Equal(after.mtime)
}

type localJar struct {
	size  int64
	mtime time.Time
	copy  string
}

const compilerName = "fast"

// a helper that keeps dying is not started again
const maxCrashes = 3

func (c *FastCompiler) Name() string { return compilerName }

func (c *FastCompiler) debugf(format string, a ...any) {
	if c.Debug != nil {
		c.Debug(fmt.Sprintf(format, a...))
	}
}

func (c *FastCompiler) work(name string) string { return filepath.Join(c.G.Work+"-fast", name) }

// Close stops the JVM and removes the private copies.
func (c *FastCompiler) Close() error {
	c.stopping.Store(true)
	c.lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
	if c.jvm != nil {
		c.jvm.Close()
	}
	return os.RemoveAll(c.work(""))
}

// ---- sources ---------------------------------------------------------------------------

var (
	rePackage   = regexp.MustCompile(`(?m)^\s*package\s+([\w.` + "`" + `]+)`)
	reInline    = regexp.MustCompile(`(?m)^.*\binline\b.*$`)
	rePrivate   = regexp.MustCompile(`\bprivate\b`)
	reMultifile = regexp.MustCompile(`\bJvmMultifileClass\b`)
	reExpect    = regexp.MustCompile(`\bexpect\b`)
	// those that start with a capital letter are taken for constants anyway
	reConst  = regexp.MustCompile(`\b(?:const\s+val|static\s+final\s+\w+)\s+` + "`?" + `([\p{Ll}_]\w*)`)
	reActual = regexp.MustCompile(`\bactual\b`)
)

func readSource(b []byte) source {
	s := source{sum: sha256.Sum256(b), text: string(b)}
	if m := rePackage.FindSubmatch(b); m != nil {
		s.pkg = strings.ReplaceAll(strings.ReplaceAll(string(m[1]), "`", ""), ".", "/")
	}
	for _, m := range reConst.FindAllSubmatch(b, -1) {
		s.consts = append(s.consts, string(m[1]))
	}
	// words in comments and strings count too: that only costs a trip to Gradle
	for _, l := range reInline.FindAll(b, -1) {
		if !rePrivate.Match(l) { // nobody else can call those
			s.inline = true
		}
	}
	s.multifile, s.expect, s.actual = reMultifile.Match(b), reExpect.Match(b), reActual.Match(b)
	return s
}

// scan reads the state of all sources that can be in the APK.
func (c *FastCompiler) scan() map[string]*source {
	c.scanCache = scanSources(c.G.Project, c.G.Module, c.extra(), c.scanCache)
	return c.scanCache
}

// extra are the sources that only the model knows: other directories, generated ones.
func (c *FastCompiler) extra() (out []string) {
	for _, u := range c.units {
		out = append(append(out, u.Sources...), u.Java...)
	}
	return
}

// scanSources reads all sources that can be in the APK of app. Files whose size and time
// are those in cache are not read again.
func scanSources(p *project.Project, app project.Module, extra []string, cache map[string]*source) map[string]*source {
	out := map[string]*source{}
	add := func(f string) {
		if out[f] != nil {
			return
		}
		fi, err := os.Stat(f)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		if s := cache[f]; s != nil && s.size == fi.Size() && s.mtime.Equal(fi.ModTime()) {
			out[f] = s
			return
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return
		}
		s := readSource(b)
		s.size, s.mtime = fi.Size(), fi.ModTime()
		out[f] = &s
	}
	for _, m := range p.Modules {
		if !p.Contributes(m, app) {
			continue
		}
		src := filepath.Join(p.Root, m.Dir, "src")
		sets, _ := os.ReadDir(src)
		for _, s := range sets {
			if s.IsDir() && inDebugAPK(s.Name()) {
				walk(filepath.Join(src, s.Name()), nil, func(f string) {
					if IsCode(f) && !strings.HasPrefix(filepath.Base(f), ".") {
						add(f)
					}
				})
			}
		}
	}
	for _, f := range extra {
		add(f)
	}
	return out
}

// snapshot is the current classes with the sources they were made of; nil if that is not
// known.
func (c *FastCompiler) snapshot() *code {
	if c.model == nil || c.must {
		return nil
	}
	out := &code{map[string]*source{}, map[string]*classCode{}}
	for p, sum := range c.compiled {
		if s := c.scanCache[p]; s != nil && s.sum == sum {
			out.text[p] = s
		} else {
			out.text[p] = unknownSource
		}
	}
	for i, u := range c.units {
		if u.why != "" {
			continue
		}
		for rel, k := range u.files {
			n := strings.TrimSuffix(rel, ".class")
			out.classes[n] = &classCode{name: n, owner: k.owner, unit: i, data: k.data, real: k.data, uses: k.uses}
		}
	}
	return out
}

// describe tells live how the classes are dexed.
func (c *FastCompiler) describe() {
	units := map[int]helper.DexOptions{}
	for i, u := range c.units {
		if u.why == "" {
			units[i] = c.dexOptions(u)
		}
	}
	c.Live().describe(units, c.lookup(), c.extra())
}

// lookup is where the class files of called functions are: the modules and their libraries.
func (c *FastCompiler) lookup() (path []string) {
	for _, u := range c.units {
		if u.why == "" {
			path = append(path, u.mirror)
		}
	}
	for _, u := range c.units {
		for _, f := range u.classpath() {
			if f = c.localJar(f); !slices.Contains(path, f) && strings.HasSuffix(f, ".jar") {
				path = append(path, f)
			}
		}
	}
	return
}

// adopt records which sources a finished build has compiled: before was read when it
// started, after when it was done. A file that changed in between may have been read in
// any state, so it counts as changed whatever it contains later.
func (c *FastCompiler) adopt(before, after map[string]*source) {
	c.compiled = map[string][32]byte{}
	for p, s := range after {
		if untouched(before[p], s) {
			c.compiled[p] = s.sum
		} else {
			c.compiled[p] = [32]byte{}
		}
	}
	for p := range before {
		if after[p] == nil {
			c.compiled[p] = [32]byte{}
		}
	}
}

// changed lists the sources that differ from the compiled ones, deleted files included.
func (c *FastCompiler) changed(now map[string]*source) (out []string) {
	for p, s := range now {
		if sum, ok := c.compiled[p]; !ok || sum != s.sum {
			out = append(out, p)
		}
	}
	for p := range c.compiled {
		if now[p] == nil {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return
}

// ---- units -----------------------------------------------------------------------------

// unit is a module's compile task together with a copy of its output.
type unit struct {
	*kotlinTask
	why      string // why Gradle has to compile it
	verified bool
	dexed    bool // D8's part of the verification is done

	fragment map[string]string
	sees     map[string]map[string]bool
	mirror   string
	files    map[string]*classInfo // class files in mirror by their path in it
	stat     map[string]fileStat   // of the original when it was copied
}

type fileStat struct {
	size  int64
	mtime time.Time
}

type classInfo struct {
	source string // SourceFile attribute
	owner  string // path of the source file, "" if unknown
	data   []byte
	uses   []string
	class  *classfile.Class
}

func (c *FastCompiler) newUnits() {
	c.units = nil
	app := filepath.Join(c.G.Project.Root, c.G.Module.Dir)
	for i, k := range c.model.Kotlin {
		u := &unit{kotlinTask: k, why: c.model.unsupported(k, app), mirror: c.work(fmt.Sprintf("classes%d", i)), files: map[string]*classInfo{}, stat: map[string]fileStat{}}
		u.fragment, u.sees = k.fragments()
		c.units = append(c.units, u)
		if u.why != "" {
			c.Log(fmt.Sprintf("Gradle compiles %s: %s", u.Task, u.why))
		}
	}
}

// sourceRoot: "/p/app/src/main/java/com/x/A.kt" → "/p/app/src/main/java/".
func sourceRoot(p string) string {
	s := filepath.ToSlash(p)
	i := strings.LastIndex(s, "/src/")
	if i < 0 {
		return ""
	}
	parts := strings.SplitN(s[i+len("/src/"):], "/", 3)
	if len(parts) < 3 {
		return ""
	}
	return s[:i] + "/src/" + parts[0] + "/" + parts[1] + "/"
}

// unitOf is the unit that compiles a file. A file that did not exist when Gradle was asked
// belongs to the unit of its neighbours.
func (c *FastCompiler) unitOf(p string) *unit {
	var found *unit
	for _, u := range c.units {
		if slices.Contains(u.Sources, p) {
			if found != nil {
				return nil // compiled twice
			}
			found = u
		}
	}
	return found
}

// place adds source files that are new since the model was written to their units.
func (c *FastCompiler) place(now map[string]*source) {
	known := map[string]bool{}
	type home struct {
		u        *unit
		fragment string
	}
	roots := map[string]home{}
	for _, u := range c.units {
		for _, f := range u.Sources {
			known[f] = true
			if r := sourceRoot(f); r != "" {
				roots[r] = home{u, u.fragment[f]}
			}
		}
	}
	for f := range now {
		if known[f] || !strings.HasSuffix(f, ".kt") {
			continue
		}
		h := roots[sourceRoot(f)]
		if h.u == nil {
			continue
		}
		h.u.Sources = append(h.u.Sources, f)
		if h.fragment != "" {
			h.u.fragment[f] = h.fragment
			for i, a := range h.u.Args {
				if strings.HasPrefix(a, "-Xfragment-sources=") {
					h.u.Args[i] = a + "," + h.fragment + ":" + f
				}
			}
		}
	}
}

// sync brings the mirror up to date with Gradle's output directory.
func (u *unit) sync(now map[string]*source) error {
	seen := map[string]bool{}
	err := filepath.WalkDir(u.Destination, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(u.Destination, p)
		rel := filepath.ToSlash(r)
		seen[rel] = true
		st := fileStat{fi.Size(), fi.ModTime()}
		if u.stat[rel] == st {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err := u.put(rel, b); err != nil {
			return err
		}
		u.stat[rel] = st
		return nil
	})
	if err != nil {
		return err
	}
	all := map[string]bool{}
	for rel := range u.stat {
		all[rel] = true
	}
	for rel := range u.files {
		all[rel] = true
	}
	for rel := range all {
		if !seen[rel] {
			_ = os.Remove(filepath.Join(u.mirror, filepath.FromSlash(rel)))
			delete(u.stat, rel)
			delete(u.files, rel)
		}
	}
	u.assign(now)
	return nil
}

// put writes a file into the mirror.
func (u *unit) put(rel string, b []byte) error {
	if strings.HasSuffix(rel, ".class") {
		k, err := classfile.Parse(b)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		u.files[rel] = &classInfo{source: k.SourceFile, data: b, uses: k.Uses, class: k}
	}
	p := filepath.Join(u.mirror, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

// assign finds the source file of every class.
func (u *unit) assign(now map[string]*source) {
	by := map[string]string{}
	for _, f := range u.Sources {
		if s := now[f]; s != nil {
			by[path.Join(s.pkg, filepath.Base(f))] = f
		}
	}
	for rel, k := range u.files {
		k.owner = by[path.Join(path.Dir(rel), k.source)]
	}
	// a lambda inlined from another file names that file as its source: it belongs to the
	// class around it
	for rel, k := range u.files {
		for n := strings.TrimSuffix(rel, ".class"); k.owner == ""; {
			i := strings.LastIndexByte(n, '$')
			if i <= strings.LastIndexByte(n, '/') {
				break
			}
			n = n[:i]
			if o := u.files[n+".class"]; o != nil {
				k.owner = o.owner
			}
		}
	}
}

// ambiguous reports another source file that a class of f could come from as well.
func (u *unit) ambiguous(f string, now map[string]*source) bool {
	s := now[f]
	for _, o := range u.Sources {
		if o != f && filepath.Base(o) == filepath.Base(f) && now[o] != nil && s != nil && now[o].pkg == s.pkg {
			return true
		}
	}
	return false
}

// together lists the sources that have to be compiled with the edited ones.
//
// In a multiplatform module a common file must not see what the platform's source sets
// declare, but in the compiled classes they are no longer apart. As sources they are, so
// all files that an edited one cannot see are compiled with it. `expect` declarations
// leave no trace in class files at all and are needed as sources, too. What the Compose
// compiler has to see as a source is in stability.go.
func (u *unit) together(edited []string, now map[string]*source) []string {
	set := map[string]bool{}
	for _, f := range edited {
		set[f] = true
	}
	if len(u.fragment) > 0 {
		for _, f := range u.Sources {
			s := now[f]
			if s == nil || set[f] {
				continue
			}
			need := s.expect || s.actual
			for _, e := range edited {
				if !u.sees[u.fragment[e]][u.fragment[f]] {
					need = true
				}
			}
			if need {
				set[f] = true
			}
		}
	}
	u.addUnstable(set, u.classesOf(set), now)
	return u.inOrder(set)
}

// inOrder lists files in the order of the build.
func (u *unit) inOrder(set map[string]bool) []string {
	out := slices.Collect(maps.Keys(set))
	pos := map[string]int{}
	for i, f := range u.Sources {
		pos[f] = i
	}
	sort.Slice(out, func(i, j int) bool { return pos[out[i]] < pos[out[j]] })
	return out
}

// ---- one compilation -------------------------------------------------------------------

// attempt is a compilation whose result has not taken the place of the old classes yet.
type attempt struct {
	u        *unit
	out      string            // the compiler's output directory
	old, new map[string][]byte // class files by relative path
	oldInfo  map[string]*classInfo
	warnings []diag.Diagnostic
}

// compile runs the compiler for files, and again with more of them if the result shows that
// the Compose compiler needs to see the source of another class.
func (c *FastCompiler) compile(ctx context.Context, u *unit, files []string) (*attempt, string, error) {
	for {
		a, why, err := c.compileOnce(ctx, u, files)
		if a == nil {
			return a, why, err
		}
		more, err := u.missing(files, a.new, c.scan())
		if err == nil && len(more) == len(files) {
			return a, "", nil
		}
		a.restore()
		if err != nil {
			return nil, "", err
		}
		files = more
	}
}

// compileOnce runs the compiler for files. why != "" means that the result is of no use for a
// reason that is not the user's.
func (c *FastCompiler) compileOnce(ctx context.Context, u *unit, files []string) (a *attempt, why string, err error) {
	a = &attempt{u: u, out: c.work("out"), old: map[string][]byte{}, new: map[string][]byte{}, oldInfo: map[string]*classInfo{}}
	if err := os.RemoveAll(a.out); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(a.out, 0o755); err != nil {
		return nil, "", err
	}
	own := map[string]bool{}
	for _, f := range files {
		own[f] = true
	}
	defer func() {
		if a == nil || why != "" || err != nil {
			if a != nil {
				a.restore()
			}
			a = nil
		}
	}()
	for rel, k := range u.files {
		if !own[k.owner] {
			continue
		}
		p := filepath.Join(u.mirror, filepath.FromSlash(rel))
		b, err := os.ReadFile(p)
		if err != nil {
			return a, "", err
		}
		a.old[rel], a.oldInfo[rel] = b, k
	}
	for rel := range a.old {
		// the compiler must not find the old version of what it compiles
		if err := os.Remove(filepath.Join(u.mirror, filepath.FromSlash(rel))); err != nil {
			return a, "", err
		}
	}
	code, text, err := c.jvm.Compile(ctx, c.args(u, files, a.out))
	if ctx.Err() != nil {
		return a, "", ctx.Err()
	}
	if err != nil {
		return a, c.helperFailed("the compiler", err), nil
	}
	var p diag.Parser
	for l := range strings.Lines(text) {
		p.Line(strings.TrimRight(l, "\r\n"))
	}
	ds := p.Diagnostics()
	switch {
	case code == "OK":
		a.warnings = ds
	case code == "COMPILATION_ERROR" && placed(ds):
		return a, "", &BuildError{Diagnostics: ds}
	default:
		c.debugf("%s: %s", code, text)
		return a, "the compiler ended with " + code, nil
	}
	err = filepath.WalkDir(a.out, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".class") {
			return err
		}
		rel, _ := filepath.Rel(a.out, p)
		b, err := os.ReadFile(p)
		a.new[filepath.ToSlash(rel)] = b
		return err
	})
	return a, "", err
}

func (c *FastCompiler) args(u *unit, files []string, out string) []string {
	args := u.partial(files, u.mirror, out)
	for i, x := range args {
		if x == "-classpath" || x == "-cp" {
			args[i+1] = c.localClasspath(args[i+1])
		}
	}
	return u.withStability(args, files, out+".stability")
}

// placed: every error points into a file. Others (a bad classpath, a plugin that is not
// happy) are not about the code, and Gradle has the last word.
func placed(ds []diag.Diagnostic) bool {
	n := 0
	for _, d := range ds {
		if d.Severity == "error" {
			if d.File == "" || d.Line == 0 {
				return false
			}
			n++
		}
	}
	return n > 0
}

// restore puts the old classes back.
func (a *attempt) restore() {
	for rel, b := range a.old {
		p := filepath.Join(a.u.mirror, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, b, 0o644)
	}
}

// commit makes the new classes the current ones.
func (a *attempt) commit(now map[string]*source) error {
	for rel := range a.old {
		delete(a.u.files, rel)
		delete(a.u.stat, rel) // no longer Gradle's version: the next sync copies it again
	}
	for rel, b := range a.new {
		delete(a.u.stat, rel)
		if err := a.u.put(rel, b); err != nil {
			return err
		}
	}
	a.u.assign(now)
	return nil
}

// localClasspath replaces the jars that a build of this project can rewrite in place by
// private copies: the compiler keeps its jars open (memory-mapped even), and neither
// notices a new content nor survives a truncated file.
func (c *FastCompiler) localClasspath(cp string) string {
	l := filepath.SplitList(cp)
	for i, p := range l {
		l[i] = c.localJar(p)
	}
	return strings.Join(l, string(filepath.ListSeparator))
}

func (c *FastCompiler) localJar(p string) string {
	if !strings.HasPrefix(p, c.G.Project.Root+string(filepath.Separator)) || !strings.HasSuffix(p, ".jar") {
		return p
	}
	fi, err := os.Stat(p)
	if err != nil {
		return p
	}
	if j, ok := c.jars[p]; ok && j.size == fi.Size() && j.mtime.Equal(fi.ModTime()) {
		return j.copy
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return p
	}
	sum := sha256.Sum256(b)
	dst := filepath.Join(c.work("jars"), fmt.Sprintf("%x.jar", sum[:12]))
	if !exists(dst) {
		if os.MkdirAll(filepath.Dir(dst), 0o755) != nil || os.WriteFile(dst, b, 0o644) != nil {
			return p
		}
	}
	if c.jars == nil {
		c.jars = map[string]localJar{}
	}
	c.jars[p] = localJar{fi.Size(), fi.ModTime(), dst}
	return dst
}

func (c *FastCompiler) dexOptions(u *unit) helper.DexOptions {
	o := c.model.Dex
	for rel := range u.files {
		// library modules reach the APK's snapshot only after AGP merged them
		if strings.HasPrefix(c.G.sigs["L"+strings.TrimSuffix(rel, ".class")+";"], libdex+"/") {
			o.Merged = true
			break
		}
	}
	o.Classpath = slices.Clone(o.Classpath)
	for i, p := range o.Classpath {
		o.Classpath[i] = c.localJar(p)
	}
	return o
}

// dex turns class files of a unit into dex.
func (c *FastCompiler) dex(ctx context.Context, u *unit, files []string) (archives, classes map[string][]byte, why string, err error) {
	archives, classes, err = c.jvm.Dex(ctx, c.dexOptions(u), files)
	if ctx.Err() != nil {
		return nil, nil, "", ctx.Err()
	}
	if err != nil {
		return nil, nil, c.helperFailed("D8", err), nil
	}
	return archives, classes, "", nil
}

// helperFailed turns an error of the JVM into the reason for using Gradle.
func (c *FastCompiler) helperFailed(what string, err error) string {
	var he *helper.Error
	if errors.As(err, &he) {
		c.debugf("%s", he.Trace)
		return what + " crashed: " + he.Error()
	}
	return what + " crashed (" + err.Error() + ")"
}

// ---- the helper JVM --------------------------------------------------------------------

func (c *FastCompiler) alive() bool { return c.jvm != nil && c.jvm.Alive() }

// start starts the JVM if none runs.
func (c *FastCompiler) start() error {
	if c.alive() {
		return nil
	}
	if c.jvm != nil && c.jvm.Crashed() {
		c.crashes++
	}
	if c.crashes >= maxCrashes {
		return c.disable(fmt.Sprintf("its JVM ended %d times", c.crashes))
	}
	cp := append([]string{c.model.D8}, c.model.Kotlin[0].Compiler...)
	// The compiler makes a new class loader for its plugins every time. With the plugins on
	// the JVM's own class path that one finds them there, already compiled by the JIT.
	for _, u := range c.units {
		for _, p := range u.plugins() {
			if u.why == "" && !slices.Contains(cp, p) {
				cp = append(cp, p)
			}
		}
	}
	j, err := helper.Start(c.Java, c.Cache, cp, false, c.Debug)
	if err != nil {
		return c.disable("its JVM does not start: " + err.Error())
	}
	c.jvm, c.cold = j, true
	c.Live().use(j)
	c.debugf("compiler JVM started, pid %d", j.PID())
	return nil
}

func (c *FastCompiler) disable(why string) error {
	c.off = why
	c.Log("the fast compiler is off, Gradle compiles: " + why)
	return errors.New(why)
}

// split implements GradleCompiler.Split.
func (c *FastCompiler) split(ctx context.Context, minAPI int, files []string) (map[string][]byte, error) {
	return c.jvm.Split(context.WithoutCancel(ctx), minAPI, files)
}

func (c *FastCompiler) useSplit() {
	c.G.Split = nil
	if c.alive() {
		c.G.Split = c.split
	}
}

// background starts the JVM, checks the modules and warms everything up, one short step at
// a time, so that a save never has to wait for more than the step that is running. The lock
// is held.
func (c *FastCompiler) background() {
	if c.cancel != nil {
		c.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.bg, c.cancel = ctx, cancel
	done := make(chan struct{})
	c.warm = done
	units := c.units
	guard.Go(func() {
		defer close(done)
		t0 := time.Now()
		if c.step(ctx, c.start) != nil {
			return
		}
		// D8 first: that is all that literal edits need
		checked := make(chan struct{})
		guard.Go(func() {
			defer close(checked)
			for _, u := range units {
				if u.why == "" && !u.verified {
					c.verifyDex(ctx, u, t0)
				}
			}
		})
		err := c.first(ctx)
		<-checked
		if err != nil {
			return
		}
		ok := false
		for _, u := range units {
			if u.why == "" && !u.verified {
				c.verify(ctx, u)
			}
			ok = ok || u.verified
		}
		if ok && ctx.Err() == nil {
			c.debugf("fast compiler ready in %d ms", ms(time.Since(t0)))
			guard.Go(func() { c.exercise(ctx) })
		}
	})
}

// first compiles something for the first time in a new JVM. That takes several seconds, so
// it is done without the lock and only reads what the others use: a save meanwhile goes to
// Gradle at once. If the classes change under it, the compilation may fail, which does not
// matter.
func (c *FastCompiler) first(ctx context.Context) error {
	var jvm *helper.Client
	var args []string
	var opt helper.DexOptions
	out := c.work("first")
	err := c.step(ctx, func() error {
		if !c.cold {
			return nil
		}
		now := c.scan()
		for _, u := range c.units {
			if l := c.newest(u, now, 1); u.why == "" && len(l) > 0 {
				jvm, args, opt = c.jvm, c.args(u, u.together(l, now), out), c.dexOptions(u)
				return os.MkdirAll(out, 0o755)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if jvm != nil {
		_, _, _ = jvm.Compile(ctx, args)
		var files []string
		_ = filepath.WalkDir(out, func(p string, _ fs.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(p, ".class") {
				files = append(files, p)
			}
			return nil
		})
		if len(files) > 0 {
			_, _, _ = jvm.Dex(ctx, opt, files)
		}
		_ = os.RemoveAll(out)
	}
	return c.step(ctx, func() error {
		if jvm == nil || c.jvm == jvm {
			c.cold = false
		}
		return nil
	})
}

// idle reports whether the background work that decides about the modules is over.
func (c *FastCompiler) idle() bool {
	select {
	case <-c.warm:
		return true
	default:
		return c.warm == nil
	}
}

func (c *FastCompiler) step(ctx context.Context, f func() error) error {
	for c.wanted.Load() > 0 && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond) // a save goes first
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil || c.stopping.Load() {
		return context.Canceled
	}
	return f()
}

// newest lists files of a unit that can be compiled alone right now, the last edited first.
func (c *FastCompiler) newest(u *unit, now map[string]*source, n int) (out []string) {
	has := map[string]bool{}
	for _, k := range u.files {
		has[k.owner] = true
	}
	for _, f := range u.Sources {
		if s := now[f]; s != nil && has[f] && c.compiled[f] == s.sum && !u.ambiguous(f, now) && !s.multifile {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return now[out[i]].mtime.After(now[out[j]].mtime) })
	return out[:min(n, len(out))]
}

var errMismatch = errors.New("mismatch")

// refuse gives a unit to Gradle for good.
func (c *FastCompiler) refuse(u *unit, format string, a ...any) error {
	if !c.alive() { // says nothing about the module: the next build starts a new JVM
		return errMismatch
	}
	u.why = fmt.Sprintf(format, a...)
	c.Log(fmt.Sprintf("Gradle compiles %s: %s", u.Task, u.why))
	return errMismatch
}

// verifyDex proves that this way of dexing gives Gradle's bytes for all classes of the
// module. Those of the files that were edited last come first: they can be patched as soon
// as they are checked.
func (c *FastCompiler) verifyDex(ctx context.Context, u *unit, t0 time.Time) {
	var rels []string
	if c.step(ctx, func() error {
		if c.must || u.dexed { // must: the classes are not known to belong to the baseline
			return errMismatch
		}
		now := c.scan()
		age := func(rel string) time.Time {
			if s := now[u.files[rel].owner]; s != nil {
				return s.mtime
			}
			return time.Time{}
		}
		rels = slices.Sorted(maps.Keys(u.files))
		sort.SliceStable(rels, func(i, j int) bool { return age(rels[i]).After(age(rels[j])) })
		return nil
	}) != nil {
		return
	}
	for n := 25; len(rels) > 0; n = min(2*n, 200) {
		part := rels[:min(n, len(rels))]
		rels = rels[len(part):]
		if c.step(ctx, func() error { return c.checkDex(ctx, u, part) }) != nil {
			return
		}
		if n == 25 {
			c.warmLiterals(ctx, u, t0)
		}
	}
	_ = c.step(ctx, func() error { u.dexed = true; return nil })
	for range 5 { // D8 needs about 50 runs until it is as fast as it gets
		c.warmLiterals(ctx, u, t0)
	}
}

// warmLiterals does throw-away literal edits in the files of a module that were edited
// last; nil: of the module with the file that was edited last.
func (c *FastCompiler) warmLiterals(ctx context.Context, u *unit, t0 time.Time) {
	var jvm *helper.Client
	var files []helper.LiteralFile
	var opt helper.DexOptions
	var path []string
	if c.step(ctx, func() error {
		now, n := c.scan(), 3
		if u == nil {
			n = 1
			var last time.Time
			for _, x := range c.units {
				if l := c.newest(x, now, 1); x.verified && len(l) > 0 && now[l[0]].mtime.After(last) {
					u, last = x, now[l[0]].mtime
				}
			}
			if u == nil {
				return errMismatch
			}
		}
		jvm, opt, path = c.jvm, c.dexOptions(u), c.lookup()
		for _, f := range c.newest(u, now, n) {
			x := helper.LiteralFile{Before: now[f].text}
			for rel, k := range u.files {
				if k.owner == f {
					x.Classes = append(x.Classes, helper.ClassFile{Name: strings.TrimSuffix(rel, ".class"), Data: k.data})
				}
			}
			files = append(files, x)
		}
		return nil
	}) != nil {
		return
	}
	for _, f := range files {
		if ctx.Err() == nil && c.quiet(time.Second) {
			_ = jvm.Warm(ctx, opt, path, f)
		}
	}
	if !u.verified {
		c.debugf("literal edits warmed up after %d ms", ms(time.Since(t0)))
	}
}

func (c *FastCompiler) checkDex(ctx context.Context, u *unit, part []string) error {
	var files []string
	names := map[string]bool{}
	for _, rel := range part {
		if u.files[rel] != nil {
			files = append(files, filepath.Join(u.mirror, filepath.FromSlash(rel)))
			names[strings.TrimSuffix(rel, ".class")] = true
		}
	}
	if len(files) == 0 {
		return nil
	}
	archives, classes, why, err := c.dex(ctx, u, files)
	if err != nil {
		return err
	}
	if why != "" {
		return c.refuse(u, "%s", why)
	}
	// what is byte for byte an archive of the APK needs no closer look
	var odd []string
	for sig, b := range archives {
		k, ok := c.G.sigs[sig]
		if !ok {
			return c.refuse(u, "%s is not in the APK as it was compiled", ShortName(sig))
		}
		if base, err := os.ReadFile(c.G.baseFile(k)); err != nil || !bytes.Equal(base, b) {
			odd = append(odd, k)
		}
	}
	if len(odd) > 0 {
		c.useSplit()
		slices.Sort(odd)
		if err := c.G.splitBases(ctx, slices.Compact(odd)); err != nil {
			return err
		}
		for sig, b := range classes {
			if cl, edited := c.reported[sig]; edited {
				if !bytes.Equal(cl.Dex, b) { // maybe only separated by another version of D8
					delete(names, strings.Trim(sig, "L;"))
				}
				continue
			}
			base, err := c.G.base(ctx, sig)
			if err != nil {
				return err
			}
			if !bytes.Equal(base, b) {
				return c.refuse(u, "the dex of %s differs from Gradle's", ShortName(sig))
			}
		}
	}
	c.Live().checked(slices.Collect(maps.Keys(names)))
	return nil
}

// verify proves that compiling up to three files gives Gradle's bytes.
func (c *FastCompiler) verify(ctx context.Context, u *unit) {
	fail := func(format string, a ...any) error { return c.refuse(u, format, a...) }
	if c.step(ctx, func() error {
		if c.must || !u.dexed || u.why != "" {
			return errMismatch
		}
		return nil
	}) != nil {
		return
	}
	n, tried, disturbed := 0, map[string]bool{}, false
	for n < 3 {
		again := false
		if c.step(ctx, func() error {
			now := c.scan()
			for _, f := range c.newest(u, now, 10) {
				if tried[f] {
					continue
				}
				tried[f], again = true, true
				t := time.Now()
				set := u.together([]string{f}, now)
				a, why, err := c.compile(ctx, u, set)
				if a != nil {
					a.restore()
				}
				after := c.scan()
				for _, x := range set {
					if !untouched(now[x], after[x]) {
						disturbed = true // saved meanwhile: the result says nothing
						return nil
					}
				}
				if err != nil {
					var be *BuildError
					if errors.As(err, &be) {
						return fail("compiled alone, %s gives errors: %v", filepath.Base(f), err)
					}
					return err
				}
				if why != "" {
					return fail("%s", why)
				}
				if d := differs(a.old, a.new); d != "" {
					if u.incremental(f) {
						c.debugf("%s says nothing: the last build compiled it without the rest of the module", filepath.Base(f))
						return nil
					}
					return fail("%s of %s differs from Gradle's", d, filepath.Base(f))
				}
				c.debugf("%s compiled like Gradle in %d ms", filepath.Base(f), ms(time.Since(t)))
				n++
				return nil
			}
			return nil
		}) != nil {
			return
		}
		if !again {
			break
		}
	}
	_ = c.step(ctx, func() error {
		if n == 0 && (disturbed || len(c.changed(c.scan())) > 0) {
			return errMismatch // tried again after the next Gradle build
		}
		if n == 0 {
			return fail("no file to compare with Gradle")
		}
		u.verified = true
		return nil
	})
}

func differs(a, b map[string][]byte) string {
	for rel := range a {
		if !bytes.Equal(a[rel], b[rel]) {
			return path.Base(rel)
		}
	}
	for rel := range b {
		if a[rel] == nil {
			return path.Base(rel)
		}
	}
	return ""
}

// exercise repeats compilations until the JVM's own compiler has seen the code: the first
// ones take several times longer than the later ones, and it keeps getting better for about
// 60. After 20 it goes slowly, and not while somebody is working. The results are thrown
// away.
func (c *FastCompiler) exercise(ctx context.Context) {
	t0 := time.Now()
	n := 0
	for n < 60 && time.Since(t0) < 10*time.Minute {
		if n >= 20 || !c.quiet(20*time.Second) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(1500 * time.Millisecond):
			}
			if !c.quiet(20 * time.Second) {
				continue
			}
		}
		n++
		if c.step(ctx, func() error {
			now := c.scan()
			var u *unit
			var f string
			for _, x := range c.units {
				if x.verified {
					if l := c.newest(x, now, 1); len(l) > 0 && (f == "" || now[l[0]].mtime.After(now[f].mtime)) {
						u, f = x, l[0]
					}
				}
			}
			if u == nil {
				return errMismatch
			}
			a, why, err := c.compile(ctx, u, u.together([]string{f}, now))
			if err != nil || why != "" {
				return errMismatch
			}
			a.restore()
			var files []string
			for rel := range a.old {
				files = append(files, filepath.Join(u.mirror, filepath.FromSlash(rel)))
			}
			_, _, _, err = c.dex(ctx, u, files)
			return err
		}) != nil {
			break
		}
		c.warmLiterals(ctx, nil, t0)
		if n == 20 {
			c.debugf("warmed up with %d compilations in %d ms", n, ms(time.Since(t0)))
		}
	}
}

// quiet reports whether nobody asked for a compilation in the last d.
func (c *FastCompiler) quiet(d time.Duration) bool {
	return c.wanted.Load() == 0 && time.Since(time.Unix(0, c.used.Load())) > d
}

// ---- Compiler --------------------------------------------------------------------------

// BeginInstall implements Compiler.
func (c *FastCompiler) BeginInstall() {
	c.lock()
	defer c.mu.Unlock()
	c.began = time.Now()
	if c.model == nil && c.off == "" {
		// known from an earlier session: the JVM starts while Gradle builds
		if m := cachedModel(c.G.Project, c.G.Module, c.Cache); m != nil {
			c.key = modelKey(c.G.Project)
			if c.useModel(m) {
				_ = c.start()
			}
		}
	}
	c.before = c.scan()
}

func (c *FastCompiler) lock() {
	c.wanted.Add(1)
	c.mu.Lock()
	c.wanted.Add(-1)
}

// Baseline implements Compiler.
func (c *FastCompiler) Baseline(ctx context.Context) error {
	c.lock()
	defer c.mu.Unlock()
	c.reported, c.must = map[string]Class{}, false
	if err := c.G.Baseline(ctx); err != nil {
		return err
	}
	if c.key != "" && c.key != modelKey(c.G.Project) {
		// other compiler arguments, maybe another compiler
		c.model, c.units, c.off, c.key, c.warm = nil, nil, "", "", nil
		if c.cancel != nil {
			c.cancel()
		}
		if c.jvm != nil {
			c.jvm.Close()
			c.jvm = nil
		}
	}
	now := c.scan()
	c.place(now)
	c.adopt(c.before, now)
	c.sync(now)
	c.describe()
	c.Live().installed(c.snapshot(), c.G.once)
	for _, u := range c.units {
		if u.dexed { // proven for the module: also right for the classes that are new
			var names []string
			for rel := range u.files {
				names = append(names, strings.TrimSuffix(rel, ".class"))
			}
			c.live.checked(names)
		}
	}
	if c.model != nil && c.off == "" && c.warm == nil {
		c.background()
	}
	return nil
}

// sync takes over the classes of a finished Gradle build.
func (c *FastCompiler) sync(now map[string]*source) {
	for _, u := range c.units {
		if u.why != "" {
			continue
		}
		if err := u.sync(now); err != nil {
			u.why = err.Error()
			c.Log(fmt.Sprintf("Gradle compiles %s: %s", u.Task, u.why))
		}
	}
}

// Prewarm implements Compiler. The JVM warms up in the background after it returns.
func (c *FastCompiler) Prewarm(ctx context.Context) error {
	c.lock()
	if c.model == nil && c.off == "" {
		c.setUp(ctx)
	}
	if c.off == "" && c.model != nil && (c.warm == nil || c.idle() && c.unverified()) {
		c.background()
	}
	c.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.G.Prewarm(ctx)
}

func (c *FastCompiler) unverified() bool {
	return slices.ContainsFunc(c.units, func(u *unit) bool { return u.why == "" && !u.verified })
}

// setUp asks Gradle how it compiles and takes over its classes.
func (c *FastCompiler) setUp(ctx context.Context) {
	c.key = modelKey(c.G.Project)
	m, err := loadModel(ctx, c.G.Gradle, c.G.Project, c.G.Module, c.Cache)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		c.debugf("%v", err)
		_ = c.disable("Gradle did not tell the compiler arguments")
		return
	}
	if !c.useModel(m) {
		return
	}
	seen := c.scanCache
	now := c.scan()
	for p, s := range now {
		// sources that only the model knows about, in directories of their own
		if _, ok := c.compiled[p]; !ok && seen[p] == nil && s.mtime.Before(c.began) {
			c.compiled[p] = s.sum
		}
	}
	c.place(now)
	if len(c.changed(now)) > 0 {
		// Asking Gradle may have compiled what was saved since the install: its classes are
		// no longer the baseline's, and only it can say which differ.
		c.must = true
		return
	}
	c.sync(now)
	c.describe()
	c.Live().installed(c.snapshot(), c.G.once)
}

// useModel makes the units of a model.
func (c *FastCompiler) useModel(m *buildModel) bool {
	if len(m.Kotlin) == 0 {
		return c.disable("the build has no Kotlin compile task") == nil
	}
	c.model = m
	if err := os.RemoveAll(c.work("")); err != nil {
		return c.disable(err.Error()) == nil
	}
	c.newUnits()
	if !slices.ContainsFunc(c.units, func(u *unit) bool { return u.why == "" }) {
		return c.disable("no module can use it") == nil
	}
	return true
}

// Initialized implements Compiler.
func (c *FastCompiler) Initialized(ctx context.Context, classes []Class) (reinstall, note string, err error) {
	c.lock()
	defer c.mu.Unlock()
	return c.G.Initialized(ctx, classes)
}

// Ready waits until the compiler can be used or is known to be of no use.
func (c *FastCompiler) Ready(ctx context.Context) {
	c.mu.Lock()
	warm := c.warm
	c.mu.Unlock()
	if warm != nil {
		select {
		case <-warm:
		case <-ctx.Done():
		}
	}
}

// Compile implements Compiler.
func (c *FastCompiler) Compile(ctx context.Context, _ []string) (*Output, error) {
	if c.Wait && c.warm != nil {
		select {
		case <-c.warm:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c.used.Store(time.Now().UnixNano())
	c.lock()
	defer c.mu.Unlock()
	// Cancelling a call ends the JVM, and a compilation takes less than a new one: only the
	// end of the session does that.
	var jvm context.Context
	if ctx.Value(background{}) != nil {
		jvm = context.WithoutCancel(ctx)
	} else {
		var end context.CancelFunc
		jvm, end = unlessStopped(ctx)
		defer end()
	}
	out, why, err := c.fast(jvm)
	if ctx.Err() != nil && ctx.Value(background{}) == nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if why == "" {
		return out, nil
	}
	if out, err = c.gradle(ctx); out == nil {
		out = &Output{} // for By and Why
	}
	out.By, out.Why = c.G.Name(), why
	if c.off == "" && c.model != nil && !c.must && c.idle() && (c.unverified() || !c.alive()) {
		c.background()
	}
	return out, err
}

// output is everything that differs from the baseline or did at some time since.
func (c *FastCompiler) output() *Output {
	out := &Output{code: c.snapshot()}
	for _, n := range c.Live().patchedClasses() {
		// a literal edit that the compiler has not seen: if the class is the installed one
		// for it, the process still needs an answer
		sig := "L" + n + ";"
		if _, known := c.reported[sig]; !known {
			if b, err := c.G.base(context.Background(), sig); err == nil && b != nil {
				c.reported[sig] = Class{Sig: sig, Dex: b}
			}
		}
	}
	for _, sig := range slices.Sorted(maps.Keys(c.reported)) {
		out.Classes = append(out.Classes, c.reported[sig])
	}
	return out
}

// report records the current version of a class.
func (c *FastCompiler) report(cl Class) {
	if _, known := c.reported[cl.Sig]; known || cl.Changed {
		c.reported[cl.Sig] = cl
	}
}

// gradle lets Gradle compile and takes over its result. Its answer covers everything that
// was compiled the fast way before, because Gradle never saw those classes: for it, the
// sources changed since its own last build.
func (c *FastCompiler) gradle(ctx context.Context) (*Output, error) {
	before := c.scan()
	c.useSplit()
	out, err := c.G.Compile(ctx, nil)
	var be *BuildError
	if err != nil && ctx.Err() == nil && !errors.As(err, &be) && c.G.Split != nil {
		c.debugf("%v; trying d8", err)
		c.G.Split = nil
		out, err = c.G.Compile(ctx, nil)
	}
	if err != nil {
		return nil, err // Gradle's class files are of no interest until a build succeeds
	}
	if out.Reinstall != "" {
		c.must = true // until the install, or until Gradle says that the edit was undone
		return out, nil
	}
	c.must = false
	now := c.scan()
	c.place(now)
	c.adopt(before, now)
	c.sync(now)
	c.describe()
	got := map[string]bool{}
	for _, cl := range out.Classes {
		got[cl.Sig] = true
		c.report(cl)
	}
	for sig := range c.reported {
		if got[sig] {
			continue
		}
		// only the fast compiler ever changed it, and that is undone
		b, err := c.G.base(ctx, sig)
		if err != nil {
			return nil, err
		}
		c.reported[sig] = Class{Sig: sig, Dex: b}
	}
	o := c.output()
	o.Warnings, o.CompileTime, o.DexTime = out.Warnings, out.CompileTime, out.DexTime
	if c.alive() && c.bg != nil {
		// the file that was just edited is the likeliest one to be edited next: this way
		// literal edits work in it before the whole module is checked
		bg := c.bg
		guard.Go(func() { c.checkEdited(bg) })
	}
	return o, nil
}

// checkEdited is checkDex for the classes that Gradle has just compiled.
func (c *FastCompiler) checkEdited(ctx context.Context) {
	for i, u := range c.units {
		if c.step(ctx, func() error {
			var part []string
			if i >= len(c.units) || c.units[i] != u || u.why != "" || c.must {
				return nil
			}
			for sig := range c.reported {
				n := strings.Trim(sig, "L;")
				if u.files[n+".class"] != nil && !c.Live().isChecked(n) {
					part = append(part, n+".class")
				}
			}
			if len(part) == 0 {
				return nil
			}
			return c.checkDex(ctx, u, part)
		}) != nil {
			return
		}
	}
}

// fast compiles the changed files itself. why != "" says why Gradle has to; nothing has
// changed then.
func (c *FastCompiler) fast(ctx context.Context) (_ *Output, why string, _ error) {
	switch {
	case c.off != "":
		return nil, "the fast compiler is off: " + c.off, nil
	case c.model == nil:
		return nil, "the fast compiler is not set up", nil
	case c.must:
		return nil, "the previous change is not installed", nil
	}
	t0 := time.Now()
	now := c.scan()
	files := c.changed(now)
	if len(files) == 0 {
		return c.output(), "", nil
	}
	edits := map[*unit][]string{}
	for _, f := range files {
		name, s := filepath.Base(f), now[f]
		u := c.unitOf(f)
		_, old := c.compiled[f]
		switch {
		case strings.HasSuffix(f, ".java"):
			why = name + " is Java"
		case s == nil:
			why = name + " was deleted"
		case !old:
			why = name + " is new"
		case u == nil:
			why = name + " belongs to no known compile task"
		case u.why != "":
			why = u.Task + ": " + u.why
		case !u.verified:
			why = "the fast compiler is still warming up"
		case s.inline:
			why = name + " declares inline functions, their code is copied into other files"
		case s.expect:
			why = name + " has expect declarations"
		case s.multifile:
			why = name + " is part of a multi-file class"
		case u.ambiguous(f, now):
			why = "the package has two files named " + name
		}
		if why != "" {
			return nil, why, nil
		}
		edits[u] = append(edits[u], f)
	}
	if !c.alive() {
		if !c.Wait {
			return nil, "the fast compiler starts again", nil
		}
		if c.start() != nil {
			return nil, "the fast compiler is off: " + c.off, nil
		}
	}
	if c.cold && !c.Wait {
		return nil, "the fast compiler is still warming up", nil
	}
	c.cold = false

	var done []*attempt
	committed := false
	defer func() {
		if !committed {
			for _, a := range done {
				a.restore()
			}
		}
	}()
	out := &Output{}
	result := map[string]Class{}
	for _, u := range c.units { // in the order of the build: dependencies first
		if edits[u] == nil {
			continue
		}
		t := time.Now()
		a, why, err := c.compile(ctx, u, u.together(edits[u], now))
		if err != nil || why != "" {
			return nil, why, err
		}
		done = append(done, a)
		out.Warnings = append(out.Warnings, a.warnings...)
		reinstall, why, err := a.compare()
		if err != nil || why != "" {
			return nil, why, err
		}
		if reinstall != "" {
			return &Output{Reinstall: reinstall, CompileTime: time.Since(t0)}, "", nil
		}
		out.CompileTime += time.Since(t)
		t = time.Now()
		var changed []string
		for rel, b := range a.new {
			if !bytes.Equal(b, a.old[rel]) {
				changed = append(changed, filepath.Join(a.out, filepath.FromSlash(rel)))
			}
		}
		if len(changed) > 0 {
			sort.Strings(changed)
			_, classes, why, err := c.dex(ctx, u, changed)
			if err != nil || why != "" {
				return nil, why, err
			}
			c.useSplit()
			for sig, b := range classes {
				if c.G.sigs[sig] == "" {
					return &Output{Reinstall: "new class " + ShortName(sig) + " (for example a new lambda)", CompileTime: time.Since(t0)}, "", nil
				}
				base, err := c.G.base(ctx, sig)
				if ctx.Err() != nil {
					return nil, "", ctx.Err()
				}
				if err != nil || base == nil {
					return nil, "the installed version of " + ShortName(sig) + " cannot be read", nil
				}
				result[sig] = Class{Sig: sig, Dex: b, Changed: !bytes.Equal(b, base)}
			}
		}
		out.DexTime += time.Since(t)
	}

	committed = true
	after := c.scan()
	for _, a := range done {
		if err := a.commit(after); err != nil {
			c.must = true // the mirror is broken: Gradle's next build replaces it
			return nil, err.Error(), nil
		}
	}
	for _, f := range files {
		if untouched(now[f], after[f]) {
			c.compiled[f] = after[f].sum
		} else {
			c.compiled[f] = [32]byte{} // saved again meanwhile: which version was it?
		}
	}
	for _, cl := range result {
		c.report(cl)
	}
	o := c.output()
	o.Warnings, o.CompileTime, o.DexTime = out.Warnings, out.CompileTime, out.DexTime
	return o, "", nil
}

// compare looks at what an edit did to the declarations: reinstall if ART can never swap
// it, why if other files may have to be compiled again.
func (a *attempt) compare() (reinstall, why string, err error) {
	for _, rel := range slices.Sorted(maps.Keys(a.new)) {
		if a.old[rel] == nil {
			return "new class " + strings.TrimSuffix(path.Base(rel), ".class") + " (for example a new lambda)", "", nil
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(a.new)) {
		if bytes.Equal(a.old[rel], a.new[rel]) {
			continue
		}
		o, err := classfile.Parse(a.old[rel])
		if err != nil {
			return "", "", err
		}
		n, err := classfile.Parse(a.new[rel])
		if err != nil {
			return "", "", err
		}
		if s := classfile.Structural(o, n); s != "" {
			return "structural change: " + s, "", nil
		}
		if why == "" && !classfile.SameABI(o, n) {
			why = "a declaration of " + path.Base(n.Name) + " changed, other files may depend on it"
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(a.old)) {
		if why == "" && a.new[rel] == nil {
			why = "the class " + strings.TrimSuffix(path.Base(rel), ".class") + " was removed"
		}
	}
	return "", why, nil
}
