package kotlin

import "strings"

// DeclKind classifies declarations.
type DeclKind int

// Declaration kinds.
const (
	KindClass DeclKind = iota
	KindInterface
	KindObject
	KindEnumEntry
	KindFunction
	KindConstructor
	KindProperty
	KindParameter
	KindTypeAlias
	KindTypeParameter
	KindLocalVariable
	KindInit
	KindLambdaParam
)

func (k DeclKind) String() string {
	switch k {
	case KindClass:
		return "class"
	case KindInterface:
		return "interface"
	case KindObject:
		return "object"
	case KindEnumEntry:
		return "enum entry"
	case KindFunction:
		return "function"
	case KindConstructor:
		return "constructor"
	case KindProperty:
		return "property"
	case KindParameter:
		return "parameter"
	case KindTypeAlias:
		return "typealias"
	case KindTypeParameter:
		return "type parameter"
	case KindLocalVariable:
		return "local variable"
	case KindInit:
		return "init"
	case KindLambdaParam:
		return "lambda parameter"
	}
	return "?"
}

// IsType reports whether the declaration introduces a type name.
func (k DeclKind) IsType() bool {
	return k == KindClass || k == KindInterface || k == KindObject || k == KindTypeAlias || k == KindTypeParameter
}

// Decl is a declaration.
type Decl struct {
	Kind      DeclKind
	ClassWord string // "class", "data class", "enum class", "companion object", "fun interface", ...
	Name      string
	NameStart int
	NameEnd   int
	Start     int // full span including annotations
	End       int
	SigStart  int
	SigEnd    int

	Modifiers     []string
	Annotations   []string
	TypeParams    []*Decl
	Params        []*Decl
	ContextParams []*Decl
	Receiver      string
	Type          string // declared type / return type
	Supertypes    []string
	Initializer   string // trimmed initializer/default text (for light type inference)
	IsVar         bool
	Variance      string // type parameters: "in", "out" or "" (declaration-site variance)
	Delegated     bool   // property declared with `by`
	// Field is a property's explicit backing field (Kotlin 2.3 `field = MutableStateFlow(0)`):
	// where it is visible (the declaring class or file) the property has the field's type.
	Field    *Decl
	Implicit bool // synthesized (e.g. lambda `it`)

	Children []*Decl // members
	Locals   []*Decl // local declarations, lambda params (flattened)

	BodyStart, BodyEnd int // -1 if none
	// GetterStart/GetterEnd span the expression of a `get() = expr` accessor (0 if none)
	GetterStart, GetterEnd int

	// For locals: visibility span.
	ScopeStart, ScopeEnd int

	Doc    string
	Parent *Decl
	src    string
}

// Signature returns a one-line source signature.
func (d *Decl) Signature() string {
	if d.src == "" || d.SigEnd <= d.SigStart || d.SigEnd > len(d.src) {
		switch d.Kind {
		case KindLambdaParam:
			if d.Type != "" {
				return d.Name + ": " + d.Type
			}
			return d.Name
		}
		return d.Name
	}
	s := d.src[d.SigStart:d.SigEnd]
	return collapseSpace(s)
}

func collapseSpace(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	out := b.String()
	out = strings.ReplaceAll(out, "( ", "(")
	out = strings.ReplaceAll(out, " )", ")")
	return out
}

// HasModifier reports whether the declaration carries modifier m.
func (d *Decl) HasModifier(m string) bool {
	for _, x := range d.Modifiers {
		if x == m {
			return true
		}
	}
	return false
}

// IsLocal reports whether the declaration is local to a body.
func (d *Decl) IsLocal() bool {
	return d.Kind == KindLocalVariable || d.Kind == KindLambdaParam || d.ScopeEnd > 0
}

// Import is an import directive.
type Import struct {
	Path       string
	Alias      string
	Star       bool
	Start, End int
	PathStart  int
	PathEnd    int
}

// Name returns the simple name the import introduces.
func (im Import) Name() string {
	if im.Alias != "" {
		return im.Alias
	}
	if i := strings.LastIndexByte(im.Path, '.'); i >= 0 {
		return im.Path[i+1:]
	}
	return im.Path
}

// Error is a syntax error.
type Error struct {
	Start, End int
	Msg        string
	Warning    bool
	Code       string // stable diagnostic code; empty means plain SYNTAX
}

// File is a parsed Kotlin file.
type File struct {
	Src          string
	Package      string
	Annotations  []string // file annotations: "@file:OptIn(X::class)"
	PackageStart int
	PackageEnd   int
	Imports      []Import
	Decls        []*Decl
	Errors       []Error
	Tokens       []Token // all tokens, including comments and newlines
	Script       bool
}

// Walk calls fn for every declaration (pre-order, including locals and params).
func (f *File) Walk(fn func(d *Decl) bool) {
	var walk func(ds []*Decl)
	walk = func(ds []*Decl) {
		for _, d := range ds {
			if !fn(d) {
				continue
			}
			walk(d.ContextParams)
			walk(d.TypeParams)
			walk(d.Params)
			walk(d.Children)
			walk(d.Locals)
		}
	}
	walk(f.Decls)
}

// TokenAt returns the index of the token containing or ending at off, or -1.
func (f *File) TokenAt(off int) int {
	lo, hi := 0, len(f.Tokens)-1
	for lo <= hi {
		m := (lo + hi) / 2
		t := f.Tokens[m]
		if off < t.Start {
			hi = m - 1
		} else if off >= t.End {
			lo = m + 1
		} else {
			return m
		}
	}
	// position right after a token (cursor at end of identifier)
	if hi >= 0 && hi < len(f.Tokens) && f.Tokens[hi].End == off {
		return hi
	}
	return -1
}
