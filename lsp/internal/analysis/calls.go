package analysis

import (
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Call checking: argument counts, named arguments and literal type mismatches.
//
// The checks are deliberately conservative. A call is only examined when every declaration
// that could possibly be its callee is known (the candidate set is the union of everything of
// that simple name in the workspace, the libraries and the builtins; qualified calls need a
// receiver of certain type with a fully known hierarchy), and a problem is reported only when
// no candidate accepts the call.

// CallProblem is a diagnostic produced by the call checks.
type CallProblem struct {
	Start, End int
	Code       string
	Message    string
	// Data carries machine-readable details for code actions: "target" (the qualified name the call
	// resolved to), "import" (the explicit import that brought it in, if any) and "suggest"
	// ("|"-separated qualified names of same-named symbols that accept the call).
	Data map[string]string
}

// callIndex maps simple names to every declaration of that name.
type callIndex struct {
	funs    map[string][]Target
	classes map[string][]Target
	lib     bool                // built from library stubs: parameters and locals are not recorded
	member  map[string]bool     // library member properties/objects/nested types (qualified calls only)
	other   map[string]bool     // non-top-level properties, parameters, locals, ... (anything callable via invoke)
	topOth  map[string][]Target // top-level properties, objects, type aliases, ... (subject to imports)
	marked  map[string]bool     // names of functions/classes that may carry an opt-in marker (optin.go)
}

func newCallIndex(lib bool) *callIndex {
	return &callIndex{lib: lib, member: map[string]bool{}, funs: map[string][]Target{}, classes: map[string][]Target{}, other: map[string]bool{},
		topOth: map[string][]Target{}, marked: map[string]bool{}}
}

var safeValueTypes = map[string]bool{"Int": true, "Long": true, "Short": true, "Byte": true, "Double": true, "Float": true,
	"String": true, "Boolean": true, "Char": true, "CharSequence": true, "Unit": true,
	"List": true, "Set": true, "Map": true, "Array": true}

func (c *callIndex) add(d *kotlin.Decl, f *File) {
	if d.Name == "" {
		return
	}
	switch d.Kind {
	case kotlin.KindFunction:
		c.funs[d.Name] = append(c.funs[d.Name], Target{d, f})
		c.noteMarked(d)
	case kotlin.KindClass:
		c.classes[d.Name] = append(c.classes[d.Name], Target{d, f})
		c.noteMarked(d)
	case kotlin.KindConstructor, kotlin.KindInit:
	case kotlin.KindProperty, kotlin.KindParameter, kotlin.KindLocalVariable:
		t := strings.TrimSuffix(strings.ReplaceAll(d.Type, " ", ""), "?")
		if d.Type != "" && safeValueTypes[t] && !d.HasModifier("vararg") {
			return
		}
		c.markOther(d, f)
	default:
		c.markOther(d, f)
	}
}

func (c *callIndex) markOther(d *kotlin.Decl, f *File) {
	if c.lib && (d.Kind == kotlin.KindParameter || d.Kind == kotlin.KindLocalVariable || d.Kind == kotlin.KindLambdaParam ||
		d.Kind == kotlin.KindTypeParameter) {
		return
	}
	if c.lib && d.Parent != nil {
		c.member[d.Name] = true
		return
	}
	if d.Parent == nil {
		c.topOth[d.Name] = append(c.topOth[d.Name], Target{d, f})
	} else {
		c.other[d.Name] = true
	}
}

// visibleTop reports whether the top-level declaration t is in scope of f without qualification.
func (r *Resolver) visibleTop(f *File, t Target) bool {
	d := t.Decl
	if d.Parent != nil || t.File == f {
		return true
	}
	pkg := r.W.PackageOf(t.File)
	if pkg == f.AST.Package || isDefaultImport(pkg) {
		return true
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" {
			continue
		}
		if im.Star && im.Path == pkg || !im.Star && im.Path == pkg+"."+d.Name {
			return true
		}
	}
	return false
}

// visibleClass is visibleTop for classes, which may also be nested in a library class: those are
// in scope only through an import or from inside a class that may inherit them.
func (r *Resolver) visibleClass(f *File, off int, t Target) bool {
	d := t.Decl
	if d.Parent == nil || !r.W.IsLibrary(t.File) {
		return r.visibleTop(f, t)
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" {
			continue
		}
		if im.Star && strings.HasSuffix(im.Path, "."+d.Parent.Name) || !im.Star && strings.HasSuffix(im.Path, "."+d.Parent.Name+"."+d.Name) {
			return true
		}
	}
	for _, e := range Enclosing(f, off) {
		if IsClassLike(e) && len(e.Supertypes) > 0 {
			return true
		}
	}
	return false
}

// blocked reports whether a non-function declaration named name (a property, parameter, local,
// object, ...) may be what a call `name(...)` invokes.
func (r *Resolver) blocked(f *File, name string, qualified bool, cis ...*callIndex) bool {
	for _, ci := range cis {
		if ci == nil {
			continue
		}
		if ci.other[name] || qualified && ci.member[name] {
			return true
		}
		for _, t := range ci.topOth[name] {
			if r.visibleTop(f, t) {
				return true
			}
		}
	}
	return false
}

func buildCallIndex(files []*File, lib bool) *callIndex {
	c := newCallIndex(lib)
	for _, f := range files {
		f.AST.Walk(func(d *kotlin.Decl) bool {
			c.add(d, f)
			return true
		})
	}
	return c
}

var callIdxCache struct {
	sync.Mutex
	lib   *index
	libCI *callIndex
	ws    *index
	wsCI  *callIndex
}

