package lsp

import (
	"path"
	"sort"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// ---- shared: hierarchy items ----

// hierarchyItem describes a declaration as a call/type hierarchy item (nil when it has no source
// location, e.g. a bundled builtin).
func (s *Server) hierarchyItem(r *analysis.Resolver, t analysis.Target) *HierarchyItem {
	if t.File == nil || t.Decl == nil || s.ws.IsBuiltin(t.File) {
		return nil
	}
	d := t.Decl
	name := d.Name
	off := d.NameStart
	sel := t.File.Doc.Range(d.NameStart, d.NameEnd)
	if d.NameEnd <= d.NameStart {
		off = d.Start
		sel = t.File.Doc.Range(d.Start, d.Start)
	}
	kind := symbolKind(d)
	if d.Name == "<script>" {
		name = path.Base(t.File.URI)
		kind = SKFile
	}
	if d.Kind == kotlin.KindInit && d.Parent != nil {
		name = d.Parent.Name + ".init"
	}
	detail := r.W.PackageOf(t.File)
	if d.Parent != nil && d.Parent.Name != "" && d.Parent.Name != "<script>" {
		q := r.QualifiedName(analysis.Target{Decl: d.Parent, File: t.File})
		if q != "" {
			detail = q
		}
	}
	if d.Kind == kotlin.KindFunction || d.Kind == kotlin.KindConstructor {
		if sig := d.Signature(); sig != "" {
			detail = strings.TrimSpace(strings.TrimPrefix(sig, "fun ")) + "  " + detail
			detail = strings.TrimSpace(detail)
		}
	}
	return &HierarchyItem{
		Name: name, Kind: kind, Detail: detail, URI: t.File.URI,
		Range:          t.File.Doc.Range(d.Start, d.End),
		SelectionRange: sel,
		Data:           &HierarchyRef{URI: t.File.URI, Offset: off, Kind: int(d.Kind)},
	}
}

// hierarchyTarget finds the declaration an item (from a prepare request) refers to. It returns
// false when the file changed so that the declaration is gone.
func (s *Server) hierarchyTarget(it HierarchyItem) (analysis.Target, bool) {
	ref := it.Data
	if ref == nil {
		// clients that drop `data`: fall back to the selection range
		f := s.ws.Get(it.URI)
		if f == nil {
			return analysis.Target{}, false
		}
		ref = &HierarchyRef{URI: it.URI, Offset: f.Doc.Offset(it.SelectionRange.Start), Kind: -1}
	}
	f := s.ws.Get(ref.URI)
	if f == nil {
		return analysis.Target{}, false
	}
	var found *kotlin.Decl
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if found != nil {
			return false
		}
		if (d.NameStart == ref.Offset && d.NameEnd > d.NameStart || d.NameEnd <= d.NameStart && d.Start == ref.Offset) &&
			(ref.Kind < 0 || int(d.Kind) == ref.Kind) {
			found = d
		}
		return true
	})
	if found == nil {
		return analysis.Target{}, false
	}
	return analysis.Target{Decl: found, File: f}, true
}

// ---- type hierarchy ----

func (s *Server) prepareTypeHierarchy(p TextDocumentPositionParams) []HierarchyItem {
	_, r, _, ts := s.resolveAt(p)
	for _, t := range ts {
		if t.Decl.Kind == kotlin.KindConstructor && t.Decl.Parent != nil {
			t = analysis.Target{Decl: t.Decl.Parent, File: t.File}
		}
		if !analysis.IsClassLike(t.Decl) {
			continue
		}
		if it := s.hierarchyItem(r, t); it != nil {
			return []HierarchyItem{*it}
		}
	}
	return nil
}

// superTargets resolves the declared supertypes of a class-like declaration.
func superTargets(r *analysis.Resolver, t analysis.Target) []analysis.Target {
	var out []analysis.Target
	seen := map[*kotlin.Decl]bool{}
	addAll := func(ts []analysis.Target) {
		for _, x := range ts {
			if !seen[x.Decl] && x.Decl != t.Decl {
				seen[x.Decl] = true
				out = append(out, x)
			}
		}
	}
	if t.Decl.Kind == kotlin.KindEnumEntry && t.Decl.Parent != nil {
		addAll([]analysis.Target{{Decl: t.Decl.Parent, File: t.File}})
	}
	for _, st := range t.Decl.Supertypes {
		addAll(resolveSupertype(r, t, st))
	}
	return out
}

