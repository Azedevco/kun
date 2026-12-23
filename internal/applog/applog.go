// Package applog reads the log of one app from a device.
package applog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/proc"
)

// Line is one message of logcat.
type Line struct {
	Time  string // "12-23 01:02:03.456", the device's clock
	PID   int
	Level string // V, D, I, W, E or F
	Tag   string
	Text  string
}

// "12-23 01:02:03.456  1234  1250 I Tag     : text" (-v threadtime)
var reLine = regexp.MustCompile(`^(\d\d-\d\d \d\d:\d\d:\d\d\.\d{3})\s+(\d+)\s+\d+ ([VDIWEFA]) (.*?)\s*: (.*)$`)

// Parse reads a line of `logcat -v threadtime`.
func Parse(s string) (Line, bool) {
	m := reLine.FindStringSubmatch(s)
	if m == nil {
		return Line{}, false
	}
	pid, _ := strconv.Atoi(m[2])
	return Line{m[1], pid, m[3], m[4], m[5]}, true
}

// Severity orders the levels.
func Severity(level string) int { return strings.Index("VDIWEFA", level) }

// ErrNotInstalled means that the device does not have the app.
var ErrNotInstalled = errors.New("not installed")

// Options of Read.
type Options struct {
	Last   int  // how many lines of the past
	Follow bool // go on until ctx ends
	Min    string
}

// Read calls emit for the app's log lines, also across restarts of the app and after a crash.
func Read(ctx context.Context, c adb.Client, appID string, o Options, emit func(Line)) error {
	uid := UID(ctx, c, appID)
	if uid == "" {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := c.Output(ctx, "get-state"); err != nil {
			return err
		}
		return ErrNotInstalled
	}
	sel := "--uid=" + uid
	sdk, _ := c.Output(ctx, "shell", "getprop", "ro.build.version.sdk")
	if n, _ := strconv.Atoi(sdk); n < 31 { // logcat has no --uid
		return readPIDs(ctx, c, appID, o, emit)
	}
	past, all, err := dump(ctx, c, sel, o)
	if err != nil {
		return err
	}
	for _, l := range past {
		emit(l)
	}
	if !o.Follow {
		return nil
	}
	// go on at the last line; lines of the same millisecond come again and are dropped
	since := ""
	seen := map[Line]int{}
	if len(all) > 0 {
		since = all[len(all)-1].Time
		for _, l := range all {
			if l.Time == since {
				seen[l]++
			}
		}
	} else if since, err = c.Output(ctx, "shell", "date", "'+%m-%d %H:%M:%S.000'"); err != nil {
		return err
	}
	return follow(ctx, c, []string{sel, "-T", since}, o, func(l Line) {
		if seen[l] > 0 {
			seen[l]--
			return
		}
		emit(l)
	})
}

// UID is the user id of the app, "" if it is not installed.
func UID(ctx context.Context, c adb.Client, appID string) string {
	out, _ := c.Output(ctx, "shell", "cmd", "package", "list", "packages", "-U", appID)
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && f[0] == "package:"+appID {
			uid, _, _ := strings.Cut(strings.TrimPrefix(f[1], "uid:"), ",")
			return uid
		}
	}
	return ""
}

func dump(ctx context.Context, c adb.Client, sel string, o Options) (past, all []Line, err error) {
	out, err := c.Output(ctx, "logcat", "-d", "-v", "threadtime", sel)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range strings.Split(out, "\n") {
		if l, ok := Parse(strings.TrimRight(s, "\r")); ok {
			all = append(all, l)
			if Severity(l.Level) >= Severity(o.Min) {
				past = append(past, l)
			}
		}
	}
	if len(past) > o.Last {
		past = past[len(past)-o.Last:]
	}
	return past, all, nil
}

func follow(ctx context.Context, c adb.Client, args []string, o Options, emit func(Line)) error {
	last := ""
	_, _ = proc.Lines(c.Cmd(ctx, append([]string{"logcat", "-v", "threadtime"}, args...)...), func(s string) {
		if l, ok := Parse(s); !ok {
			last = s
		} else if ctx.Err() == nil && Severity(l.Level) >= Severity(o.Min) {
			emit(l)
		}
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.HasPrefix(last, "---") {
		last = ""
	}
	return fmt.Errorf("the log ended: %s", strings.TrimSpace(last+" (is the device still connected?)"))
}

// readPIDs is Read for Android 11 and older: it follows the main process.
func readPIDs(ctx context.Context, c adb.Client, appID string, o Options, emit func(Line)) error {
	pid := c.PID(ctx, appID)
	if !o.Follow && pid == "" {
		return errors.New("the app is not running")
	}
	for first := true; ; first = false {
		if pid != "" {
			if first || !o.Follow {
				past, _, err := dump(ctx, c, "--pid="+pid, o)
				if err != nil {
					return err
				}
				for _, l := range past {
					emit(l)
				}
				if !o.Follow {
					return nil
				}
			}
			args := []string{"--pid=" + pid}
			if first {
				args = append(args, "-T", "1")
			}
			pctx, cancel := context.WithCancel(ctx)
			go func() { // ends when the process is replaced
				defer cancel()
				for pctx.Err() == nil {
					if p := c.PID(pctx, appID); p != "" && p != pid {
						return
					}
					sleep(pctx, time.Second)
				}
			}()
			err := follow(pctx, c, args, o, emit)
			gone := pctx.Err() == nil
			cancel()
			if gone {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		old := pid
		for pid = c.PID(ctx, appID); pid == "" || pid == old; pid = c.PID(ctx, appID) {
			if sleep(ctx, time.Second); ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
