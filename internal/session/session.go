// Package session is one running kun: it ties device, engine, file watcher, mirror,
// app log and the clients (terminal keys, JSON on stdin, control socket) together.
package session

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/hot"
	"github.com/Azedevco/kun/internal/mirror"
	"github.com/Azedevco/kun/internal/project"
	"github.com/Azedevco/kun/internal/term"
	"github.com/Azedevco/kun/internal/watch"
)

// Options of a session.
type Options struct {
	Version    string
	Dir        string
	Device     string
	Module     string
	NoMirror   bool
	NoWatch    bool
	Compiler   string // "auto", "fast" or "gradle"; "" = auto
	JSON       bool
	Verbose    bool
	ScrcpyArgs []string
	In         *os.File
	Out        *os.File
}

// Values of Options.Compiler.
const (
	CompilerAuto   = "auto"   // the warm compiler as soon as it is ready, else Gradle
	CompilerFast   = "fast"   // the same, but wait for it to be ready
	CompilerGradle = "gradle" // always Gradle
)

// Session is one running kun. All fields below "loop" belong to the goroutine that
// runs loop; other goroutines hand it functions with post.
type Session struct {
	opt     Options
	project *project.Project
	module  project.Module
	sdk     string
	model   string // of the device
	adb     adb.Client
	bus     bus
	mirror  *mirror.Mirror
	logcat  logcat
	started chan struct{} // closed when loop takes commands
	engine  *hot.Engine
	quit    context.CancelFunc
	// quitEarly: quit by a command before a device was there; what that broke is no error
	quitEarly atomic.Bool
	posts     chan func()
	cleanup   []func()

	mu    sync.Mutex // state shared with readers on other goroutines
	state string
	app   string
	// serial is adb.Serial once a device is chosen
	serial string
	last   *hot.Result

	// loop
	installed bool // an install succeeded in this session
	ready     bool // the device is connected
	running   *job
	pending   *job
	dirty     []string // files saved since the last successful compile
	// literal edits, see saved
	trying    bool            // the engine tries one
	deferred  *watch.Batch    // saved meanwhile
	announced map[string]bool // files of this burst that a saved event was sent for
	applied   bool            // something of this burst was applied
	errors    bool            // the last list of diagnostics was not empty
	checking  bool            // a Check runs
	recheck   bool            // it has to run again
}

// job is a request together with everybody who waits for its result.
type job struct {
	req      hot.Request
	waiters  []func(hot.Result)
	cancel   context.CancelCauseFunc
	reported atomic.Bool // its result is out; what follows are preparations
}

