package lsp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Azedevco/kun/lsp/internal/analysis"
	"github.com/Azedevco/kun/lsp/internal/jsonrpc"
	"github.com/Azedevco/kun/lsp/internal/kotlin"
)

func (s *Server) resolveAt(p TextDocumentPositionParams) (*analysis.File, *analysis.Resolver, kotlin.Token, []analysis.Target) {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return nil, nil, kotlin.Token{}, nil
	}
	r := s.ws.NewResolver()
	off := f.Doc.Offset(p.Position)
	tok, ts := r.ResolveAt(f, off)
	return f, r, tok, ts
}

func (s *Server) location(t analysis.Target) *Location {
	if t.File == nil || s.ws.IsBuiltin(t.File) || t.Decl.Implicit && t.Decl.Kind != kotlin.KindLambdaParam {
		return nil
	}
	start, end := t.Decl.NameStart, t.Decl.NameEnd
	if end <= start {
		start, end = t.Decl.Start, t.Decl.Start
	}
	return &Location{URI: t.File.URI, Range: t.File.Doc.Range(start, end)}
}

// ---- hover ----

func (s *Server) hover(p TextDocumentPositionParams) *Hover {
	f, r, tok, ts := s.resolveAt(p)
	if f == nil || len(ts) == 0 {
		return nil
	}
	var b strings.Builder
	for i, t := range ts {
		if i >= 3 {
			b.WriteString("\n_+" + itoa(len(ts)-3) + " more overloads_\n")
			break
		}
		if i > 0 {
			b.WriteString("\n---\n")
		}
		b.WriteString(s.describe(r, t))
	}
	rng := f.Doc.Range(tok.Start, tok.End)
	return &Hover{Contents: MarkupContent{Kind: "markdown", Value: b.String()}, Range: &rng}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// describe renders markdown for a declaration.
func (s *Server) describe(r *analysis.Resolver, t analysis.Target) string {
	d := t.Decl
	var b strings.Builder
	sig := signatureOf(r, t)
	b.WriteString("```kotlin\n" + sig + "\n```\n")
	var where string
	switch {
	case d.Kind == kotlin.KindLambdaParam && d.Implicit:
		where = "Implicit lambda parameter"
	case d.IsLocal():
		where = d.Kind.String()
	case d.Parent != nil && d.Parent.Name != "" && d.Parent.Name != "<script>":
		where = "Member of `" + d.Parent.Name + "`"
	default:
		if pkg := s.ws.PackageOf(t.File); pkg != "" {
			where = "Package `" + pkg + "`"
		} else if !s.ws.IsBuiltin(t.File) && !s.ws.IsLibrary(t.File) {
			where = "Default package"
		}
	}
	if s.ws.IsBuiltin(t.File) {
		where += " · Kotlin standard library"
	} else if s.ws.IsLibrary(t.File) {
		where += " · library"
	} else if ss, ok := s.ws.SourceSet(t.File); ok {
		where += " · source set `" + ss.Name + "`"
	}
	if mark := expectActualNote(r, t); mark != "" {
		where += " · " + mark
	}
	if where != "" {
		b.WriteString("\n*" + strings.TrimPrefix(where, " · ") + "*\n")
	}
	if doc := s.docOf(t); doc != "" {
		b.WriteString("\n" + kdocToMarkdown(doc) + "\n")
	}
	return b.String()
}

// signatureOf returns a signature, appending inferred types where none are declared.
func signatureOf(r *analysis.Resolver, t analysis.Target) string {
	d := t.Decl
	sig := d.Signature()
	if d.Kind == kotlin.KindLambdaParam && d.Implicit {
		if typ := r.LambdaParamTypeString(t); typ != "" {
			return "it: " + typ
		}
		return "it"
	}
	if sig == "" || d.SigEnd == 0 && d.Kind != kotlin.KindLambdaParam {
		switch d.Kind {
		case kotlin.KindFunction:
			// synthetic members (`copy`, `valueOf`) carry their parameters but no source
			var ps []string
			for _, p := range d.Params {
				q := p.Name + ": " + p.Type
				if p.Initializer != "" {
					q += " = …"
				}
				ps = append(ps, q)
			}
			sig = "fun " + d.Name + "(" + strings.Join(ps, ", ") + ")"
		default:
			sig = d.Name
		}
		if d.Type != "" {
			sig += ": " + d.Type
		}
		return sig
	}
	switch d.Kind {
	case kotlin.KindLocalVariable, kotlin.KindProperty, kotlin.KindLambdaParam:
		if d.Type == "" {
			if d.Kind == kotlin.KindLambdaParam {
				if typ := r.LambdaParamTypeString(t); typ != "" {
					sig += ": " + typ
				}
			} else if typ := r.TypeOf(t); typ != "" {
				sig += ": " + typ
			}
		}
	case kotlin.KindFunction:
		if d.Type == "" && d.Initializer != "" {
			if typ := r.TypeOf(t); typ != "" {
				sig += ": " + typ
			}
		}
	}
	if d.Kind == kotlin.KindEnumEntry && d.Parent != nil {
		sig = "enum entry " + d.Parent.Name + "." + sig
	}
	return sig
}

// ---- navigation ----

func (s *Server) definition(p TextDocumentPositionParams) []Location {
	f, r, tok, ts := s.resolveAt(p)
	out := []Location{}
	if len(ts) == 1 && ts[0].File == f && ts[0].Decl.NameStart == tok.Start {
		// on the name of an expect (actual) declaration itself: go to its actuals (expect)
		for _, c := range r.ExpectActualCounterparts(ts[0]) {
			if l := s.location(c); l != nil {
				out = append(out, *l)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	for _, t := range ts {
		if l := s.location(t); l != nil {
			out = append(out, *l)
		}
	}
	return out
}

func (s *Server) typeDefinition(p TextDocumentPositionParams) []Location {
	f, r, _, ts := s.resolveAt(p)
	out := []Location{}
	if f == nil {
		return out
	}
	for _, t := range ts {
		name := r.TypeOf(t)
		for _, ct := range r.LookupType(t.File, name) {
			if l := s.location(ct); l != nil {
				out = append(out, *l)
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func (s *Server) implementation(p TextDocumentPositionParams) []Location {
	_, r, _, ts := s.resolveAt(p)
	out := []Location{}
	if len(ts) == 0 {
		return out
	}
	t := ts[0]
	d := t.Decl
	// an expect declaration is implemented by its actuals (in the platform source sets)
	if d.HasModifier("expect") || d.Parent != nil && hasModifierUp(d.Parent, "expect") {
		for _, c := range r.ExpectActualCounterparts(t) {
			if c.Decl.HasModifier("actual") || c.Decl.Parent != nil && hasModifierUp(c.Decl.Parent, "actual") {
				if l := s.location(c); l != nil {
					out = append(out, *l)
				}
			}
		}
	}
	var typeName, member string
	if analysis.IsClassLike(d) {
		typeName = d.Name
	} else if d.Parent != nil && analysis.IsClassLike(d.Parent) {
		typeName, member = d.Parent.Name, d.Name
	} else {
		return out
	}
	// transitive subtypes
	subs := map[string]bool{typeName: true}
	changed := true
	var impls []analysis.Target
	seen := map[*kotlin.Decl]bool{}
	for changed {
		changed = false
		for _, f := range s.ws.Files() {
			f.AST.Walk(func(c *kotlin.Decl) bool {
				if !analysis.IsClassLike(c) || seen[c] {
					return true
				}
				for _, st := range c.Supertypes {
					if subs[analysis.BaseType(st)] {
						seen[c] = true
						subs[c.Name] = true
						impls = append(impls, analysis.Target{Decl: c, File: f})
						changed = true
						break
					}
				}
				return true
			})
		}
	}
	for _, it := range impls {
		if member == "" {
			if l := s.location(it); l != nil {
				out = append(out, *l)
			}
			continue
		}
		for _, c := range it.Decl.Children {
			if c.Name == member && c.Kind == d.Kind {
				if l := s.location(analysis.Target{Decl: c, File: it.File}); l != nil {
					out = append(out, *l)
				}
			}
		}
	}
	return out
}

// findReferences returns all locations referring to target (optionally including its declaration).
func (s *Server) findReferences(target analysis.Target, includeDecl bool) map[string][]kotlin.Token {
	out, _ := s.findReferencesUnknown(target, includeDecl)
	return out
}

// findReferencesUnknown is findReferences that also returns the project uses of the name that
// resolve to nothing at all (a receiver whose type could not be inferred): any of them may be a
// reference that the result misses.
func (s *Server) findReferencesUnknown(target analysis.Target, includeDecl bool) (map[string][]kotlin.Token, []Location) {
	r := s.ws.NewResolver()
	d := target.Decl
	out := map[string][]kotlin.Token{}
	var unknown []Location
	files := s.ws.Files()
	if d.IsLocal() || d.HasModifier("private") && d.Parent == nil {
		files = []*analysis.File{target.File}
	}
	for _, f := range files {
		if !strings.Contains(f.Doc.Text, d.Name) {
			continue
		}
		code := f.Code()
		for j, t := range code {
			if t.Kind != kotlin.Ident && t.Kind != kotlin.TemplateShort {
				continue
			}
			name := strings.Trim(strings.TrimLeft(t.Text, "$"), "`")
			if name != d.Name {
				continue
			}
			if f == target.File && t.Start == d.NameStart {
				if includeDecl {
					out[f.URI] = append(out[f.URI], t)
				}
				continue
			}
			_, ts := r.ResolveAt(f, t.Start)
			_ = j
			if len(ts) == 0 && !s.ws.IsLibrary(f) && !s.ws.IsBuiltin(f) && f.DeclAtName(t.Start) == nil {
				unknown = append(unknown, Location{URI: f.URI, Range: tokenNameRange(f, t)})
			}
			for _, x := range ts {
				if x.Decl == d {
					out[f.URI] = append(out[f.URI], t)
					break
				}
			}
		}
	}
	return out, unknown
}

func tokenNameRange(f *analysis.File, t kotlin.Token) Range {
	start := t.Start
	if t.Kind == kotlin.TemplateShort {
		start = t.Start + strings.LastIndexByte(t.Text, '$') + 1
	}
	return f.Doc.Range(start, t.End)
}

func (s *Server) references(p ReferenceParams) []Location {
	_, _, _, ts := s.resolveAt(p.TextDocumentPositionParams)
	out := []Location{}
	if len(ts) == 0 || s.ws.IsBuiltin(ts[0].File) {
		return out
	}
	refs := s.findReferences(ts[0], p.Context.IncludeDeclaration)
	uris := make([]string, 0, len(refs))
	for u := range refs {
		uris = append(uris, u)
	}
	sort.Strings(uris)
	for _, u := range uris {
		f := s.ws.Get(u)
		for _, t := range refs[u] {
			out = append(out, Location{URI: u, Range: tokenNameRange(f, t)})
		}
	}
	return out
}

func (s *Server) documentHighlight(p TextDocumentPositionParams) []DocumentHighlight {
	f, _, _, ts := s.resolveAt(p)
	out := []DocumentHighlight{}
	if f == nil || len(ts) == 0 {
		return out
	}
	target := ts[0]
	if target.File != f {
		// highlight usages in this file only
		target = analysis.Target{Decl: target.Decl, File: target.File}
	}
	refs := s.findReferencesIn(f, target)
	code := f.Code()
	for _, t := range refs {
		kind := 2
		j := f.CodeIndex(t.Start)
		if t.Start == target.Decl.NameStart && target.File == f {
			kind = 3
		} else if j >= 0 && j+1 < len(code) && code[j+1].Kind == kotlin.Op && isAssignOp(code[j+1].Text) {
			kind = 3
		}
		out = append(out, DocumentHighlight{Range: tokenNameRange(f, t), Kind: kind})
	}
	return out
}

func (s *Server) findReferencesIn(f *analysis.File, target analysis.Target) []kotlin.Token {
	r := s.ws.NewResolver()
	var out []kotlin.Token
	for _, t := range f.Code() {
		if t.Kind != kotlin.Ident && t.Kind != kotlin.TemplateShort {
			continue
		}
		if strings.Trim(strings.TrimLeft(t.Text, "$"), "`") != target.Decl.Name {
			continue
		}
		if target.File == f && t.Start == target.Decl.NameStart {
			out = append(out, t)
			continue
		}
		_, ts := r.ResolveAt(f, t.Start)
		for _, x := range ts {
			if x.Decl == target.Decl {
				out = append(out, t)
				break
			}
		}
	}
	return out
}

// ---- rename ----

func (s *Server) prepareRename(p TextDocumentPositionParams) any {
	f, _, tok, ts := s.resolveAt(p)
	if f == nil || len(ts) == 0 || s.ws.IsBuiltin(ts[0].File) || s.ws.IsLibrary(ts[0].File) || ts[0].Decl.Implicit {
		return nil
	}
	if ts[0].Decl.Kind == kotlin.KindConstructor {
		return nil
	}
	return tokenNameRange(f, tok)
}

func validIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127 || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (s *Server) rename(p RenameParams) (any, *jsonrpc.Error) {
	_, _, _, ts := s.resolveAt(p.TextDocumentPositionParams)
	if len(ts) == 0 || s.ws.IsBuiltin(ts[0].File) || s.ws.IsLibrary(ts[0].File) {
		return nil, &jsonrpc.Error{Code: jsonrpc.InvalidRequest, Message: "Cannot rename this symbol"}
	}
	name := strings.Trim(p.NewName, "`")
	if !validIdent(name) {
		return nil, &jsonrpc.Error{Code: jsonrpc.InvalidParams, Message: "'" + p.NewName + "' is not a valid Kotlin identifier"}
	}
	newText := name
	if kotlin.HardKeywords[name] {
		newText = "`" + name + "`"
	}
	refs, unknown := s.findReferencesUnknown(ts[0], true)
	if len(unknown) > 0 && !ts[0].Decl.IsLocal() {
		// renaming only the uses that could be resolved would silently break the others
		u := unknown[0]
		msg := fmt.Sprintf("Cannot rename '%s' safely: %d use(s) of that name could not be resolved (first: %s:%d). Rename them by hand.",
			ts[0].Decl.Name, len(unknown), u.URI, u.Range.Start.Line+1)
		return nil, &jsonrpc.Error{Code: jsonrpc.InvalidRequest, Message: msg}
	}
	edit := WorkspaceEdit{Changes: map[string][]TextEdit{}}
	for u, toks := range refs {
		f := s.ws.Get(u)
		for _, t := range toks {
			txt := newText
			if t.Kind == kotlin.TemplateShort {
				// "$name" -> "${newName}" when followed by an identifier character
				end := t.End
				if end < len(f.Doc.Text) && isIdentByte(f.Doc.Text[end]) {
					rng := f.Doc.Range(t.Start+strings.LastIndexByte(t.Text, '$'), t.End)
					edit.Changes[u] = append(edit.Changes[u], TextEdit{Range: rng, NewText: "${" + txt + "}"})
					continue
				}
			}
			edit.Changes[u] = append(edit.Changes[u], TextEdit{Range: tokenNameRange(f, t), NewText: txt})
		}
	}
	return edit, nil
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// ---- signature help ----

func (s *Server) signatureHelp(p TextDocumentPositionParams) *SignatureHelp {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return nil
	}
	off := f.Doc.Offset(p.Position)
	code := f.Code()
	// last token before the cursor
	j := -1
	for k := len(code) - 1; k >= 0; k-- {
		if code[k].End <= off {
			j = k
			break
		}
	}
	depth, commas := 0, 0
	open := -1
	for k := j; k >= 0; k-- {
		t := code[k]
		switch t.Kind {
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace:
			depth++
		case kotlin.LBracket, kotlin.LBrace:
			if depth == 0 {
				return nil
			}
			depth--
		case kotlin.LParen:
			if depth == 0 {
				open = k
			} else {
				depth--
			}
		case kotlin.Op:
			if depth == 0 && t.Text == "," {
				commas++
			}
		}
		if open >= 0 {
			break
		}
	}
	if open <= 0 {
		return nil
	}
	callee := open - 1
	if code[callee].Text == ">" {
		// generic call
		d := 0
		for k := callee; k >= 0; k-- {
			if code[k].Text == ">" {
				d++
			} else if code[k].Text == "<" {
				d--
				if d == 0 {
					callee = k - 1
					break
				}
			}
		}
	}
	if callee < 0 || code[callee].Kind != kotlin.Ident {
		return nil
	}
	r := s.ws.NewResolver()
	_, ts := r.ResolveAt(f, code[callee].Start)
	var sigs []SignatureInformation
	for _, t := range ts {
		d := t.Decl
		switch {
		case d.Kind == kotlin.KindFunction || d.Kind == kotlin.KindConstructor:
			sigs = append(sigs, buildSignature(r, t, d.Name, d.Params))
		case analysis.IsClassLike(d):
			sigs = append(sigs, buildSignature(r, t, d.Name, d.Params))
			for _, c := range d.Children {
				if c.Kind == kotlin.KindConstructor {
					sigs = append(sigs, buildSignature(r, analysis.Target{Decl: c, File: t.File}, d.Name, c.Params))
				}
			}
		}
	}
	if len(sigs) == 0 {
		return nil
	}
	active := 0
	for i, sg := range sigs {
		if len(sg.Parameters) > commas {
			active = i
			break
		}
	}
	return &SignatureHelp{Signatures: sigs, ActiveSignature: active, ActiveParameter: commas}
}

func buildSignature(r *analysis.Resolver, t analysis.Target, name string, params []*kotlin.Decl) SignatureInformation {
	label := name + "("
	var infos []ParameterInformation
	for i, p := range params {
		if i > 0 {
			label += ", "
		}
		ps := p.Name + ": " + p.Type
		if p.HasModifier("vararg") {
			ps = "vararg " + ps
		}
		if p.Initializer != "" {
			ps += " = " + p.Initializer
		}
		start := utf16Len(label)
		label += ps
		infos = append(infos, ParameterInformation{Label: [2]int{start, utf16Len(label)}})
	}
	label += ")"
	if t.Decl.Kind == kotlin.KindFunction {
		if rt := r.TypeOf(t); rt != "" {
			if t.Decl.Type != "" {
				rt = t.Decl.Type
			}
			label += ": " + rt
		}
	}
	si := SignatureInformation{Label: label, Parameters: infos}
	if infos == nil {
		si.Parameters = []ParameterInformation{}
	}
	if t.Decl.Doc != "" {
		si.Documentation = &MarkupContent{Kind: "markdown", Value: kdocToMarkdown(t.Decl.Doc)}
	}
	return si
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// ---- symbols ----

func symbolKind(d *kotlin.Decl) int {
	switch d.Kind {
	case kotlin.KindClass:
		if d.HasModifier("enum") {
			return SKEnum
		}
		if d.HasModifier("data") || d.HasModifier("value") {
			return SKStruct
		}
		return SKClass
	case kotlin.KindInterface:
		return SKInterface
	case kotlin.KindObject:
		return SKObject
	case kotlin.KindEnumEntry:
		return SKEnumMember
	case kotlin.KindFunction:
		if d.Parent != nil {
			return SKMethod
		}
		return SKFunction
	case kotlin.KindConstructor:
		return SKConstructor
	case kotlin.KindProperty:
		if d.HasModifier("const") {
			return SKConstant
		}
		if d.Parent != nil {
			return SKProperty
		}
		return SKVariable
	case kotlin.KindTypeAlias:
		return SKClass
	case kotlin.KindTypeParameter:
		return SKTypeParameter
	case kotlin.KindInit:
		return SKConstructor
	}
	return SKVariable
}

func (s *Server) documentSymbol(p DocumentParams) []DocumentSymbol {
	f := s.file(p.TextDocument.URI)
	out := []DocumentSymbol{}
	if f == nil {
		return out
	}
	var conv func(ds []*kotlin.Decl) []DocumentSymbol
	conv = func(ds []*kotlin.Decl) []DocumentSymbol {
		var res []DocumentSymbol
		seen := map[*kotlin.Decl]bool{}
		for _, d := range ds {
			if seen[d] || d.Implicit || d.Name == "<script>" {
				continue
			}
			seen[d] = true
			name := d.Name
			if name == "" {
				if d.Kind != kotlin.KindProperty || len(d.Children) == 0 {
					continue
				}
				var parts []string
				for _, c := range d.Children {
					parts = append(parts, c.Name)
				}
				name = "(" + strings.Join(parts, ", ") + ")"
			}
			start, end := d.Start, d.End
			if end < start {
				end = start
			}
			ns, ne := d.NameStart, d.NameEnd
			if ns < start || ne > end {
				ns, ne = start, start
			}
			ds := DocumentSymbol{Name: name, Detail: d.Signature(), Kind: symbolKind(d),
				Range: f.Doc.Range(start, end), SelectionRange: f.Doc.Range(ns, ne)}
			if d.Kind == kotlin.KindInit {
				ds.Name = "init"
			}
			if analysis.IsClassLike(d) {
				ds.Children = conv(d.Children)
			}
			res = append(res, ds)
		}
		return res
	}
	script := []*kotlin.Decl{}
	for _, d := range f.AST.Decls {
		if d.Name == "<script>" {
			for _, l := range d.Locals {
				if l.Kind == kotlin.KindFunction || analysis.IsClassLike(l) || l.Kind == kotlin.KindLocalVariable {
					script = append(script, l)
				}
			}
		}
	}
	out = append(out, conv(f.AST.Decls)...)
	out = append(out, conv(script)...)
	return out
}

func fuzzyMatch(query, name string) bool {
	if query == "" {
		return true
	}
	q := strings.ToLower(query)
	n := strings.ToLower(name)
	if strings.Contains(n, q) {
		return true
	}
	// subsequence (camel-hump-ish)
	i := 0
	for _, c := range n {
		if i < len(q) && rune(q[i]) == c {
			i++
		}
	}
	return i == len(q)
}

func (s *Server) workspaceSymbol(p WorkspaceSymbolParams) []SymbolInformation {
	out := []SymbolInformation{}
	for _, f := range s.ws.Files() {
		var walk func(ds []*kotlin.Decl, container string)
		walk = func(ds []*kotlin.Decl, container string) {
			for _, d := range ds {
				if d.Name == "" || d.Implicit || d.Name == "<script>" || d.Kind == kotlin.KindInit {
					continue
				}
				if fuzzyMatch(p.Query, d.Name) {
					out = append(out, SymbolInformation{Name: d.Name, Kind: symbolKind(d), ContainerName: container,
						Location: Location{URI: f.URI, Range: f.Doc.Range(d.NameStart, d.NameEnd)}})
				}
				if analysis.IsClassLike(d) {
					c := d.Name
					if container != "" {
						c = container + "." + d.Name
					}
					walk(d.Children, c)
				}
			}
		}
		walk(f.AST.Decls, f.AST.Package)
		if len(out) > 1000 {
			break
		}
	}
	return out
}

// ---- folding ----

func (s *Server) foldingRange(p DocumentParams) []FoldingRange {
	f := s.file(p.TextDocument.URI)
	out := []FoldingRange{}
	if f == nil {
		return out
	}
	doc := f.Doc
	var stack []kotlin.Token
	for _, t := range f.AST.Tokens {
		switch t.Kind {
		case kotlin.LBrace, kotlin.LParen, kotlin.LBracket:
			stack = append(stack, t)
		case kotlin.RBrace, kotlin.RParen, kotlin.RBracket:
			if len(stack) == 0 {
				continue
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			sl, el := doc.Position(o.Start).Line, doc.Position(t.Start).Line
			if el-1 > sl {
				out = append(out, FoldingRange{StartLine: sl, EndLine: el - 1})
			}
		case kotlin.BlockComment, kotlin.DocComment:
			sl, el := doc.Position(t.Start).Line, doc.Position(t.End).Line
			if el > sl {
				out = append(out, FoldingRange{StartLine: sl, EndLine: el, Kind: "comment"})
			}
		case kotlin.StringStart:
			// raw multi-line strings fold too
		}
	}
	if n := len(f.AST.Imports); n > 1 {
		sl := doc.Position(f.AST.Imports[0].Start).Line
		el := doc.Position(f.AST.Imports[n-1].End).Line
		if el > sl {
			out = append(out, FoldingRange{StartLine: sl, EndLine: el, Kind: "imports"})
		}
	}
	return out
}

// ---- inlay hints ----

func (s *Server) inlayHint(p InlayHintParams) []InlayHint {
	f := s.file(p.TextDocument.URI)
	out := []InlayHint{}
	if f == nil {
		return out
	}
	r := s.ws.NewResolver()
	start, end := f.Doc.Offset(p.Range.Start), f.Doc.Offset(p.Range.End)
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.Start > end || d.End < start && !(d.Kind == kotlin.KindLocalVariable) {
			return d.End >= start
		}
		if d.Implicit || d.Name == "" || d.Type != "" || d.NameEnd < start || d.NameEnd > end {
			return true
		}
		switch d.Kind {
		case kotlin.KindLocalVariable, kotlin.KindProperty:
			if d.Initializer == "" || strings.HasPrefix(d.Initializer, "catch:") {
				return true
			}
		case kotlin.KindLambdaParam:
			return true
		default:
			return true
		}
		if typ := r.TypeOf(analysis.Target{Decl: d, File: f}); typ != "" && typ != "Nothing" {
			out = append(out, InlayHint{Position: f.Doc.Position(d.NameEnd), Label: ": " + typ, Kind: 1})
		}
		return true
	})
	return out
}

func hasModifierUp(d *kotlin.Decl, m string) bool {
	for ; d != nil; d = d.Parent {
		if d.HasModifier(m) {
			return true
		}
	}
	return false
}

// expectActualNote describes the KMP role of a declaration for hover: `expect` with the source
// sets of its actuals, or `actual` with the source set of its expect declaration.
func expectActualNote(r *analysis.Resolver, t analysis.Target) string {
	d := t.Decl
	var kind string
	switch {
	case d.HasModifier("expect") || d.Parent != nil && hasModifierUp(d.Parent, "expect"):
		kind = "expect"
	case d.HasModifier("actual"):
		kind = "actual"
	default:
		return ""
	}
	var sets []string
	seen := map[string]bool{}
	for _, c := range r.ExpectActualCounterparts(t) {
		name := "?"
		if ss, ok := r.W.SourceSet(c.File); ok {
			name = ss.Name
		}
		if !seen[name] {
			seen[name] = true
			sets = append(sets, name)
		}
	}
	sort.Strings(sets)
	switch {
	case kind == "expect" && len(sets) > 0:
		return "`expect` · actual: " + strings.Join(sets, ", ")
	case kind == "expect":
		return "`expect`"
	case len(sets) > 0:
		return "`actual` · expect: " + strings.Join(sets, ", ")
	}
	return "`actual`"
}
