// Package term reads single keys from the terminal without taking it over: output, line
// wrapping and Ctrl+C keep working as in any other program.
package term

import (
	"os"
	"sync"
)

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool { return isTerminal(f.Fd()) }

// Keys switches f to delivering keys unbuffered and without echo. restore is idempotent
// and safe to call from any goroutine (signal handler, crash hook, normal exit); resume
// applies the mode again after the shell took the terminal back (Ctrl+Z, fg).
func Keys(f *os.File) (restore, resume func(), err error) {
	undo, set, err := keyMode(f.Fd())
	if err != nil {
		return func() {}, func() {}, err
	}
	var mu sync.Mutex
	done := false
	restore = func() {
		mu.Lock()
		defer mu.Unlock()
		if !done {
			done = true
			undo()
		}
	}
	resume = func() {
		mu.Lock()
		defer mu.Unlock()
		if !done {
			set()
		}
	}
	return restore, resume, nil
}
