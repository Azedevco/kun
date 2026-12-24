package lsp

import (
	"sort"
	"strings"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

func (s *Server) codeAction(p CodeActionParams) []CodeAction {
	f := s.file(p.TextDocument.URI)
	out := []CodeAction{}
	if f == nil {
		return out
	}
	uri := f.URI
	single := func(edits ...TextEdit) *WorkspaceEdit {
		return &WorkspaceEdit{Changes: map[string][]TextEdit{uri: edits}}
	}
	for _, d := range p.Context.Diagnostics {
		switch d.Code {
		case "UNUSED_IMPORT", "DUPLICATE_IMPORT":
			start := f.Doc.Offset(d.Range.Start)
			end := f.Doc.Offset(d.Range.End)
			// remove the whole line including the newline
			ls := f.Doc.LineStart(d.Range.Start.Line)
			le := f.Doc.LineStart(d.Range.End.Line + 1)
			if strings.TrimSpace(f.Doc.Text[ls:start]) == "" && strings.TrimSpace(f.Doc.Text[end:min(le, len(f.Doc.Text))]) == "" {
				start, end = ls, le
			}
			out = append(out, CodeAction{Title: "Remove unused import", Kind: "quickfix", IsPreferred: true,
				Diagnostics: []Diagnostic{d}, Edit: single(TextEdit{Range: f.Doc.Range(start, end)})})
		case "MISSING_PACKAGE":
			if pkg := diagData(d, "package"); pkg != "" {
				at := packageInsertOffset(f)
				text := "package " + pkg + "\n\n"
				if at > 0 {
					text = "\npackage " + pkg + "\n"
				}
				out = append(out, CodeAction{Title: "Add 'package " + pkg + "'", Kind: "quickfix", IsPreferred: true,
					Diagnostics: []Diagnostic{d}, Edit: single(TextEdit{Range: f.Doc.Range(at, at), NewText: text})})
			}
		case "PACKAGE_DIRECTORY_MISMATCH":
			if pkg := diagData(d, "package"); pkg != "" {
				start, end := packageNameRange(f)
				out = append(out, CodeAction{Title: "Change package to '" + pkg + "'", Kind: "quickfix", IsPreferred: true,
					Diagnostics: []Diagnostic{d}, Edit: single(TextEdit{Range: f.Doc.Range(start, end), NewText: pkg})})
			}
		case "VAL_REASSIGNMENT":
			r := s.ws.NewResolver()
			_, ts := r.ResolveAt(f, f.Doc.Offset(d.Range.Start))
			for _, t := range ts {
				if t.File != f {
					continue
				}
				kw := t.Decl.SigStart
				if kw >= 0 && strings.HasPrefix(f.Doc.Text[kw:], "val") {
					out = append(out, CodeAction{Title: "Change 'val' to 'var'", Kind: "quickfix", IsPreferred: true,
						Diagnostics: []Diagnostic{d}, Edit: single(TextEdit{Range: f.Doc.Range(kw, kw+3), NewText: "var"})})
				}
				break
			}
		case "OPT_IN_USAGE_ERROR", "OPT_IN_USAGE":
			out = append(out, s.optInActions(f, d)...)
		case "DELEGATE_SPECIAL_FUNCTION_MISSING":
			out = append(out, s.delegateActions(f, d, p.Context.Diagnostics)...)
		case "NAMED_PARAMETER_NOT_FOUND", "NAMED_ARGUMENTS_NOT_ALLOWED":
			out = append(out, wrongImportActions(f, d)...)
		case "NO_COMPANION_OBJECT":
			out = append(out, CodeAction{Title: "Add 'is'", Kind: "quickfix", IsPreferred: true, Diagnostics: []Diagnostic{d},
				Edit: single(TextEdit{Range: Range{Start: d.Range.Start, End: d.Range.Start}, NewText: "is "})})
		case kotlin.CodeNamedArgColon:
			start := f.Doc.Offset(d.Range.Start)
			end := f.Doc.Offset(d.Range.End)
			if start >= len(f.Doc.Text) || f.Doc.Text[start] != ':' {
				break
			}
			repl := " ="
			if start > 0 && (f.Doc.Text[start-1] == ' ' || f.Doc.Text[start-1] == '\t') {
				repl = "="
			}
			out = append(out, CodeAction{Title: "Use '=' for named argument", Kind: "quickfix", IsPreferred: true, Diagnostics: []Diagnostic{d},
				Edit: single(TextEdit{Range: f.Doc.Range(start, end), NewText: repl})})
		case "UNRESOLVED_REFERENCE":
			if a, ok := declareVarAction(f, d); ok {
				out = append(out, a)
			}
		case "UNUSED_VARIABLE":
			// `val _ = …` is not valid for a local before Kotlin 2.2: drop the declaration and
			// keep its initializer (whose side effects may matter)
			if a, ok := removeVariableAction(f, d); ok {
				out = append(out, a)
			}
		}
	}
	// import an unresolved name under the cursor
	off := f.Doc.Offset(p.Range.Start)
	r := s.ws.NewResolver()
	if tok, ts := r.ResolveAt(f, off); tok.Kind == kotlin.Ident && len(ts) == 0 {
		name := strings.Trim(tok.Text, "`")
		var cands []analysis.Target
		for _, t := range r.TypesNamedPrefix(name) {
			if t.Decl.Name == name {
				cands = append(cands, t)
			}
		}
		for _, t := range r.TopLevelNamedPrefix(name) {
			if t.Decl.Name == name {
				cands = append(cands, t)
			}
		}
		for _, t := range cands {
			if !s.ws.FileVisible(f, t.File) {
				continue // another KMP source set, or the JVM API in common code
			}
			if e := s.autoImport(f, t); e != nil {
				out = append(out, CodeAction{Title: "Import '" + r.QualifiedName(t) + "'", Kind: "quickfix", Edit: single(e...)})
			}
		}
	}
	// import an extension called on a receiver: `Modifier.padding(...)` without its import
	j := f.CodeIndex(off)
	if j < 0 && off > 0 {
		j = f.CodeIndex(off - 1)
	}
	if j >= 0 {
		seen := map[string]bool{}
		for _, a := range out {
			seen[strings.TrimSuffix(strings.TrimPrefix(a.Title, "Import '"), "'")] = true
		}
		first := true
		for _, t := range r.ImportableExtensions(f, j) {
			qn := r.QualifiedName(t)
			if seen[qn] || !s.ws.FileVisible(f, t.File) {
				continue
			}
			seen[qn] = true
			// the name is imported from elsewhere for another receiver (`filled.KeyboardArrowRight`
			// used on Icons.AutoMirrored.Filled): replacing that import is the fix, if nothing else uses it
			if old := replaceableImport(f, t.Decl.Name, qn); old != "" {
				d := Diagnostic{Data: map[string]string{"import": old, "suggest": qn}}
				for _, a := range wrongImportActions(f, d) {
					a.Diagnostics, a.IsPreferred = nil, first
					out = append(out, a)
					first = false
				}
			}
			if e := s.autoImport(f, t); e != nil {
				out = append(out, CodeAction{Title: "Import '" + qn + "'", Kind: "quickfix", IsPreferred: first, Edit: single(e...)})
				first = false
			}
		}
	}
	if edits := s.organizeImports(f); edits != nil {
		out = append(out, CodeAction{Title: "Organize imports", Kind: "source.organizeImports", Edit: single(edits...)})
	}
	return out
}

// declareVarAction offers `var x` for an unresolved `x = value` that starts a line (a statement).
func declareVarAction(f *analysis.File, d Diagnostic) (CodeAction, bool) {
	start, end := f.Doc.Offset(d.Range.Start), f.Doc.Offset(d.Range.End)
	src := f.Doc.Text
	if start < 0 || end > len(src) || start >= end {
		return CodeAction{}, false
	}
	rest := strings.TrimLeft(src[end:], " \t")
	if !strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, "==") {
		return CodeAction{}, false
	}
	ls := f.Doc.LineStart(d.Range.Start.Line)
	if strings.TrimSpace(src[ls:start]) != "" {
		return CodeAction{}, false
	}
	name := src[start:end]
	pos := f.Doc.Range(start, start)
	return CodeAction{Title: "Declare 'var " + name + "'", Kind: "quickfix", IsPreferred: true, Diagnostics: []Diagnostic{d},
		Edit: &WorkspaceEdit{Changes: map[string][]TextEdit{f.URI: {{Range: pos, NewText: "var "}}}}}, true
}

