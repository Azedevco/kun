package hot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/dex"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/proc"
	"github.com/Azedevco/kun/internal/project"
)

// Gradle runs the project's own Gradle.
type Gradle struct {
	Root string
	// Env is added to the environment. ANDROID_SERIAL must be in it: installDebug installs
	// on every connected device otherwise.
	Env    []string
	Output func(line string) // every output line; may be nil
}

func (g *Gradle) command() []string {
	if runtime.GOOS == "windows" {
		if p := filepath.Join(g.Root, "gradlew.bat"); isFile(p) {
			return []string{p}
		}
		return []string{"gradle"}
	}
	p := filepath.Join(g.Root, "gradlew")
	fi, err := os.Stat(p)
	switch {
	case err != nil:
		return []string{"gradle"}
	case fi.Mode()&0o111 == 0: // lost in a zip or a checkout from Windows
		return []string{"sh", p}
	}
	return []string{p}
}

// Run executes tasks and returns the parsed warnings; a failure is a *BuildError.
func (g *Gradle) Run(ctx context.Context, tasks ...string) ([]diag.Diagnostic, error) {
	argv := append(g.command(), tasks...)
	argv = append(argv, "--console=plain")
	if g.Output != nil {
		g.Output("$ " + strings.Join(argv, " "))
	}
	c := proc.Command(ctx, argv[0], argv[1:]...)
	c.Dir = g.Root
	c.Env = append(os.Environ(), g.Env...)
	var p diag.Parser
	var tail []string
	code, err := proc.Lines(c, func(l string) {
		if g.Output != nil {
			g.Output(l)
		}
		p.Line(l)
		if l != "" {
			if tail = append(tail, l); len(tail) > 15 {
				tail = tail[1:]
			}
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if code == 0 {
		return p.Diagnostics(), nil
	}
	if code == -1 && err != nil {
		return nil, &BuildError{Text: fmt.Sprintf("cannot run %s: %v", argv[0], err)}
	}
	be := &BuildError{Diagnostics: p.Diagnostics(), Text: p.Failure()}
	if be.Text == "" {
		be.Text = strings.Join(tail, "\n") // e.g. the wrapper could not download Gradle
	}
	return nil, be
}

// Dex archive directories below <module>/build/intermediates. "libdex" = the merged dex of
// the app's *library* project modules (one classes.dex per package bucket): a Kotlin
// Multiplatform `shared` module built with com.android.kotlin.multiplatform.library is
// dexed there, not in sub_project_dex_archive.
var dexAreas = map[string]string{
	"project_dex_archive":     "project_dex_archive/debug",
	"sub_project_dex_archive": "sub_project_dex_archive/debug",
	"mixed_scope_dex_archive": "mixed_scope_dex_archive/debug",
	libdex:                    "dex/debug/mergeLibDexDebug",
}

const libdex = "libdex"

// above this many changed archives a reinstall is quicker (and more certain) than a swap
const maxSwapArchives = 300

// GradleCompiler lets Gradle do everything: `dexBuilderDebug` compiles incrementally and
// dexes with AGP's own D8. Running our own d8 over the .class files does not work: it
// desugars lambdas differently from AGP's bundled D8, and ART then refuses the class.
//
// The per-class dex archives are compared with a copy taken right after the install, and
// the changed ones (a class together with its synthetic lambdas) are split with
// `d8 --intermediate --file-per-class`, which leaves unchanged classes byte-identical.
type GradleCompiler struct {
	Gradle  *Gradle
	Project *project.Project
	Module  project.Module
	D8      string
	Work    string // private directory for the snapshot and the split files
	// Split separates the classes of dex files in a warm JVM; nil or an error means that d8
	// has to be started for it.
	Split func(ctx context.Context, minAPI int, files []string) (map[string][]byte, error)

	minAPI    int
	hasLibdex bool  // the APK has library-module dex: mergeLibDexDebug has to run too
	once      *once // what the installed code computed when its classes were loaded
	touched   map[string]*archive
	bases     map[string]*pieces
	sigs      map[string]string // class → the baseline archive that defines it
}

// archive is a dex archive that differed from the baseline at least once.
type archive struct {
	sum     [32]byte
	tool    string
	classes []Class // the version with content sum
}

// pieces are the separate classes of an archive. Two D8 versions do not give the same
// bytes, so only pieces made by the same tool can be compared.
type pieces struct {
	tool    string
	classes map[string][]byte
}

func (c *GradleCompiler) Name() string { return "gradle" }
func (c *GradleCompiler) Close() error { return nil }

// BeginInstall implements Compiler. Gradle itself knows what it compiled.
func (c *GradleCompiler) BeginInstall() {}

func (c *GradleCompiler) areaDir(area string) string {
	return filepath.Join(c.Project.Root, c.Module.Dir, "build", "intermediates", filepath.FromSlash(dexAreas[area]))
}

func (c *GradleCompiler) baseFile(key string) string {
	return filepath.Join(c.Work, "base", filepath.FromSlash(key))
}

func (c *GradleCompiler) currentFile(key string) string {
	area, rel, _ := strings.Cut(key, "/")
	return filepath.Join(c.areaDir(area), filepath.FromSlash(rel))
}

// archives lists "<area>/<path>" of all .dex and .jar outputs, sorted.
func (c *GradleCompiler) archives() []string {
	var out []string
	for area := range dexAreas {
		dir := c.areaDir(area)
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || !(strings.HasSuffix(p, ".dex") || strings.HasSuffix(p, ".jar")) {
				return nil
			}
			rel, _ := filepath.Rel(dir, p)
			out = append(out, area+"/"+filepath.ToSlash(rel))
			return nil
		})
	}
	sort.Strings(out)
	return out
}

// Baseline copies the dex archives that were just installed.
func (c *GradleCompiler) Baseline(ctx context.Context) error {
	c.touched, c.bases, c.sigs = map[string]*archive{}, map[string]*pieces{}, map[string]string{}
	c.hasLibdex = false
	c.minAPI = c.Project.MinSDK(c.Module)
	if info, ok := c.Project.ReadAPKInfo(c.Module); ok && info.MinSDK > 0 {
		c.minAPI = info.MinSDK
	}
	if err := os.RemoveAll(c.Work); err != nil {
		return err
	}
	keys := c.archives()
	if len(keys) == 0 {
		return fmt.Errorf("no dex archives in %s (is there a debug build type without flavors?)", filepath.Join(c.Project.Root, c.Module.Dir, "build", "intermediates"))
	}
	var code []dex.Class
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.HasPrefix(k, libdex+"/") {
			c.hasLibdex = true
		}
		b, err := os.ReadFile(c.currentFile(k))
		if err != nil {
			return err
		}
		if strings.HasSuffix(k, ".dex") {
			l, err := dex.Code(b)
			if err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			for _, x := range l {
				c.sigs[x.Sig] = k
			}
			code = append(code, l...)
		}
		dst := c.baseFile(k)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
	}
	c.once = newOnce(code)
	return nil
}

