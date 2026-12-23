//go:build linux || darwin

package term

import (
	"syscall"
	"unsafe"
)

func ioctl(fd uintptr, req uintptr, t *syscall.Termios) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(t)))
	if e != 0 {
		return e
	}
	return nil
}

func isTerminal(fd uintptr) bool {
	var t syscall.Termios
	return ioctl(fd, getTermios, &t) == nil
}

func keyMode(fd uintptr) (undo, set func(), err error) {
	var old syscall.Termios
	if err := ioctl(fd, getTermios, &old); err != nil {
		return nil, nil, err
	}
	t := old
	// not raw mode: ISIG stays on so that Ctrl+C is a signal even if we hang, OPOST so
	// that "\n" still returns the carriage
	t.Lflag &^= syscall.ICANON | syscall.ECHO
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	set = func() { _ = ioctl(fd, setTermios, &t) }
	if err := ioctl(fd, setTermios, &t); err != nil {
		return nil, nil, err
	}
	return func() { _ = ioctl(fd, setTermios, &old) }, set, nil
}
