//go:build !linux && !darwin && !windows

package term

import "errors"

func isTerminal(uintptr) bool { return false }

func keyMode(uintptr) (undo, set func(), err error) {
	return nil, nil, errors.New("not supported on this system")
}
