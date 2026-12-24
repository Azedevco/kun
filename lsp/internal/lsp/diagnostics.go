package lsp

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

// operator convention names that may be used implicitly (by, +, [], destructuring, ...).
var implicitOperators = map[string]bool{
	"getValue": true, "setValue": true, "provideDelegate": true, "invoke": true, "plus": true, "minus": true,
	"times": true, "div": true, "rem": true, "get": true, "set": true, "contains": true, "iterator": true,
	"next": true, "hasNext": true, "compareTo": true, "equals": true, "rangeTo": true, "rangeUntil": true,
	"plusAssign": true, "minusAssign": true, "unaryMinus": true, "unaryPlus": true, "not": true, "inc": true, "dec": true,
	"component1": true, "component2": true, "component3": true, "component4": true, "component5": true,
}

func (s *Server) diagnostics(f *analysis.File) []Diagnostic {
	out := []Diagnostic{}
	if analysis.IsGeneratedPath(analysis.URIToPath(f.URI)) {
		return out // build-tool output (build/generated/...): indexed, never diagnosed
	}
	doc := f.Doc
	for _, e := range f.AST.Errors {
		sev := SevError
		if e.Warning {
			sev = SevWarning
		}
		end := e.End
		if end <= e.Start {
			end = e.Start
		}
		code := e.Code
		if code == "" {
			code = "SYNTAX"
		}
		out = append(out, Diagnostic{Range: doc.Range(e.Start, end), Severity: sev, Source: "kotlin", Message: e.Msg, Code: code})
	}
	// semantic checks are noisy on broken files; still run them, they are conservative
	out = append(out, s.importDiagnostics(f)...)
	out = append(out, s.platformImportDiagnostics(f)...)
	out = append(out, s.unresolvedImportDiagnostics(f)...)
	out = append(out, s.packageDiagnostics(f)...)
	out = append(out, s.redeclarations(f)...)
	out = append(out, s.localDiagnostics(f)...)
	out = append(out, s.unresolvedDiagnostics(f)...)
	out = append(out, s.callDiagnostics(f)...)
	out = append(out, s.unsafeCallDiagnostics(f)...)
	out = append(out, s.optInDiagnostics(f)...)
	out = append(out, s.delegateDiagnostics(f)...)
	out = append(out, s.whenClassDiagnostics(f)...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Range.Start, out[j].Range.Start
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Character < b.Character
	})
	return out
}

// libsFor reports whether the library-dependent checks may run on f: the libraries are indexed
// and describe f's API (not so in a KMP source set compiled only for iOS, JS, ...).
func (s *Server) libsFor(f *analysis.File) bool {
	return s.libsReady && s.ws.PlatformLibsApply(f)
}

// platformImportDiagnostics reports imports of the JVM/Android platform API (java.*, android.*)
// in a KMP source set that is also compiled for a non-JVM target, where they cannot resolve.
func (s *Server) platformImportDiagnostics(f *analysis.File) []Diagnostic {
	if strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) || !s.ws.PlatformAPIHidden(f) {
		return nil
	}
	var out []Diagnostic
	for _, im := range f.AST.Imports {
		root := im.Path
		if i := strings.IndexByte(root, '.'); i >= 0 {
			root = root[:i]
		}
		if !analysis.PlatformImport(im.Path) {
			continue
		}
		start := im.Start
		if k := strings.Index(f.Doc.Text[im.Start:im.End], root); k >= 0 {
			start = im.Start + k
		}
		out = append(out, Diagnostic{Range: f.Doc.Range(start, start+len(root)), Severity: SevError, Source: "kotlin",
			Code: "UNRESOLVED_REFERENCE", Message: "Unresolved reference '" + root + "'."})
	}
	return out
}

// unresolvedImportDiagnostics reports single-name imports whose path does not resolve: a package
// that is not on f's compile classpath (a test-only dependency seen from src/main) or a name that a
// known package does not declare.
func (s *Server) unresolvedImportDiagnostics(f *analysis.File) []Diagnostic {
	if !s.libsFor(f) || strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) || s.ws.PlatformAPIHidden(f) {
		return nil
	}
	var out []Diagnostic
	r := s.ws.NewResolver()
	var wsPkgs map[string]bool
	for _, im := range f.AST.Imports {
		if im.Path == "" || im.Star {
			continue
		}
		if wsPkgs == nil {
			wsPkgs = r.WorkspacePkgPrefixes()
		}
		seg, off, ok := r.UnresolvedImport(f, im, wsPkgs)
		if !ok {
			continue
		}
		start := im.Start
		if k := strings.Index(f.Doc.Text[im.Start:im.End], im.Path); k >= 0 {
			start = im.Start + k + off
		} else if k := strings.Index(f.Doc.Text[im.Start:im.End], seg); k >= 0 {
			start = im.Start + k
		}
		out = append(out, Diagnostic{Range: f.Doc.Range(start, start+len(seg)), Severity: SevError, Source: "kotlin",
			Code: "UNRESOLVED_REFERENCE", Message: "Unresolved reference '" + seg + "'."})
	}
	return out
}

// packageDiagnostics warns when a file under a source root (src/<set>/java|kotlin/) declares no
// package although its directory implies one (on Android, a class the manifest names is then not
// found at run time), or a package its directory does not match. The directories may leave out a
// common root package (`package com.example.app.ui` in src/main/kotlin/ui/), as Kotlin allows.
func (s *Server) packageDiagnostics(f *analysis.File) []Diagnostic {
	if strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) {
		return nil
	}
	want, ok := analysis.ExpectedPackage(analysis.URIToPath(f.URI))
	have := f.AST.Package
	if !ok || want == have || want == "" {
		return nil
	}
	if have != "" && strings.HasSuffix("."+have, "."+want) {
		return nil
	}
	data := map[string]string{"package": want}
	if have == "" {
		end := strings.IndexByte(f.Doc.Text, '\n')
		if end < 0 {
			end = len(f.Doc.Text)
		}
		return []Diagnostic{{Range: f.Doc.Range(0, end), Severity: SevWarning, Source: "kotlin", Code: "MISSING_PACKAGE",
			Message: "Missing package declaration: expected 'package " + want + "'", Data: data}}
	}
	start, end := packageNameRange(f)
	return []Diagnostic{{Range: f.Doc.Range(start, end), Severity: SevWarning, Source: "kotlin", Code: "PACKAGE_DIRECTORY_MISMATCH",
		Message: "Package directive '" + have + "' does not match file location '" + want + "'", Data: data}}
}

// packageNameRange returns the offsets of the package name in the package header.
func packageNameRange(f *analysis.File) (int, int) {
	start, end := f.AST.PackageStart, f.AST.PackageEnd
	if end > start && end <= len(f.Doc.Text) {
		if k := strings.Index(f.Doc.Text[start:end], f.AST.Package); k >= 0 {
			return start + k, start + k + len(f.AST.Package)
		}
	}
	return start, end
}

// packageInsertOffset is where a package header goes: after file annotations (`@file:...`) and
// leading comments, before the imports and declarations.
func packageInsertOffset(f *analysis.File) int {
	code := f.Code()
	off := 0
	for i := 0; i < len(code); i++ {
		if code[i].Kind != kotlin.At || i+2 >= len(code) || code[i+1].Text != "file" || code[i+2].Text != ":" {
			break
		}
		// skip the annotation: name, optional (...) or [...]
		j := i + 3
		if j < len(code) && code[j].Kind == kotlin.LBracket {
			for depth := 0; j < len(code); j++ {
				if code[j].Kind == kotlin.LBracket {
					depth++
				} else if code[j].Kind == kotlin.RBracket {
					if depth--; depth == 0 {
						break
					}
				}
			}
		} else {
			for j+2 < len(code) && code[j+1].Text == "." {
				j += 2
			}
			if j+1 < len(code) && code[j+1].Kind == kotlin.LParen {
				j++
				for depth := 0; j < len(code); j++ {
					if code[j].Kind == kotlin.LParen {
						depth++
					} else if code[j].Kind == kotlin.RParen {
						if depth--; depth == 0 {
							break
						}
					}
				}
			}
		}
		if j >= len(code) {
			break
		}
		off = code[j].End
		i = j
	}
	if off == 0 {
		return 0
	}
	if nl := strings.IndexByte(f.Doc.Text[off:], '\n'); nl >= 0 {
		return off + nl + 1
	}
	return len(f.Doc.Text)
}

func (s *Server) importDiagnostics(f *analysis.File) []Diagnostic {
	var out []Diagnostic
	used := map[string]bool{}
	inImport := func(off int) bool {
		for _, im := range f.AST.Imports {
			if off >= im.Start && off < im.End {
				return true
			}
		}
		return false
	}
	for _, t := range f.AST.Tokens {
		switch t.Kind {
		case kotlin.Ident:
			if !inImport(t.Start) {
				used[strings.Trim(t.Text, "`")] = true
			}
		case kotlin.TemplateShort:
			used[strings.Trim(strings.TrimLeft(t.Text, "$"), "`")] = true
		case kotlin.DocComment:
			// KDoc links: [Name]
			txt := t.Text
			for {
				i := strings.IndexByte(txt, '[')
				if i < 0 {
					break
				}
				j := strings.IndexByte(txt[i:], ']')
				if j < 0 {
					break
				}
				ref := txt[i+1 : i+j]
				if k := strings.IndexByte(ref, '.'); k >= 0 {
					ref = ref[:k]
				}
				used[ref] = true
				txt = txt[i+j:]
			}
		}
	}
	seen := map[string]bool{}
	for _, im := range f.AST.Imports {
		r := f.Doc.Range(im.Start, im.End)
		key := im.Path + " as " + im.Alias
		if im.Star {
			key += ".*"
		}
		if seen[key] {
			out = append(out, Diagnostic{Range: r, Severity: SevWarning, Source: "kotlin", Code: "DUPLICATE_IMPORT",
				Message: "Duplicate import '" + im.Path + "'", Tags: []int{TagUnnecessary}})
			continue
		}
		seen[key] = true
		if im.Star || im.Path == "" {
			continue
		}
		name := im.Name()
		if !used[name] && !implicitOperators[name] {
			out = append(out, Diagnostic{Range: r, Severity: SevWarning, Source: "kotlin", Code: "UNUSED_IMPORT",
				Message: "Unused import directive '" + im.Path + "'", Tags: []int{TagUnnecessary}})
		}
	}
	return out
}

// paramTypes builds an overload key: type parameters are replaced by their bounds.
func paramTypes(d *kotlin.Decl) string {
	subst := func(t string) string {
		for _, tp := range d.TypeParams {
			if strings.TrimSuffix(t, "?") == tp.Name {
				if tp.Type != "" {
					return tp.Type
				}
				return "Any?"
			}
		}
		return strings.ReplaceAll(t, " ", "")
	}
	var parts []string
	for _, p := range d.Params {
		t := subst(p.Type)
		if p.HasModifier("vararg") {
			t = "vararg " + t
		}
		parts = append(parts, t)
	}
	return subst(d.Receiver) + "|" + strings.Join(parts, ",")
}

func hasAnnotation(d *kotlin.Decl, name string) bool {
	for _, a := range d.Annotations {
		if strings.HasPrefix(a, "@"+name) || strings.Contains(a, ":"+name) {
			return true
		}
	}
	return false
}

func (s *Server) redeclarations(f *analysis.File) []Diagnostic {
	var out []Diagnostic
	check := func(ds []*kotlin.Decl) {
		props := map[string]*kotlin.Decl{}
		types := map[string]*kotlin.Decl{}
		funs := map[string]*kotlin.Decl{}
		for _, d := range ds {
			if d.Name == "" || d.Implicit {
				continue
			}
			var prev *kotlin.Decl
			var msg string
			switch {
			case d.Kind == kotlin.KindProperty && d.Receiver == "":
				prev, msg = props[d.Name], "Conflicting declarations: "
				props[d.Name] = d
			case analysis.IsClassLike(d) || d.Kind == kotlin.KindTypeAlias:
				if d.Kind == kotlin.KindEnumEntry {
					prev, msg = types[d.Name], "Redeclaration: "
				} else {
					prev, msg = types[d.Name], "Redeclaration: "
				}
				types[d.Name] = d
			case d.Kind == kotlin.KindFunction:
				key := d.Name + "\x00" + paramTypes(d)
				prev, msg = funs[key], "Conflicting overloads: "
				funs[key] = d
			}
			if prev != nil && (hasAnnotation(prev, "JvmName") || hasAnnotation(d, "JvmName") ||
				hasAnnotation(prev, "Deprecated") || hasAnnotation(d, "Deprecated")) {
				prev = nil // platform-renamed or hidden overloads are legal
			}
			if prev != nil && !prev.HasModifier("expect") && !d.HasModifier("expect") &&
				!prev.HasModifier("actual") && !d.HasModifier("actual") {
				for _, x := range []*kotlin.Decl{prev, d} {
					out = append(out, Diagnostic{Range: f.Doc.Range(x.NameStart, x.NameEnd), Severity: SevError,
						Source: "kotlin", Code: "REDECLARATION", Message: msg + x.Signature()})
				}
			}
		}
	}
	check(f.AST.Decls)
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if analysis.IsClassLike(d) {
			// constructor `val` params appear as children; dedupe identical pointers
			uniq := make([]*kotlin.Decl, 0, len(d.Children))
			seen := map[*kotlin.Decl]bool{}
			for _, c := range d.Children {
				if !seen[c] {
					seen[c] = true
					uniq = append(uniq, c)
				}
			}
			check(uniq)
		}
		return true
	})
	return out
}

// localDiagnostics: val reassignment and unused local variables.
func (s *Server) localDiagnostics(f *analysis.File) []Diagnostic {
	var out []Diagnostic
	r := s.ws.NewResolver()
	code := f.Code()
	usedLocals := map[*kotlin.Decl]bool{}
	for j, t := range code {
		if t.Kind != kotlin.Ident && t.Kind != kotlin.TemplateShort {
			continue
		}
		if t.Kind == kotlin.Ident && f.DeclAtName(t.Start) != nil {
			continue
		}
		name := strings.Trim(strings.TrimLeft(t.Text, "$"), "`")
		// cheap pre-filter: only resolve identifiers that might be locals
		var targets []analysis.Target
		if !analysis.IsQualified(code, j) {
			targets = r.Lookup(f, t.Start, name)
		}
		for _, tg := range targets {
			if tg.File == f {
				usedLocals[tg.Decl] = true
			}
		}
		// assignment to val: x = ..., x += ...
		if j+1 < len(code) && code[j+1].Kind == kotlin.Op && code[j+1].Text == "=" && !analysis.IsQualified(code, j) {
			if j > 0 && (code[j-1].Kind == kotlin.LParen || code[j-1].Text == ",") && code[j+1].Text == "=" {
				continue // named argument
			}
			for _, tg := range targets {
				d := tg.Decl
				reassignable := d.IsVar
				isVal := false
				switch d.Kind {
				case kotlin.KindLocalVariable:
					isVal = !d.IsVar && d.Initializer != ""
				case kotlin.KindParameter:
					isVal = d.Parent != nil && (d.Parent.Kind == kotlin.KindFunction || d.Parent.Kind == kotlin.KindConstructor)
				case kotlin.KindLambdaParam:
					isVal = true
				}
				if isVal && !reassignable {
					out = append(out, Diagnostic{Range: f.Doc.Range(t.Start, t.End), Severity: SevError, Source: "kotlin",
						Code: "VAL_REASSIGNMENT", Message: "'val' cannot be reassigned."})
				}
				break
			}
		}
	}
	fileSuppressed := suppresses(f.AST.Annotations, "UNUSED_VARIABLE")
	f.AST.Walk(func(d *kotlin.Decl) bool {
		for _, l := range d.Locals {
			if l.Kind != kotlin.KindLocalVariable || l.Implicit || l.Name == "_" || usedLocals[l] || l.NameEnd <= l.NameStart || l.Delegated {
				continue
			}
			if fileSuppressed || suppressedAt(l, d, "UNUSED_VARIABLE") {
				continue
			}
			if strings.HasPrefix(l.Initializer, "for:") || strings.HasPrefix(l.Initializer, "catch:") {
				continue // loop variables and catch parameters are often intentionally unused
			}
			kind := "Variable"
			out = append(out, Diagnostic{Range: f.Doc.Range(l.NameStart, l.NameEnd), Severity: SevWarning, Source: "kotlin",
				Code: "UNUSED_VARIABLE", Message: kind + " '" + l.Name + "' is never used", Tags: []int{TagUnnecessary}})
		}
		return true
	})
	return out
}

// unresolvedDiagnostics reports references that resolve to nothing. It needs the project's
// libraries (the Kotlin stdlib at least) to be indexed, and is conservative:
// anything the analysis cannot fully see is assumed to be fine.
func (s *Server) unresolvedDiagnostics(f *analysis.File) []Diagnostic {
	if !s.libsFor(f) || strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) {
		return nil
	}
	var out []Diagnostic
	r := s.ws.NewResolver()
	if !r.NamesCertain(f) {
		if os.Getenv("KLS_DEBUG_GATE") != "" {
			fmt.Fprintf(os.Stderr, "gate-skip %s\n", f.URI)
			for _, im := range f.AST.Imports {
				if im.Path != "" && !r.ImportResolvedPublic(im) {
					fmt.Fprintf(os.Stderr, "gate-skip-import %s\n", im.Path)
				}
			}
		}
		return nil
	}
	code := f.Code()
	inHeader := func(off int) bool {
		if off >= f.AST.PackageStart && off < f.AST.PackageEnd {
			return true
		}
		for _, im := range f.AST.Imports {
			if off >= im.Start && off < im.End {
				return true
			}
		}
		return false
	}
	for j, t := range code {
		if t.Kind != kotlin.Ident && t.Kind != kotlin.TemplateShort {
			continue
		}
		if inHeader(t.Start) {
			continue
		}
		bad := false
		if t.Kind == kotlin.Ident && analysis.IsQualified(code, j) {
			bad = r.UnresolvedMember(f, j)
		} else {
			bad = r.UnresolvedName(f, j)
		}
		if bad {
			name := strings.Trim(strings.TrimLeft(t.Text, "$"), "`")
			start := t.Start
			if t.Kind == kotlin.TemplateShort {
				start = t.End - len(strings.TrimLeft(t.Text, "$"))
			}
			out = append(out, Diagnostic{Range: f.Doc.Range(start, t.End), Severity: SevError, Source: "kotlin",
				Code: "UNRESOLVED_REFERENCE", Message: "Unresolved reference '" + name + "'."})
		}
	}
	return out
}

func isAssignOp(s string) bool {
	switch s {
	case "=", "+=", "-=", "*=", "/=", "%=":
		return true
	}
	return false
}

