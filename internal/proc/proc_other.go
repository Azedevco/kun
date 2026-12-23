//go:build !unix

package proc

import (
	"os"
	"os/exec"
)

func setGroup(*exec.Cmd) {}

// Outlive lets the process run on when we are killed, as it does here anyway.
func Outlive(*exec.Cmd) {}

// Terminate stops the process.
func Terminate(c *exec.Cmd) error {
	if c.Process == nil {
		return nil
	}
	return c.Process.Kill()
}

// Detach lets the process outlive us; without a process group there is nothing to do.
func Detach(*exec.Cmd) {}

// Alive reports whether a process with this id exists.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid) // opens the process on Windows
	if err != nil {
		return false
	}
	_ = p.Release()
	return true
}