// callIndexes returns the workspace and library call indexes for the resolver's snapshot.
func (r *Resolver) callIndexes() (ws, lib *callIndex) {
	callIdxCache.Lock()
	defer callIdxCache.Unlock()
	if r.idx.lib != nil && callIdxCache.lib != r.idx.lib {
		w := r.W
		w.mu.RLock()
		files := make([]*File, 0, len(w.libFiles))
		for _, f := range w.libFiles {
			files = append(files, f)
		}
		w.mu.RUnlock()
		callIdxCache.libCI = buildCallIndex(files, true)
		callIdxCache.lib = r.idx.lib
	}
	if callIdxCache.ws != r.idx {
		w := r.W
		w.mu.RLock()
		files := []*File{w.builtins}
		for uri, f := range w.files {
			if _, isLib := w.libFiles[uri]; !isLib {
				files = append(files, f)
			}
		}
		w.mu.RUnlock()
		callIdxCache.wsCI = buildCallIndex(files, false)
		callIdxCache.ws = r.idx
	}
	lib = callIdxCache.libCI
	if r.idx.lib == nil {
		lib = nil
	}
	return callIdxCache.wsCI, lib
}

// ---------------------------------------------------------------------------------------
// candidates

type candidate struct {
	d       *kotlin.Decl
	file    *File        // file declaring d
	owner   *kotlin.Decl // class for constructors
	params  []*kotlin.Decl
	java    bool // library Java member: parameter names and nullability are unreliable
	unknown bool // cannot be judged: treated as applicable
	label   string
}

func isJavaParams(ps []*kotlin.Decl) bool {
	if len(ps) == 0 {
		return false
	}
	for i, p := range ps {
		if p.Name != "p"+strconv.Itoa(i) {
			return false
		}
	}
	return true
}

func (r *Resolver) funCandidate(t Target) candidate {
	d := t.Decl
	c := candidate{d: d, file: t.File, params: d.Params, label: funLabel(d)}
	if t.File == r.W.builtins || d.HasModifier("expect") || d.HasModifier("actual") || hasAnno(d, "JvmOverloads") ||
		len(d.ContextParams) > 0 {
		c.unknown = true
	}
	c.java = r.W.IsLibrary(t.File) && isJavaParams(d.Params)
	return c
}

func hasAnno(d *kotlin.Decl, name string) bool {
	for _, a := range d.Annotations {
		if strings.HasPrefix(a, "@"+name) || strings.Contains(a, ":"+name) {
			return true
		}
	}
	return false
}

func funLabel(d *kotlin.Decl) string {
	var ps []string
	for _, p := range d.Params {
		ps = append(ps, p.Signature())
	}
	return "fun " + d.Name + "(" + strings.Join(ps, ", ") + ")"
}

func hasPrimaryCtor(d *kotlin.Decl, f *File) bool {
	if len(d.Params) > 0 {
		return true
	}
	src := f.AST.Src
	i := d.NameEnd
	if i <= 0 || i > len(src) {
		return false
	}
	end := len(src)
	if d.BodyStart > i {
		end = d.BodyStart
	} else if d.End > i && d.End < end {
		end = d.End
	}
	s := strings.TrimSpace(src[i:end])
	if strings.HasPrefix(s, "<") {
		depth := 0
		for k := 0; k < len(s); k++ {
			if s[k] == '<' {
				depth++
			} else if s[k] == '>' {
				depth--
				if depth == 0 {
					s = strings.TrimSpace(s[k+1:])
					break
				}
			}
		}
	}
	if strings.HasPrefix(s, "(") {
		return true
	}
	head := s
	if k := strings.IndexAny(head, ":{"); k >= 0 {
		head = head[:k]
	}
	return strings.Contains(head, "constructor")
}

// classCandidates returns constructor candidates for a class; ok is false when the class cannot
// be instantiated with `Name(...)` in a way we model.
func (r *Resolver) ctorCandidates(t Target) (out []candidate, unknown bool) {
	d := t.Decl
	if t.File == r.W.builtins || r.W.IsLibrary(t.File) && strings.HasPrefix(r.W.PackageOf(t.File), "kotlin") {
		return nil, true
	}
	if d.Kind != kotlin.KindClass {
		return nil, true
	}
	for _, m := range []string{"abstract", "sealed", "enum", "annotation", "expect", "actual"} {
		if d.HasModifier(m) {
			return nil, true
		}
	}
	if strings.Contains(d.ClassWord, "enum") || strings.Contains(d.ClassWord, "annotation") || strings.Contains(d.ClassWord, "interface") {
		return nil, true
	}
	lib := r.W.IsLibrary(t.File)
	var secondary []*kotlin.Decl
	for _, ch := range d.Children {
		switch {
		case ch.Kind == kotlin.KindConstructor:
			secondary = append(secondary, ch)
		case ch.Kind == kotlin.KindObject && ch.HasModifier("companion"):
			for _, m := range ch.Children {
				if m.Name == "invoke" {
					return nil, true
				}
			}
		}
	}
	for _, e := range r.idx.extsOf("invoke") {
		if strings.Contains(e.Decl.Receiver, d.Name) {
			return nil, true
		}
	}
	for _, e := range r.idx.memberExtsOf("invoke") {
		if strings.Contains(e.Decl.Receiver, d.Name) {
			return nil, true
		}
	}
	if hasPrimaryCtor(d, t.File) {
		out = append(out, candidate{d: d, file: t.File, owner: d, params: d.Params, label: ctorLabel(d, d.Params)})
	} else if !lib && len(secondary) == 0 {
		out = append(out, candidate{d: d, file: t.File, owner: d, label: ctorLabel(d, nil)})
	}
	for _, s := range secondary {
		out = append(out, candidate{d: s, file: t.File, owner: d, params: s.Params, label: ctorLabel(d, s.Params), java: lib && isJavaParams(s.Params)})
	}
	if len(out) == 0 {
		return nil, true
	}
	if lib {
		// Java constructors: parameter info is arity-only
		for i := range out {
			if isJavaParams(out[i].params) {
				out[i].java = true
			}
		}
	}
	return out, false
}

