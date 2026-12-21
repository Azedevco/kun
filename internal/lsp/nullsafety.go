package lsp

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// unsafeCallDiagnostics reports member accesses with `.` on receivers of nullable type.
// Like the unresolved-reference check it needs the libraries (declared nullability of library
// functions) and a file whose imports all resolve.
func (s *Server) unsafeCallDiagnostics(f *analysis.File) []Diagnostic {
	if !s.libsFor(f) || strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) {
		return nil
	}
	r := s.ws.NewResolver()
	if !r.ImportsResolved(f) {
		return nil
	}
	var out []Diagnostic
	code := f.Code()
	for j, t := range code {
		if t.Kind != kotlin.Ident || j < 2 || code[j-1].Kind != kotlin.Op || code[j-1].Text != "." {
			continue
		}
		if off := t.Start; off >= f.AST.PackageStart && off < f.AST.PackageEnd {
			continue
		}
		inImport := false
		for _, im := range f.AST.Imports {
			inImport = inImport || t.Start >= im.Start && t.Start < im.End
		}
		if inImport {
			continue
		}
		if recv, bad := r.UnsafeCall(f, j); bad {
			out = append(out, Diagnostic{Range: f.Doc.Range(code[j-1].Start, t.End), Severity: SevError, Source: "kotlin",
				Code: "UNSAFE_CALL", Message: analysis.UnsafeCallMessage(recv)})
		}
	}
	return out
}