// Run runs a session until ctx ends, the user quits or stdin closes in JSON mode. It
// returns the process exit code.
func Run(ctx context.Context, opt Options) int {
	ctx, quit := context.WithCancel(ctx)
	defer quit()
	s := &Session{opt: opt, quit: quit, posts: make(chan func(), 64), started: make(chan struct{}), mirror: &mirror.Mirror{}}
	tty := !opt.JSON && term.IsTerminal(opt.In)
	if opt.JSON {
		s.bus.add(&jsonSink{w: opt.Out})
	} else {
		s.bus.add(&human{w: opt.Out, verbose: opt.Verbose, keys: tty,
			color: term.IsTerminal(opt.Out) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"})
	}
	err := s.run(ctx, tty)
	for i := len(s.cleanup) - 1; i >= 0; i-- {
		s.cleanup[i]()
	}
	if err != nil && !errors.Is(err, context.Canceled) && !(ctx.Err() != nil && s.quitEarly.Load()) {
		s.bus.emit(errorEvent{err.Error()})
		s.bus.emit(byeEvent{})
		return 1
	}
	s.bus.emit(byeEvent{})
	return 0
}

func (s *Session) run(ctx context.Context, tty bool) error {
	root, err := project.FindRoot(s.opt.Dir)
	if err != nil {
		return err
	}
	if s.project, err = project.Load(root); err != nil {
		return err
	}

	// one reader for the whole life of stdin: prompts and keys take from the same place
	var keys chan byte
	if tty {
		keys = make(chan byte)
		guard.Go(func() { readBytes(s.opt.In, keys) })
	}
	ask := func(ctx context.Context, q string, opts []string) (int, error) {
		if !tty {
			return 0, errNoTTY
		}
		return prompt(ctx, s.opt.Out, keys, q, opts)
	}
	if err := s.chooseModule(ctx, ask); err != nil {
		return err
	}
	s.app = s.module.AppID

	l, unlock, err := listen(root)
	if err != nil {
		return err
	}
	s.cleanup = append(s.cleanup, unlock)
	// at once: choosing or booting a device can take minutes
	guard.Go(func() { s.serve(ctx, l) })

	s.sdk = project.FindSDK(root)
	s.adb.Path = project.FindADB(s.sdk)
	if s.adb.Path == "" {
		return errors.New("adb not found: install the Android SDK platform-tools and set ANDROID_HOME (`kun doctor` checks everything)")
	}
	if project.FindJava() == "" {
		return errors.New("no Java found: install a JDK (17 or newer) and set JAVA_HOME (`kun doctor` checks everything)")
	}
	s.mirror.Path = mirror.Find()
	s.mirror.ADB = s.adb.Path
	s.mirror.Extra = s.opt.ScrcpyArgs
	s.mirror.Title = s.project.Name + " - kun"
	s.mirror.OnState = func(st, detail string) { s.bus.emit(mirrorEvent{st, detail}) }
	s.mirror.Output = func(line string) { s.bus.emit(logEvent{"debug", "scrcpy", line}) }

	s.bus.emit(helloEvent{"kun", s.opt.Version, os.Getpid(), s.info()})
	s.setState(StateStarting)

	want := s.opt.Device
	if want == "" {
		want = os.Getenv("ANDROID_SERIAL")
	}
	dev, err := s.chooseDevice(ctx, want, ask)
	if err != nil {
		return err
	}
	s.adb.Serial = dev.Serial
	s.mu.Lock()
	s.serial = dev.Serial
	s.mu.Unlock()
	s.mirror.Serial = dev.Serial
	s.model = dev.Model
	s.ready = true
	s.bus.emit(deviceEvent{Status: "ready", Serial: dev.Serial, Model: dev.Model})

	if err := s.newEngine(); err != nil {
		return err
	}
	if project.FindD8(s.sdk) == "" {
		s.warn("d8 not found (Android SDK build-tools): every change will be a full reinstall")
	}

	// before the install, so that no save is missed while Gradle works
	var batches <-chan watch.Batch
	if !s.opt.NoWatch {
		batches, err = watch.Start(ctx, root, watch.Options{Also: hot.Inputs(s.project, s.module), Logf: func(f string, a ...any) { s.warn(fmt.Sprintf(f, a...)) }})
		if err != nil {
			return err
		}
	}

	if tty {
		restore, resume, err := term.Keys(s.opt.In)
		if err == nil {
			defer restore()
			guard.OnCrash(restore)
			onContinue(ctx, resume)
		}
	}
	close(s.started)
	if s.opt.JSON {
		guard.Go(func() {
			s.readCommands(ctx, newScanner(s.opt.In), &jsonSinkClient{jsonSink{w: s.opt.Out}, &s.bus})
			s.quit() // the editor went away
		})
	}

	defer s.mirror.Stop()
	defer s.logcat.stop()
	s.mirror.DeviceReady(true)
	if !s.opt.NoMirror {
		s.mirror.Start()
	}
	s.request(ctx, hot.Request{Mode: hot.Install}, nil)
	s.loop(ctx, batches, keys)

	s.setState(StateStopping)
	s.finishRunning()
	return nil
}

func (s *Session) loop(ctx context.Context, batches <-chan watch.Batch, keys <-chan byte) {
	devices := adb.Track(ctx, s.adb.Path)
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-s.posts:
			f()
		case b, ok := <-batches:
			if !ok {
				batches = nil
				continue
			}
			s.saved(ctx, b)
		case list, ok := <-devices:
			if !ok {
				devices = nil
				continue
			}
			s.devicesChanged(ctx, list)
		case k, ok := <-keys:
			if !ok {
				keys = nil
				continue
			}
			s.key(ctx, k)
		}
	}
}

// finishRunning waits for the cancelled job so that Gradle and adb are not left behind.
func (s *Session) finishRunning() {
	deadline := time.After(6 * time.Second)
	for s.running != nil {
		select {
		case f := <-s.posts:
			f()
		case <-deadline:
			return
		}
	}
}

func (s *Session) post(ctx context.Context, f func()) {
	select {
	case s.posts <- f:
	case <-ctx.Done():
	}
}

