package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/Azedevco/KotlineLSP/server"
	"github.com/Azedevco/kun/internal/session"
)

// command describes a command for the parser, the help and the shell completion.
type command struct {
	name       string
	args       string // positional arguments, for the help
	short      string
	long       string
	example    string
	flags      []flagDef
	shows      string // which common flags mean something here
	maxArgs    int    // -1 = any number
	gradleArgs bool   // takes "-- GRADLE ARGS"
	group      string
	run        func(context.Context, *cli) error
}

// flagDef is an option. The type of the value is that of the field ptr returns.
type flagDef struct {
	name   string
	value  string // placeholder in the help; "" for switches
	help   string
	ptr    func(*options) any
	def    string
	num    int
	values []string // for completion
}

var (
	deviceFlag  = flagDef{name: "device", value: "NAME", help: "serial of the device, or the name of an emulator\n(default: $ANDROID_SERIAL, or the only connected device)", ptr: func(o *options) any { return &o.Device }}
	moduleFlag  = flagDef{name: "module", value: "NAME", help: "Gradle module, for example :androidApp (default: the app module)", ptr: func(o *options) any { return &o.Module }}
	jsonFlag    = flagDef{name: "json", help: "answer in JSON (docs/CLI.md)", ptr: func(o *options) any { return &o.JSON }}
	verboseFlag = flagDef{name: "verbose", help: "show the raw output of the tools", ptr: func(o *options) any { return &o.Verbose }}
)

func (c *command) common() []flagDef {
	return []flagDef{deviceFlag, moduleFlag, jsonFlag, verboseFlag}
}

// allFlags are the options the command accepts. The common ones are accepted everywhere, so
// that a script can pass the same ones to every command.
func (c *command) allFlags() []flagDef { return append(c.common(), c.flags...) }

// helpFlags are the options that do something.
func (c *command) helpFlags() []flagDef {
	out := append([]flagDef(nil), c.flags...)
	for _, f := range c.common() {
		if f.name == "json" || strings.Contains(c.shows, f.name) {
			out = append(out, f)
		}
	}
	return out
}

func find(name string) *command {
	for _, c := range commands() {
		if c.name == name {
			return c
		}
	}
	return nil
}

const gradleNote = "\nEverything after -- goes to Gradle."

const devKeys = `Keys while it runs:
  r apply the changes        s device window on/off
  R apply, restart activity  l app log on/off
  i reinstall                h help
  q quit`

func commands() []*command { return table }

var table []*command