// organizeImports sorts imports and drops unused/duplicate ones.
func (s *Server) organizeImports(f *analysis.File) []TextEdit {
	ims := f.AST.Imports
	if len(ims) == 0 {
		return nil
	}
	unused := map[int]bool{}
	for _, d := range s.importDiagnostics(f) {
		unused[f.Doc.Offset(d.Range.Start)] = true
	}
	var keep []string
	seen := map[string]bool{}
	for _, im := range ims {
		if unused[im.Start] {
			continue
		}
		line := strings.TrimSpace(f.Doc.Text[im.Start:im.End])
		line = strings.TrimSuffix(line, ";")
		if seen[line] {
			continue
		}
		seen[line] = true
		keep = append(keep, line)
	}
	sort.Slice(keep, func(i, j int) bool {
		// java/javax/kotlin last, alias imports at the end, per IntelliJ defaults
		ki, kj := importGroup(keep[i]), importGroup(keep[j])
		if ki != kj {
			return ki < kj
		}
		return keep[i] < keep[j]
	})
	start := ims[0].Start
	end := ims[len(ims)-1].End
	newText := strings.Join(keep, "\n")
	if newText == f.Doc.Text[start:end] {
		return nil
	}
	if newText == "" {
		// also eat the trailing newline
		if end < len(f.Doc.Text) && f.Doc.Text[end] == '\n' {
			end++
		}
	}
	return []TextEdit{{Range: f.Doc.Range(start, end), NewText: newText}}
}

