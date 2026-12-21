package lsp

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

var completionKeywords = []string{
	"abstract", "annotation", "as", "break", "by", "catch", "class", "companion", "const", "constructor",
	"context", "continue", "crossinline", "data", "do", "else", "enum", "expect", "actual", "external",
	"false", "final", "finally", "for", "fun", "get", "if", "import", "in", "infix", "init", "inline",
	"inner", "interface", "internal", "is", "lateinit", "noinline", "null", "object", "open", "operator",
	"out", "override", "package", "private", "protected", "public", "reified", "return", "sealed", "set",
	"super", "suspend", "tailrec", "this", "throw", "true", "try", "typealias", "val", "value", "var",
	"vararg", "when", "where", "while",
}

type snippet struct{ label, body, detail string }

var snippets = []snippet{
	{"main", "fun main() {\n\t$0\n}", "main function"},
	{"fun", "fun ${1:name}(${2}): ${3:Unit} {\n\t$0\n}", "function"},
	{"class", "class ${1:Name}(${2}) {\n\t$0\n}", "class"},
	{"data class", "data class ${1:Name}(val ${2:id}: ${3:Int})", "data class"},
	{"data object", "data object ${1:Name}", "data object"},
	{"sealed interface", "sealed interface ${1:Name} {\n\t$0\n}", "sealed interface"},
	{"enum class", "enum class ${1:Name} {\n\t${2:A}, ${3:B}\n}", "enum class"},
	{"interface", "interface ${1:Name} {\n\t$0\n}", "interface"},
	{"object", "object ${1:Name} {\n\t$0\n}", "object"},
	{"when", "when (${1:x}) {\n\t${2:value} -> $0\n\telse -> {}\n}", "when expression"},
	{"when guard", "when (${1:x}) {\n\tis ${2:Type} if ${3:condition} -> $0\n\telse -> {}\n}", "when with guard condition (Kotlin 2.2)"},
	{"for", "for (${1:item} in ${2:items}) {\n\t$0\n}", "for loop"},
	{"fori", "for (${1:i} in 0..<${2:n}) {\n\t$0\n}", "indexed for loop"},
	{"if", "if (${1:condition}) {\n\t$0\n}", "if statement"},
	{"try", "try {\n\t$1\n} catch (e: ${2:Exception}) {\n\t$0\n}", "try/catch"},
	{"context fun", "context(${1:scope}: ${2:Scope})\nfun ${3:name}() {\n\t$0\n}", "function with context parameters (Kotlin 2.2)"},
	{"suspend fun", "suspend fun ${1:name}() {\n\t$0\n}", "suspend function"},
	{"typealias", "typealias ${1:Name} = ${0:Type}", "type alias"},
}

func completionKind(d *kotlin.Decl) int {
	switch d.Kind {
	case kotlin.KindClass:
		if d.HasModifier("enum") {
			return CIEnum
		}
		if d.HasModifier("data") || d.HasModifier("value") {
			return CIStruct
		}
		return CIClass
	case kotlin.KindInterface:
		return CIInterface
	case kotlin.KindObject:
		return CIModule
	case kotlin.KindEnumEntry:
		return CIEnumMember
	case kotlin.KindFunction:
		if d.Parent != nil && analysis.IsClassLike(d.Parent) {
			return CIMethod
		}
		return CIFunction
	case kotlin.KindConstructor:
		return CIConstructor
	case kotlin.KindProperty:
		if d.Parent != nil && analysis.IsClassLike(d.Parent) {
			return CIProperty
		}
		return CIVariable
	case kotlin.KindTypeAlias:
		return CIClass
	case kotlin.KindTypeParameter:
		return CITypeParameter
	}
	return CIVariable
}

// identStart returns the start offset of the identifier prefix ending at off.
func identStart(src string, off int) int {
	i := off
	for i > 0 {
		r, size := utf8.DecodeLastRuneInString(src[:i])
		if r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			i -= size
			continue
		}
		break
	}
	return i
}

