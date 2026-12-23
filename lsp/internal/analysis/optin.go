package analysis

import (
	"regexp"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
)

// Opt-in checks: a declaration annotated with a marker (an annotation class annotated
// @RequiresOptIn) may be used only where the use site opts in, by being annotated @OptIn(Marker::class)
// or with the marker itself (on the enclosing function, class, property or file), or when the build
// enables the marker for the whole project. Everything is conservative: a use is reported only when
// the callee resolution is certain (every overload that could be meant is marked) and no opt-in
// anywhere around the use site could cover it.

// optInConfig holds project-wide opt-ins read from the build files.
type optInConfig struct {
	markers map[string]bool
	all     bool
}

// SetGlobalOptIns records the markers the build opts into for the whole project (-opt-in compiler
// arguments, optIn language settings). all means "every marker": the build enables opt-ins that
// could not be read.
func (w *Workspace) SetGlobalOptIns(markers []string, all bool) {
	m := make(map[string]bool, len(markers))
	for _, x := range markers {
		m[x] = true
	}
	w.mu.Lock()
	w.optIn = optInConfig{markers: m, all: all}
	w.mu.Unlock()
}

func (w *Workspace) globallyOptedIn(fq string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.optIn.all || w.optIn.markers[fq]
}

// OptInProblem is a use of an opt-in API without opt-in.
type OptInProblem struct {
	Start, End int
	Code       string // OPT_IN_USAGE_ERROR or OPT_IN_USAGE
	Message    string
	Warning    bool
	Marker     string // fully-qualified marker annotation
	Callee     string // simple name of what is used
}

type optInMarker struct {
	FQ, Simple string
	Warning    bool
	Message    string
}

var (
	reAnnoName    = regexp.MustCompile(`^@\s*(?:(?:file|field|get|set|param|property|receiver|setparam|delegate)\s*:\s*)?([A-Za-z_][\w.]*)`)
	reClassArg    = regexp.MustCompile("`?([A-Za-z_][\\w.]*)`?\\s*::\\s*class")
	reWarnLevel   = regexp.MustCompile(`level\s*=\s*[\w.]*WARNING`)
	reMessageArg  = regexp.MustCompile(`message\s*=\s*"((?:[^"\\]|\\.)*)"`)
	reFirstString = regexp.MustCompile(`^@[\w.:]*\(\s*"((?:[^"\\]|\\.)*)"`)
)

// annoName returns the (possibly qualified) name of annotation text, "" for forms we do not read.
func annoName(a string) string {
	m := reAnnoName.FindStringSubmatch(a)
	if m == nil {
		return ""
	}
	return m[1]
}

func lastSegment(s string) string { return s[strings.LastIndexByte(s, '.')+1:] }

func isOptInAnno(name string) bool {
	return name == "OptIn" || name == "kotlin.OptIn" || name == "androidx.annotation.OptIn"
}

func isRequiresOptInAnno(name string) bool {
	return name == "RequiresOptIn" || name == "kotlin.RequiresOptIn" || name == "androidx.annotation.RequiresOptIn"
}

// noOptInAnnos are annotations that are never opt-in markers (cheap pre-filter of the call index).
var noOptInAnnos = map[string]bool{"Composable": true, "Preview": true, "JvmStatic": true, "JvmOverloads": true, "JvmName": true,
	"JvmField": true, "Suppress": true, "Deprecated": true, "Test": true, "Inject": true, "Provides": true, "Binds": true,
	"Stable": true, "Immutable": true, "SuppressLint": true, "Throws": true, "OptIn": true, "TargetApi": true,
	"RequiresApi": true, "VisibleForTesting": true, "Keep": true, "Serializable": true, "SerialName": true,
	"Before": true, "After": true, "Singleton": true, "Module": true, "InstallIn": true, "HiltViewModel": true,
	"NonRestartableComposable": true, "ReadOnlyComposable": true, "Parcelize": true, "Entity": true, "Dao": true,
	"Query": true, "Insert": true, "Update": true, "Delete": true, "Override": true}

// noteMarked records that d (or a class containing it) carries an annotation that could be a marker.
func (c *callIndex) noteMarked(d *kotlin.Decl) {
	for x := d; x != nil; x = x.Parent {
		for _, a := range x.Annotations {
			if n := annoName(a); n != "" && !noOptInAnnos[lastSegment(n)] {
				c.marked[d.Name] = true
				return
			}
		}
	}
}