func ctorLabel(d *kotlin.Decl, ps []*kotlin.Decl) string {
	var parts []string
	for _, p := range ps {
		parts = append(parts, p.Signature())
	}
	return "constructor " + d.Name + "(" + strings.Join(parts, ", ") + ")"
}

// ---------------------------------------------------------------------------------------
// call syntax

type arg struct {
	start, end         int // source span of the whole argument
	name               string
	nameStart, nameEnd int
	spread             bool
	lambda             bool
	tokens             []kotlin.Token // value tokens (without `name =`)
}

func matchParenFwd(code []kotlin.Token, open int) int {
	depth := 0
	for k := open; k < len(code); k++ {
		switch code[k].Kind {
		case kotlin.LParen:
			depth++
		case kotlin.RParen:
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
}

// splitArgs splits the tokens between code[open] and code[closeIdx]; ok is false when the
// split is not certain (angle brackets at the top level may hide commas).
func splitArgs(code []kotlin.Token, open, closeIdx int) ([]arg, bool) {
	var args []arg
	depth := 0
	cur := []kotlin.Token{}
	flush := func() {
		if len(cur) == 0 {
			return
		}
		a := arg{start: cur[0].Start, end: cur[len(cur)-1].End, tokens: cur}
		if len(cur) >= 3 && cur[0].Kind == kotlin.Ident && cur[1].Kind == kotlin.Op && cur[1].Text == "=" {
			a.name = strings.Trim(cur[0].Text, "`")
			a.nameStart, a.nameEnd = cur[0].Start, cur[0].End
			a.tokens = cur[2:]
		}
		if len(a.tokens) > 0 && a.tokens[0].Kind == kotlin.Op && a.tokens[0].Text == "*" {
			a.spread = true
		}
		args = append(args, a)
		cur = []kotlin.Token{}
	}
	for k := open + 1; k < closeIdx; k++ {
		t := code[k]
		switch t.Kind {
		case kotlin.LParen, kotlin.LBracket, kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RParen, kotlin.RBracket, kotlin.RBrace, kotlin.TemplateEnd:
			depth--
		case kotlin.Op:
			if depth == 0 {
				switch t.Text {
				case "<", ">":
					return nil, false
				case ",":
					if len(cur) == 0 {
						return nil, false
					}
					flush()
					continue
				}
			}
		}
		cur = append(cur, t)
	}
	if depth != 0 {
		return nil, false
	}
	flush()
	return args, true
}

// ---------------------------------------------------------------------------------------
// applicability

type problemKind int

const (
	pkOK problemKind = iota
	pkNamed
	pkTooMany
	pkMissing
	pkOther
)

type callResult struct {
	kind    problemKind
	missing []string
	at      arg // offending argument (named / too many)
	mapping map[int]*kotlin.Decl
}

func paramHasDefault(p *kotlin.Decl) bool { return p.Initializer != "" }

// assign matches arguments against a candidate's parameters. lambda is the trailing lambda
// (or nil).
func assign(c candidate, args []arg, lambda *arg) callResult {
	res := callResult{mapping: map[int]*kotlin.Decl{}}
	ps := c.params
	filled := make([]bool, len(ps))
	p := 0
	outOfOrder := false
	sawNamed := false
	all := append([]arg{}, args...)
	if lambda != nil {
		all = append(all, *lambda)
	}
	for ai, a := range all {
		isTrailing := lambda != nil && ai == len(all)-1
		switch {
		case isTrailing:
			if len(ps) == 0 {
				return callResult{kind: pkTooMany, at: a}
			}
			last := len(ps) - 1
			if ps[last].HasModifier("vararg") {
				res.kind = pkOther
				return res
			}
			if filled[last] {
				return callResult{kind: pkTooMany, at: a}
			}
			filled[last] = true
			res.mapping[ai] = ps[last]
		case a.name != "":
			sawNamed = true
			idx := -1
			for i, q := range ps {
				if q.Name == a.name {
					idx = i
					break
				}
			}
			if idx < 0 {
				return callResult{kind: pkNamed, at: a}
			}
			if filled[idx] {
				res.kind = pkOther
				return res
			}
			filled[idx] = true
			res.mapping[ai] = ps[idx]
			if idx == p {
				p++
			} else {
				outOfOrder = true
			}
		default:
			if outOfOrder && sawNamed {
				res.kind = pkOther
				return res
			}
			if p >= len(ps) {
				return callResult{kind: pkTooMany, at: a}
			}
			if ps[p].HasModifier("vararg") {
				res.mapping[ai] = ps[p]
				filled[p] = true
				continue
			}
			if a.spread || filled[p] {
				res.kind = pkOther
				return res
			}
			filled[p] = true
			res.mapping[ai] = ps[p]
			p++
		}
	}
	for i, q := range ps {
		if !filled[i] && !q.HasModifier("vararg") && !paramHasDefault(q) {
			res.missing = append(res.missing, q.Name)
		}
	}
	if len(res.missing) > 0 {
		res.kind = pkMissing
	}
	return res
}

// ---------------------------------------------------------------------------------------
// the check

var noCheckNames = map[string]bool{
	"when": true, "catch": true, "constructor": true, "init": true, "get": true, "set": true, "by": true,
	"where": true, "copy": true, "values": true, "valueOf": true, "invoke": true, "entries": true,
	"equals": true, "hashCode": true, "toString": true, "compareTo": true, "iterator": true, "getValue": true,
	"setValue": true, "provideDelegate": true, "contains": true, "component1": true, "component2": true,
	"component3": true, "component4": true, "component5": true, "name": true, "ordinal": true,
	"let": true, "run": true, "apply": true, "also": true, "with": true, "to": true, "lazy": true,
}

// javaLangNames are java.lang types (implicitly imported) whose constructors cannot be seen when
// no platform jar is indexed.
var javaLangNames = map[string]bool{"Object": true, "StringBuilder": true, "StringBuffer": true, "Thread": true,
	"Runnable": true, "Math": true, "System": true, "Integer": true, "Long": true, "Double": true, "Float": true,
	"Short": true, "Byte": true, "Character": true, "Boolean": true, "Number": true, "String": true, "Class": true,
	"ThreadLocal": true, "ProcessBuilder": true, "StackTraceElement": true, "Throwable": true, "Void": true,
	"Enum": true, "Iterable": true, "Record": true}

// platformIndexed reports whether java.lang is among the indexed libraries.
func (r *Resolver) platformIndexed() bool {
	for _, t := range r.idx.typesOf("Thread") {
		if r.W.IsLibrary(t.File) && r.W.PackageOf(t.File) == "java.lang" {
			return true
		}
	}
	return false
}

func hasNewline(src string, a, b int) bool {
	if a < 0 || b > len(src) || a >= b {
		return false
	}
	return strings.Contains(src[a:b], "\n")
}

// CallChecks reports argument-count, named-argument and literal type problems in f.
func (r *Resolver) CallChecks(f *File) []CallProblem { return r.callChecks(f, false) }

// CallChecksNoStdlib is the variant for projects whose dependencies are not indexed (no stdlib
// stubs): only calls of capitalized names (constructors and factory functions) are judged, since
// a lowercase name may be a standard library function we cannot see.
func (r *Resolver) CallChecksNoStdlib(f *File) []CallProblem { return r.callChecks(f, true) }

func (r *Resolver) callChecks(f *File, limited bool) []CallProblem {
	if len(f.AST.Errors) > 0 || f.AST.Script || r.W.IsLibrary(f) || r.W.IsBuiltin(f) {
		return nil
	}
	// imports the index cannot see may introduce any function of their name
	unresolvedImports := map[string]bool{}
	for _, im := range f.AST.Imports {
		if im.Path == "" || r.importResolved(im) {
			continue
		}
		if im.Star {
			return nil
		}
		unresolvedImports[im.Name()] = true
	}
	var out []CallProblem
	platform := r.platformIndexed()
	wsCI, libCI := r.callIndexes()
	code := f.Code()
	src := f.AST.Src
	for j, t := range code {
		if t.Kind != kotlin.Ident || j+1 >= len(code) || code[j+1].Kind != kotlin.LParen {
			continue
		}
		if hasNewline(src, t.End, code[j+1].Start) {
			continue
		}
		name := strings.Trim(t.Text, "`")
		if limited && (!isUpper(name) || IsQualified(code, j)) {
			continue
		}
		if !platform && (javaLangNames[name] || strings.HasSuffix(name, "Exception") || strings.HasSuffix(name, "Error")) ||
			noCheckNames[name] || kotlin.Modifiers[name] || softNames[name] || unresolvedImports[name] || f.DeclAtName(t.Start) != nil {
			continue
		}
		if !IsQualified(code, j) && r.UnresolvedName(f, j) {
			continue // reported as an unresolved reference instead
		}
		if !limited && !IsQualified(code, j) {
			if p, ok := r.invokeNonFunction(f, j, wsCI, libCI); ok {
				out = append(out, p)
				continue
			}
		}
		if ps := r.checkCall(f, code, j, name, wsCI, libCI); len(ps) > 0 {
			// a lambda receiver we cannot see may supply members of that name
			if !IsQualified(code, j) && r.inReceiverLambda(f, j) {
				continue
			}
			out = append(out, ps...)
		}
	}
	out = append(out, r.initializerChecks(f, limited)...)
	if !limited {
		out = append(out, r.typeMismatchChecks(f)...)
		out = append(out, r.funcValueChecks(f)...)
	}
	return out
}

func (r *Resolver) checkCall(f *File, code []kotlin.Token, j int, name string, wsCI, libCI *callIndex) []CallProblem {
	src := f.AST.Src
	qualified := false
	if j > 0 {
		prev := code[j-1]
		switch {
		case prev.Kind == kotlin.At:
			return nil
		case prev.Kind == kotlin.Op && (prev.Text == "." || prev.Text == "?."):
			qualified = true
		case prev.Kind == kotlin.Op && (prev.Text == "::" || prev.Text == "!!"):
			return nil
		case prev.Kind == kotlin.Keyword && (prev.Text == "fun" || prev.Text == "class" || prev.Text == "interface" ||
			prev.Text == "object" || prev.Text == "val" || prev.Text == "var" || prev.Text == "typealias"):
			return nil
		case !hasNewline(src, prev.End, code[j].Start) && endsOperand(prev) && !(prev.Kind == kotlin.Keyword):
			return nil // infix call
		case prev.Kind == kotlin.Ident && !hasNewline(src, prev.End, code[j].Start):
			return nil
		case prev.Kind == kotlin.Op && prev.Text == "<":
			return nil
		}
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" && im.Alias == name {
			return nil
		}
	}
	open := j + 1
	closeIdx := matchParenFwd(code, open)
	if closeIdx < 0 {
		return nil
	}
	args, ok := splitArgs(code, open, closeIdx)
	if !ok {
		return nil
	}
	for _, a := range args {
		if len(a.tokens) == 0 {
			return nil
		}
	}
	// trailing lambda
	var lambda *arg
	if closeIdx+1 < len(code) {
		nx := code[closeIdx+1]
		switch {
		case nx.Kind == kotlin.LBrace:
			if hasNewline(src, code[closeIdx].End, nx.Start) {
				return nil
			}
			if j > 0 && code[j-1].Kind == kotlin.Op && code[j-1].Text == ":" {
				break // class body after a supertype constructor call
			}
			if j > 0 && code[j-1].Kind == kotlin.Op && code[j-1].Text == "," && enclosingParen(code, j) < 0 {
				return nil
			}
			end := matchBraceFwd(code, closeIdx+1)
			if end < 0 {
				return nil
			}
			lambda = &arg{start: nx.Start, end: code[end].End, lambda: true, tokens: code[closeIdx+1 : end+1]}
		case nx.Kind == kotlin.Ident && closeIdx+2 < len(code) && code[closeIdx+2].Kind == kotlin.At:
			return nil // labeled trailing lambda
		case nx.Kind == kotlin.At && closeIdx+2 < len(code) && code[closeIdx+2].Kind == kotlin.LBrace:
			return nil
		}
	}
	// candidates
	var cands []candidate
	if qualified {
		var ok bool
		cands, ok = r.qualifiedCandidates(f, code, j, name, wsCI, libCI)
		if !ok {
			return nil
		}
	} else {
		var ok bool
		cands, ok = r.unqualifiedCandidates(f, code[j].Start, name, wsCI, libCI)
		if !ok {
			return nil
		}
	}
	if len(cands) == 0 {
		return nil
	}
	results := make([]callResult, len(cands))
	anyOK := false
	allJava, anyJava := true, false
	for _, c := range cands {
		if c.unknown {
			return nil
		}
		if c.java {
			anyJava = true
		} else {
			allJava = false
		}
	}
	if anyJava {
		for i := range args {
			if args[i].name == "" {
				continue
			}
			if allJava {
				x := args[i]
				return []CallProblem{r.withSuggestions(f, cands, args, lambda, wsCI, libCI, qualified, CallProblem{Start: x.nameStart, End: x.nameEnd,
					Code:    "NAMED_ARGUMENTS_NOT_ALLOWED",
					Message: "Named arguments are not allowed for non-Kotlin functions (" + r.candName(cands[0]) + ")"})}
			}
			return nil
		}
	}
	for i, c := range cands {
		a := args
		results[i] = assign(c, a, lambda)
		if results[i].kind == pkOK {
			anyOK = true
		}
	}
	if anyOK {
		out := append(r.literalArgChecks(f, cands, results, args), r.typedArgChecks(f, cands, results, args)...)
		return append(out, r.lambdaArgChecks(f, cands, results, args, lambda)...)
	}
	for _, res := range results {
		if res.kind == pkOther {
			return nil
		}
	}
	// pick the closest candidate
	best, bestDist := 0, 1<<30
	n := len(args)
	if lambda != nil {
		n++
	}
	for i, c := range cands {
		d := len(c.params) - n
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			best, bestDist = i, d
		}
	}
	res := results[best]
	c := cands[best]
	switch res.kind {
	case pkNamed:
		msg := "Cannot find a parameter with this name: " + res.at.name
		if q := r.foreignName(f, c); q != "" {
			msg += " (in " + q + ")"
		}
		return []CallProblem{r.withSuggestions(f, cands, args, lambda, wsCI, libCI, qualified, CallProblem{Start: res.at.nameStart, End: res.at.nameEnd,
			Code: "NAMED_PARAMETER_NOT_FOUND", Message: msg})}
	case pkTooMany:
		return []CallProblem{{Start: res.at.start, End: res.at.end, Code: "TOO_MANY_ARGUMENTS",
			Message: "Too many arguments for '" + c.label + "'"}}
	case pkMissing:
		var out []CallProblem
		for _, m := range res.missing {
			out = append(out, CallProblem{Start: code[closeIdx].Start, End: code[closeIdx].End, Code: "NO_VALUE_FOR_PARAMETER",
				Message: "No value passed for parameter '" + m + "'"})
		}
		return out
	}
	return nil
}

