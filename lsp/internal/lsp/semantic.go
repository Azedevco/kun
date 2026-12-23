package lsp

import (
	"sort"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

var semanticTypes = []string{"namespace", "type", "class", "enum", "interface", "struct", "typeParameter",
	"parameter", "variable", "property", "enumMember", "function", "method", "keyword", "modifier",
	"comment", "string", "number", "operator", "decorator", "label"}

var semanticModifiers = []string{"declaration", "readonly", "static", "deprecated", "defaultLibrary", "documentation"}

const (
	stNamespace = iota
	stType
	stClass
	stEnum
	stInterface
	stStruct
	stTypeParameter
	stParameter
	stVariable
	stProperty
	stEnumMember
	stFunction
	stMethod
	stKeyword
	stModifier
	stComment
	stString
	stNumber
	stOperator
	stDecorator
	stLabel
)

const (
	smDeclaration = 1 << iota
	smReadonly
	smStatic
	smDeprecated
	smDefaultLibrary
	smDocumentation
)

func semanticTypeOf(d *kotlin.Decl) int {
	switch d.Kind {
	case kotlin.KindClass:
		if d.HasModifier("enum") {
			return stEnum
		}
		if d.HasModifier("data") || d.HasModifier("value") {
			return stStruct
		}
		return stClass
	case kotlin.KindInterface:
		return stInterface
	case kotlin.KindObject:
		return stClass
	case kotlin.KindTypeAlias:
		return stType
	case kotlin.KindTypeParameter:
		return stTypeParameter
	case kotlin.KindEnumEntry:
		return stEnumMember
	case kotlin.KindFunction:
		if d.Parent != nil && analysis.IsClassLike(d.Parent) {
			return stMethod
		}
		return stFunction
	case kotlin.KindConstructor:
		return stClass
	case kotlin.KindParameter, kotlin.KindLambdaParam:
		return stParameter
	case kotlin.KindProperty:
		return stProperty
	}
	return stVariable
}

type tokenEncoder struct {
	doc      *analysis.File
	data     []uint32
	lastLine int
	lastChar int
}

func (e *tokenEncoder) emit(start, end, typ, mods int) {
	doc := e.doc.Doc
	for start < end {
		pos := doc.Position(start)
		lineEnd := doc.LineEnd(pos.Line)
		segEnd := end
		if segEnd > lineEnd {
			segEnd = lineEnd
		}
		if segEnd > start {
			length := utf16Len(doc.Text[start:segEnd])
			dl := pos.Line - e.lastLine
			dc := pos.Character
			if dl == 0 {
				dc = pos.Character - e.lastChar
			}
			e.data = append(e.data, uint32(dl), uint32(dc), uint32(length), uint32(typ), uint32(mods))
			e.lastLine, e.lastChar = pos.Line, pos.Character
		}
		if pos.Line+1 >= doc.LineCount() {
			break
		}
		start = doc.LineStart(pos.Line + 1)
	}
}

func (s *Server) semanticTokens(p DocumentParams) *SemanticTokens {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return &SemanticTokens{Data: []uint32{}}
	}
	return &SemanticTokens{Data: s.semanticData(f, 0, len(f.Doc.Text))}
}