func (s *Session) newEngine() error {
	work, err := hot.WorkDir(s.project.Root)
	if err != nil {
		return err
	}
	// The snapshot is worthless after this session: somebody else may install meanwhile.
	s.cleanup = append(s.cleanup, func() { _ = os.RemoveAll(work) })
	g := &hot.Gradle{
		Root: s.project.Root,
		Env:  []string{"ANDROID_SERIAL=" + s.adb.Serial},
		Output: func(l string) {
			s.bus.emit(logEvent{"debug", "gradle", l})
			if strings.HasPrefix(l, "Starting a Gradle Daemon") && strings.Contains(l, "busy") {
				s.bus.emit(logEvent{"info", "gradle", "Gradle is busy with another build and starts a second process for this one: that can take a minute"})
			}
		},
	}
	if os.Getenv("ANDROID_HOME") == "" && s.sdk != "" {
		g.Env = append(g.Env, "ANDROID_HOME="+s.sdk)
	}
	gradle := &hot.GradleCompiler{Gradle: g, Project: s.project, Module: s.module, D8: project.FindD8(s.sdk), Work: work}
	note := func(t string) { s.bus.emit(logEvent{"info", "hot", t}) }
	var compiler hot.Compiler = gradle
	if s.opt.Compiler != CompilerGradle {
		compiler = &hot.FastCompiler{
			G: gradle, Java: project.FindJava(), Cache: filepath.Dir(work), Wait: s.opt.Compiler == CompilerFast,
			Log: note, Debug: func(t string) { s.bus.emit(logEvent{"debug", "compiler", t}) },
		}
	}
	s.engine = &hot.Engine{
		ADB: s.adb, Project: s.project, Module: s.module, Gradle: g, AppID: s.module.AppID,
		Compiler: compiler,
		Log:      note,
		Phase:    s.setState,
	}
	s.cleanup = append(s.cleanup, func() { _ = s.engine.Compiler.Close() }, s.engine.Close)
	return nil
}

func (s *Session) chooseModule(ctx context.Context, ask askFunc) error {
	if s.opt.Module == "" {
		if m, ok := s.project.Containing(s.opt.Dir); ok {
			s.module = m
			return nil
		}
	}
	m, ok, err := s.project.Select(s.opt.Module)
	if err != nil {
		return err
	}
	if !ok {
		var opts []string
		for _, a := range s.project.Apps {
			opts = append(opts, a.Label()+" ("+a.AppID+")")
		}
		i, err := ask(ctx, "The project has several apps:", opts)
		if errors.Is(err, errNoTTY) {
			return fmt.Errorf("the project has several apps, choose one with --module: %s", strings.Join(opts, ", "))
		}
		if err != nil {
			return err
		}
		m = s.project.Apps[i]
	}
	s.module = m
	return nil
}

// ---- jobs ------------------------------------------------------------------------------

// request queues a job. Jobs never overlap; whatever arrives while one runs is merged into
// exactly one more.
func (s *Session) request(ctx context.Context, req hot.Request, done func(hot.Result)) {
	j := &job{req: req}
	if done != nil {
		j.waiters = append(j.waiters, done)
	}
	if p := s.pending; p != nil {
		p.req.Mode = max(p.req.Mode, req.Mode)
		p.req.Auto = p.req.Auto && req.Auto
		if p.req.Since.IsZero() {
			p.req.Since = req.Since
		}
		p.waiters = append(p.waiters, j.waiters...)
	} else {
		s.pending = j
	}
	s.next(ctx)
}

func (s *Session) next(ctx context.Context) {
	if s.running != nil || s.pending == nil || ctx.Err() != nil {
		return
	}
	j := s.pending
	s.pending = nil
	s.running = j
	jctx, cancel := context.WithCancelCause(ctx)
	j.cancel = cancel
	if !s.installed {
		// the first build failed (or was cancelled): the save that fixes it installs
		j.req.Mode = hot.Install
	}
	if len(s.dirty) > 0 {
		j.req.Files = append([]string(nil), s.dirty...)
	}
	taken := len(s.dirty)
	guard.Go(func() {
		s.engine.Report = func(r hot.Result) { s.report(r, j) }
		r := s.engine.Do(jctx, j.req)
		known := s.engine.Installed()
		done := func() {
			cancel(nil)
			s.running = nil
			if r.Outcome == hot.Cancelled && !known {
				s.installed = false // an install was cut short: the next job starts with one
			}
			switch r.Outcome {
			case hot.Installed:
				s.installed = true
				s.dirty = s.dirty[taken:]
			case hot.Swapped, hot.Restarted, hot.NoChange, hot.NotRunning:
				s.dirty = s.dirty[taken:]
			}
			if r.Verify != "" {
				s.verifySoon(ctx)
			}
			s.next(ctx)
			if s.running == nil && ctx.Err() == nil {
				s.idle()
			}
		}
		s.posts <- done // also after ctx ended: finishRunning waits for it
	})
}

