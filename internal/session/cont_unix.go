//go:build linux || darwin || freebsd || netbsd || openbsd

package session

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/Azedevco/kun/internal/guard"
)

// onContinue calls f when the process is continued (Ctrl+Z, then fg).
func onContinue(ctx context.Context, f func()) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGCONT)
	guard.Go(func() {
		defer signal.Stop(c)
		for {
			select {
			case <-ctx.Done():
				return
			case <-c:
				f()
			}
		}
	})
}
