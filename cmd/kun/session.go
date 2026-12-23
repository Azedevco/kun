package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Azedevco/kun/internal/project"
	"github.com/Azedevco/kun/internal/session"
)

func dev(ctx context.Context, c *cli) error {
	o := c.opt
	switch o.Compiler {
	case session.CompilerAuto, session.CompilerFast, session.CompilerGradle:
	default:
		return failf(exitUsage, "--compiler is auto, fast or gradle, not %q", o.Compiler)
	}
	extra, err := splitArgs(o.Scrcpy)
	if err != nil {
		return failf(exitUsage, "--scrcpy-args: %v", err)
	}
	c.streamed = true
	code := session.Run(ctx, session.Options{
		Version: Version, Dir: c.dir(), Device: o.Device, Module: o.Module,
		NoMirror: o.NoMirror, NoWatch: o.NoWatch, Compiler: o.Compiler, ScrcpyArgs: extra,
		JSON: o.JSON, Verbose: o.Verbose, In: c.in, Out: c.out,
	})
	if code != 0 {
		return &failure{code: code}
	}
	return nil
}

// remote passes a command to the session that runs for the project. Compile errors go to
// stdout in file:line:col form, so this works as an editor's "make" program.
func remote(ctx context.Context, c *cli) error {
	root, err := project.FindRoot(c.dir())
	if err != nil {
		return failf(exitSetup, "%v", err)
	}
	raw, r, err := session.Call(ctx, root, c.cmd.name)
	if errors.Is(err, session.ErrNoSession) {
		return failf(exitNoSession, "%v", err)
	}
	if err != nil {
		return err
	}
	if c.opt.JSON { // the session's own reply, docs/PROTOCOL.md
		c.streamed = true
		fmt.Fprintf(c.out, "%s\n", raw)
	}
	switch {
	case r.Error != "":
		return failf(exitFail, "%s", r.Error)
	case r.Result != nil:
		for _, d := range r.Result.Diagnostics {
			if d.Severity == "error" || c.opt.Verbose {
				c.say("%s", d)
			}
		}
		c.say("%s", session.Summary(*r.Result))
	case r.Status != nil:
		s := r.Status
		c.say("%s %s, %s, device %s, mirror %s, pid %d", s.Project.Name, s.Project.Module, s.State, s.Device, s.Mirror, s.PID)
		if s.Last != nil {
			c.say("last: %s", session.Summary(*s.Last))
		}
	}
	if !r.OK {
		return &failure{code: exitFail}
	}
	return nil
}

// splitArgs splits like a shell does: blanks separate, quotes and backslashes protect.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in, quote := false, rune(0)
	esc := false
	for _, c := range s {
		switch {
		case esc:
			cur.WriteRune(c)
			esc = false
		case c == '\\' && quote != '\'':
			esc, in = true, true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(c)
			in = true
		}
	}
	if quote != 0 || esc {
		return nil, errors.New("unfinished quote")
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}
