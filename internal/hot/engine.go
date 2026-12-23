// Package hot is the hot-reload engine: Android Studio's "Apply Changes" without the IDE.
//
//  1. make dex of the edited sources: if only literals changed, by patching them into the
//     classes that run (live.go), else with a Compiler
//  2. replace the classes in the process over a debugger connection that stays open (link.go)
//  3. re-render Compose through the Recomposer's hot-reload hooks, or restart the activity
//  4. after a patch, compile for real in the background and compare (Check)
//
// What ART cannot redefine in place (new classes and lambdas, added or removed methods and
// fields, changed signatures), resource / manifest / Gradle changes and changed classes
// that are not loaded yet fall back to a full installDebug + launch.
package hot

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/helper"
	"github.com/Azedevco/kun/internal/jdwp"
	"github.com/Azedevco/kun/internal/project"
)

// Mode is what a job does after compiling.
type Mode int

const (
	Apply   Mode = iota // swap the code, re-render
	Restart             // swap the code, recreate the activity
	Install             // full installDebug + launch
)

func (m Mode) String() string { return [...]string{"apply", "restart", "install"}[m] }

// Outcomes of a job.
const (
	Swapped      = "swapped"         // the new code runs in the existing process
	Restarted    = "restarted"       // same, and the activity was recreated
	Installed    = "installed"       // installed and launched
	NoChange     = "no_change"       // the device already runs this code
	CompileError = "compile_error"   // see Diagnostics; the running app is untouched
	NotRunning   = "app_not_running" // automatic apply only
	NotInstalled = "not_installed"   // automatic apply before a successful install
	Failed       = "failed"
	Cancelled    = "cancelled"
)

// Timings of a job in milliseconds; a step that did not run is 0.
type Timings struct {
	Total      int64 `json:"total_ms"`
	Compile    int64 `json:"compile_ms,omitempty"`
	Dex        int64 `json:"dex_ms,omitempty"`
	Swap       int64 `json:"swap_ms,omitempty"`
	Recompose  int64 `json:"recompose_ms,omitempty"`
	Restart    int64 `json:"restart_ms,omitempty"`
	Install    int64 `json:"install_ms,omitempty"`
	Launch     int64 `json:"launch_ms,omitempty"`
	SaveToLive int64 `json:"save_to_live_ms,omitempty"` // file save seen → new code running
}

// Result of a job.
type Result struct {
	Action      string            `json:"action"` // the requested mode
	Outcome     string            `json:"outcome"`
	OK          bool              `json:"ok"`
	Auto        bool              `json:"auto"`               // triggered by a save
	Reason      string            `json:"reason,omitempty"`   // why it was a reinstall / why it failed
	Note        string            `json:"note,omitempty"`     // e.g. the screen was not re-rendered
	Classes     []string          `json:"classes,omitempty"`  // swapped classes
	Compiler    string            `json:"compiler,omitempty"` // "literal", or which Compiler made the dex
	Fallback    string            `json:"fallback,omitempty"` // why the fast compiler was not used
	Skipped     []Skipped         `json:"skipped,omitempty"`  // the faster ways and why they were not used
	Remember    string            `json:"remember,omitempty"` // what happened to `remember` state
	Verify      string            `json:"verify,omitempty"`   // "pending": a Verified follows
	Timings     Timings           `json:"timings"`
	Errors      int               `json:"errors,omitempty"` // number of errors in Diagnostics
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
}

// Skipped is a faster way that a job could not take.
type Skipped struct {
	Compiler string `json:"compiler"`
	Reason   string `json:"reason"`
}

// Literal is the Compiler of results that were made by patching constants.
const Literal = "literal"

