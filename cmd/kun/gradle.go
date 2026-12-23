package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/build"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/emulator"
	"github.com/Azedevco/kun/internal/project"
	"github.com/Azedevco/kun/internal/source"
)

// workspace is a loaded project with its tools.
type workspace struct {
	*project.Project
	sdk string
}

func (c *cli) load(dir string) (*workspace, error) {
	root, err := project.FindRoot(dir)
	if err != nil {
		return nil, failf(exitSetup, "%v", err)
	}
	p, err := project.Load(root)
	if err != nil {
		return nil, failf(exitSetup, "%v", err)
	}
	return &workspace{p, project.FindSDK(root)}, nil
}

// app is the application module to work on.
func (c *cli) app(w *workspace, dir string) (project.Module, error) {
	if c.opt.Module == "" {
		if m, ok := w.Containing(dir); ok {
			return m, nil
		}
	}
	m, ok, err := w.Select(c.opt.Module)
	if err != nil {
		if c.opt.Module != "" {
			return m, failf(exitUsage, "%v", err)
		}
		return m, failf(exitSetup, "%v", err)
	}
	if !ok {
		var names []string
		for _, a := range w.Apps {
			names = append(names, a.Label())
		}
		i, err := c.choose("The project has several apps:", names)
		if errors.Is(err, errNoTTY) {
			return m, failf(exitUsage, "the project has several apps, choose one with --module: %s", strings.Join(names, ", "))
		}
		if err != nil {
			return m, err
		}
		m = w.Apps[i]
	}
	return m, nil
}

