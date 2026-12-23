package analysis

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Null-safety checks (UNSAFE_CALL): `x.foo` where x has a declared nullable type and no null
// check is visible. The check is deliberately conservative: it only fires for stable values
// (vals, parameters, lambda parameters, call results) whose nullable type is certain, and any
// textual sign of a null check or smart cast of the same name earlier in the enclosing
// function silences it.

// UnsafeCallMessage is the diagnostic text for a call on a nullable receiver of type t.
func UnsafeCallMessage(t Type) string {
	return "Only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type '" + t.String() + "'."
}

// UnsafeCall reports whether the identifier at code index j, preceded by `.`, accesses a member
// of a receiver whose type is certainly nullable. It returns the receiver type.
func (r *Resolver) UnsafeCall(f *File, j int) (Type, bool) {
	code := f.Code()
	if j < 2 || code[j].Kind != kotlin.Ident {
		return Type{}, false
	}
	if op := code[j-1]; op.Kind != kotlin.Op || op.Text != "." {
		return Type{}, false
	}
	name := strings.Trim(code[j].Text, "`")
	if name == "" || anyMembers[name] || name == "class" {
		return Type{}, false
	}
	// the receiver expression must be a certain, nullable chain of plain `.` accesses
	end := j - 2
	if k := code[end].Kind; k != kotlin.Ident && k != kotlin.RParen && k != kotlin.RBrace {
		return Type{}, false
	}
	ref, start, ok := r.certainFrom(f, end, 0)
	if !ok || ref.Static != nil || !ref.Full.Known() || !ref.Full.Nullable {
		return Type{}, false
	}
	for i := start; i <= end; i++ {
		if code[i].Kind == kotlin.Op && (code[i].Text == "?." || code[i].Text == "!!" || code[i].Text == "::" || code[i].Text == "?:") {
			return Type{}, false
		}
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" && im.Alias == name {
			return Type{}, false
		}
	}
	recv := ref.Full
	if code[end].Kind == kotlin.Ident {
		if !r.stableNullable(f, end, start) {
			return Type{}, false
		}
		if st, ok := r.flowNullable(f, start, end); ok {
			if st != sN {
				return Type{}, false
			}
		} else if r.hasNullEvidence(f, end, strings.Trim(code[end].Text, "`"), j) {
			return Type{}, false
		}
	}
	// extensions on nullable receivers (`let`, `isNullOrEmpty`, `orEmpty`, ...) are fine
	if r.nullableExtension(name) {
		return Type{}, false
	}
	// the member must exist, otherwise it is an unresolved reference (reported elsewhere)
	if len(r.receiverMembers(f, recv, name)) == 0 && len(r.Extensions(f, recv.Name, name)) == 0 {
		return Type{}, false
	}
	return recv, true
}

// nullableExtension reports whether some extension named name accepts a nullable receiver.
func (r *Resolver) nullableExtension(name string) bool {
	for _, e := range r.idx.extsOf(name) {
		rt := ParseType(e.Decl.Receiver)
		if rt.Nullable || rt.Name == "" && rt.Func == nil {
			return true
		}
		for _, tp := range e.Decl.TypeParams {
			if tp.Name == rt.Name {
				if tp.Type == "" || strings.HasSuffix(strings.TrimSpace(tp.Type), "?") {
					return true
				}
			}
		}
	}
	return false
}

// stableNullable checks that the identifier at code index j denotes a stable value (never a
// var, delegated property or unresolved name) and that its initializer, if any, does not
// narrow the declared nullable type (`val s: String? = "x"` smart-casts to String).
func (r *Resolver) stableNullable(f *File, j, start int) bool {
	targets := r.resolveIdentAt(f, j)
	if len(targets) == 0 {
		return false
	}
	for _, tg := range targets {
		d := tg.Decl
		if d.IsVar || d.Delegated || d.HasModifier("vararg") {
			return false
		}
		switch d.Kind {
		case kotlin.KindLocalVariable, kotlin.KindProperty:
			if d.Initializer != "" || d.BodyStart >= 0 && d.BodyEnd > d.BodyStart {
				if strings.HasPrefix(d.Initializer, "for:") {
					return false
				}
				if ref, ok := r.certainBodyRef(tg, 0); !ok || !ref.Full.Nullable {
					return false
				}
			}
		case kotlin.KindParameter, kotlin.KindLambdaParam, kotlin.KindFunction:
		default:
			return false
		}
	}
	return true
}

// scopeStart returns the offset of the innermost function-like declaration containing code token j.
func scopeStart(f *File, off int) int {
	chain := Enclosing(f, off)
	for k := len(chain) - 1; k >= 0; k-- {
		if !IsClassLike(chain[k]) {
			return chain[k].Start
		}
	}
	if len(chain) > 0 {
		return chain[len(chain)-1].Start
	}
	return 0
}

var nullGuardFuncs = map[string]bool{"requireNotNull": true, "checkNotNull": true, "require": true, "check": true, "assert": true,
	"assertNotNull": true, "assertNull": true, "isNullOrEmpty": true, "isNullOrBlank": true}

// hasNullEvidence looks for any sign that the value named name is null-checked or smart-cast
// before the use at code index use: comparisons with null, `is`/`as`, `!!`, `?:`, `?.`,
// `requireNotNull(x)`, `x.isNullOrEmpty()`, `when (x)`.
func (r *Resolver) hasNullEvidence(f *File, at int, name string, use int) bool {
	code := f.Code()
	from := scopeStart(f, code[at].Start)
	lo := f.CodeIndex(from)
	if lo < 0 {
		lo = 0
	}
	isOp := func(i int, text string) bool {
		return i >= 0 && i < len(code) && (code[i].Kind == kotlin.Op || code[i].Kind == kotlin.Keyword) && code[i].Text == text
	}
	for i := lo; i < use; i++ {
		if code[i].Kind != kotlin.Ident || strings.Trim(code[i].Text, "`") != name || i == at {
			continue
		}
		next := i + 1
		switch {
		case isOp(next, "!=") || isOp(next, "==") || isOp(next, "!==") || isOp(next, "==="):
			return true
		case isOp(i-1, "!=") || isOp(i-1, "==") || isOp(i-1, "!==") || isOp(i-1, "==="):
			return true
		case isOp(next, "is") || isOp(next, "!is") || isOp(next, "as") || isOp(next, "as?"):
			return true
		case isOp(next, "!!") || isOp(next, "?:") || isOp(next, "?."):
			return true
		case isOp(next, ".") && next+1 < len(code) && code[next+1].Kind == kotlin.Ident && nullGuardFuncs[code[next+1].Text]:
			return true
		case i >= 2 && code[i-1].Kind == kotlin.LParen && code[i-2].Kind == kotlin.Ident && nullGuardFuncs[code[i-2].Text]:
			return true
		case i >= 3 && isOp(i-3, "when") && code[i-2].Kind == kotlin.LParen && code[i-1].Kind == kotlin.Keyword && code[i-1].Text == "val":
			return true
		case i >= 2 && code[i-1].Kind == kotlin.LParen && (code[i-2].Kind == kotlin.Keyword || code[i-2].Kind == kotlin.Ident) && code[i-2].Text == "when":
			return true
		}
	}
	return false
}