// resolveSupertype resolves one supertype entry (`Base()`, `a.b.Iface<T>`, `Outer.Nested`) as
// seen from the declaring file. A qualified entry only matches classes whose qualified name ends
// with it; when the simple name stays ambiguous all candidates the resolver ranks first are kept.
func resolveSupertype(r *analysis.Resolver, t analysis.Target, st string) []analysis.Target {
	name := analysis.BaseType(st)
	if name == "" {
		return nil
	}
	qual := strings.TrimSpace(st)
	if i := strings.IndexAny(qual, "<(?"); i >= 0 {
		qual = qual[:i]
	}
	if i := strings.Index(qual, " by "); i >= 0 {
		qual = qual[:i]
	}
	qual = strings.TrimSpace(qual)
	var out []analysis.Target
	from := t.File
	if strings.Contains(qual, ".") {
		from = nil // every class of that simple name; the qualifier picks
	}
	for _, c := range r.LookupType(from, name) {
		if !analysis.IsClassLike(c.Decl) && c.Decl.Kind != kotlin.KindTypeAlias {
			continue
		}
		if strings.Contains(qual, ".") {
			q := r.QualifiedName(c)
			if q != qual && !strings.HasSuffix(q, "."+qual) {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func (s *Server) typeHierarchySupertypes(p HierarchyItemParams) []HierarchyItem {
	out := []HierarchyItem{}
	t, ok := s.hierarchyTarget(p.Item)
	if !ok {
		return out
	}
	r := s.ws.NewResolver()
	for _, x := range superTargets(r, t) {
		if it := s.hierarchyItem(r, x); it != nil {
			out = append(out, *it)
		}
	}
	return out
}

// typeHierarchySubtypes lists the project's direct subtypes of the item. A candidate counts only
// when its supertype entry resolves to the item's declaration, so same-named classes elsewhere
// are not mixed in.
func (s *Server) typeHierarchySubtypes(p HierarchyItemParams) []HierarchyItem {
	out := []HierarchyItem{}
	t, ok := s.hierarchyTarget(p.Item)
	if !ok {
		return out
	}
	r := s.ws.NewResolver()
	name := t.Decl.Name
	for _, f := range s.ws.Files() {
		if !strings.Contains(f.Doc.Text, name) {
			continue
		}
		f.AST.Walk(func(c *kotlin.Decl) bool {
			if c.Kind == kotlin.KindEnumEntry && c.Parent == t.Decl && f == t.File && len(c.Children) > 0 {
				// an enum entry with a body is an anonymous subclass
				if it := s.hierarchyItem(r, analysis.Target{Decl: c, File: f}); it != nil {
					out = append(out, *it)
				}
				return true
			}
			if !analysis.IsClassLike(c) || c == t.Decl {
				return true
			}
			for _, st := range c.Supertypes {
				if analysis.BaseType(st) != name {
					continue
				}
				for _, x := range resolveSupertype(r, analysis.Target{Decl: c, File: f}, st) {
					if x.Decl == t.Decl {
						if it := s.hierarchyItem(r, analysis.Target{Decl: c, File: f}); it != nil {
							out = append(out, *it)
						}
						return true
					}
				}
			}
			return true
		})
	}
	return out
}

// ---- call hierarchy ----

// callable reports whether d can be the subject of a call hierarchy: functions, constructors
// (shown as their class, since calls resolve to the class) and instantiable classes.
func callable(d *kotlin.Decl) bool {
	switch d.Kind {
	case kotlin.KindFunction:
		return true
	case kotlin.KindClass:
		return !d.HasModifier("abstract") && !d.HasModifier("sealed") && !d.HasModifier("enum") && !d.HasModifier("annotation")
	}
	return false
}

func (s *Server) prepareCallHierarchy(p TextDocumentPositionParams) []HierarchyItem {
	_, r, _, ts := s.resolveAt(p)
	for _, t := range ts {
		if t.Decl.Kind == kotlin.KindConstructor && t.Decl.Parent != nil {
			t = analysis.Target{Decl: t.Decl.Parent, File: t.File}
		}
		if !callable(t.Decl) {
			continue
		}
		if it := s.hierarchyItem(r, t); it != nil {
			return []HierarchyItem{*it}
		}
	}
	return nil
}

// callerOf returns the innermost declaration that a call at off belongs to: a function,
// constructor or init block, a property (its initializer, getter or delegate), a class (a
// supertype call or primary constructor default) or the script of a .kts file.
func callerOf(f *analysis.File, off int) *kotlin.Decl {
	chain := analysis.Enclosing(f, off)
	for i := len(chain) - 1; i >= 0; i-- {
		d := chain[i]
		switch {
		case d.Kind == kotlin.KindFunction, d.Kind == kotlin.KindConstructor, d.Kind == kotlin.KindProperty,
			d.Kind == kotlin.KindInit, analysis.IsClassLike(d):
			// init blocks and secondary constructors may not be in the chain: look among children
			for _, c := range d.Children {
				if (c.Kind == kotlin.KindInit || c.Kind == kotlin.KindConstructor) && c.Start <= off && off < c.End {
					return c
				}
			}
			return d
		}
	}
	if len(chain) > 0 && chain[0].Name == "<script>" {
		return chain[0]
	}
	return nil
}

func (s *Server) incomingCalls(p HierarchyItemParams) []CallHierarchyIncomingCall {
	out := []CallHierarchyIncomingCall{}
	t, ok := s.hierarchyTarget(p.Item)
	if !ok {
		return out
	}
	r := s.ws.NewResolver()
	refs := s.findReferences(t, false)
	uris := make([]string, 0, len(refs))
	for u := range refs {
		uris = append(uris, u)
	}
	sort.Strings(uris)
	for _, u := range uris {
		f := s.ws.Get(u)
		if f == nil {
			continue
		}
		code := f.Code()
		byCaller := map[*kotlin.Decl]int{} // caller -> index in out
		for _, tok := range refs[u] {
			if inImportOrPackage(f, tok.Start) {
				continue
			}
			if analysis.IsClassLike(t.Decl) {
				// a class: only instantiations `Foo(...)` (and `::Foo`), not type uses
				j := f.CodeIndex(tok.Start)
				call := j >= 0 && j+1 < len(code) && code[j+1].Kind == kotlin.LParen && code[j+1].Start == tok.End
				ref := j > 0 && code[j-1].Kind == kotlin.Op && code[j-1].Text == "::"
				if !call && !ref {
					continue
				}
			}
			caller := callerOf(f, tok.Start)
			if caller == nil {
				continue
			}
			rng := tokenNameRange(f, tok)
			if i, ok := byCaller[caller]; ok {
				out[i].FromRanges = append(out[i].FromRanges, rng)
				continue
			}
			it := s.hierarchyItem(r, analysis.Target{Decl: caller, File: f})
			if it == nil {
				continue
			}
			byCaller[caller] = len(out)
			out = append(out, CallHierarchyIncomingCall{From: *it, FromRanges: []Range{rng}})
		}
	}
	return out
}

// outgoingCalls lists what the item's body calls: functions (also `::f` references) and class
// instantiations. Calls inside nested local functions and classes belong to those and are left out.
func (s *Server) outgoingCalls(p HierarchyItemParams) []CallHierarchyOutgoingCall {
	out := []CallHierarchyOutgoingCall{}
	t, ok := s.hierarchyTarget(p.Item)
	if !ok {
		return out
	}
	f, d := t.File, t.Decl
	lo, hi := d.Start, d.End
	if d.Kind == kotlin.KindFunction || d.Kind == kotlin.KindConstructor {
		// parameters' default values count too, the name and return type do not
		lo = d.NameEnd
	}
	// spans owned by nested declarations
	var skip [][2]int
	nested := append(append([]*kotlin.Decl{}, d.Children...), d.Locals...)
	for _, c := range nested {
		if c.Kind == kotlin.KindFunction || c.Kind == kotlin.KindConstructor || c.Kind == kotlin.KindInit || analysis.IsClassLike(c) ||
			analysis.IsClassLike(d) && c.Kind == kotlin.KindProperty && c.Parent == d && !hasNameIn(d.Params, c.Name) {
			skip = append(skip, [2]int{c.Start, c.End})
		}
	}
	if analysis.IsClassLike(d) && d.BodyStart > 0 {
		// a class's own calls: supertype calls and primary constructor defaults before its body,
		// plus init blocks (listed as their own callers), so stop at the body
		hi = d.BodyStart
	}
	inSkip := func(off int) bool {
		for _, sp := range skip {
			if sp[0] <= off && off < sp[1] {
				return true
			}
		}
		return false
	}
	r := s.ws.NewResolver()
	code := f.Code()
	idx := map[*kotlin.Decl]int{}
	for j, tok := range code {
		if tok.Start < lo || inSkip(tok.Start) || tok.Kind != kotlin.Ident {
			continue
		}
		if tok.Start >= hi {
			break
		}
		if f.DeclAtName(tok.Start) != nil {
			continue
		}
		isRef := j > 0 && code[j-1].Kind == kotlin.Op && code[j-1].Text == "::"
		isCall := false
		if j+1 < len(code) {
			n := code[j+1]
			switch {
			case n.Kind == kotlin.LParen:
				isCall = true
			case n.Kind == kotlin.LBrace:
				isCall = suffixLambda(code, j)
			case n.Kind == kotlin.Op && n.Text == "<":
				// generic call `f<T>(...)`
				if c := closeAngle(code, j+1); c > 0 && c+1 < len(code) && (code[c+1].Kind == kotlin.LParen || code[c+1].Kind == kotlin.LBrace) {
					isCall = true
				}
			}
		}
		if !isCall && !isRef {
			continue
		}
		_, ts := r.ResolveAt(f, tok.Start)
		if len(ts) == 0 {
			continue
		}
		x := ts[0]
		if x.Decl.Kind == kotlin.KindConstructor && x.Decl.Parent != nil {
			x = analysis.Target{Decl: x.Decl.Parent, File: x.File}
		}
		if !callable(x.Decl) || x.Decl.IsLocal() && x.Decl.Kind != kotlin.KindFunction {
			continue
		}
		rng := f.Doc.Range(tok.Start, tok.End)
		if i, ok := idx[x.Decl]; ok {
			out[i].FromRanges = append(out[i].FromRanges, rng)
			continue
		}
		it := s.hierarchyItem(r, x)
		if it == nil {
			continue
		}
		idx[x.Decl] = len(out)
		out = append(out, CallHierarchyOutgoingCall{To: *it, FromRanges: []Range{rng}})
	}
	return out
}

func hasNameIn(ds []*kotlin.Decl, name string) bool {
	for _, d := range ds {
		if d.Name == name {
			return true
		}
	}
	return false
}

// closeAngle returns the index of the `>` closing the `<` at i when the tokens between look like
// type arguments, or -1.
func closeAngle(code []kotlin.Token, i int) int {
	depth := 0
	for k := i; k < len(code) && k < i+40; k++ {
		t := code[k]
		switch {
		case t.Kind == kotlin.Op && t.Text == "<":
			depth++
		case t.Kind == kotlin.Op && t.Text == ">":
			depth--
			if depth == 0 {
				return k
			}
		case t.Kind == kotlin.Op && (t.Text == ">>" || t.Text == ">>>"):
			return -1
		case t.Kind == kotlin.Ident, t.Kind == kotlin.Op && (t.Text == "," || t.Text == "." || t.Text == "?" || t.Text == "*" || t.Text == ":"),
			t.Kind == kotlin.LParen, t.Kind == kotlin.RParen, t.Kind == kotlin.Keyword && (t.Text == "in" || t.Text == "out" || t.Text == "suspend"):
		default:
			return -1
		}
	}
	return -1
}