// callDiagnostics reports wrong argument counts, unknown named arguments and literal type mismatches.
func (s *Server) callDiagnostics(f *analysis.File) []Diagnostic {
	if strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) {
		return nil
	}
	r := s.ws.NewResolver()
	var out []Diagnostic
	checks := r.CallChecksNoStdlib // dependencies not indexed: only judge capitalized callees
	if s.libsReady {
		checks = r.CallChecks
	}
	if !s.ws.PlatformLibsApply(f) {
		// a KMP source set for non-JVM targets: the indexed (JVM) libraries are not its API, so
		// even a capitalized callee may be a library class with other constructors there
		return nil
	}
	for _, p := range checks(f) {
		d := Diagnostic{Range: f.Doc.Range(p.Start, p.End), Severity: SevError, Source: "kotlin", Code: p.Code, Message: p.Message}
		if len(p.Data) > 0 {
			d.Data = p.Data
		}
		out = append(out, d)
	}
	return out
}

// optInDiagnostics reports uses of experimental APIs (declarations marked with an @RequiresOptIn
// annotation) without opt-in. It waits until the build's project-wide opt-ins are known.
func (s *Server) optInDiagnostics(f *analysis.File) []Diagnostic {
	if !s.optInKnown || strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) || !s.ws.PlatformLibsApply(f) {
		return nil
	}
	var out []Diagnostic
	r := s.ws.NewResolver()
	for _, p := range r.OptInChecks(f, !s.libsReady) {
		sev := SevError
		if p.Warning {
			sev = SevWarning
		}
		out = append(out, Diagnostic{Range: f.Doc.Range(p.Start, p.End), Severity: sev, Source: "kotlin", Code: p.Code, Message: p.Message,
			Data: map[string]string{"optInMarker": p.Marker}})
	}
	return out
}

// delegateDiagnostics reports delegated properties whose delegate lacks getValue/setValue.
func (s *Server) delegateDiagnostics(f *analysis.File) []Diagnostic {
	if !s.libsFor(f) || strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) {
		return nil
	}
	var out []Diagnostic
	for _, p := range s.ws.NewResolver().DelegateChecks(f) {
		out = append(out, Diagnostic{Range: f.Doc.Range(p.Start, p.End), Severity: SevError, Source: "kotlin", Code: p.Code, Message: p.Message,
			Data: map[string]string{"delegateFunc": p.Func, "delegateImports": strings.Join(p.Imports, ",")}})
	}
	return out
}

// whenClassDiagnostics reports when-branch conditions that name a class where `is Class` is meant.
func (s *Server) whenClassDiagnostics(f *analysis.File) []Diagnostic {
	if !s.libsFor(f) || strings.HasSuffix(f.URI, ".kts") || s.ws.IsLibrary(f) || s.ws.IsBuiltin(f) {
		return nil
	}
	var out []Diagnostic
	for _, p := range s.ws.NewResolver().WhenClassChecks(f) {
		out = append(out, Diagnostic{Range: f.Doc.Range(p.Start, p.End), Severity: SevError, Source: "kotlin", Code: p.Code, Message: p.Message,
			Data: map[string]string{"className": p.Name}})
	}
	return out
}

// suppresses reports whether one of annos is a `@Suppress`/`@SuppressWarnings` naming code
// (or IntelliJ's broader "unused" for the UNUSED_* warnings).
func suppresses(annos []string, code string) bool {
	for _, a := range annos {
		a = strings.TrimPrefix(a, "@")
		if i := strings.Index(a, ":"); i >= 0 && i < strings.Index(a+"(", "(") {
			a = a[i+1:] // use-site target: @file:Suppress(...)
		}
		name, args, _ := strings.Cut(a, "(")
		name = name[strings.LastIndex(name, ".")+1:]
		if name != "Suppress" && name != "SuppressWarnings" {
			continue
		}
		if strings.Contains(args, `"`+code+`"`) ||
			strings.HasPrefix(code, "UNUSED_") && strings.Contains(args, `"unused"`) {
			return true
		}
	}
	return false
}

// suppressedAt reports whether code is suppressed on the local l or on any declaration
// enclosing it (starting at its owner d).
func suppressedAt(l, d *kotlin.Decl, code string) bool {
	if suppresses(l.Annotations, code) {
		return true
	}
	for p := d; p != nil; p = p.Parent {
		if suppresses(p.Annotations, code) {
			return true
		}
	}
	return false
}
