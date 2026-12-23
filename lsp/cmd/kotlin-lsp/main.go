// Command kotlin-lsp is a Language Server Protocol implementation for Kotlin, written in Go.
//
// Usage:
//
//	kotlin-lsp            # serve LSP over stdio
//	kotlin-lsp --version
//	kotlin-lsp check FILE...   # print diagnostics (CI-friendly)
//	kotlin-lsp fmt [--indent N | --tabs] FILE...  # format files in place (.editorconfig aware)
//	kotlin-lsp deps [DIR]      # download the Gradle project's libraries (and android.jar)
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/Azedevco/KotlineLSP/internal/lsp"
)

func main() {
	version := flag.Bool("version", false, "print version and exit")
	logFile := flag.String("log", "", "write server logs to this file (default: stderr)")
	flag.Bool("stdio", true, "communicate over stdio (default, accepted for editor compatibility)")
	flag.Parse()
	if *version {
		fmt.Printf("kotlin-lsp %s (Kotlin language %s)\n", lsp.Version, lsp.KotlinVersion)
		return
	}
	switch flag.Arg(0) {
	case "check":
		os.Exit(lsp.CheckFiles(flag.Args()[1:], os.Stdout))
	case "fmt":
		os.Exit(lsp.FormatFiles(flag.Args()[1:], os.Stderr))
	case "deps":
		os.Exit(lsp.SyncDeps(flag.Args()[1:], os.Stdout))
	}
	var w io.Writer = os.Stderr
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer f.Close()
		w = f
	}
	logger := log.New(w, "kotlin-lsp: ", log.LstdFlags)
	s := lsp.NewServer(os.Stdin, os.Stdout, logger)
	os.Exit(s.Run())
}
