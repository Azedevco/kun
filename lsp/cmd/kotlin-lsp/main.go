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
	"os"

	"github.com/Azedevco/kun/lsp/server"
)

func main() {
	os.Exit(server.Main("kotlin-lsp", os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