func (s *Server) completion(p CompletionParams) *CompletionList {
	f := s.file(p.TextDocument.URI)
	list := &CompletionList{Items: []CompletionItem{}}
	if f == nil {
		return list
	}
	src := f.Doc.Text
	off := f.Doc.Offset(p.Position)
	start := identStart(src, off)
	prefix := src[start:off]

	// no completion inside comments and string literal text
	if i := f.AST.TokenAt(max(off-1, 0)); i >= 0 {
		t := f.AST.Tokens[i]
		if t.IsComment() && off > t.Start && (off < t.End || t.Kind == kotlin.LineComment) {
			return list
		}
		if (t.Kind == kotlin.StringText || t.Kind == kotlin.EscapeSeq) && off <= t.End && off > t.Start {
			return list
		}
		if t.Kind == kotlin.StringStart && off == t.End {
			return list
		}
	}

	line := f.Doc.Line(p.Position.Line)
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "import ") || strings.HasPrefix(trimmed, "package ") {
		return s.importCompletion(f, p, trimmed)
	}

	r := s.ws.NewResolver()
	seen := map[string]bool{}
	add := func(item CompletionItem) {
		key := item.Label + "\x00" + item.Detail
		if seen[key] {
			return
		}
		seen[key] = true
		list.Items = append(list.Items, item)
	}

	// member access?
	before := strings.TrimRight(src[:start], " \t")
	if strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "..") || strings.HasSuffix(before, "::") {
		dotEnd := len(before)
		j := f.CodeIndex(dotEnd - 1)
		code := f.Code()
		if j >= 0 && code[j].End == dotEnd && j > 0 {
			recv := r.ExprTypeEndingAt(f, j-1)
			var members []analysis.Target
			if recv.Static != nil {
				members = r.StaticMembers(*recv.Static)
				// `Modifier.` : a companion object that extends types gets their extensions
				for _, c := range recv.Static.Decl.Children {
					if c.Kind == kotlin.KindObject && c.HasModifier("companion") {
						for _, st := range c.Supertypes {
							if b := analysis.BaseType(st); b != "" {
								members = append(members, r.Extensions(f, b, "")...)
							}
						}
					}
				}
			}
			if recv.Name != "" && (recv.Static == nil || recv.Static.Decl.Kind == kotlin.KindObject) {
				cts := recv.Scoped // the class the declaring file meant, when known
				if len(cts) == 0 {
					cts = r.LookupType(f, recv.Name)
				}
				for _, ct := range cts {
					if analysis.IsClassLike(ct.Decl) {
						members = append(members, r.Members(ct)...)
						members = append(members, r.SyntheticMembersOf(ct)...)
						break
					}
				}
				members = append(members, r.Extensions(f, recv.Name, "")...)
			} else if recv.Name == "" && code[j-1].Kind == kotlin.Ident {
				for _, typ := range smartCasts(r, f, j-1) {
					for _, ct := range r.LookupType(f, typ) {
						if analysis.IsClassLike(ct.Decl) {
							members = append(members, r.Members(ct)...)
						}
					}
				}
				members = append(members, r.Extensions(f, "Any", "")...)
			}
			// an override hides what it overrides (`toString` of the class and of `Any`):
			// members come own-class first, so keep the first of each name and parameter types
			overridden := map[string]bool{}
			for i, m := range members {
				if m.Decl.Kind == kotlin.KindConstructor || m.Decl.Kind == kotlin.KindInit || m.Decl.Name == "" {
					continue
				}
				if m.Decl.Receiver == "" && m.Decl.Parent != nil {
					sig := m.Decl.Name + "("
					for _, p := range m.Decl.Params {
						sig += p.Type + ","
					}
					if m.Decl.Kind != kotlin.KindFunction {
						sig = m.Decl.Name + "\x00prop"
					}
					if overridden[sig] {
						continue
					}
					overridden[sig] = true
				}
				if !privateAccessible(m, f, off) {
					continue
				}
				if strings.HasSuffix(before, "::") && false {
					continue
				}
				var edits []TextEdit
				if m.Decl.Parent == nil && m.Decl.Receiver != "" && !s.ws.IsBuiltin(m.File) &&
					!analysis.IsDefaultImportPkg(s.ws.PackageOf(m.File)) {
					edits = s.autoImport(f, m) // top-level extension from another package
				}
				add(s.itemFor(r, m, sortKey(1, i), edits))
			}
			return list
		}
	}

	// annotations
	if strings.HasSuffix(before, "@") {
		for _, t := range r.TypesNamedPrefix(prefix) {
			if t.Decl.HasModifier("annotation") && s.ws.FileVisible(f, t.File) {
				add(s.itemFor(r, t, sortKey(1, 0), s.autoImport(f, t)))
			}
		}
		return list
	}

	vis := r.Visible(f, start)
	for i, t := range vis {
		if t.Decl.Kind == kotlin.KindConstructor {
			continue
		}
		prio := 2
		if t.Decl.IsLocal() || t.Decl.Kind == kotlin.KindParameter {
			prio = 1
		}
		if s.ws.IsBuiltin(t.File) {
			prio = 4
		} else if s.ws.IsLibrary(t.File) {
			prio = 3
		}
		add(s.itemFor(r, t, sortKey(prio, i), nil))
	}
	// types and functions from other packages, with auto-import
	if len(prefix) >= 1 {
		visible := map[string]bool{}
		for _, t := range vis {
			visible[t.Decl.Name] = true
		}
		others := append(r.TypesNamedPrefix(prefix), r.TopLevelNamedPrefix(prefix)...)
		for i, t := range others {
			if visible[t.Decl.Name] || s.ws.IsBuiltin(t.File) || t.Decl.HasModifier("private") || !s.ws.FileVisible(f, t.File) {
				continue // (another KMP source set's code, or java.* in common code)
			}
			if t.Decl.Parent != nil && !analysis.IsClassLike(t.Decl.Parent) {
				continue
			}
			edits := s.autoImport(f, t)
			if edits == nil {
				continue
			}
			item := s.itemFor(r, t, sortKey(5, i), edits)
			item.LabelDetails = &struct {
				Detail      string `json:"detail,omitempty"`
				Description string `json:"description,omitempty"`
			}{Description: r.QualifiedName(t)}
			add(item)
		}
	}
	for i, kw := range completionKeywords {
		if strings.HasPrefix(kw, prefix) {
			add(CompletionItem{Label: kw, Kind: CIKeyword, SortText: sortKey(3, i)})
		}
	}
	if s.snippets {
		for i, sn := range snippets {
			add(CompletionItem{Label: sn.label, Kind: CISnippet, Detail: sn.detail, InsertText: sn.body,
				InsertTextFormat: 2, SortText: sortKey(6, i), FilterText: strings.ReplaceAll(sn.label, " ", "")})
		}
	}
	return list
}