// semanticData encodes the tokens of f that overlap the byte range [lo, hi). Positions stay
// relative to the start of the document, as the protocol requires for range requests too.
func (s *Server) semanticData(f *analysis.File, lo, hi int) []uint32 {
	toks := f.AST.Tokens
	if len(toks) == 0 || lo >= hi {
		return []uint32{}
	}
	r := s.ws.NewResolver()
	enc := &tokenEncoder{doc: f}
	code := f.Code()
	// start a few tokens early (on a line start) so that annotation/label state is right
	first := sort.Search(len(toks), func(i int) bool { return toks[i].End > lo })
	for first > 0 && toks[first-1].Kind != kotlin.Newline {
		first--
	}
	if first > 0 {
		first--
	}
	ci := sort.Search(len(code), func(i int) bool { return code[i].Start >= toks[first].Start }) // index into code tokens
	annotation := false
	for _, t := range toks[first:] {
		if t.Start >= hi {
			break
		}
		for ci < len(code) && code[ci].Start < t.Start {
			ci++
		}
		if t.End <= lo {
			// before the range: only keep the annotation state current
			if t.Kind == kotlin.At && ci+1 < len(code) && code[ci+1].Start == t.End && code[ci+1].Kind == kotlin.Ident &&
				!(ci > 0 && code[ci-1].End == t.Start && (code[ci-1].Kind == kotlin.Ident || code[ci-1].Kind == kotlin.Keyword)) {
				annotation = true
			} else if t.Kind == kotlin.Ident {
				annotation = false
			}
			continue
		}
		switch t.Kind {
		case kotlin.LineComment, kotlin.BlockComment, kotlin.ShebangComment:
			enc.emit(t.Start, t.End, stComment, 0)
		case kotlin.DocComment:
			enc.emit(t.Start, t.End, stComment, smDocumentation)
		case kotlin.StringStart, kotlin.StringText, kotlin.StringEnd, kotlin.CharLit, kotlin.EscapeSeq:
			enc.emit(t.Start, t.End, stString, 0)
		case kotlin.TemplateStart, kotlin.TemplateEnd:
			enc.emit(t.Start, t.End, stOperator, 0)
		case kotlin.IntLit, kotlin.FloatLit:
			enc.emit(t.Start, t.End, stNumber, 0)
		case kotlin.Keyword:
			enc.emit(t.Start, t.End, stKeyword, 0)
		case kotlin.At:
			if ci > 0 && code[ci-1].Kind == kotlin.Ident && code[ci-1].End == t.Start {
				enc.emit(t.Start, t.End, stLabel, 0) // label declaration: loop@
				continue
			}
			if ci+1 < len(code) && code[ci+1].Start == t.End && code[ci+1].Kind == kotlin.Ident {
				if ci > 0 && code[ci-1].Kind == kotlin.Keyword && code[ci-1].End == t.Start {
					enc.emit(t.Start, code[ci+1].End, stLabel, 0) // return@label
					continue
				}
				annotation = true
			}
			enc.emit(t.Start, t.End, stDecorator, 0)
		case kotlin.TemplateShort:
			nameStart := t.Start + strings.LastIndexByte(t.Text, '$') + 1
			enc.emit(t.Start, nameStart, stOperator, 0)
			if _, ts := r.ResolveAt(f, t.Start); len(ts) > 0 {
				enc.emit(nameStart, t.End, semanticTypeOf(ts[0].Decl), modsFor(s, ts[0], false))
			} else {
				enc.emit(nameStart, t.End, stVariable, 0)
			}
		case kotlin.Ident:
			if annotation {
				annotation = false
				enc.emit(t.Start, t.End, stDecorator, 0)
				continue
			}
			if ci > 0 && code[ci-1].Kind == kotlin.At && code[ci-1].End == t.Start && ci > 1 && code[ci-2].Kind == kotlin.Keyword {
				continue // part of return@label, already emitted
			}
			if ci+1 < len(code) && code[ci+1].Kind == kotlin.At && code[ci+1].Start == t.End {
				enc.emit(t.Start, t.End, stLabel, 0)
				continue
			}
			if d := f.DeclAtName(t.Start); d != nil {
				enc.emit(t.Start, t.End, semanticTypeOf(d), modsFor(s, analysis.Target{Decl: d, File: f}, true))
				continue
			}
			if isContextualKeyword(code, ci) {
				if kotlin.IsModifier(t.Text) {
					enc.emit(t.Start, t.End, stModifier, 0)
				} else {
					enc.emit(t.Start, t.End, stKeyword, 0)
				}
				continue
			}
			if inImportOrPackage(f, t.Start) {
				if ci+1 < len(code) && code[ci+1].Text == "." {
					enc.emit(t.Start, t.End, stNamespace, 0)
					continue
				}
			}
			_, ts := r.ResolveAt(f, t.Start)
			if len(ts) > 0 {
				enc.emit(t.Start, t.End, semanticTypeOf(ts[0].Decl), modsFor(s, ts[0], false))
			}
		}
	}
	if enc.data == nil {
		enc.data = []uint32{}
	}
	return enc.data
}

func inImportOrPackage(f *analysis.File, off int) bool {
	if off >= f.AST.PackageStart && off < f.AST.PackageEnd {
		return true
	}
	for _, im := range f.AST.Imports {
		if off >= im.PathStart && off < im.PathEnd {
			return true
		}
	}
	return false
}

func modsFor(s *Server, t analysis.Target, decl bool) int {
	m := 0
	if decl {
		m |= smDeclaration
	}
	d := t.Decl
	switch d.Kind {
	case kotlin.KindProperty, kotlin.KindLocalVariable:
		if !d.IsVar {
			m |= smReadonly
		}
	case kotlin.KindParameter, kotlin.KindLambdaParam, kotlin.KindEnumEntry:
		m |= smReadonly
	}
	if d.Kind == kotlin.KindObject || d.HasModifier("const") {
		m |= smStatic
	}
	for _, a := range d.Annotations {
		if strings.HasPrefix(a, "@Deprecated") {
			m |= smDeprecated
		}
	}
	if t.File != nil && (s.ws.IsBuiltin(t.File) || s.ws.IsLibrary(t.File)) {
		m |= smDefaultLibrary
	}
	return m
}

