//go:build linux || darwin || freebsd || netbsd || openbsd

package session

import (
	"fmt"
	"os"
	"syscall"
)

// shortDir is a directory for sockets whose usual path is too long. It has a fixed name, so
// that every terminal and editor finds it. Others can write to /tmp: it must be ours.
func shortDir() (string, error) {
	dir := fmt.Sprintf("/tmp/kun-%d", os.Getuid())
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || !fi.IsDir() || int(st.Uid) != os.Getuid() || fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s belongs to somebody else or is open to others; remove it, or use a shorter cache directory", dir)
	}
	return dir, nil
}

// tryLock takes an exclusive lock that the kernel drops when the process dies.
func tryLock(path string) (release func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { f.Close() }, true, nil
}
