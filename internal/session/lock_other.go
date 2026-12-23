//go:build !(linux || darwin || freebsd || netbsd || openbsd)

package session

import (
	"os"
	"path/filepath"
)

// shortDir is a directory for sockets whose usual path is too long.
func shortDir() (string, error) { return filepath.Join(os.TempDir(), "kun"), nil }

// Without flock, control.go's "does somebody answer on the socket" decides alone.
func tryLock(string) (release func(), ok bool, err error) { return func() {}, true, nil }