// isContextualKeyword decides whether a soft keyword / modifier identifier acts as a keyword here.
func isContextualKeyword(code []kotlin.Token, i int) bool {
	t := code[i]
	var next, prev kotlin.Token
	if i+1 < len(code) {
		next = code[i+1]
	}
	if i > 0 {
		prev = code[i-1]
	}
	switch t.Text {
	case "import", "package":
		return i == 0 || next.Kind == kotlin.Ident
	case "by":
		return prev.Kind != kotlin.Op || prev.Text == ">" || prev.Text == "?"
	case "get", "set":
		return next.Kind == kotlin.LParen && (i+2 < len(code) && (code[i+2].Kind == kotlin.RParen || t.Text == "set")) ||
			next.Text == "=" && prev.Kind != kotlin.LParen && prev.Text != ","
	case "init":
		return next.Kind == kotlin.LBrace
	case "constructor":
		return next.Kind == kotlin.LParen
	case "where":
		return next.Kind == kotlin.Ident && i+2 < len(code) && code[i+2].Text == ":"
	case "catch", "finally":
		return prev.Kind == kotlin.RBrace
	case "context":
		return next.Kind == kotlin.LParen && i+2 < len(code) && (code[i+2].Kind == kotlin.Ident || code[i+2].Text == "_")
	case "field":
		return next.Text == "=" && prev.Kind != kotlin.Op
	case "it":
		return false
	case "out", "in":
		return next.Kind == kotlin.Ident && (prev.Text == "<" || prev.Text == ",")
	case "value":
		return next.Text == "class"
	}
	if kotlin.IsModifier(t.Text) {
		if next.Kind == kotlin.Keyword {
			switch next.Text {
			case "class", "fun", "val", "var", "object", "interface", "typealias":
				return true
			}
		}
		if next.Kind == kotlin.Ident && (kotlin.IsModifier(next.Text) || next.Text == "constructor") {
			return true
		}
		if next.Kind == kotlin.At {
			return true
		}
		if t.Text == "vararg" || t.Text == "crossinline" || t.Text == "noinline" {
			return next.Kind == kotlin.Ident
		}
		if t.Text == "suspend" && (next.Kind == kotlin.LParen || next.Kind == kotlin.Ident) && prev.Text == ":" {
			return true
		}
		if t.Text == "reified" {
			return true
		}
	}
	return false
}

// ---- range and delta requests ----

func (s *Server) semanticTokensRange(p SemanticTokensRangeParams) *SemanticTokens {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return &SemanticTokens{Data: []uint32{}}
	}
	return &SemanticTokens{Data: s.semanticData(f, f.Doc.Offset(p.Range.Start), f.Doc.Offset(p.Range.End))}
}

// semanticResult is the last full result sent for a document, kept so that the next request can
// be answered with a delta.
type semanticResult struct {
	id   string
	data []uint32
}

func (s *Server) semanticTokensFull(p DocumentParams) *SemanticTokensResult {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return &SemanticTokensResult{Data: []uint32{}}
	}
	data := s.semanticData(f, 0, len(f.Doc.Text))
	return &SemanticTokensResult{ResultID: s.rememberSemantic(f.URI, data), Data: data}
}

func (s *Server) rememberSemantic(uri string, data []uint32) string {
	if s.semResults == nil {
		s.semResults = map[string]semanticResult{}
	}
	s.semSeq++
	id := itoa(s.semSeq)
	s.semResults[uri] = semanticResult{id: id, data: data}
	return id
}

// semanticTokensDelta answers with the edit turning the previous result into the current one
// (one replacement of the differing middle part), or with a full result when the previous one is
// unknown.
func (s *Server) semanticTokensDelta(p SemanticTokensDeltaParams) any {
	f := s.file(p.TextDocument.URI)
	if f == nil {
		return &SemanticTokensResult{Data: []uint32{}}
	}
	prev, ok := s.semResults[f.URI]
	data := s.semanticData(f, 0, len(f.Doc.Text))
	id := s.rememberSemantic(f.URI, data)
	if !ok || prev.id != p.PreviousResultID {
		return &SemanticTokensResult{ResultID: id, Data: data}
	}
	return &SemanticTokensDelta{ResultID: id, Edits: semanticEdits(prev.data, data)}
}

func semanticEdits(old, cur []uint32) []SemanticTokensEdit {
	pre := 0
	for pre < len(old) && pre < len(cur) && old[pre] == cur[pre] {
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(cur)-pre && old[len(old)-1-suf] == cur[len(cur)-1-suf] {
		suf++
	}
	if pre == len(old) && pre == len(cur) {
		return []SemanticTokensEdit{}
	}
	ins := cur[pre : len(cur)-suf]
	e := SemanticTokensEdit{Start: pre, DeleteCount: len(old) - suf - pre}
	if len(ins) > 0 {
		e.Data = append([]uint32{}, ins...)
	}
	return []SemanticTokensEdit{e}
}
