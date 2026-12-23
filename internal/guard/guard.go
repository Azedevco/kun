// Package guard makes sure cleanup that the user would notice (above all: restoring the
// terminal) also happens when some goroutine panics. A panic outside the main goroutine
// kills the process without running main's deferred calls, so every goroutine of this
// program is started through Go.
package guard

import "sync"

var (
	mu    sync.Mutex
	hooks []func()
)

// OnCrash registers f to run before a panic takes the process down.
func OnCrash(f func()) {
	mu.Lock()
	hooks = append(hooks, f)
	mu.Unlock()
}

// Go runs f in a goroutine whose panic runs the crash hooks first.
func Go(f func()) {
	go func() {
		defer Recover()
		f()
	}()
}

// Recover is deferred by goroutines that were not started with Go (main).
func Recover() {
	r := recover()
	if r == nil {
		return
	}
	Cleanup()
	panic(r)
}

// Cleanup runs the crash hooks now, for exits that skip deferred calls (os.Exit).
func Cleanup() {
	mu.Lock()
	hs := hooks
	hooks = nil
	mu.Unlock()
	for _, h := range hs {
		h()
	}
}