// Initialized implements Compiler.
func (c *GradleCompiler) Initialized(ctx context.Context, classes []Class) (reinstall, note string, err error) {
	return c.once.compiled(ctx, classes, c.base)
}

func (c *GradleCompiler) tasks() []string {
	t := []string{c.Module.Task("dexBuilderDebug")}
	if c.hasLibdex {
		t = append(t, c.Module.Task("mergeLibDexDebug"))
	}
	return t
}

// Prewarm runs the apply's exact task list once: Gradle stores a configuration cache entry
// per task list, and the first apply would pay several seconds for that.
func (c *GradleCompiler) Prewarm(ctx context.Context) error {
	_, err := c.Gradle.Run(ctx, c.tasks()...)
	return err
}

// Compile implements Compiler. Gradle finds the changed files itself.
func (c *GradleCompiler) Compile(ctx context.Context, _ []string) (*Output, error) {
	t0 := time.Now()
	warnings, err := c.Gradle.Run(ctx, c.tasks()...)
	if err != nil {
		return nil, err
	}
	out := &Output{Warnings: warnings, CompileTime: time.Since(t0)}
	t1 := time.Now()
	defer func() { out.DexTime = time.Since(t1) }()

	current := map[string][]byte{}
	for _, k := range c.archives() {
		cur, err := os.ReadFile(c.currentFile(k))
		if err != nil {
			return nil, err
		}
		base, err := os.ReadFile(c.baseFile(k))
		added := errors.Is(err, fs.ErrNotExist)
		if err != nil && !added {
			return nil, err
		}
		same := !added && bytes.Equal(cur, base)
		if same && c.touched[k] == nil {
			continue
		}
		switch {
		case !same && strings.HasSuffix(k, ".jar"):
			out.Reinstall = "a dex jar changed"
			return out, nil
		case added:
			out.Reinstall = "new class file " + classOfArchive(k)
			return out, nil
		}
		// new classes inside the archive (a new lambda is one) need no d8 to be seen
		if n, err := newClass(cur, base); err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		} else if n != "" {
			out.Reinstall = "new class " + ShortName(n) + " (for example a new lambda)"
			return out, nil
		}
		current[k] = cur
	}
	if len(current) > maxSwapArchives {
		out.Reinstall = fmt.Sprintf("%d class files changed", len(current))
		return out, nil
	}
	if err := c.split(ctx, current); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for k := range current {
		for _, cl := range c.touched[k].classes {
			if !seen[cl.Sig] {
				seen[cl.Sig] = true
				out.Classes = append(out.Classes, cl)
			}
		}
	}
	sort.Slice(out.Classes, func(i, j int) bool { return out.Classes[i].Sig < out.Classes[j].Sig })
	return out, nil
}

// newClass is a class defined in cur but not in base, "" if there is none.
func newClass(cur, base []byte) (string, error) {
	cs, err := dex.Classes(cur)
	if err != nil {
		return "", err
	}
	bs, err := dex.Classes(base)
	if err != nil {
		return "", err
	}
	had := map[string]bool{}
	for _, s := range bs {
		had[s] = true
	}
	for _, s := range cs {
		if !had[s] {
			return s, nil
		}
	}
	return "", nil
}

