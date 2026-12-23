package proc

import "syscall"

// dieWithUs: after a kill -9 nobody else would stop scrcpy or a build that installs. The
// kernel sends the signal when the thread that started the child ends; the threads of a Go
// program end with it, as long as no goroutine exits while it is locked to one.
func dieWithUs(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGTERM }
