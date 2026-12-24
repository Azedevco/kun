package lsp

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/deps"
	"github.com/Azedevco/kun/lsp/internal/library"
)

// startLibraries resolves, downloads and indexes the libraries of the Gradle build containing
// dir, in the background. Cached results are used immediately and refreshed when the build
// files changed.
func (s *Server) startLibraries(dir string) {
	if !s.depsEnabled || s.libRoot != "" {
		return
	}
	root := deps.FindRoot(dir)
	if root == "" {
		s.optInKnown = true // not a Gradle build: no project-wide opt-ins
		return
	}
	s.libRoot = root
	token := s.beginProgress("Kotlin libraries", "reading Gradle build")
	go func() {
		start := time.Now()
		logf := func(format string, args ...any) {
			msg := fmt.Sprintf(format, args...)
			s.logger.Print(msg)
			s.reportProgress(token, msg)
		}
		cp, fresh := deps.Cached(root)
		if cp != nil {
			s.loadClasspath(cp, logf)
		}
		if !fresh {
			synced, err := deps.Sync(root, deps.Options{Offline: s.offline, Force: true, Log: logf})
			if err != nil {
				logf("dependencies: %v", err)
				s.endProgress(token, "failed: "+err.Error())
				if cp == nil {
					s.tasks <- func() {
						s.conn.Notify("window/showMessage", map[string]any{"type": 2,
							"message": "kotlin-lsp: could not resolve dependencies: " + err.Error()})
					}
				}
				return
			}
			cp = synced
			s.loadClasspath(cp, logf)
		}
		s.endProgress(token, fmt.Sprintf("%d libraries indexed in %.1fs", len(cp.Jars), time.Since(start).Seconds()))
	}()
}

// loadClasspath generates/loads stubs for cp and indexes them (called off the main loop).
func (s *Server) loadClasspath(cp *deps.Classpath, logf func(string, ...any)) {
	cp.Jars = withPlatformJar(cp, logf)
	stubs := library.Stubs(filepath.Join(deps.CacheDir(), "stubs"), cp.Jars, logf)
	srcs := libSources(cp, stubs)
	logf("indexing %d library packages", len(srcs))
	optIn := deps.FindOptIns(cp.Root)
	s.ws.SetGlobalOptIns(optIn.Markers, optIn.All)
	s.ws.SetLibraries(srcs)
	s.startDocs(cp.Jars, s.logger.Printf)
	stdlib := false
	for _, l := range cp.Libraries {
		if strings.HasPrefix(l, "org.jetbrains.kotlin:kotlin-stdlib:") {
			stdlib = true
		}
	}
	s.tasks <- func() {
		s.optInKnown = true
		s.libsReady = stdlib
		s.refreshOpenDiagnostics()
	}
}

func (s *Server) beginProgress(title, msg string) string {
	if !s.progress || s.conn == nil {
		return ""
	}
	s.reqID++
	token := fmt.Sprintf("kotlin-lsp/%d", s.reqID)
	s.conn.Request(1_000_000+s.reqID, "window/workDoneProgress/create", map[string]any{"token": token})
	s.conn.Notify("$/progress", map[string]any{"token": token, "value": map[string]any{"kind": "begin", "title": title, "message": msg}})
	return token
}

func (s *Server) reportProgress(token, msg string) {
	if token == "" {
		return
	}
	s.conn.Notify("$/progress", map[string]any{"token": token, "value": map[string]any{"kind": "report", "message": msg}})
}

func (s *Server) endProgress(token, msg string) {
	if token == "" {
		return
	}
	s.conn.Notify("$/progress", map[string]any{"token": token, "value": map[string]any{"kind": "end", "message": msg}})
}

// loadLibrariesSync is used by the CLI: resolve (downloading if needed) and index libraries.
func (s *Server) loadLibrariesSync(dir string, logf func(string, ...any)) {
	root := deps.FindRoot(dir)
	if root == "" {
		s.optInKnown = true
		return
	}
	optIn := deps.FindOptIns(root)
	s.ws.SetGlobalOptIns(optIn.Markers, optIn.All)
	s.optInKnown = true
	cp, err := deps.Sync(root, deps.Options{Log: logf})
	if err != nil {
		logf("dependencies: %v", err)
		return
	}
	stubs := library.Stubs(filepath.Join(deps.CacheDir(), "stubs"), withPlatformJar(cp, logf), logf)
	srcs := libSources(cp, stubs)
	s.ws.SetLibraries(srcs)
	s.ws.SetLibraryResources(libraryResources(cp))
	for _, l := range cp.Libraries {
		if strings.HasPrefix(l, "org.jetbrains.kotlin:kotlin-stdlib:") {
			s.libsReady = true
		}
	}
}

// withPlatformJar returns the classpath jars plus, for non-Android projects, the installed JDK's
// java.base (so java.lang / java.util / java.io ... are visible). Without a JDK the analysis falls
// back to a built-in list of java.lang names and treats java.* imports as opaque.
func withPlatformJar(cp *deps.Classpath, logf func(string, ...any)) []string {
	jars := cp.Jars
	if cp.Android != "" {
		return jars
	}
	jdk, err := deps.JDKJar()
	if err != nil {
		logf("jdk: %v", err)
		return jars
	}
	return append(append([]string(nil), jars...), jdk)
}

// libSources turns stubs into library sources, marking those of test-only jars.
func libSources(cp *deps.Classpath, stubs []library.Stub) []analysis.LibSource {
	test := map[string]bool{}
	for _, j := range cp.TestJars {
		test[j] = true
	}
	srcs := make([]analysis.LibSource, len(stubs))
	for i, st := range stubs {
		srcs[i] = analysis.LibSource{Path: st.Path, Source: st.Source, Test: test[st.Jar]}
	}
	return srcs
}
