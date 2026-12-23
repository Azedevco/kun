package term

import "syscall"

var setConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

const (
	enableLineInput = 0x2
	enableEchoInput = 0x4
)

func isTerminal(fd uintptr) bool {
	var m uint32
	return syscall.GetConsoleMode(syscall.Handle(fd), &m) == nil
}

func keyMode(fd uintptr) (undo, set func(), err error) {
	var old uint32
	if err := syscall.GetConsoleMode(syscall.Handle(fd), &old); err != nil {
		return nil, nil, err
	}
	put := func(m uint32) error {
		if r, _, e := setConsoleMode.Call(fd, uintptr(m)); r == 0 {
			return e
		}
		return nil
	}
	set = func() { _ = put(old &^ (enableLineInput | enableEchoInput)) }
	if err := put(old &^ (enableLineInput | enableEchoInput)); err != nil {
		return nil, nil, err
	}
	return func() { _ = put(old) }, set, nil
}
