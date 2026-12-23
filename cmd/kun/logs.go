package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Azedevco/kun/internal/applog"
	"github.com/Azedevco/kun/internal/session"
	"github.com/Azedevco/kun/internal/source"
)

func logs(ctx context.Context, c *cli) error {
	level := strings.ToUpper(c.opt.Level)
	if len(level) != 1 || !strings.Contains("VDIWE", level) {
		return failf(exitUsage, "--level is V, D, I, W or E, not %q", c.opt.Level)
	}
	if c.opt.Lines < 0 {
		return failf(exitUsage, "--lines is 0 or more")
	}
	w, err := c.load(c.dir())
	if err != nil {
		return err
	}
	m, err := c.app(w, c.dir())
	if err != nil {
		return err
	}
	_, client, err := c.device(ctx, w.sdk, false)
	if err != nil {
		return err
	}
	app := m.AppID
	if info, ok := w.ReadAPKInfo(m); ok {
		app = info.ApplicationID
	}
	if app == "" {
		return failf(exitSetup, "applicationId not found in the build script; build the app once with `kun build`")
	}
	x := &source.Index{Root: w.Root}
	color := colors(c.out)
	err = applog.Read(ctx, client, app, applog.Options{Last: c.opt.Lines, Follow: !c.opt.NoFollow, Min: level}, func(l applog.Line) {
		file, line := "", 0
		if f, ok := source.ParseFrame(l.Text); ok {
			if p, ok := x.Find(f); ok {
				file, line = p, f.Line
			}
		}
		if c.opt.JSON {
			c.out.Write(object([]field{{"v", session.ProtocolVersion}, {"event", "app_log"}, {"time", l.Time}, {"pid", l.PID},
				{"level", l.Level}, {"tag", l.Tag}, {"text", l.Text}, {"file", file}, {"line", line}}))
			return
		}
		fmt.Fprintln(c.out, logLine(l, short(file), line, color))
	})
	switch {
	case errors.Is(err, context.Canceled) && !c.opt.NoFollow:
		c.streamed = true
		return nil // Ctrl+C is how one leaves
	case errors.Is(err, applog.ErrNotInstalled):
		return failf(exitFail, "%s is not installed on %s (start it with `kun run`)", app, client.Serial)
	}
	c.streamed = err == nil
	return err
}

// logLine is "01:02:03.456 E Tag: text"; a frame of the project ends in (path:line).
func logLine(l applog.Line, file string, line int, color bool) string {
	text := l.Text
	at := ""
	if i := strings.LastIndexByte(text, '('); file != "" && i >= 0 {
		text, at = text[:i], fmt.Sprintf("(%s:%d)", file, line)
	}
	_, clock, _ := strings.Cut(l.Time, " ")
	if !color {
		return fmt.Sprintf("%s %s %s: %s%s", clock, l.Level, l.Tag, text, at)
	}
	col := func(code, s string) string {
		if code == "" || s == "" {
			return s
		}
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	code := map[string]string{"V": dim, "D": dim, "W": yellow, "E": red, "F": red, "A": red}[l.Level]
	return col(dim, clock) + " " + col(code, l.Level) + " " + col(blue, l.Tag+":") + " " + col(code, text) + col(bold, at)
}
