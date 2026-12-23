//go:build unix && !linux

package proc

import "syscall"

// dieWithUs is not possible here: a kill -9 of kun leaves its children running.
func dieWithUs(*syscall.SysProcAttr) {}
