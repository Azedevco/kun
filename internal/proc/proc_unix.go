//go:build unix

package proc

import (
	"os/exec"
	"syscall"
)

func setGroup(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	dieWithUs(c.SysProcAttr)
}

// Outlive lets the process run on when we are killed.
func Outlive(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// Terminate asks the whole process group to stop.
func Terminate(c *exec.Cmd) error {
	if c.Process == nil || c.Process.Pid <= 1 {
		return nil
	}
	return syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
}

// Detach lets the process outlive us and the terminal.
func Detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Alive reports whether a process with this id exists.
func Alive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