func init() { // not a composite literal: help and completion refer to the table
	remoteCmd := func(name, short, long string) *command {
		return &command{name: name, args: "[DIR]", short: short, long: long, example: "kun " + name, maxArgs: 1, shows: "verbose", group: "session", run: remote}
	}
	table = []*command{
		{name: "dev", args: "[DIR]", group: "work", maxArgs: 1, shows: "device module verbose",
			short: "build, start and show the app; apply every saved change",
			long: `Builds and installs the debug app, starts it, shows the device with scrcpy and applies
every file you save to the running app. Plain ` + "`kun`" + ` inside a project does the same.

` + devKeys,
			example: `kun dev --device Pixel_9 --scrcpy-args "--always-on-top"`,
			run:     dev,
			flags: []flagDef{
				{name: "no-mirror", help: "do not open the device window (scrcpy)", ptr: func(o *options) any { return &o.NoMirror }},
				{name: "scrcpy-args", value: "ARGS", help: `more scrcpy options, for example "--max-size=1920"`, ptr: func(o *options) any { return &o.Scrcpy }},
				{name: "no-watch", help: "do not apply on save, only on request", ptr: func(o *options) any { return &o.NoWatch }},
				{name: "compiler", value: "NAME", help: "auto: a warm compiler, Gradle for what that cannot do (default)\nfast: the same, but wait until it is ready\ngradle: always Gradle (slower, about 1 GB less memory)", ptr: func(o *options) any { return &o.Compiler }, def: session.CompilerAuto, values: []string{session.CompilerAuto, session.CompilerFast, session.CompilerGradle}},
			}},
		{name: "new", args: "[NAME]", group: "work", maxArgs: 1,
			short: "create a project",
			long: `Asks for what the options do not say; without a terminal, or with --yes, the defaults
are used. The folder must be missing or empty.

Templates:
  compose  one app module with Jetpack Compose
  views    one app module with an XML layout
  none     one app module without an activity
  kmp      Kotlin Multiplatform: Android and desktop, shared code and Compose UI`,
			example: "kun new MyApp --template kmp --package com.example.myapp",
			run:     newProject,
			flags: []flagDef{
				{name: "template", value: "NAME", help: "compose (default), views, none or kmp", ptr: func(o *options) any { return &o.Template }, values: []string{"compose", "views", "none", "kmp"}},
				{name: "package", value: "ID", help: "package name and application id (default: com.example.<name>)", ptr: func(o *options) any { return &o.Package }},
				{name: "dir", value: "DIR", help: "project folder (default: ./<name>)", ptr: func(o *options) any { return &o.Dir }},
				{name: "min-sdk", value: "API", help: "lowest supported Android version (default: 24)", ptr: func(o *options) any { return &o.MinSDK }},
				{name: "no-shared-ui", help: "kmp: share only the logic, not the Compose UI", ptr: func(o *options) any { return &o.NoSharedUI }},
				{name: "yes", help: "ask nothing", ptr: func(o *options) any { return &o.Yes }},
			}},
		{name: "run", args: "[DIR]", group: "work", maxArgs: 1, gradleArgs: true, shows: "device module verbose",
			short: "build, install and start the app once",
			long:  "Builds and installs the debug app, starts it and exits." + gradleNote, example: "kun run --device emulator-5554", run: runOnce},
		{name: "build", args: "[DIR]", group: "work", maxArgs: 1, gradleArgs: true, shows: "module verbose",
			short:   "build the debug or release APK",
			long:    "Builds the APK of the app module; a project without an Android app is assembled as a whole.\nCompile errors are printed as file:line:col: error: message." + gradleNote,
			example: "kun build --release -- --no-build-cache", run: buildAPK,
			flags: []flagDef{{name: "release", help: "build the release variant instead of debug", ptr: func(o *options) any { return &o.Release }}}},
		{name: "install", args: "[DIR]", group: "work", maxArgs: 1, gradleArgs: true, shows: "device module verbose",
			short: "build and install the debug app without starting it",
			long:  "Builds the debug app and installs it on the device." + gradleNote, example: "kun install", run: installOnly},
		{name: "test", args: "[FILTER]", group: "work", maxArgs: 1, gradleArgs: true, shows: "module verbose",
			short:   "run the unit tests of all modules, or of --module",
			long:    "Runs the unit tests that need no device, in every module that has some. FILTER is a part of\nthe name package.Class.test; * stands for anything." + gradleNote,
			example: "kun test GreetingTest", run: runTests},
		{name: "clean", args: "[DIR]", group: "work", maxArgs: 1, gradleArgs: true, shows: "module verbose",
			short: "delete the build output",
			long:  "Runs Gradle's clean task." + gradleNote, example: "kun clean", run: clean},
		{name: "logs", args: "[DIR]", group: "work", maxArgs: 1, shows: "device module",
			short:   "show the log of the app",
			long:    "Shows the app's logcat messages, also after a restart or a crash. Stack frames that belong to\nthe project are shown as path:line. With --json: one JSON object per line.",
			example: "kun logs --level W --no-follow", run: logs,
			flags: []flagDef{
				{name: "lines", value: "N", help: "how many past lines to show (default: 50)", ptr: func(o *options) any { return &o.Lines }, num: 50},
				{name: "level", value: "L", help: "lowest level: V, D, I, W or E (default: V)", ptr: func(o *options) any { return &o.Level }, def: "V", values: []string{"V", "D", "I", "W", "E"}},
				{name: "no-follow", help: "print the past lines and exit", ptr: func(o *options) any { return &o.NoFollow }},
			}},

		remoteCmd("apply", "apply the changes to the running app", "Tells the running `kun dev` session of the project to apply all changes and waits for the result.\nCompile errors are printed as file:line:col: error: message, so this works as\nan editor's make program."),
		remoteCmd("restart", "apply, then restart the activity", "Like `kun apply`, and recreates the activity afterwards."),
		remoteCmd("reinstall", "install and start the app again", "Tells the running `kun dev` session to do a full install."),
		remoteCmd("status", "show what the session does", "Shows project, device, state and last result of the running `kun dev` session."),
		remoteCmd("quit", "end the session", "Ends the running `kun dev` session of the project."),

		{name: "lsp", args: "[ARGS]", group: "code", maxArgs: -1,
			short:   "run the Kotlin language server on stdin and stdout",
			long:    "The language server of KotlineLSP " + server.Version + ". Editors start it; ARGS are those of kotlin-lsp\n(`kun lsp --help`). Its commands check, fmt and deps work too.",
			example: "kun lsp --log lsp.log",
			run: func(context.Context, *cli) error {
				return failf(exitUsage, "`lsp` has to be the first argument: kun lsp [ARGS]")
			}},
		{name: "fmt", args: "[PATH...]", group: "code", maxArgs: -1,
			short:   "format Kotlin files",
			long:    "Formats files and folders in place (default: the current folder). .editorconfig sets the\nindentation. Build output and hidden folders are skipped.",
			example: "kun fmt --check app/src", run: format,
			flags: []flagDef{{name: "check", help: "change nothing; list the files that are not formatted and exit with 1", ptr: func(o *options) any { return &o.Check }}}},
		{name: "check", args: "[PATH...]", group: "code", maxArgs: -1, shows: "verbose",
			short:   "find errors without Gradle",
			long:    "Reports what the language server knows about files and folders (default: the whole project).\nIt is quick, but no compiler: `kun build` finds more. Libraries missing from Gradle's cache are\ndownloaded.",
			example: "kun check app/src/main", run: check},

		{name: "devices", args: "[DIR]", group: "setup", maxArgs: 1, short: "list connected devices and emulators",
			long: "Lists what adb sees, and the emulators that can be started.", example: "kun devices --json", run: devices},
		{name: "emulator", args: "[list|start [NAME]|stop [NAME]]", group: "setup", maxArgs: 2, shows: "verbose",
			short:   "list, start or stop emulators",
			long:    "  list          the emulators of this computer and which of them run (default)\n  start [NAME]  start one and wait until Android runs; NAME may be left out if there is one\n  stop [NAME]   stop the named one (name or serial); without NAME those that kun started",
			example: "kun emulator start Pixel_9 --headless", run: emulators,
			flags: []flagDef{{name: "headless", help: "start: no window and no sound", ptr: func(o *options) any { return &o.Headless }}}},
		{name: "doctor", args: "[DIR]", group: "setup", maxArgs: 1, shows: "device module", short: "check JDK, SDK, adb, scrcpy, device and project",
			long: "Checks everything kun needs and says how to fix what is missing. It changes nothing.", example: "kun doctor", run: doctor},
		{name: "completion", args: "bash|zsh|fish", group: "setup", maxArgs: 1, short: "print a shell completion script",
			long: "  bash: kun completion bash > ~/.local/share/bash-completion/completions/kun\n  zsh:  kun completion zsh > \"${fpath[1]}/_kun\"\n  fish: kun completion fish > ~/.config/fish/completions/kun.fish", example: "kun completion fish | source", run: completion},
		{name: "version", group: "setup", short: "print the version", long: "Prints the versions of kun, its JSON protocol and the language server.", example: "kun version", run: version},
		{name: "help", args: "[COMMAND]", group: "setup", maxArgs: 1, short: "explain a command", long: "Lists the commands, or explains one.", example: "kun help dev", run: help},
	}
}