func importGroup(line string) int {
	p := strings.TrimPrefix(line, "import ")
	switch {
	case strings.Contains(p, " as "):
		return 3
	case strings.HasPrefix(p, "java.") || strings.HasPrefix(p, "javax.") || strings.HasPrefix(p, "kotlin.") && !strings.HasPrefix(p, "kotlinx."):
		return 2
	}
	return 1
}

// optInMarker extracts the fully-qualified marker from an opt-in diagnostic.
func optInMarker(d Diagnostic) string {
	if m, ok := d.Data.(map[string]any); ok {
		if v, ok := m["optInMarker"].(string); ok {
			return v
		}
	}
	if m, ok := d.Data.(map[string]string); ok {
		return m["optInMarker"]
	}
	// the default message names the marker: "... must be marked with '@a.b.Marker' or ..."
	if i := strings.Index(d.Message, "marked with '@"); i >= 0 {
		rest := d.Message[i+len("marked with '@"):]
		if j := strings.IndexByte(rest, '\''); j > 0 {
			return rest[:j]
		}
	}
	return ""
}

// optInActions offers to opt in to the marker of an OPT_IN_USAGE diagnostic: with an @OptIn on the
// enclosing function (class, property) and with a file-level @file:OptIn.
func (s *Server) optInActions(f *analysis.File, d Diagnostic) []CodeAction {
	fq := optInMarker(d)
	if fq == "" || !strings.Contains(fq, ".") {
		return nil
	}
	simple := fq[strings.LastIndexByte(fq, '.')+1:]
	use := simple
	needImport := f.AST.Package == "" || fq != f.AST.Package+"."+simple
	for _, im := range f.AST.Imports {
		switch {
		case im.Path == fq && im.Alias == "":
			needImport = false
		case im.Path == fq:
			needImport, use = false, im.Alias
		case im.Star && im.Path+"."+simple == fq:
			needImport = false
		}
	}
	var importEdits []TextEdit
	if needImport {
		importEdits = []TextEdit{importEdit(f, fq)}
	}
	arg := use + "::class"
	single := func(edits ...TextEdit) *WorkspaceEdit {
		return &WorkspaceEdit{Changes: map[string][]TextEdit{f.URI: edits}}
	}
	var out []CodeAction
	off := f.Doc.Offset(d.Range.Start)
	var target *kotlin.Decl
	for _, e := range analysis.Enclosing(f, off) {
		if e.Kind == kotlin.KindFunction || e.Kind == kotlin.KindProperty || e.Kind == kotlin.KindConstructor || analysis.IsClassLike(e) {
			target = e
		}
	}
	// the innermost function wins; failing that, the innermost property or class
	var fn *kotlin.Decl
	for _, e := range analysis.Enclosing(f, off) {
		if e.Kind == kotlin.KindFunction || e.Kind == kotlin.KindConstructor {
			fn = e
		}
	}
	if fn != nil {
		target = fn
	}
	if target != nil && target.Name != "" && target.Name != "<script>" {
		if e, ok := optInDeclEdit(f, target, arg); ok {
			out = append(out, CodeAction{Title: "Opt in for '" + simple + "' on '" + target.Name + "'", Kind: "quickfix", IsPreferred: true,
				Diagnostics: []Diagnostic{d}, Edit: single(mergeEdits(f, append(importEdits, e))...)})
		}
	}
	if e, ok := optInFileEdit(f, arg); ok {
		out = append(out, CodeAction{Title: "Opt in for '" + simple + "' in the file", Kind: "quickfix",
			Diagnostics: []Diagnostic{d}, Edit: single(mergeEdits(f, append(importEdits, e))...)})
	}
	return out
}

