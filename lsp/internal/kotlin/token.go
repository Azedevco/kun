package kotlin

// Kind is a token kind.
type Kind int

// Token kinds.
const (
	EOF Kind = iota
	Newline
	Ident
	Keyword
	IntLit
	FloatLit
	CharLit
	StringStart    // opening quote(s) of a string, including any $ prefix
	StringText     // literal text inside a string
	StringEnd      // closing quote(s)
	TemplateShort  // $name inside a string
	TemplateStart  // ${ inside a string
	TemplateEnd    // } that closes a ${
	EscapeSeq      // \n, A ... inside a string
	LineComment    // // ...
	BlockComment   // /* ... */
	DocComment     // /** ... */
	ShebangComment // #!...
	Op             // operators and punctuation
	LParen
	RParen
	LBrace
	RBrace
	LBracket
	RBracket
	At // @ annotation marker
	Illegal
)

var kindNames = [...]string{"EOF", "Newline", "Ident", "Keyword", "Int", "Float", "Char", "StringStart",
	"StringText", "StringEnd", "TemplateShort", "TemplateStart", "TemplateEnd", "Escape", "LineComment",
	"BlockComment", "DocComment", "Shebang", "Op", "(", ")", "{", "}", "[", "]", "@", "Illegal"}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "?"
}

// Token is a lexical token. Start/End are byte offsets.
type Token struct {
	Kind  Kind
	Text  string
	Start int
	End   int
}

// IsComment reports whether the token is a comment.
func (t Token) IsComment() bool {
	return t.Kind == LineComment || t.Kind == BlockComment || t.Kind == DocComment || t.Kind == ShebangComment
}

// Is reports whether the token is the given keyword/operator/identifier text.
func (t Token) Is(s string) bool {
	return t.Text == s && (t.Kind == Keyword || t.Kind == Op || t.Kind == Ident ||
		t.Kind == LParen || t.Kind == RParen || t.Kind == LBrace || t.Kind == RBrace ||
		t.Kind == LBracket || t.Kind == RBracket || t.Kind == At)
}

// HardKeywords are reserved words that can never be identifiers.
var HardKeywords = map[string]bool{
	"as": true, "break": true, "class": true, "continue": true, "do": true, "else": true,
	"false": true, "for": true, "fun": true, "if": true, "in": true, "interface": true, "is": true,
	"null": true, "object": true, "package": true, "return": true, "super": true, "this": true,
	"throw": true, "true": true, "try": true, "typealias": true, "typeof": true, "val": true,
	"var": true, "when": true, "while": true,
}

// SoftKeywords act as keywords only in specific contexts.
var SoftKeywords = map[string]bool{
	"by": true, "catch": true, "constructor": true, "delegate": true, "dynamic": true, "field": true,
	"file": true, "finally": true, "get": true, "import": true, "init": true, "param": true,
	"property": true, "receiver": true, "set": true, "setparam": true, "value": true, "where": true,
	"context": true, "all": true,
}

// Modifiers are modifier keywords.
var Modifiers = map[string]bool{
	"abstract": true, "actual": true, "annotation": true, "companion": true, "const": true,
	"crossinline": true, "data": true, "enum": true, "expect": true, "external": true, "final": true,
	"infix": true, "inline": true, "inner": true, "internal": true, "lateinit": true, "noinline": true,
	"open": true, "operator": true, "out": true, "override": true, "private": true, "protected": true,
	"public": true, "reified": true, "sealed": true, "suspend": true, "tailrec": true, "vararg": true,
	"value": true, "fun": false,
}

// IsModifier reports whether s is a modifier keyword.
func IsModifier(s string) bool { return Modifiers[s] }