func version(_ context.Context, c *cli) error {
	c.add("version", Version)
	c.add("protocol", session.ProtocolVersion)
	c.add("lsp", server.Version)
	c.add("kotlin", server.KotlinVersion)
	c.say("kun %s (protocol %d, language server %s for Kotlin %s)", Version, session.ProtocolVersion, server.Version, server.KotlinVersion)
	return nil
}

func help(_ context.Context, c *cli) error {
	if c.opt.JSON {
		return helpJSON(c)
	}
	if len(c.args) == 0 {
		c.say("%s", overview(c))
		return nil
	}
	cmd := find(c.args[0])
	if cmd == nil {
		return failf(exitUsage, "there is no command %q (see `kun help`)", c.args[0])
	}
	c.say("%s", cmd.help())
	return nil
}

func overview(c *cli) string {
	var b strings.Builder
	b.WriteString("kun - Kotlin apps from any editor: create, run with instant reload, build, test\n\n" +
		"  " + c.paint(bold, "kun new MyApp") + "   create a project\n" +
		"  " + c.paint(bold, "kun") + "             in a project: build, start, and apply every save to the running app\n")
	for _, g := range [][2]string{{"work", "Work on an app"}, {"session", "Talk to a running `kun dev`, from an editor or another terminal"}, {"code", "Source code"}, {"setup", "Set-up"}} {
		fmt.Fprintf(&b, "\n%s:\n", g[1])
		for _, cmd := range table {
			if cmd.group == g[0] {
				fmt.Fprintf(&b, "  %-11s %s\n", cmd.name, cmd.short)
			}
		}
	}
	b.WriteString("\nEvery command takes --json, --device NAME, --module NAME, --verbose and --help.\n" +
		"Exit codes: 0 ok, 1 failure, 2 wrong usage, 3 no running session,\n" +
		"4 project, SDK, JDK or device missing, 130 interrupted")
	return b.String()
}