// OptInChecks reports uses of opt-in APIs without opt-in.
func (r *Resolver) OptInChecks(f *File, limited bool) []OptInProblem {
	if len(f.AST.Errors) > 0 || f.AST.Script || r.W.IsLibrary(f) || r.W.IsBuiltin(f) {
		return nil
	}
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
	o := &optInRun{r: r, f: f, annos: map[annoKey]*optInMarker{}}
	var out []OptInProblem
	wsCI, libCI := r.callIndexes()
	code := f.Code()
	src := f.AST.Src
	for j, t := range code {
		if t.Kind != kotlin.Ident || j+1 >= len(code) || code[j+1].Kind != kotlin.LParen || hasNewline(src, t.End, code[j+1].Start) {
			continue
		}
		name := strings.Trim(t.Text, "`")
		if limited && (!isUpper(name) || IsQualified(code, j)) {
			continue
		}
		if !(wsCI != nil && wsCI.marked[name]) && !(libCI != nil && libCI.marked[name]) {
			continue
		}
		if noCheckNames[name] || kotlin.Modifiers[name] || softNames[name] || unresolvedImports[name] || f.DeclAtName(t.Start) != nil {
			continue
		}
		if !callSyntaxOK(src, code, j) {
			continue
		}
		qualified := IsQualified(code, j)
		var cands []candidate
		var ok bool
		if qualified {
			cands, ok = r.qualifiedCandidates(f, code, j, name, wsCI, libCI)
		} else {
			cands, ok = r.unqualifiedCandidates(f, t.Start, name, wsCI, libCI)
		}
		if !ok || len(cands) == 0 {
			continue
		}
		ms, ok := o.calleeMarkers(cands)
		if !ok {
			continue
		}
		if !qualified && (r.UnresolvedName(f, j) || r.inReceiverLambda(f, j)) {
			continue
		}
		for _, m := range ms {
			if o.covered(code, j, m) {
				continue
			}
			out = append(out, o.problem(t, name, m))
		}
	}
	return out
}

// callSyntaxOK mirrors the syntactic filters of checkCall: it rejects identifiers that are not
// plain call expressions (annotations, callable references, infix calls, declarations).
func callSyntaxOK(src string, code []kotlin.Token, j int) bool {
	if j == 0 {
		return true
	}
	prev := code[j-1]
	switch {
	case prev.Kind == kotlin.At:
		return false
	case prev.Kind == kotlin.Op && (prev.Text == "::" || prev.Text == "!!" || prev.Text == "<"):
		return false
	case prev.Kind == kotlin.Keyword && (prev.Text == "fun" || prev.Text == "class" || prev.Text == "interface" ||
		prev.Text == "object" || prev.Text == "val" || prev.Text == "var" || prev.Text == "typealias"):
		return false
	case prev.Kind == kotlin.Op && (prev.Text == "." || prev.Text == "?."):
		return true
	case !hasNewline(src, prev.End, code[j].Start) && endsOperand(prev) && prev.Kind != kotlin.Keyword:
		return false // infix call
	case prev.Kind == kotlin.Ident && !hasNewline(src, prev.End, code[j].Start):
		return false
	}
	return true
}

type annoKey struct {
	f    *File
	anno string
}

type optInRun struct {
	r     *Resolver
	f     *File
	annos map[annoKey]*optInMarker
}

func (o *optInRun) problem(t kotlin.Token, name string, m optInMarker) OptInProblem {
	p := OptInProblem{Start: t.Start, End: t.End, Code: "OPT_IN_USAGE_ERROR", Warning: m.Warning, Marker: m.FQ, Callee: name}
	if m.Warning {
		p.Code = "OPT_IN_USAGE"
	}
	p.Message = m.Message
	if p.Message == "" {
		p.Message = "This declaration needs opt-in. Its usage must be marked with '@" + m.FQ + "' or '@OptIn(" + m.FQ + "::class)'"
	}
	return p
}

// calleeMarkers returns the markers carried by every candidate callee (the declaration itself or
// any class containing it). It fails when the candidates share none, or one cannot be judged.
func (o *optInRun) calleeMarkers(cands []candidate) ([]optInMarker, bool) {
	var common []optInMarker
	for i, c := range cands {
		if c.unknown || c.d == nil || c.file == nil {
			return nil, false
		}
		ms := o.declMarkers(c.file, c.d)
		if i == 0 {
			common = ms
			continue
		}
		var keep []optInMarker
		for _, m := range common {
			for _, x := range ms {
				if x.FQ == m.FQ {
					keep = append(keep, m)
					break
				}
			}
		}
		common = keep
	}
	return common, len(common) > 0
}

// declMarkers lists the opt-in markers on d and on the classes containing it.
func (o *optInRun) declMarkers(file *File, d *kotlin.Decl) []optInMarker {
	var out []optInMarker
	seen := map[string]bool{}
	for x := d; x != nil; x = x.Parent {
		for _, a := range x.Annotations {
			if m := o.marker(file, a); m != nil && !seen[m.FQ] {
				seen[m.FQ] = true
				out = append(out, *m)
			}
		}
	}
	return out
}