func (s *Session) idle() {
	if s.ready {
		s.setState(StateWatching)
	} else {
		s.setState(StateWaitingDevice)
	}
}

// report publishes a job's result; it runs on the job's goroutine.
func (s *Session) report(r hot.Result, j *job) {
	j.reported.Store(true)
	s.mu.Lock()
	s.app = s.engine.AppID
	s.last = &r
	s.mu.Unlock()
	// a list replaces the previous one: an empty list tells the editor that all is well
	if r.Compiler == hot.Literal {
		s.clearDiagnostics()
	} else if r.OK || r.Outcome == hot.NotRunning || len(r.Diagnostics) > 0 {
		list := r.Diagnostics
		if list == nil {
			list = make([]diag.Diagnostic, 0)
		}
		s.diagnostics(list)
	}
	ev := r
	ev.Diagnostics = nil
	s.bus.emit(resultEvent{ev})
	for _, w := range j.waiters {
		w(r)
	}
}

func (s *Session) diagnostics(list []diag.Diagnostic) {
	s.mu.Lock()
	s.errors = diag.Errors(list) > 0
	s.mu.Unlock()
	s.bus.emit(diagnosticsEvent{list})
}

// clearDiagnostics: a literal edit was applied, so nothing else is different from what was
// compiled last. The warnings of that time still hold, errors do not.
func (s *Session) clearDiagnostics() {
	s.mu.Lock()
	had := s.errors
	s.mu.Unlock()
	if had {
		s.diagnostics([]diag.Diagnostic{})
	}
}

