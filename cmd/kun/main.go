// Command kun is one tool for Kotlin app development: create, run with instant reload, build,
// test, and a language server. `kun help` lists the commands.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/Azedevco/KotlineLSP/server"
	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/project"
	"github.com/Azedevco/kun/internal/session"
	"github.com/Azedevco/kun/internal/term"
)

// Version is set by release builds (-ldflags "-X main.Version=…").
var Version = "0.1.0-dev"

// Exit codes; docs/CLI.md documents them.
const (
	exitOK          = 0
	exitFail        = 1
	exitUsage       = 2
	exitNoSession   = 3
	exitSetup       = 4 // project, SDK, JDK or device missing
	exitInterrupted = 130
)

// options are the values of all flags of all commands.
type options struct {
	Device, Module string
	JSON, Verbose  bool

	NoMirror, NoWatch bool   // dev
	Scrcpy, Compiler  string // dev
	Release           bool   // build

	Template, Package, Dir string // new
	MinSDK                 int    // new
	NoSharedUI, Yes        bool   // new

	Check    bool   // fmt
	Headless bool   // emulator
	Lines    int    // logs
	NoFollow bool   // logs
	Level    string // logs
}

// cli is one invocation.
type cli struct {
	cmd      *command
	opt      options
	set      map[string]bool // the flags that were given
	args     []string        // positional
	extra    []string        // after "--"
	in       *os.File
	out, err *os.File
	data     []field // command specific part of the JSON answer
	streamed bool    // the command wrote its own JSON
}

type field struct {
	name  string
	value any
}

// failure is an error with an exit code. An empty message means that the command has
// already said what is wrong.
type failure struct {
	code int
	msg  string
}

func (f *failure) Error() string { return f.msg }

func failf(code int, format string, args ...any) error {
	return &failure{code, fmt.Sprintf(format, args...)}
}

func exitCode(err error) int {
	var f *failure
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &f):
		return f.code
	case errors.Is(err, context.Canceled):
		return exitInterrupted
	}
	return exitFail
}

