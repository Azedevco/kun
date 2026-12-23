package session

import (
	"context"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/proc"
)

// logcat follows the log of the app's process, also across restarts of the app.
type logcat struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (l *logcat) on() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cancel != nil
}

func (l *logcat) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
}

func (s *Session) startLogcat(ctx context.Context) {
	l := &s.logcat
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		return
	}
	ctx, l.cancel = context.WithCancel(ctx)
	guard.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		cur := ""
		first := true
		stop := func() {}
		defer func() { stop() }()
		for {
			if pid := s.adb.PID(ctx, s.appID()); pid != "" && pid != cur {
				stop()
				cur = pid
				pctx, cancel := context.WithCancel(ctx)
				stop = cancel
				args := []string{"logcat", "--pid=" + pid, "-v", "brief"}
				if first { // the recent past; of a restarted app everything
					args = append(args, "-T", "30")
				}
				guard.Go(func() {
					_, _ = proc.Lines(s.adb.Cmd(pctx, args...), func(t string) {
						if pctx.Err() == nil {
							s.bus.emit(logEvent{"info", "logcat", t})
						}
					})
				})
			}
			first = false
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
}