// gradle runs tasks quietly and reports compile errors and Gradle's own.
func (c *cli) gradle(ctx context.Context, w *workspace, label, serial, appID string, tasks ...string) (build.Outcome, error) {
	if project.FindJava() == "" {
		return build.Outcome{}, failf(exitSetup, "no Java found: install a JDK (17 or newer) and set JAVA_HOME (`kun doctor` checks everything)")
	}
	p := c.progress(label)
	defer p.stop()
	r := &build.Runner{Project: w.Project, Extra: c.extra, Task: p.set}
	if serial != "" {
		r.Env = append(r.Env, "ANDROID_SERIAL="+serial)
	}
	if os.Getenv("ANDROID_HOME") == "" && w.sdk != "" {
		r.Env = append(r.Env, "ANDROID_HOME="+w.sdk)
	}
	if c.opt.Verbose {
		raw := c.out
		if c.opt.JSON { // stdout is for the answer
			raw = c.err
		}
		r.Line = func(l string) { fmt.Fprintln(raw, l) }
	}
	start := time.Now()
	out, ok, err := r.Run(ctx, tasks...)
	p.stop()
	if err != nil {
		return out, err
	}
	if out.Diagnostics == nil {
		out.Diagnostics = []diag.Diagnostic{}
	}
	c.add("diagnostics", out.Diagnostics)
	c.add("duration_ms", time.Since(start).Milliseconds())
	for _, d := range out.Diagnostics {
		if d.Severity == "error" || c.opt.Verbose {
			c.say("%s", c.diagnostic(d))
		}
	}
	if ok {
		return out, nil
	}
	if n := diag.Errors(out.Diagnostics); n > 0 {
		return out, failf(exitFail, "%d error%s", n, plural(n))
	}
	msg := out.Text
	if h := build.Hint(msg, appID); h != "" {
		msg += "\nfix: " + h
	}
	return out, failf(exitFail, "%s failed: %s", label, msg)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// diagnostic is d in the form editors parse, with the severity coloured on a terminal.
func (c *cli) diagnostic(d diag.Diagnostic) string {
	d.File = short(d.File)
	s := d.String()
	color := yellow
	if d.Severity == "error" {
		color = red
	}
	return strings.Replace(s, d.Severity+": ", c.paint(color, d.Severity+":")+" ", 1)
}

// short is a path relative to the current directory when it is below that.
func short(p string) string {
	wd, err := os.Getwd()
	if err != nil || !filepath.IsAbs(p) {
		return p
	}
	for _, base := range []string{wd, resolved(wd)} {
		if rel, err := filepath.Rel(base, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return rel
		}
	}
	return p
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func since(t time.Time) string { return fmt.Sprintf("%.1f s", time.Since(t).Seconds()) }

func size(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func buildAPK(ctx context.Context, c *cli) error {
	w, err := c.load(c.dir())
	if err != nil {
		return err
	}
	variant := "debug"
	if c.opt.Release {
		variant = "release"
	}
	start := time.Now()
	if len(w.Apps) == 0 && c.opt.Module == "" { // plain Kotlin
		if _, err := c.gradle(ctx, w, "building", "", "", "assemble"); err != nil {
			return err
		}
		c.add("apks", []build.APK{})
		c.say("%s in %s", c.paint(green, "built "+w.Name), since(start))
		return nil
	}
	m, err := c.app(w, c.dir())
	if err != nil {
		return err
	}
	isApp := slices.ContainsFunc(w.Apps, func(a project.Module) bool { return a.Path == m.Path })
	task := "assemble"
	if isApp {
		task += strings.ToUpper(variant[:1]) + variant[1:]
	}
	if _, err := c.gradle(ctx, w, "building", "", m.AppID, m.Task(task)); err != nil {
		return err
	}
	apks := []build.APK{}
	if isApp {
		apks = build.APKs(w.Project, m, variant)
	}
	c.add("apks", apks)
	for _, a := range apks {
		note := ""
		if strings.Contains(filepath.Base(a.Path), "unsigned") {
			note = "; not signed, so it cannot be installed"
		}
		c.say("%s (%s%s)", short(a.Path), size(a.Bytes), note)
	}
	c.say("%s in %s", c.paint(green, "built "+m.Label()), since(start))
	return nil
}

func installOnly(ctx context.Context, c *cli) error {
	_, _, _, err := c.install(ctx)
	return err
}

// install puts the debug app on the device.
func (c *cli) install(ctx context.Context) (dev adb.Client, model, appID string, err error) {
	w, err := c.load(c.dir())
	if err != nil {
		return
	}
	m, err := c.app(w, c.dir())
	if err != nil {
		return
	}
	d, client, err := c.device(ctx, w.sdk, true)
	if err != nil {
		return
	}
	c.add("device", d.Serial)
	start := time.Now()
	if _, err = c.gradle(ctx, w, "installing", d.Serial, m.AppID, m.Task("installDebug")); err != nil {
		return
	}
	appID = m.AppID
	if info, ok := w.ReadAPKInfo(m); ok {
		appID = info.ApplicationID
	}
	c.add("app_id", appID)
	c.say("%s on %s in %s", c.paint(green, "installed "+appID), name(d), since(start))
	return client, name(d), appID, nil
}

func name(d adb.Device) string {
	if d.Model == d.Serial || d.Model == "" {
		return d.Serial
	}
	return d.Model + " (" + d.Serial + ")"
}

func runOnce(ctx context.Context, c *cli) error {
	client, _, appID, err := c.install(ctx)
	if err != nil {
		return err
	}
	if appID == "" {
		return failf(exitFail, "applicationId not found in the build script or the APK metadata")
	}
	if client.Launcher(ctx, appID) == "" && ctx.Err() == nil {
		return failf(exitFail, "%s is installed, but it has no launcher activity to start", appID)
	}
	if err := client.Launch(ctx, appID); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return failf(exitFail, "%v", err)
	}
	select { // time to crash in onCreate
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(500 * time.Millisecond):
	}
	if client.PID(ctx, appID) == "" && ctx.Err() == nil {
		return failf(exitFail, "%s was started but does not run any more; it probably crashed: kun logs --no-follow --level E", appID)
	}
	c.say("%s", c.paint(green, "started "+appID))
	return nil
}

func clean(ctx context.Context, c *cli) error {
	w, err := c.load(c.dir())
	if err != nil {
		return err
	}
	task := "clean"
	if c.opt.Module != "" {
		m, err := c.app(w, c.dir())
		if err != nil {
			return err
		}
		task = m.Task(task)
	}
	start := time.Now()
	if _, err := c.gradle(ctx, w, "cleaning", "", "", task); err != nil {
		return err
	}
	c.say("%s in %s", c.paint(green, "cleaned"), since(start))
	return nil
}

func runTests(ctx context.Context, c *cli) error {
	w, err := c.load(".")
	if err != nil {
		return err
	}
	var tasks []string
	unknown := []string{}
	if c.opt.Module != "" {
		m, ok, err := w.Select(c.opt.Module)
		if err != nil || !ok {
			return failf(exitUsage, "%v", err)
		}
		if tasks, ok = build.TestTask(w.Project, m); !ok {
			tasks = []string{m.Task("test")}
		}
	} else {
		for _, m := range w.Modules {
			if !build.HasTests(w.Project, m) {
				continue
			}
			t, ok := build.TestTask(w.Project, m)
			if !ok {
				unknown = append(unknown, m.Label())
			}
			tasks = append(tasks, t...)
		}
	}
	c.add("not_tested", unknown)
	report := build.TestReport{Failures: []build.Failure{}}
	if len(tasks) == 0 {
		c.add("tests", report)
		if len(unknown) > 0 {
			return failf(exitFail, "cannot tell how to test %s: name one with --module", strings.Join(unknown, ", "))
		}
		c.say("no tests: no module has a test source folder")
		return nil
	}
	args := []string{"--continue"} // all failures, not only those of the first module
	if len(c.args) > 0 {
		f := c.args[0]
		if !strings.Contains(f, "*") {
			f = "*" + f + "*"
		}
		script, err := lenientScript()
		if err != nil {
			return err
		}
		args = append(args, "--init-script", script)
		for _, t := range tasks {
			args = append(args, t, "--tests", f)
		}
	} else {
		args = append(args, tasks...)
	}

	// Failed tests are reported from their results, not as Gradle's "There were failing tests".
	out, runErr := c.gradle(ctx, w, "testing", "", "", args...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	report = build.Results(w.Project, out.Tasks, &source.Index{Root: w.Root})
	c.add("tests", report)
	for _, f := range report.Failures {
		where := diag.Diagnostic{File: f.File, Line: f.Line, Severity: "error", Message: f.Class + "." + f.Name + ": " + f.Message}
		c.say("%s", c.diagnostic(where))
	}
	if len(unknown) > 0 {
		c.say("%s", c.paint(yellow, "not tested (cannot tell how): "+strings.Join(unknown, ", ")+"; name one with --module"))
	}
	sum := fmt.Sprintf("%d test%s, %d failed, %d skipped", report.Total, plural(report.Total), report.Failed, report.Skipped)
	switch {
	case report.Failed > 0:
		if diag.Errors(out.Diagnostics) > 0 {
			sum += "; other modules did not compile"
		}
		return failf(exitFail, "%s", sum)
	case runErr != nil:
		return runErr
	case report.Total == 0 && len(c.args) > 0:
		return failf(exitFail, "no test matches %q", c.args[0])
	}
	ran := slices.ContainsFunc(tasks, func(t string) bool {
		s, ok := out.Tasks[":"+strings.TrimPrefix(t, ":")]
		return ok && s == ""
	})
	if !ran && report.Total > 0 {
		sum += " (unchanged since the last run)"
	}
	c.say("%s", c.paint(green, sum))
	return nil
}

func lenientScript() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "kun", "lenient-tests.init.gradle")
	if b, err := os.ReadFile(p); err == nil && string(b) == build.LenientTests {
		return p, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	return p, os.WriteFile(p, []byte(build.LenientTests), 0o600)
}

// device picks the device to work on. It never guesses between several. start allows to
// boot the emulator that was named.
func (c *cli) device(ctx context.Context, sdk string, start bool) (adb.Device, adb.Client, error) {
	path := project.FindADB(sdk)
	no := func(format string, args ...any) (adb.Device, adb.Client, error) {
		return adb.Device{}, adb.Client{}, failf(exitSetup, format, args...)
	}
	if path == "" {
		return no("adb not found: install the Android SDK platform-tools and set ANDROID_HOME (`kun doctor` checks everything)")
	}
	list, err := adb.Devices(ctx, path)
	if err != nil {
		return no("%v", err)
	}
	use := func(d adb.Device) (adb.Device, adb.Client, error) {
		switch d.State {
		case "device":
			return d, adb.Client{Path: path, Serial: d.Serial}, nil
		case "unauthorized":
			return no("%s is not authorized: accept the USB debugging question on its screen", d.Serial)
		}
		return no("%s is %s (see `kun doctor`)", d.Serial, d.State)
	}
	want := c.opt.Device
	if want == "" {
		want = os.Getenv("ANDROID_SERIAL")
	}
	if want != "" {
		for _, d := range list {
			if d.Serial == want {
				return use(d)
			}
		}
		if !slices.Contains(project.AVDs(), want) {
			return no("device %q is not connected (see `kun devices`)", want)
		}
		m, err := manager(sdk, path)
		if err != nil {
			return adb.Device{}, adb.Client{}, err
		}
		running, err := m.Running(ctx)
		if err != nil {
			return no("%v", err)
		}
		for _, r := range running {
			if r.AVD == want {
				return adb.Device{Serial: r.Serial, State: "device", Model: want}, adb.Client{Path: path, Serial: r.Serial}, nil
			}
		}
		if !start {
			return no("the emulator %s does not run: kun emulator start %s", want, want)
		}
		i, err := c.startEmulator(ctx, m, want, false)
		if err != nil {
			return adb.Device{}, adb.Client{}, err
		}
		return adb.Device{Serial: i.Serial, State: "device", Model: want}, adb.Client{Path: path, Serial: i.Serial}, nil
	}
	var ready []adb.Device
	var names []string
	for _, d := range list {
		if d.Ready() {
			ready = append(ready, d)
			names = append(names, name(d))
		}
	}
	switch {
	case len(ready) == 1:
		return use(ready[0])
	case len(ready) == 0 && len(list) > 0:
		return use(list[0])
	case len(ready) == 0:
		if a := project.AVDs(); len(a) > 0 {
			return no("no device is connected; start an emulator with --device NAME: %s", strings.Join(a, ", "))
		}
		return no("no device is connected (see `kun doctor`)")
	}
	i, err := c.choose("Several devices are connected:", names)
	if errors.Is(err, errNoTTY) {
		return adb.Device{}, adb.Client{}, failf(exitUsage, "several devices are connected, choose one with --device: %s", strings.Join(names, ", "))
	}
	if err != nil {
		return adb.Device{}, adb.Client{}, err
	}
	return use(ready[i])
}

func manager(sdk, adbPath string) (*emulator.Manager, error) {
	dir, err := emulator.DefaultDir()
	return &emulator.Manager{ADB: adbPath, Bin: project.FindEmulator(sdk), Dir: dir}, err
}

func (c *cli) startEmulator(ctx context.Context, m *emulator.Manager, avd string, headless bool) (emulator.Instance, error) {
	p := c.progress("starting " + avd)
	defer p.stop()
	i, err := m.Start(ctx, avd, headless)
	if err != nil && ctx.Err() == nil {
		return i, failf(exitFail, "%v", err)
	}
	return i, err
}
