package analysis

import (
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// nullableRange reports whether the value of the expression first..last is certainly of a
// nullable type, looking through the constructs certainRange types: `if` / `when` / `try`
// (nullable when some branch value is), `a ?: b` (nullable when b is), `x as? T`, `x as T?`,
// `null`, parentheses and plain postfix chains (see nullableCertain). Anything else is not
// certain.
func (r *Resolver) nullableRange(f *File, first, last, depth int) bool {
	code := f.Code()
	if depth > 10 || first < 0 || last >= len(code) || first > last {
		return false
	}
	for last > first && code[last].Kind == kotlin.Op && code[last].Text == ";" {
		last--
	}
	t0 := code[first]
	if t0.Kind == kotlin.Keyword {
		switch t0.Text {
		case "null":
			return first == last
		case "if":
			brs, ok := ifBranches(f, first, last)
			return ok && r.anyNullableBranch(f, brs, depth)
		case "when":
			brs, ok := whenBranches(f, first, last)
			return ok && r.anyNullableBranch(f, brs, depth)
		case "try":
			blocks, ok := tryBlocks(f, first, last)
			if !ok {
				return false
			}
			for _, bl := range blocks {
				if r.nullableBlock(f, bl[0], bl[1], depth) {
					return true
				}
			}
			return false
		case "return", "throw", "break", "continue":
			return false
		}
	}
	ops, ok := r.scanOps(f, first, last)
	if !ok {
		return false
	}
	if len(ops) > 0 {
		best := pickOp(ops)
		i := best.i
		switch best.prec {
		case precAs:
			if i == first || typeEnd(code, i+1, last) != last {
				return false
			}
			if code[i].Text == "as?" {
				return true
			}
			return code[last].Kind == kotlin.Op && code[last].Text == "?" // `x as T?`
		case precElvis:
			return i > first && i < last && r.nullableRange(f, i+1, last, depth+1)
		}
		return false
	}
	if code[first].Kind == kotlin.LParen && last > first+1 && matchFwd(code, first) == last {
		return r.nullableRange(f, first+1, last-1, depth+1)
	}
	return r.nullableCertain(f, first, last)
}

func (r *Resolver) anyNullableBranch(f *File, brs [][2]int, depth int) bool {
	for _, b := range brs {
		if r.nullableBranch(f, b[0], b[1], depth) {
			return true
		}
	}
	return false
}

// nullableBranch: a branch is a block (its last statement is the value) or a plain expression.
func (r *Resolver) nullableBranch(f *File, s, e, depth int) bool {
	code := f.Code()
	for e > s && code[e].Kind == kotlin.Op && code[e].Text == ";" {
		e--
	}
	if s > e {
		return false
	}
	if code[s].Kind == kotlin.LBrace && matchFwd(code, s) == e {
		return r.nullableBlock(f, s, e, depth)
	}
	return r.nullableRange(f, s, e, depth+1)
}

func (r *Resolver) nullableBlock(f *File, open, close, depth int) bool {
	stmts := stmtRanges(f, open, close)
	if len(stmts) == 0 {
		return false
	}
	s := stmts[len(stmts)-1]
	return r.nullableRange(f, s[0], s[1], depth+1)
}