func main() {
	// the language server owns stdin and stdout: nothing of ours may come before it
	if len(os.Args) > 1 && os.Args[1] == "lsp" {
		os.Exit(server.Main("kun lsp", os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, in, out, errOut *os.File) int {
	defer guard.Recover()
	c := &cli{in: in, out: out, err: errOut}
	err := c.parse(args)
	if err == nil {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		defer onSignal(cancel)()
		err = c.cmd.run(ctx, c)
	}
	return c.finish(err)
}

// finish reports the end of a command: one JSON object, or the error on stderr.
func (c *cli) finish(err error) int {
	code := exitCode(err)
	msg := ""
	if err != nil {
		msg = err.Error()
		if code == exitInterrupted {
			msg = "interrupted"
		}
	}
	switch {
	case c.streamed:
	case c.opt.JSON:
		name := ""
		if c.cmd != nil {
			name = c.cmd.name
		}
		head := []field{{"v", session.ProtocolVersion}, {"command", name}, {"ok", err == nil}, {"exit", code}}
		if msg != "" {
			head = append(head, field{"error", msg})
		}
		c.out.Write(object(append(head, c.data...)))
	case msg != "":
		fmt.Fprintln(c.err, c.paintErr(red, "kun: "+msg))
	}
	return code
}

// object is one line of JSON with the fields in this order.
func object(fields []field) []byte {
	b := []byte{'{'}
	for i, f := range fields {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(append(append(b, plainJSON(f.name)...), ':'), plainJSON(f.value)...)
	}
	return append(b, '}', '\n')
}

// plainJSON does not write < and > as \u003c and \u003e: this is not for web pages.
func plainJSON(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return []byte("null")
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

func (c *cli) add(name string, value any) { c.data = append(c.data, field{name, value}) }

// say prints for people; with --json it is silent.
func (c *cli) say(format string, args ...any) {
	if !c.opt.JSON {
		fmt.Fprintf(c.out, format+"\n", args...)
	}
}

const (
	red, green, yellow, blue, dim, bold = "31", "32", "33", "34", "2", "1"
)

func colors(f *os.File) bool {
	return os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" && term.IsTerminal(f)
}

func paint(f *os.File, code, s string) string {
	if s == "" || !colors(f) {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (c *cli) paint(code, s string) string    { return paint(c.out, code, s) }
func (c *cli) paintErr(code, s string) string { return paint(c.err, code, s) }

// parse fills c from the command line. Options may stand before, between and after the words.
func (c *cli) parse(args []string) error {
	hasExtra := false
	if i := slices.Index(args, "--"); i >= 0 {
		args, c.extra, hasExtra = args[:i], args[i+1:], true
	}
	// known early, so that also a wrong command line is answered in JSON
	c.opt.JSON = slices.Contains(args, "--json") || slices.Contains(args, "-json")

	name, rest := splitCommand(args)
	if name == "" && slices.ContainsFunc(rest, func(a string) bool { return a == "--version" || a == "-version" }) {
		name, rest = "version", slices.DeleteFunc(slices.Clone(rest), func(a string) bool { return a == "--version" || a == "-version" })
	}
	plain := name == ""
	if plain {
		name = "dev"
	}
	c.cmd = find(name)
	if c.cmd == nil {
		if fi, err := os.Stat(name); err != nil || !fi.IsDir() {
			return failf(exitUsage, "%q is neither a command nor a directory (see `kun help`)", name)
		}
		c.cmd = find("dev") // kun DIR
		c.args = []string{name}
	}

	fs := flag.NewFlagSet("kun", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	for _, f := range c.cmd.allFlags() {
		switch p := f.ptr(&c.opt).(type) {
		case *string:
			fs.StringVar(p, f.name, f.def, "")
		case *bool:
			fs.BoolVar(p, f.name, *p, "")
		case *int:
			fs.IntVar(p, f.name, f.num, "")
		}
	}
	help := false
	for {
		if err := fs.Parse(rest); err != nil {
			if !errors.Is(err, flag.ErrHelp) {
				return failf(exitUsage, "%s (see `kun help %s`)", flagError(err), c.cmd.name)
			}
			help = true
			break
		}
		if fs.NArg() == 0 {
			break
		}
		c.args = append(c.args, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	c.set = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { c.set[f.Name] = true })
	switch {
	case help && plain:
		c.cmd, c.args = find("help"), nil
		return nil
	case help:
		c.cmd, c.args = find("help"), []string{c.cmd.name}
		return nil
	case plain && len(c.args) == 0 && len(c.set) == btoi(c.set["json"]):
		// `kun` alone: the session of the project here, or what else kun can do
		if _, err := project.FindRoot("."); err != nil {
			c.cmd = find("help")
			return nil
		}
	}
	if len(c.args) > c.cmd.maxArgs && c.cmd.maxArgs >= 0 {
		return failf(exitUsage, "unexpected argument %q (see `kun help %s`)", c.args[c.cmd.maxArgs], c.cmd.name)
	}
	if hasExtra && !c.cmd.gradleArgs {
		return failf(exitUsage, "`kun %s` takes no arguments after -- (see `kun help %s`)", c.cmd.name, c.cmd.name)
	}
	return nil
}

var reOption = regexp.MustCompile(` -(\w)`)

// flagError says it with two dashes, as the help does.
func flagError(err error) string {
	s := err.Error()
	if n, ok := strings.CutPrefix(s, "flag provided but not defined: -"); ok {
		return "unknown option --" + n
	}
	return reOption.ReplaceAllString(strings.Replace(s, "flag needs an argument:", "this option needs a value:", 1), " --$1")
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// splitCommand finds the first word that is not an option or the value of one.
func splitCommand(args []string) (name string, rest []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			return a, slices.Concat(args[:i], args[i+1:])
		}
		n := strings.TrimLeft(a, "-")
		if strings.Contains(n, "=") {
			continue
		}
		for _, cmd := range commands() {
			if j := slices.IndexFunc(cmd.allFlags(), func(f flagDef) bool { return f.name == n }); j >= 0 {
				if _, isBool := cmd.allFlags()[j].ptr(new(options)).(*bool); !isBool {
					i++
				}
				break
			}
		}
	}
	return "", args
}

// dir is the DIR argument.
func (c *cli) dir() string {
	if len(c.args) > 0 {
		return c.args[0]
	}
	return "."
}

// onSignal ends the command in an orderly way on the first signal; a second one means that
// something hangs: restore the terminal and go.
func onSignal(cancel func()) (stop func()) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		if _, ok := <-ch; !ok {
			return
		}
		cancel()
		if _, ok := <-ch; !ok {
			return
		}
		guard.Cleanup()
		os.Exit(exitInterrupted)
	}()
	return func() { signal.Stop(ch); close(ch) }
}