// marker resolves annotation text used in file to an opt-in marker, or nil.
func (o *optInRun) marker(file *File, anno string) *optInMarker {
	k := annoKey{file, anno}
	if m, ok := o.annos[k]; ok {
		return m
	}
	var res *optInMarker
	defer func() { o.annos[k] = res }()
	name := annoName(anno)
	if name == "" || isOptInAnno(name) || isRequiresOptInAnno(name) {
		return nil
	}
	t, ok := o.resolveClass(file, name)
	if !ok || !strings.Contains(t.Decl.ClassWord, "annotation") && !t.Decl.HasModifier("annotation") {
		return nil
	}
	for _, a := range t.Decl.Annotations {
		if !isRequiresOptInAnno(annoName(a)) {
			continue
		}
		m := &optInMarker{FQ: o.r.QualifiedName(t), Simple: t.Decl.Name, Warning: reWarnLevel.MatchString(a)}
		if s := reMessageArg.FindStringSubmatch(a); s != nil {
			m.Message = unescapeKotlin(s[1])
		} else if s := reFirstString.FindStringSubmatch(a); s != nil {
			m.Message = unescapeKotlin(s[1])
		}
		res = m
		return res
	}
	return nil
}

func unescapeKotlin(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 't', 'r':
				b.WriteByte(' ')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// resolveClass finds the single class an annotation name denotes in file.
func (o *optInRun) resolveClass(file *File, name string) (Target, bool) {
	r := o.r
	if strings.Contains(name, ".") {
		var found []Target
		for _, t := range r.idx.typesOf(lastSegment(name)) {
			if qn := r.QualifiedName(t); qn == name || strings.HasSuffix(qn, "."+name) {
				found = append(found, t)
			}
		}
		if len(found) == 1 {
			return found[0], true
		}
		return Target{}, false
	}
	ts := r.LookupType(file, name)
	if len(ts) != 1 {
		return Target{}, false
	}
	return ts[0], true
}

// nameDenotes reports whether a name used in the use-site file (a simple, qualified or aliased
// name) may denote marker m. Anything plausible counts: staying silent is the safe error.
func (o *optInRun) nameDenotes(name string, m optInMarker) bool {
	if name == m.FQ || strings.Contains(name, ".") && strings.HasSuffix(m.FQ, "."+name) {
		return true
	}
	if name == m.Simple {
		return true
	}
	for _, im := range o.f.AST.Imports {
		if im.Alias != "" && im.Alias == name && im.Path == m.FQ {
			return true
		}
	}
	return false
}

// annoCovers reports whether annotation text opts in to m (or is m itself, or suppresses the
// diagnostic).
func (o *optInRun) annoCovers(anno string, m optInMarker) bool {
	if strings.Contains(anno, "OPT_IN_USAGE") {
		return true
	}
	name := annoName(anno)
	if name == "" {
		return strings.HasPrefix(anno, "@[") // grouped annotations: look inside
	}
	if isOptInAnno(name) {
		for _, a := range reClassArg.FindAllStringSubmatch(anno, -1) {
			if o.nameDenotes(a[1], m) {
				return true
			}
		}
		return false
	}
	return o.nameDenotes(name, m)
}

func (o *optInRun) annosCover(as []string, m optInMarker) bool {
	for _, a := range as {
		if o.annoCovers(a, m) {
			return true
		}
	}
	return false
}

// covered reports whether the use at code token j is opted in for m.
func (o *optInRun) covered(code []kotlin.Token, j int, m optInMarker) bool {
	if o.r.W.globallyOptedIn(m.FQ) {
		return true
	}
	f := o.f
	if o.annosCover(f.AST.Annotations, m) {
		return true
	}
	off := code[j].Start
	for _, d := range Enclosing(f, off) {
		if o.annosCover(d.Annotations, m) {
			return true
		}
		for _, l := range d.Locals {
			if l.Start <= off && off <= l.End && o.annosCover(l.Annotations, m) {
				return true
			}
		}
		for _, p := range d.Params {
			if p.Start <= off && off <= p.End && o.annosCover(p.Annotations, m) {
				return true
			}
		}
	}
	// annotated statements and expressions (`@OptIn(X::class) val a = ...`, `@OptIn(X::class) { ... }`)
	for k := j - 1; k >= 0 && j-k < 600; k-- {
		t := code[k]
		if t.Kind == kotlin.Op && t.Text == ";" || t.Kind == kotlin.RBrace {
			break
		}
		if t.Kind != kotlin.At {
			continue
		}
		end := k + 1
		for end < len(code) && end < k+8 && code[end].Start < off && !(code[end].Kind == kotlin.LParen) && code[end].Kind != kotlin.At &&
			(code[end].Kind == kotlin.Ident || code[end].Text == "." || code[end].Text == ":") {
			end++
		}
		text := f.AST.Src[t.Start:code[end-1].End]
		if end < len(code) && code[end].Kind == kotlin.LParen {
			if cl := matchParenFwd(code, end); cl >= 0 {
				text = f.AST.Src[t.Start:code[cl].End]
			}
		}
		if o.annoCovers(text, m) {
			return true
		}
	}
	return false
}