func (c *command) usage() string {
	s := "kun " + c.name
	if c.name != "lsp" && c.name != "help" && c.name != "version" {
		s += " [OPTIONS]"
	}
	if c.args != "" {
		s += " " + c.args
	}
	if c.gradleArgs {
		s += " [-- GRADLE ARGS]"
	}
	return s
}

func (c *command) help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: %s\n\n%s\n", c.usage(), c.long)
	if c.name != "lsp" {
		b.WriteString("\nOptions:\n")
		for _, f := range c.helpFlags() {
			n := "--" + f.name
			if f.value != "" {
				n += " " + f.value
			}
			fmt.Fprintf(&b, "  %-19s %s\n", n, strings.ReplaceAll(f.help, "\n", "\n"+strings.Repeat(" ", 22)))
		}
	}
	fmt.Fprintf(&b, "\nExample:\n  %s", c.example)
	return b.String()
}

func helpJSON(c *cli) error {
	type option struct {
		Name  string `json:"name"`
		Value string `json:"value,omitempty"`
		Help  string `json:"help"`
	}
	type entry struct {
		Name    string   `json:"name"`
		Usage   string   `json:"usage"`
		Summary string   `json:"summary"`
		Example string   `json:"example"`
		Options []option `json:"options"`
	}
	list := []entry{}
	for _, cmd := range table {
		if len(c.args) > 0 && c.args[0] != cmd.name {
			continue
		}
		e := entry{cmd.name, cmd.usage(), cmd.short, cmd.example, []option{}}
		if cmd.name != "lsp" {
			for _, f := range cmd.helpFlags() {
				e.Options = append(e.Options, option{"--" + f.name, f.value, f.help})
			}
		}
		list = append(list, e)
	}
	if len(list) == 0 {
		return failf(exitUsage, "there is no command %q (see `kun help`)", c.args[0])
	}
	c.add("commands", list)
	return nil
}