// saved handles a batch of saved files. Edits of literals are tried at once, also while a
// job runs, with the first file and again when the burst is over; everything else becomes
// a job then.
func (s *Session) saved(ctx context.Context, b watch.Batch) {
	var files []string
	for _, f := range b.Files {
		if hot.Affects(s.project, s.module, f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return
	}
	b.Files = files
	if !s.ready {
		if !b.Early {
			s.announce(files)
			s.announced = nil
			s.dirty = append(s.dirty, files...) // applied when the device is back
		}
		return
	}
	if s.trying {
		if n := s.deferred; n != nil {
			b.Early = b.Early && n.Early
			b.Files, b.First = append(n.Files, b.Files...), n.First
		}
		s.deferred = &b
		return
	}
	s.trying = true
	guard.Go(func() {
		r, done, same := s.engine.TryLiteral(ctx, hot.Request{Mode: hot.Apply, Auto: true, Since: b.First})
		s.post(ctx, func() {
			s.trying = false
			if done || !b.Early {
				s.announce(b.Files)
			}
			if done {
				s.report(r, &job{})
				s.verifySoon(ctx)
			}
			s.applied = s.applied || done
			if !b.Early {
				if !done && !(same && s.applied) {
					s.dirty = append(s.dirty, b.Files...)
					s.request(ctx, hot.Request{Mode: hot.Apply, Auto: true, Since: b.First}, nil)
				}
				s.announced, s.applied = nil, false
			}
			if n := s.deferred; n != nil {
				s.deferred = nil
				s.saved(ctx, *n)
			}
		})
	})
}

// announce emits a saved event for the files that had none in this burst.
func (s *Session) announce(files []string) {
	var list []string
	for _, f := range files {
		if !s.announced[f] {
			if s.announced == nil {
				s.announced = map[string]bool{}
			}
			s.announced[f] = true
			list = append(list, f)
		}
	}
	if len(list) > 0 {
		s.bus.emit(savedEvent{list})
	}
}

// how long after a literal edit it is compiled: the next one may follow at once
const checkDelay = 350 * time.Millisecond

// verifySoon compiles in the background what literal edits have changed.
func (s *Session) verifySoon(ctx context.Context) {
	if s.checking {
		s.recheck = true
		return
	}
	s.checking = true
	guard.Go(func() {
		select {
		case <-time.After(checkDelay):
		case <-ctx.Done():
			return
		}
		v := s.engine.Check(ctx)
		s.post(ctx, func() {
			s.checking = false
			if v != nil {
				if len(v.Diagnostics) > 0 {
					s.diagnostics(v.Diagnostics)
				}
				s.bus.emit(verifiedEvent{*v})
				if v.Reinstall && s.ready {
					s.request(ctx, hot.Request{Mode: hot.Apply, Auto: true}, nil)
				}
			}
			if s.recheck {
				s.recheck = false
				s.verifySoon(ctx)
			}
		})
	})
}

func (s *Session) devicesChanged(ctx context.Context, list []adb.Device) {
	ready := false
	for _, d := range list {
		if d.Serial == s.adb.Serial && d.Ready() {
			ready = true
		}
	}
	if ready == s.ready {
		return
	}
	s.ready = ready
	if !ready {
		s.mirror.DeviceReady(false)
		s.bus.emit(deviceEvent{Status: "lost", Serial: s.adb.Serial})
		if s.running == nil {
			s.idle()
		}
		return
	}
	guard.Go(func() {
		// a rebooted device is listed long before it is usable
		wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		if s.adb.WaitBoot(wctx) != nil {
			return
		}
		s.post(ctx, func() {
			if !s.ready {
				return // gone again
			}
			s.mirror.DeviceReady(true)
			s.bus.emit(deviceEvent{Status: "ready", Serial: s.adb.Serial, Model: s.model})
			if s.running == nil {
				s.idle()
			}
			if len(s.dirty) > 0 && !s.opt.NoWatch {
				s.request(ctx, hot.Request{Mode: hot.Apply, Auto: true}, nil)
			}
		})
	})
}

// ---- clients ---------------------------------------------------------------------------

func (s *Session) key(ctx context.Context, k byte) {
	run := func(cmd string) {
		s.command(ctx, command{Cmd: cmd}, func(r replyEvent) {
			if r.Error != "" {
				s.warn(r.Error)
			}
		})
	}
	switch k {
	case 'r':
		run("apply")
	case 'R':
		run("restart")
	case 'i':
		run("reinstall")
	case 's':
		run("mirror")
	case 'l':
		run("logcat")
	case 'q', 3, 4: // also Ctrl+C / Ctrl+D as characters
		s.quit()
	case 'h', '?':
		fmt.Fprintln(s.opt.Out, keyHelp)
	case '\n', '\r':
		fmt.Fprintln(s.opt.Out)
	}
}

// command executes a command on the loop goroutine. reply is called exactly once, maybe
// much later and on another goroutine.
func (s *Session) command(ctx context.Context, c command, reply func(replyEvent)) {
	re := replyEvent{ID: c.ID, Cmd: c.Cmd}
	ok := func() { re.OK = true; reply(re) }
	fail := func(t string) { re.Error = t; reply(re) }
	mode := hot.Apply
	switch c.Cmd {
	case "apply":
	case "restart":
		mode = hot.Restart
	case "reinstall":
		mode = hot.Install
	case "status":
		re.Status = s.status()
		ok()
		return
	case "mirror":
		on := !s.mirror.Wanted()
		if c.On != nil {
			on = *c.On
		}
		ok()
		// stopping waits for scrcpy: not on this goroutine
		if on {
			s.mirror.Start()
		} else {
			guard.Go(s.mirror.Stop)
		}
		return
	case "logcat":
		on := !s.logcat.on()
		if c.On != nil {
			on = *c.On
		}
		if on {
			s.startLogcat(ctx)
		} else {
			s.logcat.stop()
		}
		s.bus.emit(logcatEvent{on})
		ok()
		return
	case "cancel":
		// the preparations after an install are not worth stopping
		busy := s.running != nil && !s.running.reported.Load()
		if !busy && s.pending == nil {
			fail("nothing runs that can be cancelled")
			return
		}
		if p := s.pending; p != nil { // it would start at once
			s.pending = nil
			for _, w := range p.waiters {
				w(hot.Result{Action: p.req.Mode.String(), Outcome: hot.Cancelled, Auto: p.req.Auto})
			}
		}
		if busy {
			s.running.cancel(hot.ErrStopped)
		}
		ok()
		return
	case "quit":
		ok()
		s.quit()
		return
	default:
		fail(fmt.Sprintf("unknown command %q", c.Cmd))
		return
	}
	if !s.ready {
		fail("device " + s.adb.Serial + " is not connected")
		return
	}
	s.request(ctx, hot.Request{Mode: mode, Auto: c.Auto && mode == hot.Apply}, func(r hot.Result) {
		re.OK, re.Result = r.OK, &r
		reply(re)
	})
}

// peer is where replies go; it counts the ones still owed.
type peer interface {
	sink
	owed() *sync.WaitGroup
}

func (c *client) owed() *sync.WaitGroup { return &c.wg }

// jsonSinkClient is the stdin/stdout client. It already receives all events; replies go
// through the bus lock so that lines never mix.
type jsonSinkClient struct {
	jsonSink
	b *bus
}

func (j *jsonSinkClient) put(p payload) {
	j.b.mu.Lock()
	defer j.b.mu.Unlock()
	j.jsonSink.put(p)
}
func (j *jsonSinkClient) owed() *sync.WaitGroup { return new(sync.WaitGroup) }

func newScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 16<<20)
	return sc
}