// Verified is the outcome of compiling after literal edits.
type Verified struct {
	Outcome     string            `json:"outcome"`
	Compiler    string            `json:"compiler,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Classes     []string          `json:"classes,omitempty"` // corrected classes
	Remember    string            `json:"remember,omitempty"`
	Timings     Timings           `json:"timings"`
	Errors      int               `json:"errors,omitempty"`
	Diagnostics []diag.Diagnostic `json:"-"`
	// Reinstall: the compiler's code cannot be swapped in, an apply is needed.
	Reinstall bool `json:"-"`
}

// ErrStopped is the cause for cancelling a job whose session goes on.
var ErrStopped = helper.ErrStopped

// unlessStopped is ctx without that cause: for what must not end halfway.
func unlessStopped(ctx context.Context) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		if !errors.Is(context.Cause(ctx), ErrStopped) {
			cancel()
		}
	})
	return out, func() { stop(); cancel() }
}

// background marks the context of a Check.
type background struct{}

// Outcomes of Verified, besides CompileError and Failed.
const (
	Confirmed = "confirmed" // the compiler made the same code
	Corrected = "corrected" // it did not: its code runs now
)

// Request is one job.
type Request struct {
	Mode  Mode
	Auto  bool      // caused by a save: never starts the app when it is not running
	Files []string  // files saved since the last successful compile; nil = unknown
	Since time.Time // when the save was seen; zero if not caused by one

	start time.Time
}

// literalCompiler is a Compiler that knows the class files it makes.
type literalCompiler interface {
	Compiler
	Live() *live
	// Ready waits while the compiler warms up.
	Ready(ctx context.Context)
}

// Engine applies code to one app on one device. Do must not be called concurrently with
// itself; TryLiteral and Check may be called at any time.
type Engine struct {
	ADB      adb.Client
	Project  *project.Project
	Module   project.Module
	Gradle   *Gradle
	Compiler Compiler
	AppID    string // corrected from the APK's metadata after each install

	Log   func(text string)  // progress for people
	Phase func(phase string) // "installing", "launching", "preparing", "compiling", "swapping"
	// Report is called when a job's outcome is decided. After an install that is before
	// the preparations for the next apply, which are part of the same Do.
	Report func(Result)

	work   sync.Mutex // compiling and installing: a job or a Check
	mu     sync.Mutex // cancel
	cancel context.CancelFunc

	device    sync.Mutex // everything below, held during each push
	print     *fingerprinter
	apk       string              // where the device keeps the APK of our install; "" = unknown
	installed map[string][32]byte // resources and scripts of the installed APK
	baseline  bool                // the device runs what the compiler has as its baseline
	link      *link
	idle      *time.Timer // closes link
	process   process     // the one that swapped is about
	// what the process runs instead of the APK's code, by the hash of the compiled dex; gone
	// when the process is. unknownDex: something else.
	swapped map[string][32]byte
	pushes  int // counts the literal ones
}

var unknownDex [32]byte

// A process has one debugger connection: after this long without an edit it is free for
// others. The next edit connects again.
const linkIdle = 10 * time.Minute

func ms(d time.Duration) int64 { return d.Milliseconds() }

// Do runs one job to its end and returns its result.
func (e *Engine) Do(ctx context.Context, req Request) Result {
	req.start = time.Now()
	res := Result{Action: req.Mode.String(), Auto: req.Auto, Compiler: e.Compiler.Name()}
	e.do(ctx, req, &res)
	if ctx.Err() != nil && !res.OK {
		res.Outcome, res.Reason, res.Diagnostics = Cancelled, "", nil
	}
	if res.Outcome != Installed { // an install reports before its preparations
		e.finish(req, &res)
	}
	return res
}

func (e *Engine) finish(req Request, res *Result) {
	now := time.Now()
	res.Timings.Total = ms(now.Sub(req.start))
	if !req.Since.IsZero() && (res.Outcome == Swapped || res.Outcome == Restarted || res.Outcome == Installed) {
		res.Timings.SaveToLive = ms(now.Sub(req.Since))
	}
	res.Errors = diag.Errors(res.Diagnostics)
	e.Report(*res)
}

func (e *Engine) live() *live {
	if c, ok := e.Compiler.(literalCompiler); ok {
		return c.Live()
	}
	return nil
}

// begin takes over the compiler, from a Check if one runs.
func (e *Engine) begin() (end func()) {
	e.mu.Lock()
	if e.cancel != nil {
		e.cancel()
	}
	e.mu.Unlock()
	e.work.Lock()
	return e.work.Unlock
}

func (e *Engine) do(ctx context.Context, req Request, res *Result) {
	if req.Mode == Apply && e.literal(ctx, req, res) == "" {
		return
	}
	if ctx.Err() != nil {
		return
	}
	defer e.begin()()
	if req.Mode == Install {
		e.install(ctx, req, res, "")
		return
	}
	e.device.Lock()
	baseline, resource := e.baseline, ""
	if baseline {
		// resources, manifest and build scripts need a new APK
		resource = changedFile(e.installed, e.fingerprint())
	}
	e.device.Unlock()
	if !baseline {
		if req.Auto {
			res.Outcome, res.Reason = NotInstalled, "the app was not installed in this session yet"
			return
		}
		e.install(ctx, req, res, "what the device runs is unknown (no install in this session)")
		return
	}
	if resource != "" {
		e.install(ctx, req, res, resource+" changed")
		return
	}

	e.Phase("compiling")
	out, unlock, err := e.compile(ctx, res)
	if err != nil {
		e.buildFailed(err, res)
		return
	}
	reason := e.push(ctx, req, out, res)
	unlock()
	if reason != "" {
		res.Classes, res.Remember = nil, ""
		e.install(ctx, req, res, reason)
	}
}

// compile compiles the current sources. The device is locked when it returns without an
// error: the result is about what runs there now.
func (e *Engine) compile(ctx context.Context, res *Result) (out *Output, unlock func(), err error) {
	for {
		e.device.Lock()
		pushes := e.pushes
		e.device.Unlock()
		out, err := e.Compiler.Compile(ctx, nil)
		if out != nil && out.By != "" {
			res.Compiler, res.Fallback = out.By, out.Why
			if len(res.Skipped) == 0 || res.Skipped[len(res.Skipped)-1].Compiler != e.Compiler.Name() {
				res.Skipped = append(res.Skipped, Skipped{e.Compiler.Name(), out.Why})
			}
		}
		if err != nil {
			return nil, nil, err
		}
		res.Timings.Compile += ms(out.CompileTime)
		res.Timings.Dex += ms(out.DexTime)
		res.Diagnostics = out.Warnings
		e.device.Lock()
		if e.pushes == pushes {
			return out, e.device.Unlock, nil
		}
		e.device.Unlock() // a literal edit was applied meanwhile: this is older
	}
}

// push brings the process to a compiled state. reinstall says why that is not possible.
// The device is locked.
func (e *Engine) push(ctx context.Context, req Request, out *Output, res *Result) (reinstall string) {
	if out.Reinstall != "" {
		return out.Reinstall
	}
	// the process may have ended a moment ago, and a new one started
	reinstall, lost := e.pushOnce(ctx, req, out, res)
	if lost && ctx.Err() == nil {
		res.Reason, res.Classes = "", nil
		reinstall, _ = e.pushOnce(ctx, req, out, res)
	}
	return reinstall
}

func (e *Engine) pushOnce(ctx context.Context, req Request, out *Output, res *Result) (reinstall string, lost bool) {
	err := e.attach(ctx)
	if ctx.Err() != nil {
		return "", false
	}
	if errors.Is(err, errForeign) {
		return err.Error(), false
	}
	todo := e.pending(out.Classes)
	if err == nil && e.link == nil {
		switch {
		case !req.Auto:
			return "the app is not running", false
		case len(todo) == 0:
			res.Outcome, res.OK = NoChange, true
		default:
			res.Outcome, res.Reason = NotRunning, e.AppID+" is not running"
		}
		return "", false
	}
	if len(todo) == 0 {
		if l := e.live(); l != nil && err == nil {
			l.settled(out.code, nil)
		}
		res.Outcome, res.OK = NoChange, true
		if req.Mode == Restart {
			e.restart(ctx, res)
		}
		return "", false
	}
	failed := func(err error) (string, bool) {
		lost := errors.Is(err, jdwp.ErrLost) && !errors.Is(err, jdwp.ErrSilent)
		if ctx.Err() != nil {
			return "", false
		}
		if req.Auto {
			// e.g. another debugger is attached: do not restart the app behind the user's back
			res.Outcome, res.Reason = Failed, err.Error()
			return "", lost
		}
		return err.Error(), lost
	}
	if err != nil {
		return failed(err)
	}
	p := e.adapt(ctx, todo, out, req.Mode == Apply)
	if p.reinstall != "" {
		return p.reinstall, false
	}
	if len(p.classes)+len(p.lines) > 0 {
		e.Phase("swapping")
	}
	never, err := e.send(ctx, p, req.Mode == Apply, res)
	if err != nil {
		if never {
			return err.Error(), false
		}
		return failed(err)
	}
	for _, c := range todo {
		e.swapped[c.Sig] = sha256.Sum256(c.Dex)
	}
	res.Outcome, res.OK = Swapped, true
	if len(p.classes)+len(p.lines) == 0 {
		res.Outcome = NoChange
	}
	if req.Mode == Restart {
		e.restart(ctx, res)
	}
	return "", false
}

// adapt decides what to send of compiled classes.
func (e *Engine) adapt(ctx context.Context, todo []Class, out *Output, render bool) *push {
	p := &push{classes: todo, all: true, raw: true}
	if l := e.live(); l != nil {
		p = l.adapt(ctx, todo, out.code)
	}
	if p.raw {
		var err error
		if p.reinstall, p.note, err = e.Compiler.Initialized(ctx, todo); err != nil {
			p.reinstall = "the changed code cannot be compared with the installed one: " + err.Error()
		}
	}
	if !render && p.reinstall == "" && len(p.classes) > 0 {
		p.all = true // the activity starts again
	}
	return p
}

// attach makes sure that there is a connection to the running process. link is nil
// without an error if the app does not run.
func (e *Engine) attach(ctx context.Context) error {
	if e.link.alive() {
		return nil
	}
	e.link.close()
	e.link = nil
	p, err := findProcess(ctx, e.ADB, e.AppID)
	if err != nil {
		return err
	}
	if p != e.process {
		// a new process runs the APK's code again, if it is still ours: every install, also
		// of the same file, puts it into a directory with a new name
		if p.pid != "" && e.apk != "" {
			if now := apkPath(ctx, e.ADB, e.AppID); now != "" && now != e.apk {
				return errForeign
			}
		}
		e.process, e.swapped = p, map[string][32]byte{}
		if l := e.live(); l != nil {
			l.restarted()
		}
	}
	if p.pid == "" {
		return nil
	}
	l, err := connect(ctx, e.ADB, e.AppID, p)
	if err != nil {
		return err
	}
	e.link = l
	return nil
}

var errForeign = errors.New("the app on the device was not installed by this session")

// apkPath is where the package manager keeps the app, "" if it does not say.
func apkPath(ctx context.Context, c adb.Client, appID string) string {
	out, err := shellOutput(ctx, c, "pm path "+appID)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(l, "package:"); ok && strings.HasSuffix(p, "/base.apk") {
			return p
		}
	}
	return ""
}

// send pushes code into the process. never means that ART cannot take this change in
// place.
func (e *Engine) send(ctx context.Context, p *push, render bool, res *Result) (never bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	ctx, cancel := unlessStopped(ctx) // the app is stopped meanwhile, its code half exchanged
	defer cancel()
	if e.idle == nil {
		e.idle = time.AfterFunc(linkIdle, e.release)
	}
	e.idle.Reset(linkIdle)
	code, err := e.link.apply(ctx, p, render, &res.Timings)
	for _, c := range p.classes {
		res.Classes = append(res.Classes, ShortName(c.Sig))
	}
	if !code {
		var je *jdwp.Error
		var nl notLoaded
		switch {
		case errors.As(err, &nl):
			return true, err
		case errors.As(err, &je) && !p.half:
			// refused as a whole: the process runs what it ran
			if why := e.artReason(ctx); why != "" {
				e.Log("ART: " + why)
			}
			if je.Structural() {
				return true, fmt.Errorf("structural change: %s", jdwp.ErrorText(je.Code))
			}
			return false, err
		}
		if !p.sent {
			return false, err
		}
		// nobody knows how far it came
		for _, c := range append(p.classes, p.lines...) {
			e.swapped[c.Sig] = unknownDex
		}
		if p.done != nil {
			p.done(false)
		}
		return false, err
	}
	if p.done != nil {
		p.done(true)
	}
	if err != nil {
		res.Note = "the screen was not re-rendered (" + err.Error() + "): the new code runs the next time it is called; restart the activity to see it now"
	} else if render {
		res.Remember = p.remember()
	}
	if res.Note == "" {
		res.Note = p.note
	}
	return false, nil
}

// release gives the debugger connection of an idle app free.
func (e *Engine) release() {
	e.device.Lock()
	defer e.device.Unlock()
	e.link.close()
	e.link = nil
}

// Installed reports whether the device is known to run an APK that this Engine installed.
func (e *Engine) Installed() bool {
	e.device.Lock()
	defer e.device.Unlock()
	return e.baseline
}

// Close ends the connection to the app; it runs on.
func (e *Engine) Close() {
	e.begin()()
	if e.idle != nil {
		e.idle.Stop()
	}
	e.release()
}

// ---- literal edits ---------------------------------------------------------------------

// TryLiteral applies the current sources if they differ only in literals from what runs.
// It takes a few milliseconds if they do not, and does not wait for a build that runs.
// done is false if a job has to do it, or if there is nothing to do because the process
// runs these sources (same). The result goes only to the caller.
func (e *Engine) TryLiteral(ctx context.Context, req Request) (res Result, done, same bool) {
	req.start = time.Now()
	res = Result{Action: req.Mode.String(), Auto: req.Auto, Compiler: Literal}
	if why := e.literal(ctx, req, &res); why != "" {
		return res, false, why == nothing
	}
	now := time.Now()
	res.Timings.Total = ms(now.Sub(req.start))
	if !req.Since.IsZero() {
		res.Timings.SaveToLive = ms(now.Sub(req.Since))
	}
	return res, true, false
}

// literal is the fast path. why is "" if it did the job.
func (e *Engine) literal(ctx context.Context, req Request, res *Result) (why string) {
	l := e.live()
	if l == nil {
		return "off"
	}
	defer func() {
		if why != "" && why != nothing {
			res.Skipped = append(res.Skipped, Skipped{Literal, why})
		}
	}()
	e.device.Lock()
	defer e.device.Unlock()
	if !e.baseline {
		return "the app was not installed in this session yet"
	}
	if f := changedFile(e.installed, e.fingerprint()); f != "" {
		return f + " changed"
	}
	var p *push
	var try Result
	var made int64
	for again := true; ; again = false {
		// the connection first: what has to be patched depends on the process
		if err := e.attach(ctx); err != nil {
			return err.Error()
		}
		if e.link == nil {
			return "the app is not running"
		}
		t := time.Now()
		if p, why = l.patch(ctx); why != "" {
			return why
		}
		if p == nil {
			return nothing
		}
		made, try = ms(time.Since(t)), Result{}
		_, err := e.send(ctx, p, true, &try)
		if err == nil {
			break
		}
		// the process may have ended a moment ago, and a new one started
		if p.sent || !again || !errors.Is(err, jdwp.ErrLost) || errors.Is(err, jdwp.ErrSilent) {
			return "it was not accepted: " + err.Error()
		}
	}
	e.pushes++
	for _, c := range p.classes {
		e.swapped[c.Sig] = unknownDex // not what any compiler has made
	}
	res.Compiler, res.Outcome, res.OK, res.Verify = Literal, Swapped, true, "pending"
	res.Classes, res.Note, res.Remember = try.Classes, try.Note, try.Remember
	res.Timings = try.Timings
	res.Timings.Compile = made
	return ""
}

const nothing = "nothing changed"

// Check compiles the current sources after literal edits and corrects the process if the
// patched code is not what the compiler makes. nil: there is nothing to say, because
// nothing is unverified, or a job or another edit came in between.
func (e *Engine) Check(ctx context.Context) *Verified {
	c, ok := e.Compiler.(literalCompiler)
	if !ok || !c.Live().unverified() {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.Ready(ctx)
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()
	e.work.Lock()
	defer e.work.Unlock()
	if ctx.Err() != nil || !c.Live().unverified() {
		return nil // a job took over
	}
	start := time.Now()
	var res Result
	// a cancelled call would end the compiler's JVM: only Gradle can be interrupted
	out, unlock, err := e.compile(context.WithValue(ctx, background{}, true), &res)
	v := &Verified{Outcome: Confirmed, Compiler: res.Compiler, Diagnostics: res.Diagnostics}
	if v.Compiler == "" {
		v.Compiler = c.Name()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		e.buildFailed(err, &res)
		v.Outcome, v.Reason, v.Diagnostics = res.Outcome, res.Reason, res.Diagnostics
		v.Errors = diag.Errors(v.Diagnostics)
		return v
	}
	defer unlock()
	if !c.Live().unverified() || ctx.Err() != nil {
		return nil // the process ended
	}
	v.Timings = res.Timings
	defer func() { v.Timings.Total = ms(time.Since(start)) }()
	if out.Reinstall != "" {
		v.Outcome, v.Reason, v.Reinstall = Failed, out.Reinstall, true
		return v
	}
	if !e.link.alive() {
		err := e.attach(ctx)
		if errors.Is(err, errForeign) {
			v.Outcome, v.Reason, v.Reinstall = Failed, err.Error(), true
			return v
		}
		if err != nil || e.link == nil || !c.Live().unverified() {
			return nil
		}
	}
	todo := e.pending(out.Classes)
	p := e.adapt(ctx, todo, out, true)
	if p.reinstall != "" {
		v.Outcome, v.Reason, v.Reinstall = Failed, p.reinstall, true
		return v
	}
	wrong := len(p.classes) > 0
	if _, err := e.send(ctx, p, true, &res); err != nil {
		v.Outcome, v.Reason = Failed, err.Error()
		return v
	}
	for _, c := range todo {
		e.swapped[c.Sig] = sha256.Sum256(c.Dex)
	}
	if wrong {
		v.Outcome, v.Classes, v.Remember = Corrected, res.Classes, res.Remember
		v.Reason = "the compiler made other code than the literal edit"
	}
	v.Timings.Swap, v.Timings.Recompose = res.Timings.Swap, res.Timings.Recompose
	return v
}

// pending are the classes whose code differs from what the process runs right now: the
// last swapped version if there was one, else the APK's.
func (e *Engine) pending(classes []Class) (todo []Class) {
	for _, c := range classes {
		if h, ok := e.swapped[c.Sig]; ok {
			if h != sha256.Sum256(c.Dex) {
				todo = append(todo, c)
			}
		} else if c.Changed {
			todo = append(todo, c)
		}
	}
	return
}

func (e *Engine) fingerprint() map[string][32]byte {
	if e.print == nil {
		e.print = &fingerprinter{project: e.Project, module: e.Module}
	}
	return e.print.sum()
}

func (e *Engine) buildFailed(err error, res *Result) {
	res.Outcome, res.Reason = Failed, err.Error()
	var be *BuildError
	if errors.As(err, &be) {
		res.Diagnostics, res.Reason = be.Diagnostics, be.Text
		if diag.Errors(be.Diagnostics) > 0 {
			res.Outcome = CompileError
		}
	}
}

func (e *Engine) restart(ctx context.Context, res *Result) {
	t := time.Now()
	_, err := e.ADB.RestartActivity(ctx, e.AppID)
	res.Timings.Restart = ms(time.Since(t))
	if err != nil {
		res.Outcome, res.OK, res.Reason = Failed, false, "the activity could not be restarted: "+err.Error()
		return
	}
	res.Outcome = Restarted
}

// install is installDebug + launch + baseline; reason != "" means it is the fallback of an
// apply.
func (e *Engine) install(ctx context.Context, req Request, res *Result, reason string) {
	res.Reason, res.Diagnostics = reason, nil
	res.Compiler = "gradle"
	if reason != "" {
		e.Log("cannot hot swap: " + reason + "; reinstalling")
	}
	e.Phase("installing")
	// Taken before the build: a file saved while Gradle runs may or may not be in the APK,
	// so it has to count as changed.
	e.device.Lock()
	print := e.fingerprint()
	hashes := e.print.cache
	e.device.Unlock()
	e.Compiler.BeginInstall()
	t := time.Now()
	warnings, err := e.Gradle.Run(ctx, e.Module.Task("installDebug"))
	res.Timings.Install = ms(time.Since(t))
	if err != nil {
		if ctx.Err() != nil {
			e.device.Lock()
			e.baseline = false // maybe installed, maybe not
			e.device.Unlock()
			return
		}
		e.buildFailed(err, res) // nothing was installed: the baseline is still right
		return
	}
	ctx, cancel := unlessStopped(ctx) // only the start of the app is left
	defer cancel()
	res.Diagnostics = warnings
	e.device.Lock()
	e.print.settle(print, hashes)
	e.installed = print
	e.link.close()
	e.link, e.process, e.swapped = nil, process{}, map[string][32]byte{}
	if info, ok := e.Project.ReadAPKInfo(e.Module); ok {
		e.AppID = info.ApplicationID
	}
	e.apk = apkPath(ctx, e.ADB, e.AppID)
	berr := e.Compiler.Baseline(ctx)
	e.baseline = berr == nil
	e.device.Unlock()

	e.Phase("launching")
	if e.AppID == "" {
		res.Outcome, res.Reason = Failed, "applicationId not found in the build script or the APK metadata"
		return
	}
	t = time.Now()
	if err := e.ADB.Launch(ctx, e.AppID); err != nil {
		res.Outcome, res.Reason = Failed, "installed, but not started: "+err.Error()
		return
	}
	res.Timings.Launch = ms(time.Since(t))
	res.Outcome, res.OK = Installed, true
	if berr != nil {
		res.Note = "hot reload is not available: " + berr.Error()
	}
	e.finish(req, res)
	if berr != nil {
		return
	}
	// while the user looks at the app
	e.Phase("preparing")
	if err := e.Compiler.Prewarm(ctx); err != nil && ctx.Err() == nil {
		// typically a half-finished edit; the apply queued by that save reports it
		e.Log("preparing the first apply failed (it will just be slower)")
	}
}

// artReason is what ART logged about a refused redefinition.
func (e *Engine) artReason(ctx context.Context) string {
	out, _ := e.ADB.Output(ctx, "logcat", "-d", "-t", "300")
	if i := strings.LastIndex(out, "FAILURE TO REDEFINE"); i >= 0 {
		s, _, _ := strings.Cut(out[i:], "\n")
		return s
	}
	return ""
}

// Running is the app's process id, "" if it does not run.
func (e *Engine) Running(ctx context.Context) string { return e.ADB.PID(ctx, e.AppID) }