// privateAccessible reports whether m may be referenced at offset off of f.
// Kotlin: a private member is visible inside its declaring class (nested classes
// included; a companion's private members also to the class around it), and a
// private top-level declaration only in its own file.
func privateAccessible(m analysis.Target, f *analysis.File, off int) bool {
	d := m.Decl
	if !d.HasModifier("private") {
		return true
	}
	if m.File != f {
		return false
	}
	owner := d.Parent
	for owner != nil && !analysis.IsClassLike(owner) {
		owner = owner.Parent
	}
	if owner == nil {
		return true // top-level private: same file
	}
	if owner.Kind == kotlin.KindObject && owner.HasModifier("companion") && owner.Parent != nil {
		owner = owner.Parent
	}
	return off >= owner.Start && off <= owner.End
}

func smartCasts(r *analysis.Resolver, f *analysis.File, j int) []string {
	code := f.Code()
	var out []string
	for k := j - 1; k >= 0 && k > j-400; k-- {
		t := code[k]
		if t.Kind == kotlin.Keyword && (t.Text == "is" || t.Text == "as") && k+1 < len(code) && code[k+1].Kind == kotlin.Ident {
			name := code[k+1].Text
			m := k + 1
			for m+2 < len(code) && code[m+1].Text == "." && code[m+2].Kind == kotlin.Ident {
				m += 2
				name = code[m].Text
			}
			out = append(out, name)
		}
	}
	_ = r
	return out
}

func sortKey(prio, i int) string {
	return string(rune('0'+prio)) + padInt(i)
}

func padInt(i int) string {
	s := itoa(i)
	for len(s) < 6 {
		s = "0" + s
	}
	return s
}

