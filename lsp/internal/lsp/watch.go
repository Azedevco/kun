package lsp

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
)

// ---- watched files ----
//
// External edits (git checkout, code generators, another editor) reach the index through
// workspace/didChangeWatchedFiles. Clients that support dynamic registration are asked to watch
// Kotlin sources; others send the events they were configured to send.

func (s *Server) registerWatchers() {
	if !s.watchDyn {
		return
	}
	s.reqID++
	s.conn.Request(1_000_000+s.reqID, "client/registerCapability", map[string]any{
		"registrations": []map[string]any{{
			"id":     "kotlin-lsp/watched-files",
			"method": "workspace/didChangeWatchedFiles",
			"registerOptions": map[string]any{"watchers": []map[string]any{
				{"globPattern": "**/*.kt"},
				{"globPattern": "**/*.kts"},
				// folder deletions (a removed package directory) arrive as one event for the folder
				{"globPattern": "**/*", "kind": 4},
			}},
		}},
	})
}

// applyWatchedChanges updates the index from file events and reports whether anything changed.
// Open documents are owned by the client and are left alone.
func (s *Server) applyWatchedChanges(changes []FileEvent) bool {
	changed := false
	for _, c := range changes {
		if !strings.HasPrefix(c.URI, "file://") {
			continue
		}
		path := analysis.URIToPath(c.URI)
		isKotlin := strings.HasSuffix(path, ".kt") || strings.HasSuffix(path, ".kts")
		if !isKotlin {
			if c.Type == 3 && s.ws.RemoveDir(strings.TrimSuffix(c.URI, "/")) > 0 {
				changed = true
			}
			continue
		}
		if f := s.ws.Get(c.URI); f != nil && f.Open {
			continue
		}
		if c.Type == 3 {
			if s.ws.Get(c.URI) != nil {
				s.ws.Remove(c.URI)
				changed = true
			}
			continue
		}
		if !s.indexedPath(path) {
			continue
		}
		s.ws.Close(c.URI) // (re)load from disk; removes the file when it is gone
		changed = true
	}
	return changed
}

// indexedPath reports whether a file at path belongs to the indexed sources of a workspace root
// (with no roots, every Kotlin file counts).
func (s *Server) indexedPath(path string) bool {
	if len(s.roots) == 0 {
		return true
	}
	for _, r := range s.roots {
		if analysis.Indexed(r, path) {
			return true
		}
	}
	return false
}
