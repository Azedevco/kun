package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// funcValueChecks checks the arguments of invocations of function-typed values
// (`onOpenFile(text)` where `onOpenFile: (String) -> Unit` is a parameter, local or property of
// the same file): each positional argument is compared with the parameter type of the function
// type, with the same one-sided rules as ordinary argument checks.
func (r *Resolver) funcValueChecks(f *File) []CallProblem {
	var out []CallProblem
	code := f.Code()
	src := f.AST.Src
	for j, t := range code {
		if t.Kind != kotlin.Ident || j+1 >= len(code) || code[j+1].Kind != kotlin.LParen || hasNewline(src, t.End, code[j+1].Start) {
			continue
		}
		if j > 0 {
			p := code[j-1]
			switch {
			case p.Kind == kotlin.At || p.Kind == kotlin.Ident && !hasNewline(src, p.End, t.Start):
				continue
			case p.Kind == kotlin.Op && (p.Text == "." || p.Text == "?." || p.Text == "::" || p.Text == "!!" || p.Text == "<"):
				continue
			case p.Kind == kotlin.Keyword && kotlin.Modifiers[p.Text], p.Kind == kotlin.Keyword && (p.Text == "fun" || p.Text == "class" ||
				p.Text == "interface" || p.Text == "object" || p.Text == "val" || p.Text == "var" || p.Text == "typealias"):
				continue
			}
		}
		if f.DeclAtName(t.Start) != nil {
			continue
		}
		targets := r.resolveIdentAt(f, j)
		if len(targets) != 1 {
			continue
		}
		d := targets[0].Decl
		if targets[0].File != f || d.Type == "" || d.Delegated || d.Name != strings.Trim(t.Text, "`") ||
			d.Kind != kotlin.KindParameter && d.Kind != kotlin.KindLambdaParam && d.Kind != kotlin.KindProperty && d.Kind != kotlin.KindLocalVariable {
			continue
		}
		ft := ParseType(d.Type)
		if ft.Func == nil || ft.Nullable || ft.Func.Recv != nil {
			continue
		}
		closeIdx := matchParenFwd(code, j+1)
		if closeIdx < 0 {
			continue
		}
		if closeIdx+1 < len(code) && code[closeIdx+1].Kind == kotlin.LBrace && !hasNewline(src, code[closeIdx].End, code[closeIdx+1].Start) {
			continue // trailing lambda: another argument
		}
		args, ok := splitArgs(code, j+1, closeIdx)
		if !ok || len(args) != len(ft.Func.Params) {
			continue
		}
		namer := r.scopeNamer(f, t.Start, d)
		for ai, a := range args {
			if a.name != "" || a.spread || len(a.tokens) == 0 {
				args = nil
				break
			}
			_ = ai
		}
		for ai, a := range args {
			e := ft.Func.Params[ai].MarkParams(namer)
			first := f.CodeIndex(a.tokens[0].Start)
			last := f.CodeIndex(a.tokens[len(a.tokens)-1].Start)
			if first < 0 || last < first {
				continue
			}
			if act, bad := r.exprMismatch(f, first, last, e); bad {
				out = append(out, tmProblem("ARGUMENT_TYPE_MISMATCH", act, e, a.tokens[0].Start, a.end))
			}
		}
	}
	return out
}
