package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// CodeNoCompanion is Kotlin's NO_COMPANION_OBJECT: a class name used as a value.
const CodeNoCompanion = "NO_COMPANION_OBJECT"

// WhenClassProblem is a when-branch condition that names a class where a value (or `is Class`) belongs.
type WhenClassProblem struct {
	Start, End int // the class name as written
	Code       string
	Message    string
	Name       string // the name as written, `Screen.Reader`
}

// WhenClassChecks reports `when (x) { Screen.Reader -> ... }` branches whose condition is exactly a class
// without companion object (data class, plain class, interface, sealed subclass): an `is` is missing.
// Reported only when the name resolves certainly to that one class.
func (r *Resolver) WhenClassChecks(f *File) []WhenClassProblem {
	if len(f.AST.Errors) > 0 || f.AST.Script || r.W.IsLibrary(f) || r.W.IsBuiltin(f) || !r.ImportsResolved(f) {
		return nil
	}
	code := f.Code()
	text := f.Doc.Text
	var out []WhenClassProblem
	for i, t := range code {
		if t.Kind != kotlin.Keyword || t.Text != "when" || i+1 >= len(code) || code[i+1].Kind != kotlin.LParen {
			continue
		}
		p := matchClose(code, i+1)
		if p < 0 || p+1 >= len(code) || code[p+1].Kind != kotlin.LBrace {
			continue
		}
		depth := 0
		for k := p + 2; k < len(code); k++ {
			c := code[k]
			switch c.Kind {
			case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
				depth++
				continue
			case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
				depth--
				continue
			}
			if depth < 0 {
				break
			}
			if depth != 0 || c.Kind != kotlin.Ident {
				continue
			}
			// a branch condition starts after `{`, `,`, `;` or at the start of a line
			prev := code[k-1]
			nl := strings.Contains(text[prev.End:c.Start], "\n")
			okStart := prev.Kind == kotlin.LBrace || prev.Kind == kotlin.Op && (prev.Text == "," || prev.Text == ";")
			if !okStart && nl {
				switch prev.Kind {
				case kotlin.RParen, kotlin.RBrace, kotlin.RBracket, kotlin.Ident, kotlin.StringEnd, kotlin.IntLit, kotlin.FloatLit, kotlin.CharLit:
					okStart = true
				case kotlin.Keyword:
					okStart = prev.Text == "null" || prev.Text == "true" || prev.Text == "false" || prev.Text == "this"
				}
			}
			if !okStart {
				continue
			}
			// Ident(.Ident)* followed by `->` or `,`
			e := k
			for e+2 < len(code) && code[e+1].Kind == kotlin.Op && code[e+1].Text == "." && code[e+2].Kind == kotlin.Ident {
				e += 2
			}
			if e+1 >= len(code) {
				continue
			}
			n := code[e+1]
			if !(n.Kind == kotlin.Op && (n.Text == "->" || n.Text == ",")) {
				continue
			}
			if pr, ok := r.whenClassProblem(f, code, k, e); ok {
				out = append(out, pr)
			}
			// skip the rest of this chain
			k = e
		}
	}
	return out
}

func matchClose(code []kotlin.Token, open int) int {
	depth := 0
	for k := open; k < len(code); k++ {
		switch code[k].Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
}

func (r *Resolver) whenClassProblem(f *File, code []kotlin.Token, k, e int) (WhenClassProblem, bool) {
	var last Target
	for j := k; j <= e; j += 2 {
		ts := r.resolveIdentAt(f, j)
		if len(ts) != 1 {
			return WhenClassProblem{}, false
		}
		d := ts[0].Decl
		if d.Kind != kotlin.KindClass && d.Kind != kotlin.KindInterface {
			return WhenClassProblem{}, false
		}
		last = ts[0]
	}
	if last.Decl.Name != strings.Trim(code[e].Text, "`") || companionOf(last.Decl) != nil || last.Decl.HasModifier("companion") {
		return WhenClassProblem{}, false
	}
	name := f.Doc.Text[code[k].Start:code[e].End]
	return WhenClassProblem{Start: code[k].Start, End: code[e].End, Code: CodeNoCompanion, Name: name,
		Message: "Classifier '" + name + "' does not have a companion object, so it cannot be used as an expression. Did you mean 'is " + name + "'?"}, true
}