func matchBraceFwd(code []kotlin.Token, open int) int {
	depth := 0
	for k := open; k < len(code); k++ {
		switch code[k].Kind {
		case kotlin.LBrace, kotlin.TemplateStart:
			depth++
		case kotlin.RBrace, kotlin.TemplateEnd:
			depth--
			if depth == 0 {
				return k
			}
		}
	}
	return -1
}

func (r *Resolver) unqualifiedCandidates(f *File, off int, name string, wsCI, libCI *callIndex) ([]candidate, bool) {
	r.W.mu.RLock()
	javaName := r.W.javaNames[name]
	r.W.mu.RUnlock()
	if javaName {
		return nil, false
	}
	// implicit receivers: members inherited from classes we cannot see
	for _, d := range Enclosing(f, off) {
		if IsClassLike(d) {
			for _, m := range r.Members(Target{d, f}) {
				if m.Decl.Name == name && m.Decl.Kind != kotlin.KindFunction {
					return nil, false
				}
			}
		}
		if IsClassLike(d) && !r.complete(Target{d, f}, 0, map[*kotlin.Decl]bool{}) {
			return nil, false
		}
		if d.Receiver != "" {
			cs, ok := r.classCandidates(BaseType(d.Receiver))
			if !ok {
				return nil, false
			}
			for _, c := range cs {
				if !r.complete(c, 0, map[*kotlin.Decl]bool{}) {
					return nil, false
				}
			}
		}
	}
	if r.blocked(f, name, false, wsCI, libCI) {
		return nil, false
	}
	var cands []candidate
	for _, ci := range []*callIndex{wsCI, libCI} {
		if ci == nil {
			continue
		}
		for _, t := range ci.funs[name] {
			if r.visibleTop(f, t) {
				cands = append(cands, r.funCandidate(t))
			}
		}
		for _, t := range ci.classes[name] {
			if !r.visibleClass(f, off, t) {
				continue
			}
			cs, unknown := r.ctorCandidates(t)
			if unknown {
				return nil, false
			}
			cands = append(cands, cs...)
		}
	}
	// a library without stdlib stubs makes any name possible
	return cands, true
}

func (r *Resolver) qualifiedCandidates(f *File, code []kotlin.Token, j int, name string, wsCI, libCI *callIndex) ([]candidate, bool) {
	if j < 2 || generatedName(name) {
		return nil, false
	}
	for _, im := range f.AST.Imports {
		if im.Alias != "" {
			return nil, false
		}
	}
	ref, ok := r.certain(f, j-2, 0)
	if !ok || generatedName(ref.Name) {
		return nil, false
	}
	if code[j-2].Kind == kotlin.Ident && len(r.smartCastTypes(f, j-2)) > 0 {
		return nil, false
	}
	if r.blocked(f, name, true, wsCI, libCI) {
		// a property of that name may be a function value with `invoke`
		return nil, false
	}
	static := ref.Static != nil
	classes, ok := r.classCandidates(ref.Name)
	if !ok {
		return nil, false
	}
	var cands []candidate
	seen := map[*kotlin.Decl]bool{}
	addFun := func(t Target) {
		if !seen[t.Decl] {
			seen[t.Decl] = true
			cands = append(cands, r.funCandidate(t))
		}
	}
	for _, c := range classes {
		if !r.complete(c, 0, map[*kotlin.Decl]bool{}) {
			return nil, false
		}
		if c.Decl.HasModifier("expect") {
			return nil, false
		}
		var members []Target
		members = append(members, r.Members(c)...)
		if static || c.Decl.Kind == kotlin.KindObject {
			members = append(members, r.StaticMembers(c)...)
		}
		for _, ch := range c.Decl.Children {
			if ch.Name == name {
				members = append(members, Target{ch, c.File})
			}
		}
		for _, m := range members {
			if m.Decl.Name != name {
				continue
			}
			if m.Decl.Kind != kotlin.KindFunction || m.Decl.Implicit {
				return nil, false
			}
			addFun(m)
		}
	}
	// extensions (any receiver) and member extensions
	for _, ci := range []*callIndex{wsCI, libCI} {
		if ci == nil {
			continue
		}
		for _, t := range ci.funs[name] {
			if t.Decl.Receiver != "" && r.visibleTop(f, t) {
				addFun(t)
			}
		}
		if len(ci.classes[name]) > 0 {
			return nil, false // Outer.Inner(...) constructors and the like
		}
	}
	return cands, len(cands) > 0
}