func (s *Server) itemFor(r *analysis.Resolver, t analysis.Target, sort string, edits []TextEdit) CompletionItem {
	d := t.Decl
	item := CompletionItem{Label: d.Name, Kind: completionKind(d), Detail: signatureOf(r, t), SortText: sort,
		AdditionalTextEdits: edits}
	if d.Doc != "" {
		item.Documentation = &MarkupContent{Kind: "markdown", Value: kdocToMarkdown(d.Doc)}
	}
	if kotlin.HardKeywords[d.Name] {
		item.InsertText = "`" + d.Name + "`"
	}
	if s.snippets && (d.Kind == kotlin.KindFunction) {
		item.InsertTextFormat = 2
		switch {
		case len(d.Params) == 0:
			item.InsertText = d.Name + "()"
		case len(d.Params) == 1 && strings.Contains(d.Params[0].Type, "->"):
			item.InsertText = d.Name + " { $0 }"
		default:
			item.InsertText = d.Name + "($0)"
		}
	}
	if d.HasModifier("deprecated") {
		item.Detail += " (deprecated)"
	}
	return item
}

// autoImport returns an edit importing t into f, or nil if not needed/possible.
func (s *Server) autoImport(f *analysis.File, t analysis.Target) []TextEdit {
	if s.ws.IsBuiltin(t.File) {
		return nil
	}
	pkg := s.ws.PackageOf(t.File)
	if pkg == s.ws.PackageOf(f) {
		return nil
	}
	qn := s.ws.NewResolver().QualifiedName(t)
	if qn == "" || !strings.Contains(qn, ".") {
		return nil
	}
	for _, im := range f.AST.Imports {
		if im.Path == qn || im.Star && im.Path == pkg {
			return nil
		}
	}
	return []TextEdit{importEdit(f, qn)}
}

func importEdit(f *analysis.File, qn string) TextEdit {
	doc := f.Doc
	if n := len(f.AST.Imports); n > 0 {
		// keep imports sorted: insert before the first import that sorts after qn
		for _, im := range f.AST.Imports {
			if im.Path > qn {
				pos := doc.Position(im.Start)
				return TextEdit{Range: Range{Start: pos, End: pos}, NewText: "import " + qn + "\n"}
			}
		}
		pos := doc.Position(f.AST.Imports[n-1].End)
		return TextEdit{Range: Range{Start: pos, End: pos}, NewText: "\nimport " + qn}
	}
	if f.AST.PackageEnd > 0 {
		pos := doc.Position(f.AST.PackageEnd)
		return TextEdit{Range: Range{Start: pos, End: pos}, NewText: "\n\nimport " + qn}
	}
	return TextEdit{NewText: "import " + qn + "\n\n"}
}

func (s *Server) importCompletion(f *analysis.File, p CompletionParams, trimmed string) *CompletionList {
	list := &CompletionList{Items: []CompletionItem{}}
	isPkg := strings.HasPrefix(trimmed, "package ")
	typed := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(trimmed, "import "), "package "))
	base := ""
	if i := strings.LastIndexByte(typed, '.'); i >= 0 {
		base = typed[:i+1]
	}
	seen := map[string]bool{}
	addSeg := func(full string, kind int, detail string) {
		if !strings.HasPrefix(full, base) || full == "" {
			return
		}
		rest := full[len(base):]
		seg := rest
		k := kind
		if i := strings.IndexByte(rest, '.'); i >= 0 {
			seg = rest[:i]
			k = CIModule
			detail = ""
		}
		if seen[seg] {
			return
		}
		seen[seg] = true
		list.Items = append(list.Items, CompletionItem{Label: seg, Kind: k, Detail: detail})
	}
	r := s.ws.NewResolver()
	for _, wf := range s.ws.Files() {
		if wf.AST.Package != "" {
			addSeg(wf.AST.Package, CIModule, "")
		}
		if isPkg {
			continue
		}
		for _, d := range wf.AST.Decls {
			if d.Name == "" || d.Kind == kotlin.KindInit || d.HasModifier("private") {
				continue
			}
			t := analysis.Target{Decl: d, File: wf}
			addSeg(r.QualifiedName(t), completionKind(d), d.Signature())
			if analysis.IsClassLike(d) {
				for _, c := range d.Children {
					if analysis.IsClassLike(c) {
						addSeg(r.QualifiedName(analysis.Target{Decl: c, File: wf}), completionKind(c), c.Signature())
					}
				}
			}
		}
	}
	for _, pk := range analysis.DefaultImports {
		addSeg(pk, CIModule, "")
	}
	sort.Slice(list.Items, func(i, j int) bool { return list.Items[i].Label < list.Items[j].Label })
	return list
}
