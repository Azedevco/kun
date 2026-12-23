// Package proc starts child processes the way a terminal tool needs them: in their own
// process group (Ctrl+C in the terminal reaches only us, and we stop the child ourselves),
// without our stdin, and killed as a whole group when the context ends.
package proc

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

// Command is exec.CommandContext with its own process group; cancelling ctx stops the group.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	setGroup(c)
	c.Cancel = func() error { return Terminate(c) }
	// a child that ignores the signal, or a grandchild holding the pipes, must not hang us
	c.WaitDelay = 3 * time.Second
	return c
}

// Lines runs c and calls line for every line of its combined output. The exit code is -1
// if the command could not run or was killed.
func Lines(c *exec.Cmd, line func(string)) (int, error) {
	pr, pw := io.Pipe()
	c.Stdout, c.Stderr = pw, pw
	if err := c.Start(); err != nil {
		return -1, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := bufio.NewReader(pr)
		for {
			s, err := r.ReadString('\n')
			if s != "" {
				line(strings.TrimRight(s, "\r\n"))
			}
			if err != nil {
				return
			}
		}
	}()
	err := c.Wait()
	pw.Close()
	<-done
	return ExitCode(err), err
}

// ExitCode maps the error of (*exec.Cmd).Wait to an exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