// mergeEdits joins insertions at the same position (their order is the order given, reversed for
// text that must come first) so that the edit list has no ambiguous ties.
func mergeEdits(f *analysis.File, edits []TextEdit) []TextEdit {
	var out []TextEdit
	for _, e := range edits {
		merged := false
		for i := range out {
			if out[i].Range == e.Range && e.Range.Start == e.Range.End {
				// the declaration/annotation text goes before an import inserted at the same place
				out[i].NewText = e.NewText + out[i].NewText
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, e)
		}
	}
	return out
}

// matchParen returns the offset of the ')' closing the '(' at src[open], or -1.
func matchParen(src string, open int) int {
	depth := 0
	for i := open; i < len(src); i++ {
		switch src[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// optInDeclEdit adds `@OptIn(arg)` to d: into an existing @OptIn when there is one, otherwise as a
// new annotation line above d (or inline when d does not start its line).
func optInDeclEdit(f *analysis.File, d *kotlin.Decl, arg string) (TextEdit, bool) {
	src := f.Doc.Text
	for _, a := range d.Annotations {
		if !strings.HasPrefix(a, "@OptIn(") && !strings.HasPrefix(a, "@kotlin.OptIn(") {
			continue
		}
		at := strings.Index(src[d.Start:], a)
		if at < 0 {
			continue
		}
		at += d.Start
		open := at + strings.IndexByte(a, '(')
		if cl := matchParen(src, open); cl > 0 && cl < at+len(a) {
			inner := strings.TrimSpace(src[open+1 : cl])
			ins := ", " + arg
			pos := cl
			if strings.HasSuffix(inner, ",") {
				ins = " " + arg
			}
			// keep a multi-line argument list tidy: insert right after the last argument
			for pos > open+1 && (src[pos-1] == ' ' || src[pos-1] == '\n' || src[pos-1] == '\t' || src[pos-1] == '\r') {
				pos--
			}
			return TextEdit{Range: f.Doc.Range(pos, pos), NewText: ins}, true
		}
	}
	ls := f.Doc.LineStart(f.Doc.Position(d.Start).Line)
	prefix := src[ls:d.Start]
	if strings.TrimSpace(prefix) == "" {
		pos := f.Doc.Position(ls)
		return TextEdit{Range: Range{Start: pos, End: pos}, NewText: prefix + "@OptIn(" + arg + ")\n"}, true
	}
	pos := f.Doc.Position(d.Start)
	return TextEdit{Range: Range{Start: pos, End: pos}, NewText: "@OptIn(" + arg + ") "}, true
}

// optInFileEdit adds `@file:OptIn(arg)` to the file header (or extends an existing one).
func optInFileEdit(f *analysis.File, arg string) (TextEdit, bool) {
	src := f.Doc.Text
	headerEnd := 0 // no package directive: file annotations go first
	if f.AST.PackageEnd > 0 {
		headerEnd = strings.LastIndex(src[:f.AST.PackageStart], "package")
		if headerEnd < 0 {
			return TextEdit{}, false
		}
	}
	header := src[:headerEnd]
	for _, a := range f.AST.Annotations {
		if !strings.HasPrefix(a, "@file:OptIn(") {
			continue
		}
		at := strings.Index(header, a)
		if at < 0 {
			continue
		}
		open := at + strings.IndexByte(a, '(')
		if cl := matchParen(src, open); cl > 0 {
			inner := strings.TrimSpace(src[open+1 : cl])
			ins := ", " + arg
			if strings.HasSuffix(inner, ",") {
				ins = " " + arg
			}
			pos := cl
			for pos > open+1 && (src[pos-1] == ' ' || src[pos-1] == '\n' || src[pos-1] == '\t' || src[pos-1] == '\r') {
				pos--
			}
			return TextEdit{Range: f.Doc.Range(pos, pos), NewText: ins}, true
		}
	}
	pos := headerEnd
	p := f.Doc.Position(pos)
	return TextEdit{Range: Range{Start: p, End: p}, NewText: "@file:OptIn(" + arg + ")\n"}, true
}

// diagData reads a string entry of a diagnostic's Data (a map after a JSON round trip).
func diagData(d Diagnostic, key string) string {
	switch m := d.Data.(type) {
	case map[string]string:
		return m[key]
	case map[string]any:
		v, _ := m[key].(string)
		return v
	}
	return ""
}

// delegateActions offers to import the getValue/setValue extension a delegated property lacks, and
// (when both are missing) one action importing both.
func (s *Server) delegateActions(f *analysis.File, d Diagnostic, all []Diagnostic) []CodeAction {
	single := func(edits ...TextEdit) *WorkspaceEdit {
		return &WorkspaceEdit{Changes: map[string][]TextEdit{f.URI: edits}}
	}
	have := map[string]bool{}
	for _, im := range f.AST.Imports {
		if im.Alias == "" && !im.Star {
			have[im.Path] = true
		}
	}
	var out []CodeAction
	var group []Diagnostic
	for _, x := range all {
		if x.Code == d.Code && x.Range == d.Range {
			group = append(group, x)
		}
	}
	for _, imp := range strings.Split(diagData(d, "delegateImports"), ",") {
		if imp == "" || have[imp] {
			continue
		}
		out = append(out, CodeAction{Title: "Import '" + imp + "'", Kind: "quickfix", IsPreferred: true,
			Diagnostics: []Diagnostic{d}, Edit: single(importEdit(f, imp))})
	}
	// the first diagnostic of the range offers the combined action
	if len(group) > 1 && group[0].Message == d.Message {
		var qns []string
		seen := map[string]bool{}
		for _, x := range group {
			first := strings.Split(diagData(x, "delegateImports"), ",")[0]
			if first != "" && !have[first] && !seen[first] {
				seen[first] = true
				qns = append(qns, first)
			}
		}
		if len(qns) > 1 {
			var edits []TextEdit
			for i := len(qns) - 1; i >= 0; i-- { // same-place insertions come out reversed
				edits = append(edits, importEdit(f, qns[i]))
			}
			quoted := make([]string, len(qns))
			for i, q := range qns {
				quoted[i] = "'" + q + "'"
			}
			out = append(out, CodeAction{Title: "Import " + strings.Join(quoted, " and "), Kind: "quickfix",
				Diagnostics: group, Edit: single(mergeEdits(f, edits)...)})
		}
	}
	return out
}

// wrongImportActions offers, for a call rejected by the symbol it resolved to, to switch to a
// same-named symbol that accepts the call: the explicit import is replaced (keeping the imports
// sorted), or a new import is added when the symbol came in implicitly.
func wrongImportActions(f *analysis.File, d Diagnostic) []CodeAction {
	var out []CodeAction
	old := diagData(d, "import")
	for _, q := range strings.Split(diagData(d, "suggest"), "|") {
		if q == "" {
			continue
		}
		have := false
		for _, im := range f.AST.Imports {
			if im.Path == q && im.Alias == "" && !im.Star {
				have = true
			}
		}
		var edits []TextEdit
		title := "Replace import with '" + q + "'"
		ims := f.AST.Imports
		idx := -1
		for i, im := range ims {
			if old != "" && im.Path == old && im.Alias == "" && !im.Star {
				idx = i
			}
		}
		switch {
		case idx >= 0 && have:
			edits = []TextEdit{removeLineEdit(f, ims[idx])}
		case idx >= 0:
			if (idx == 0 || ims[idx-1].Path <= q) && (idx == len(ims)-1 || q <= ims[idx+1].Path) {
				edits = []TextEdit{{Range: f.Doc.Range(ims[idx].PathStart, ims[idx].PathEnd), NewText: q}}
			} else {
				edits = []TextEdit{removeLineEdit(f, ims[idx]), importEdit(f, q)}
			}
		case have:
			continue
		default:
			title = "Import '" + q + "'"
			edits = []TextEdit{importEdit(f, q)}
		}
		out = append(out, CodeAction{Title: title, Kind: "quickfix", IsPreferred: len(out) == 0,
			Diagnostics: []Diagnostic{d}, Edit: &WorkspaceEdit{Changes: map[string][]TextEdit{f.URI: edits}}})
	}
	return out
}

// removeLineEdit deletes the whole line of an import.
func removeLineEdit(f *analysis.File, im kotlin.Import) TextEdit {
	start, end := im.Start, im.End
	ls := f.Doc.LineStart(f.Doc.Position(start).Line)
	le := f.Doc.LineStart(f.Doc.Position(end).Line + 1)
	if strings.TrimSpace(f.Doc.Text[ls:start]) == "" && strings.TrimSpace(f.Doc.Text[end:min(le, len(f.Doc.Text))]) == "" {
		start, end = ls, le
	}
	return TextEdit{Range: f.Doc.Range(start, end)}
}

// removeVariableAction turns `val x = expr` (or `val x: T = expr`) into `expr`.
func removeVariableAction(f *analysis.File, d Diagnostic) (CodeAction, bool) {
	code := f.Code()
	start := f.Doc.Offset(d.Range.Start)
	j := f.CodeIndex(start)
	if j < 1 || code[j].Start != start || code[j-1].Kind != kotlin.Keyword || code[j-1].Text != "val" && code[j-1].Text != "var" {
		return CodeAction{}, false
	}
	nest := 0
	for k := j + 1; k+1 < len(code) && k < j+40; k++ {
		t := code[k]
		switch t.Kind {
		case kotlin.LParen, kotlin.LBracket:
			nest++
		case kotlin.RParen, kotlin.RBracket:
			nest--
		case kotlin.LBrace, kotlin.RBrace, kotlin.EOF:
			return CodeAction{}, false
		case kotlin.Keyword:
			if t.Text == "by" {
				return CodeAction{}, false
			}
		case kotlin.Op:
			if t.Text == ";" {
				return CodeAction{}, false
			}
			if t.Text == "=" && nest == 0 {
				return CodeAction{Title: "Remove variable '" + strings.Trim(code[j].Text, "`") + "'", Kind: "quickfix",
					Diagnostics: []Diagnostic{d},
					Edit:        &WorkspaceEdit{Changes: map[string][]TextEdit{f.URI: {{Range: f.Doc.Range(code[j-1].Start, code[k+1].Start), NewText: ""}}}}}, true
			}
		}
	}
	return CodeAction{}, false
}

// replaceableImport returns the path of the single explicit import of name in f that is not qn,
// when name is used only once outside the imports (so that replacing the import breaks nothing).
func replaceableImport(f *analysis.File, name, qn string) string {
	old := ""
	for _, im := range f.AST.Imports {
		if im.Star || im.Alias != "" || im.Name() != name || im.Path == qn {
			continue
		}
		if old != "" {
			return ""
		}
		old = im.Path
	}
	if old == "" {
		return ""
	}
	uses := 0
	for _, t := range f.Code() {
		if t.Kind == kotlin.Ident && strings.Trim(t.Text, "`") == name && !inImportRange(f, t.Start) {
			uses++
		}
	}
	if uses != 1 {
		return ""
	}
	return old
}

func inImportRange(f *analysis.File, off int) bool {
	for _, im := range f.AST.Imports {
		if off >= im.Start && off < im.End {
			return true
		}
	}
	return false
}
