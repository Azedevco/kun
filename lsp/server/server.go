// Package server embeds the Kotlin language server and its command line in another Go program.
// The kotlin-lsp binary is a thin caller of Main.
package server

import (
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"

	"github.com/Azedevco/kun/lsp/internal/lsp"
)

// Version is the version of the language server.
const Version = lsp.Version

// KotlinVersion is the Kotlin language version whose syntax the server targets.
const KotlinVersion = lsp.KotlinVersion

// Main runs the kotlin-lsp command line and returns the process exit code. args are the arguments
// after the program name, name is what the program is called in messages. Without a command
// (check, fmt, deps) it serves LSP over stdin and stdout until the client sends "exit" or closes
// stdin; nothing else may write to stdout meanwhile.
//
// Background work (reading stdin, library downloads) is not stopped when Main returns: the caller
// is expected to exit the process.
func Main(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	version := flags.Bool("version", false, "print version and exit")
	logFile := flags.String("log", "", "write server logs to this file (default: stderr)")
	flags.Bool("stdio", true, "communicate over stdio (default, accepted for editor compatibility)")
	if err := flags.Parse(args); err == flag.ErrHelp {
		return 0
	} else if err != nil {
		return 2 // Parse has printed the error and the usage
	}
	if *version {
		fmt.Fprintf(stdout, "%s %s (Kotlin language %s)\n", name, Version, KotlinVersion)
		return 0
	}
	switch flags.Arg(0) {
	case "check":
		return lsp.CheckFiles(name, flags.Args()[1:], stdout, stderr)
	case "fmt":
		return lsp.FormatFiles(name, flags.Args()[1:], stderr)
	case "deps":
		return lsp.SyncDeps(flags.Args()[1:], stdout)
	}
	w := stderr
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		defer f.Close()
		w = f
	}
	return lsp.NewServer(stdin, stdout, log.New(w, name+": ", log.LstdFlags)).Run()
}

// Format returns the Kotlin source src formatted. path is the file it belongs to; it is only used
// to find the .editorconfig files that set the indentation (default: 4 spaces).
func Format(path, src string) string {
	return lsp.Format(src, lsp.IndentFor(path), 0, math.MaxInt32)
}

// Diagnostic is a problem found in a Kotlin file.
type Diagnostic struct {
	Path     string // absolute
	Line     int    // 1-based
	Column   int    // 1-based, in UTF-16 code units
	Severity string // "error", "warning", "info" or "hint"
	Code     string // stable identifier such as "UNRESOLVED_REFERENCE"
	Message  string
}

// Check returns the diagnostics of the given files and directories (scanned recursively); pass a
// project's root directory to check all of it. When the first path is inside a Gradle project its
// libraries are resolved first, which downloads the ones missing from the cache. The error is about
// a path that cannot be read. logf receives progress messages, possibly from several goroutines at
// once; it may be nil.
func Check(paths []string, logf func(format string, args ...any)) ([]Diagnostic, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var out []Diagnostic
	err := lsp.Check(paths, logf, func(path string, d lsp.Diagnostic) {
		out = append(out, Diagnostic{Path: path, Line: d.Range.Start.Line + 1, Column: d.Range.Start.Character + 1,
			Severity: lsp.SeverityName(d.Severity), Code: d.Code, Message: d.Message})
	})
	return out, err
}