// ---------------------------------------------------------------------------------------
// literal type checks

type litKind int

const (
	litNone litKind = iota
	litInt
	litLong
	litDouble
	litFloat
	litString
	litChar
	litBool
	litNull
)

func (k litKind) typeName() string {
	switch k {
	case litInt:
		return "Int"
	case litLong:
		return "Long"
	case litDouble:
		return "Double"
	case litFloat:
		return "Float"
	case litString:
		return "String"
	case litChar:
		return "Char"
	case litBool:
		return "Boolean"
	}
	return ""
}

// classifyLiteral recognises an expression consisting of a single literal.
func classifyLiteral(ts []kotlin.Token) litKind {
	if len(ts) == 0 {
		return litNone
	}
	if len(ts) == 2 && ts[0].Kind == kotlin.Op && (ts[0].Text == "-" || ts[0].Text == "+") &&
		(ts[1].Kind == kotlin.IntLit || ts[1].Kind == kotlin.FloatLit) {
		ts = ts[1:]
	}
	if len(ts) == 1 {
		t := ts[0]
		switch t.Kind {
		case kotlin.IntLit, kotlin.FloatLit:
			return numberKind(t.Text)
		case kotlin.CharLit:
			return litChar
		case kotlin.Keyword:
			switch t.Text {
			case "true", "false":
				return litBool
			case "null":
				return litNull
			}
		}
		return litNone
	}
	if ts[0].Kind == kotlin.StringStart && ts[len(ts)-1].Kind == kotlin.StringEnd {
		depth := 0
		for i, t := range ts {
			switch t.Kind {
			case kotlin.StringStart:
				depth++
			case kotlin.StringEnd:
				depth--
				if depth == 0 && i != len(ts)-1 {
					return litNone
				}
			}
		}
		if depth == 0 {
			return litString
		}
	}
	return litNone
}

func numberKind(s string) litKind {
	l := strings.ToLower(strings.ReplaceAll(s, "_", ""))
	if strings.HasPrefix(l, "0x") || strings.HasPrefix(l, "0b") {
		if strings.HasSuffix(l, "l") {
			return litLong
		}
		radix := 2
		if strings.HasPrefix(l, "0x") {
			radix = 16
		}
		if v, err := strconv.ParseUint(l[2:], radix, 64); err == nil && v <= 0x7fffffff {
			return litInt
		}
		return litNone
	}
	switch {
	case strings.HasSuffix(l, "f"):
		return litFloat
	case strings.HasSuffix(l, "l"):
		return litLong
	case strings.HasSuffix(l, "u") || strings.HasSuffix(l, "ul"):
		return litNone
	case strings.ContainsAny(l, ".e"):
		return litDouble
	}
	if v, err := strconv.ParseUint(l, 10, 64); err == nil && v <= 2147483648 {
		return litInt
	}
	return litNone
}

type expectedType struct {
	display  string
	base     string
	nullable bool
}

var scalarTypes = map[string]bool{"Int": true, "Long": true, "Short": true, "Byte": true, "Double": true, "Float": true,
	"String": true, "Char": true, "Boolean": true}

