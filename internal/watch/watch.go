// Package watch reports saved project files, whatever editor saved them.
package watch

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/guard"
)

// Batch is a burst of saves.
type Batch struct {
	Files []string  // absolute paths, each once, in order of the first event
	First time.Time // when the first event of the burst arrived
	// Early: one file of a burst that is not over; its final batch follows. For work that is
	// fast enough to do it twice and does not mind the state between two files of a save.
	Early bool
}

// Options configure a watcher.
type Options struct {
	// Debounce is how long the tree must be quiet before a batch is delivered: "save all"
	// and rename-saves are several events, a formatter saves right after the editor did.
	Debounce  time.Duration
	Poll      time.Duration // interval of the polling fallback
	Logf      func(format string, args ...any)
	ForcePoll bool
	// Also names files that count although Relevant does not know them. May be nil.
	Also func(path string) bool
}

// skipDirs are never watched: build outputs would trigger an apply from our own build.
var skipDirs = map[string]bool{
	"build": true, ".gradle": true, ".git": true, ".idea": true, ".kotlin": true,
	".hg": true, ".svn": true, ".vscode": true, ".cxx": true, "node_modules": true,
	".fleet": true, ".externalNativeBuild": true,
}

func skipDir(root, path string) bool {
	return path != root && skipDirs[filepath.Base(path)] && !insideSource(root, path)
}

// insideSource: src/main/java/com/x/build/ is a package, not a build directory.
func insideSource(root, path string) bool {
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return false
	}
	for _, p := range strings.Split(filepath.ToSlash(rel), "/") {
		if p == "src" {
			return true
		}
	}
	return false
}

// sed -i writes the new contents to such a file and renames it
var reSed = regexp.MustCompile(`^sed[0-9A-Za-z]{6}$`)

// Relevant reports whether a file can change the app: anything under a src/ directory
// (code, resources, assets, manifests), the Gradle files and properties. Editors' temporary files are
// not: vim's 4913 write probe, backups, swap files, Emacs locks, JetBrains safe-write.
func Relevant(root, path string) bool {
	name := filepath.Base(path)
	if name == "4913" || name == "" ||
		strings.HasPrefix(name, ".") || strings.HasPrefix(name, "#") ||
		strings.HasSuffix(name, "~") {
		return false
	}
	for _, s := range []string{".swp", ".swo", ".swx", ".tmp", ".bak", ".orig", ".part"} {
		if strings.HasSuffix(name, s) {
			return false
		}
	}
	if strings.Contains(name, "___jb_") || reSed.MatchString(name) {
		return false
	}
	if strings.HasSuffix(name, ".gradle") || strings.HasSuffix(name, ".gradle.kts") ||
		strings.HasSuffix(name, ".properties") || name == "google-services.json" || strings.HasSuffix(name, ".versions.toml") {
		return true
	}
	if insideSource(root, path) {
		return true
	}
	return strings.HasSuffix(name, ".pro") // proguard rules next to the build script
}

// source produces raw events: the path of a file that was written, created, renamed or
// removed.
type source interface {
	run(ctx context.Context, emit func(path string)) error
}

// Start watches root recursively until ctx ends. The watch is in place when it returns.
func Start(ctx context.Context, root string, o Options) (<-chan Batch, error) {
	if o.Debounce <= 0 {
		o.Debounce = 60 * time.Millisecond
	}
	if o.Poll <= 0 {
		o.Poll = 400 * time.Millisecond
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}
	var src source
	if !o.ForcePoll {
		s, err := newNative(root, o.Logf)
		if err != nil {
			o.Logf("file watching falls back to polling: %v", err)
		} else {
			src = s
		}
	}
	if src == nil {
		src = newPoller(root, o.Poll, o.Also)
	}
	raw := make(chan string, 256)
	guard.Go(func() {
		defer close(raw)
		emit := func(p string) {
			if Relevant(root, p) || o.Also != nil && o.Also(p) {
				select {
				case raw <- p:
				case <-ctx.Done():
				}
			}
		}
		if err := src.run(ctx, emit); err != nil && ctx.Err() == nil {
			o.Logf("file watching falls back to polling: %v", err)
			_ = newPoller(root, o.Poll, o.Also).run(ctx, emit)
		}
	})
	out := make(chan Batch, 16)
	guard.Go(func() {
		defer close(out)
		debounce(ctx, raw, out, o.Debounce)
	})
	return out, nil
}

func debounce(ctx context.Context, raw <-chan string, out chan<- Batch, quiet time.Duration) {
	var b Batch
	seen := map[string]bool{}
	var timer <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-raw:
			if !ok {
				return
			}
			if len(b.Files) == 0 {
				b.First = time.Now()
			}
			if !seen[p] {
				seen[p] = true
				b.Files = append(b.Files, p)
			}
			timer = time.After(quiet)
			// a file that was renamed away is about to be written again
			if _, err := os.Stat(p); err == nil {
				select {
				case out <- Batch{Files: []string{p}, First: b.First, Early: true}:
				default:
				}
			}
		case <-timer:
			timer = nil
			select {
			case out <- b:
			case <-ctx.Done():
				return
			}
			b, seen = Batch{}, map[string]bool{}
		}
	}
}

// poller compares size and modification time of all relevant files.
type poller struct {
	root  string
	every time.Duration
	also  func(string) bool
	last  map[string]stamp
}

type stamp struct {
	mtime time.Time
	size  int64
}

func newPoller(root string, every time.Duration, also func(string) bool) *poller {
	p := &poller{root: root, every: every, also: also}
	p.last = p.scan()
	return p
}

func (p *poller) scan() map[string]stamp {
	m := map[string]stamp{}
	_ = filepath.WalkDir(p.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDir(p.root, path) {
				return filepath.SkipDir
			}
			return nil
		}
		if Relevant(p.root, path) || p.also != nil && p.also(path) {
			if fi, err := d.Info(); err == nil {
				m[path] = stamp{fi.ModTime(), fi.Size()}
			}
		}
		return nil
	})
	return m
}

func (p *poller) run(ctx context.Context, emit func(string)) error {
	t := time.NewTicker(p.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		now := p.scan()
		for path, s := range now {
			if old, ok := p.last[path]; !ok || old != s {
				emit(path)
			}
		}
		for path := range p.last {
			if _, ok := now[path]; !ok {
				emit(path)
			}
		}
		p.last = now
	}
}