func (s *Session) readCommands(ctx context.Context, sc *bufio.Scanner, p peer) {
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var c command
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			p.put(replyEvent{Error: "not a JSON command: " + err.Error()})
			continue
		}
		if cl, ok := p.(*client); ok && c.Cmd == "subscribe" {
			p.put(replyEvent{ID: c.ID, Cmd: c.Cmd, OK: true, Status: s.status()})
			s.bus.add(cl)
			continue
		}
		select {
		case <-s.started:
		default:
			s.early(c, p)
			continue
		}
		wg := p.owed()
		wg.Add(1)
		var once sync.Once
		s.post(ctx, func() {
			s.command(ctx, c, func(r replyEvent) {
				p.put(r)
				once.Do(wg.Done)
			})
		})
	}
}

// early answers while there is no device yet and so nobody in loop.
func (s *Session) early(c command, p peer) {
	r := replyEvent{ID: c.ID, Cmd: c.Cmd}
	switch c.Cmd {
	case "status":
		r.OK, r.Status = true, s.status()
	case "quit":
		r.OK = true
		s.quitEarly.Store(true)
		time.AfterFunc(100*time.Millisecond, s.quit) // the reply has to get out
	default:
		r.Error = "the session is still starting"
	}
	p.put(r)
}

// waitReplies keeps a connection open whose client has sent everything it had to say.
func (s *Session) waitReplies(ctx context.Context, c *client) {
	done := make(chan struct{})
	guard.Go(func() { c.wg.Wait(); close(done) })
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Session) info() projectInfo {
	return projectInfo{s.project.Root, s.project.Name, s.module.Label(), s.appID()}
}

func (s *Session) appID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}

func (s *Session) status() *statusInfo {
	info := s.info()
	s.mu.Lock()
	defer s.mu.Unlock()
	return &statusInfo{s.state, os.Getpid(), s.opt.Version, info, s.serial, s.mirror.State(), s.logcat.on(), s.last}
}

func (s *Session) setState(st string) {
	s.mu.Lock()
	same := s.state == st
	s.state = st
	s.mu.Unlock()
	if !same {
		s.bus.emit(stateEvent{st})
	}
}

func (s *Session) warn(t string) { s.bus.emit(logEvent{"warn", "hot", t}) }

// ---- stdin -----------------------------------------------------------------------------

func readBytes(f *os.File, out chan<- byte) {
	defer close(out)
	b := make([]byte, 64)
	for {
		n, err := f.Read(b)
		for _, c := range b[:n] {
			out <- c
		}
		if err != nil {
			return
		}
	}
}

func prompt(ctx context.Context, w io.Writer, keys <-chan byte, q string, opts []string) (int, error) {
	fmt.Fprintln(w, q)
	for i, o := range opts {
		fmt.Fprintf(w, "  %d) %s\n", i+1, o)
	}
	for {
		fmt.Fprintf(w, "Number (1-%d, q to cancel): ", len(opts))
		var line []byte
	read:
		for {
			select {
			case <-ctx.Done():
				fmt.Fprintln(w)
				return 0, ctx.Err()
			case c, ok := <-keys:
				if !ok {
					return 0, errors.New("nothing chosen")
				}
				if c == '\n' {
					break read
				}
				line = append(line, c)
			}
		}
		t := strings.TrimSpace(string(line))
		if t == "q" {
			return 0, errors.New("nothing chosen")
		}
		if n, err := strconv.Atoi(t); err == nil && n >= 1 && n <= len(opts) {
			return n - 1, nil
		}
	}
}