// rejects reports whether a value of literal kind k can never be assigned to the scalar type.
func rejects(k litKind, base string) bool {
	switch k {
	case litInt:
		return base == "Double" || base == "Float" || base == "String" || base == "Char" || base == "Boolean"
	case litLong:
		return base == "Int" || base == "Short" || base == "Byte" || base == "Double" || base == "Float" ||
			base == "String" || base == "Char" || base == "Boolean"
	case litDouble:
		return base == "Int" || base == "Long" || base == "Short" || base == "Byte" || base == "Float" ||
			base == "String" || base == "Char" || base == "Boolean"
	case litFloat:
		return base == "Int" || base == "Long" || base == "Short" || base == "Byte" || base == "Double" ||
			base == "String" || base == "Char" || base == "Boolean"
	case litString:
		return base == "Int" || base == "Long" || base == "Short" || base == "Byte" || base == "Double" ||
			base == "Float" || base == "Char" || base == "Boolean"
	case litChar:
		return base == "Int" || base == "Long" || base == "Short" || base == "Byte" || base == "Double" ||
			base == "Float" || base == "String" || base == "Boolean"
	case litBool:
		return scalarTypes[base] && base != "Boolean"
	}
	return false
}

func typeParamInChain(d *kotlin.Decl, name string) bool {
	for c := d; c != nil; c = c.Parent {
		for _, tp := range c.TypeParams {
			if tp.Name == name {
				return true
			}
		}
	}
	return false
}

// userClass: every declaration of name is a plain class/interface/object of the workspace.
func (r *Resolver) userClassOnly(name string) bool {
	ts := r.idx.typesOf(name)
	if len(ts) == 0 {
		return false
	}
	r.W.mu.RLock()
	javaName := r.W.javaNames[name]
	r.W.mu.RUnlock()
	if javaName {
		return false
	}
	for _, t := range ts {
		if t.File == r.W.builtins || r.W.IsLibrary(t.File) || !IsClassLike(t.Decl) || t.Decl.Kind == kotlin.KindEnumEntry ||
			t.Decl.HasModifier("expect") {
			return false
		}
	}
	return true
}

// resolveExpected interprets a declared type that is simple and fully known.
func (r *Resolver) resolveExpected(typ string, scope *kotlin.Decl, depth int) (expectedType, bool) {
	var e expectedType
	t := strings.ReplaceAll(typ, " ", "")
	if t == "" || depth > 4 || strings.ContainsAny(t, "<>(),.&@*") || strings.Contains(t, "->") {
		return e, false
	}
	nullable := strings.HasSuffix(t, "?")
	base := strings.TrimSuffix(t, "?")
	if base == "" || strings.Contains(base, "?") || typeParamInChain(scope, base) {
		return e, false
	}
	e = expectedType{display: t, base: base, nullable: nullable}
	ts := r.idx.typesOf(base)
	if scalarTypes[base] {
		for _, x := range ts {
			if x.File == r.W.builtins || r.W.IsLibrary(x.File) {
				continue // library declarations: nested ones are not in scope, top-level ones need an import
			}
			return expectedType{}, false // shadowed by the project's own type
		}
		return e, true
	}
	if len(ts) == 1 && ts[0].Decl.Kind == kotlin.KindTypeAlias {
		inner, ok := r.resolveExpected(ts[0].Decl.Type, ts[0].Decl, depth+1)
		if !ok || len(ts[0].Decl.TypeParams) > 0 {
			return expectedType{}, false
		}
		inner.display = t
		inner.nullable = inner.nullable || nullable
		return inner, true
	}
	if r.userClassOnly(base) {
		return e, true
	}
	return expectedType{}, false
}

func (r *Resolver) literalArgChecks(f *File, cands []candidate, results []callResult, args []arg) []CallProblem {
	var out []CallProblem
	for ai, a := range args {
		if a.spread {
			continue
		}
		k := classifyLiteral(a.tokens)
		if k == litNone {
			continue
		}
		var want *expectedType
		reject := true
		for ci, c := range cands {
			if results[ci].kind != pkOK {
				continue
			}
			p := results[ci].mapping[ai]
			if p == nil || c.java || c.unknown {
				reject = false
				break
			}
			e, ok := r.resolveExpected(p.Type, p, 0)
			if !ok || !literalRejected(r, k, e) {
				reject = false
				break
			}
			if want == nil {
				ee := e
				want = &ee
			} else if want.display != e.display {
				reject = false
				break
			}
		}
		if !reject || want == nil {
			continue
		}
		out = append(out, mismatch(k, *want, a.tokens[0].Start, a.end, "ARGUMENT_TYPE_MISMATCH"))
	}
	return out
}

func literalRejected(r *Resolver, k litKind, e expectedType) bool {
	if k == litNull {
		return !e.nullable
	}
	if scalarTypes[e.base] {
		return rejects(k, e.base)
	}
	return true // a user-defined class: no literal converts to it
}

func mismatch(k litKind, e expectedType, start, end int, code string) CallProblem {
	if k == litNull {
		return CallProblem{Start: start, End: end, Code: "NULL_FOR_NONNULL_TYPE",
			Message: "Null can not be a value of a non-null type '" + e.display + "'."}
	}
	if code == "INITIALIZER_TYPE_MISMATCH" {
		return CallProblem{Start: start, End: end, Code: code,
			Message: "Initializer type mismatch: expected '" + e.display + "', actual '" + k.typeName() + "'."}
	}
	if code == "RETURN_TYPE_MISMATCH" {
		return CallProblem{Start: start, End: end, Code: code,
			Message: "Return type mismatch: expected '" + e.display + "', actual '" + k.typeName() + "'."}
	}
	return CallProblem{Start: start, End: end, Code: code,
		Message: "Argument type mismatch: actual type is '" + k.typeName() + "', but '" + e.display + "' was expected."}
}