// split brings c.touched[k].classes up to date for all current archives. Archives whose
// content did not change since their last split are not split again.
func (c *GradleCompiler) split(ctx context.Context, current map[string][]byte) error {
	var todo, files []string
	for k, b := range current {
		if a := c.touched[k]; a == nil || a.sum != sha256.Sum256(b) || c.bases[k] == nil || c.bases[k].tool != a.tool {
			todo = append(todo, k)
			files = append(files, c.currentFile(k))
		}
	}
	if len(todo) == 0 {
		return nil
	}
	// two JVMs side by side if there is no warm one: the snapshot half is needed only once
	// per archive
	baseErr := make(chan error, 1)
	go func() { baseErr <- c.splitBases(ctx, todo) }()
	cur, tool, err := c.pieces(ctx, "cur", files)
	if berr := <-baseErr; err == nil {
		err = berr
	}
	if err != nil {
		return err
	}
	for _, k := range todo {
		if c.bases[k].tool != tool { // the warm JVM ended between the two
			return errors.New("the dex tools changed during the build, try again")
		}
		sigs, err := dex.Classes(current[k])
		if err != nil {
			return err
		}
		a := &archive{sum: sha256.Sum256(current[k]), tool: tool}
		for _, sig := range sigs {
			now, base := cur[sig], c.bases[k].classes[sig]
			if now == nil || base == nil {
				return fmt.Errorf("d8 output: %s is missing", sig)
			}
			a.classes = append(a.classes, Class{Sig: sig, Dex: now, Changed: !bytes.Equal(now, base)})
		}
		c.touched[k] = a
	}
	return nil
}

// splitBases separates the snapshot's versions of archives, once per tool.
func (c *GradleCompiler) splitBases(ctx context.Context, keys []string) error {
	var todo, files []string
	for _, k := range keys {
		if b := c.bases[k]; b == nil || b.tool != c.tool() {
			todo = append(todo, k)
			files = append(files, c.baseFile(k))
		}
	}
	if len(todo) == 0 {
		return nil
	}
	all, tool, err := c.pieces(ctx, "base", files)
	if err != nil {
		return err
	}
	for _, k := range todo {
		c.bases[k] = &pieces{tool, map[string][]byte{}}
	}
	for sig, b := range all {
		if p := c.bases[c.sigs[sig]]; p != nil {
			p.classes[sig] = b
		}
	}
	return nil
}

// base is a class as it is in the APK; nil if it is not there.
func (c *GradleCompiler) base(ctx context.Context, sig string) ([]byte, error) {
	k, ok := c.sigs[sig]
	if !ok {
		return nil, nil
	}
	if err := c.splitBases(ctx, []string{k}); err != nil {
		return nil, err
	}
	return c.bases[k].classes[sig], nil
}

const (
	toolWarm = "warm"
	toolD8   = "d8"
)

func (c *GradleCompiler) tool() string {
	if c.Split != nil {
		return toolWarm
	}
	return toolD8
}

func (c *GradleCompiler) pieces(ctx context.Context, name string, files []string) (map[string][]byte, string, error) {
	if split := c.Split; split != nil {
		m, err := split(ctx, c.minAPI, files)
		return m, toolWarm, err
	}
	m, err := c.runD8(ctx, filepath.Join(c.Work, "split", name), files)
	return m, toolD8, err
}

func (c *GradleCompiler) runD8(ctx context.Context, dir string, files []string) (map[string][]byte, error) {
	if c.D8 == "" {
		return nil, errors.New("d8 not found: install Android SDK build-tools (sdkmanager \"build-tools;36.0.0\")")
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	args := []string{"--debug", "--intermediate", "--min-api", strconv.Itoa(c.minAPI), "--file-per-class", "--output", dir}
	var tail []string
	code, err := proc.Lines(proc.Command(ctx, c.D8, append(args, files...)...), func(l string) {
		if tail = append(tail, l); len(tail) > 10 {
			tail = tail[1:]
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if code != 0 {
		return nil, fmt.Errorf("d8 failed (%v): %s", err, strings.Join(tail, "\n"))
	}
	out := map[string][]byte{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".dex") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, strings.TrimSuffix(p, ".dex"))
		out["L"+filepath.ToSlash(rel)+";"] = b
		return nil
	})
	return out, err
}

// classOfArchive: "<area>/dexBuilderDebug/out/com/x/Foo.dex" → "com.x.Foo".
func classOfArchive(key string) string {
	if _, s, ok := strings.Cut(key, "/out/"); ok {
		key = s
	}
	return strings.ReplaceAll(strings.TrimSuffix(key, ".dex"), "/", ".")
}

// ShortName: "Lcom/x/Foo;" → "Foo".
func ShortName(sig string) string {
	s := strings.TrimSuffix(strings.TrimPrefix(sig, "L"), ";")
	return s[strings.LastIndexByte(s, '/')+1:]
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
