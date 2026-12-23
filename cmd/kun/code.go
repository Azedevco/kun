package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Azedevco/KotlineLSP/server"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/project"
	"github.com/Azedevco/kun/internal/source"
)

// kotlinFiles expands folders; a file that is named is taken whatever its name.
func kotlinFiles(paths []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if abs, err := filepath.Abs(p); err == nil && !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	for _, root := range paths {
		fi, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			add(root)
			continue
		}
		err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && p != root && source.SkipDir(d.Name()):
				return filepath.SkipDir
			case d.Type().IsRegular() && (strings.HasSuffix(p, ".kt") || strings.HasSuffix(p, ".kts")):
				add(p)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func format(ctx context.Context, c *cli) error {
	paths := c.args
	if len(paths) == 0 {
		paths = []string{"."}
	}
	files, err := kotlinFiles(paths)
	if err != nil {
		return failf(exitUsage, "%v", err)
	}
	changed := []string{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		text := server.Format(f, string(b))
		if text == string(b) {
			continue
		}
		if !c.opt.Check {
			if err := os.WriteFile(f, []byte(text), 0o644); err != nil { // keeps the file's mode
				return err
			}
		}
		changed = append(changed, f)
		c.say("%s", short(f))
	}
	c.add("checked", len(files))
	c.add("changed", changed)
	n := len(changed)
	if c.opt.Check && n > 0 {
		return failf(exitFail, "%d of %d file%s not formatted (run `kun fmt`)", n, len(files), plural(len(files)))
	}
	if !c.opt.Check {
		c.say("%s", c.paint(green, fmt.Sprintf("formatted %d of %d file%s", n, len(files), plural(len(files)))))
	}
	return nil
}

func check(ctx context.Context, c *cli) error {
	paths := c.args
	if len(paths) == 0 {
		root, err := project.FindRoot(".")
		if err != nil {
			return failf(exitSetup, "%v; name the files or folders to check", err)
		}
		paths = []string{root}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			return failf(exitUsage, "%v", err)
		}
	}
	var logf func(string, ...any)
	if c.opt.Verbose {
		logf = func(f string, a ...any) { fmt.Fprintf(c.err, f+"\n", a...) }
	}
	p := c.progress("checking")
	type answer struct {
		list []server.Diagnostic
		err  error
	}
	ch := make(chan answer, 1)
	go func() {
		l, err := server.Check(paths, logf)
		ch <- answer{l, err}
	}()
	var a answer
	select {
	case a = <-ch:
	case <-ctx.Done(): // it cannot be stopped, but we are about to exit
		p.stop()
		return ctx.Err()
	}
	p.stop()
	if a.err != nil {
		return failf(exitFail, "%v", a.err)
	}
	type item struct {
		diag.Diagnostic
		Code string `json:"code"`
	}
	list := []item{}
	errors, warnings := 0, 0
	for _, d := range a.list {
		i := item{diag.Diagnostic{File: d.Path, Line: d.Line, Col: d.Column, Severity: d.Severity, Message: d.Message}, d.Code}
		list = append(list, i)
		switch d.Severity {
		case "error":
			errors++
		case "warning":
			warnings++
		}
		c.say("%s [%s]", c.diagnostic(i.Diagnostic), d.Code)
	}
	c.add("diagnostics", list)
	sum := fmt.Sprintf("%d error%s, %d warning%s", errors, plural(errors), warnings, plural(warnings))
	if errors > 0 {
		return failf(exitFail, "%s", sum)
	}
	c.say("%s", c.paint(green, sum))
	return nil
}