// initializerChecks flags a single literal that cannot be the declared type:
// `val x: Int = "abc"`, `fun f(): Int = "abc"` and `return "abc"` in a function returning Int.
// limited (no libraries indexed) only judges builtin scalar types the file does not import.
func (r *Resolver) initializerChecks(f *File, limited bool) []CallProblem {
	var out []CallProblem
	code := f.Code()
	check := func(ts []kotlin.Token, typ string, scope *kotlin.Decl, kind string) {
		k := classifyLiteral(ts)
		if k == litNone {
			return
		}
		e, ok := r.resolveExpected(typ, scope, 0)
		if !ok || !literalRejected(r, k, e) {
			return
		}
		if limited && (!scalarTypes[e.base] || importsName(f, e.base)) {
			return
		}
		out = append(out, mismatch(k, e, ts[0].Start, ts[len(ts)-1].End, kind))
	}
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.Type == "" || d.Initializer == "" || d.Delegated || d.Implicit || d.BodyStart < 0 || d.BodyEnd <= d.BodyStart ||
			strings.HasPrefix(d.Initializer, "for:") || strings.HasPrefix(d.Initializer, "catch:") {
			return true
		}
		kind := "INITIALIZER_TYPE_MISMATCH"
		switch d.Kind {
		case kotlin.KindProperty, kotlin.KindLocalVariable:
		case kotlin.KindFunction:
			if d.Name == "" {
				return true
			}
			kind = "RETURN_TYPE_MISMATCH"
		default:
			return true
		}
		a, b := f.CodeIndex(d.BodyStart), f.CodeIndex(d.BodyEnd-1)
		if a < 0 || b < a || code[a].Start != d.BodyStart || code[b].End != d.BodyEnd {
			return true
		}
		scope := d.Parent
		if scope == nil {
			for _, e := range Enclosing(f, d.Start) {
				if e != d {
					scope = e
				}
			}
		}
		if d.Kind == kotlin.KindFunction {
			scope = d
		}
		check(code[a:b+1], d.Type, scope, kind)
		return true
	})
	for j, t := range code {
		if t.Kind != kotlin.Keyword || t.Text != "return" || j+1 >= len(code) || code[j+1].Kind == kotlin.At ||
			strings.Contains(f.Doc.Text[t.End:code[j+1].Start], "\n") {
			continue
		}
		chain := Enclosing(f, t.Start)
		if len(chain) == 0 {
			continue
		}
		fn := chain[len(chain)-1]
		if fn.Kind != kotlin.KindFunction || fn.Name == "" || fn.Type == "" || fn.Initializer != "" {
			continue
		}
		last := stmtEndFrom(f, j+1)
		if last <= j {
			continue
		}
		check(code[j+1:last+1], fn.Type, fn, "RETURN_TYPE_MISMATCH")
	}
	return out
}

// importsName reports whether the file imports something named (or aliased as) name.
func importsName(f *File, name string) bool {
	for _, im := range f.AST.Imports {
		if !im.Star && im.Name() == name {
			return true
		}
	}
	return false
}

// candName is the qualified name of the declaration a candidate stands for (the class for constructors).
func (r *Resolver) candName(c candidate) string {
	d := c.d
	if c.owner != nil {
		d = c.owner
	}
	return r.QualifiedName(Target{d, c.file})
}

// foreignName is the qualified name of c when it lives in another package than f, else "".
func (r *Resolver) foreignName(f *File, c candidate) string {
	if r.W.PackageOf(c.file) == f.AST.Package {
		return ""
	}
	return r.candName(c)
}

// withSuggestions completes a rejected-call problem with the resolved target and, when other
// top-level symbols of the same simple name would accept the named arguments, a "Did you mean"
// hint (typically the same name imported from the wrong package).
func (r *Resolver) withSuggestions(f *File, cands []candidate, args []arg, lambda *arg, wsCI, libCI *callIndex, qualified bool, p CallProblem) CallProblem {
	if qualified || len(cands) == 0 {
		return p
	}
	targets := map[string]bool{}
	for _, c := range cands {
		targets[r.candName(c)] = true
	}
	name := cands[0].d.Name
	if cands[0].owner != nil {
		name = cands[0].owner.Name
	}
	p.Data = map[string]string{}
	if len(targets) == 1 {
		tn := r.candName(cands[0])
		p.Data["target"] = tn
		for _, im := range f.AST.Imports {
			if !im.Star && im.Alias == "" && im.Path == tn {
				p.Data["import"] = tn
			}
		}
	}
	named := false
	for _, a := range args {
		if a.name != "" {
			named = true
		}
	}
	if !named {
		return p
	}
	var sugg []string
	seen := map[string]bool{}
	try := func(cs []candidate) {
		for _, c := range cs {
			if c.unknown || c.java || c.d.Receiver != "" {
				continue
			}
			q := r.candName(c)
			if targets[q] || seen[q] || assign(c, args, lambda).kind != pkOK {
				continue
			}
			seen[q] = true
			sugg = append(sugg, q)
		}
	}
	for _, ci := range []*callIndex{wsCI, libCI} {
		if ci == nil {
			continue
		}
		for _, t := range ci.funs[name] {
			if t.Decl.Parent == nil {
				try([]candidate{r.funCandidate(t)})
			}
		}
		for _, t := range ci.classes[name] {
			if t.Decl.Parent != nil {
				continue
			}
			if cs, unknown := r.ctorCandidates(t); !unknown {
				try(cs)
			}
		}
	}
	if len(sugg) == 0 {
		return p
	}
	sort.Strings(sugg)
	p.Data["suggest"] = strings.Join(sugg, "|")
	quoted := make([]string, len(sugg))
	for i, q := range sugg {
		quoted[i] = "'" + q + "'"
	}
	p.Message += ". Did you mean " + strings.Join(quoted, " or ") + "?"
	return p
}
