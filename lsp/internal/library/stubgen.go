// Package library turns compiled libraries (jars) into Kotlin declaration stubs that the
// analysis package indexes like source: classes, members, top-level functions and extensions.
package library

import (
	"archive/zip"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/classfile"
)

// javaToKotlin maps JVM classes to the Kotlin types they are seen as.
var javaToKotlin = map[string]string{
	"java/lang/Object": "kotlin/Any", "java/lang/String": "kotlin/String", "java/lang/CharSequence": "kotlin/CharSequence",
	"java/lang/Comparable": "kotlin/Comparable", "java/lang/Enum": "kotlin/Enum", "java/lang/Number": "kotlin/Number",
	"java/lang/Throwable": "kotlin/Throwable", "java/lang/Integer": "kotlin/Int", "java/lang/Long": "kotlin/Long",
	"java/lang/Short": "kotlin/Short", "java/lang/Byte": "kotlin/Byte", "java/lang/Double": "kotlin/Double",
	"java/lang/Float": "kotlin/Float", "java/lang/Boolean": "kotlin/Boolean", "java/lang/Character": "kotlin/Char",
	"java/lang/Iterable": "kotlin/collections/Iterable", "java/lang/Cloneable": "kotlin/Cloneable",
	"java/lang/annotation/Annotation": "kotlin/Annotation", "java/lang/Void": "kotlin/Nothing",
	"java/util/Collection": "kotlin/collections/MutableCollection", "java/util/List": "kotlin/collections/MutableList",
	"java/util/Set": "kotlin/collections/MutableSet", "java/util/Map": "kotlin/collections/MutableMap",
	"java/util/Map$Entry": "kotlin/collections/MutableMap.MutableEntry", "java/util/Iterator": "kotlin/collections/MutableIterator",
	"java/util/ListIterator": "kotlin/collections/MutableListIterator",
}

var hardKeywords = map[string]bool{"as": true, "break": true, "class": true, "continue": true, "do": true, "else": true,
	"false": true, "for": true, "fun": true, "if": true, "in": true, "interface": true, "is": true, "null": true,
	"object": true, "package": true, "return": true, "super": true, "this": true, "throw": true, "true": true,
	"try": true, "typealias": true, "typeof": true, "val": true, "var": true, "when": true, "while": true}

func ident(s string) string {
	if hardKeywords[s] {
		return "`" + s + "`"
	}
	return s
}

func validName(s string) bool {
	if s == "" || strings.ContainsAny(s, "$<>-/;[ .") {
		return false
	}
	return true
}

// node is a class (Kotlin or Java) in the stub tree.
type node struct {
	internal    string // a/b/Outer$Inner
	pkg         string // a.b
	simple      string
	cls         *classfile.Class
	kc          *classfile.KClass
	children    []*node
	companionOf *node
}

// Package is the generated stub source for one package of one jar.
type Package struct {
	Name   string // dotted package name
	Source string
}

// Generate reads a jar and returns Kotlin stub sources, one per package.
func Generate(jar string) ([]Package, error) {
	zr, err := zip.OpenReader(jar)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	nodes := map[string]*node{}
	var facades []*classfile.Class
	var builtinPkgs []struct {
		pkg string
		p   *classfile.KPackage
	}
	for _, f := range zr.File {
		name := f.Name
		if strings.HasSuffix(name, ".kotlin_builtins") {
			// the standard library's compiler-known classes: Any, String, Int, List, Map, ...
			rc, err := f.Open()
			if err != nil {
				continue
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				continue
			}
			classes, pkg, err := classfile.DecodeBuiltins(data)
			if err != nil {
				continue
			}
			for _, kc := range classes {
				if v := kc.Flags.Visibility(); v != classfile.VisPublic && v != classfile.VisProtected {
					continue
				}
				internal := kc.Name
				if i := strings.LastIndexByte(internal, '/'); i >= 0 {
					internal = internal[:i+1] + strings.ReplaceAll(internal[i+1:], ".", "$")
				}
				n := &node{internal: internal, cls: &classfile.Class{Name: internal}, kc: kc}
				if i := strings.LastIndexByte(kc.Name, '/'); i >= 0 {
					n.pkg = strings.ReplaceAll(kc.Name[:i], "/", ".")
				}
				n.simple = kc.Name[strings.LastIndexAny(kc.Name, "/.")+1:]
				nodes[internal] = n
			}
			if pkg != nil {
				dir := path.Dir(name)
				builtinPkgs = append(builtinPkgs, struct {
					pkg string
					p   *classfile.KPackage
				}{strings.ReplaceAll(dir, "/", "."), pkg})
			}
			continue
		}
		if !strings.HasSuffix(name, ".class") || strings.HasPrefix(name, "META-INF/") || strings.HasSuffix(name, "module-info.class") ||
			strings.HasSuffix(name, "package-info.class") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			continue
		}
		c, err := classfile.Parse(data)
		if err != nil {
			continue
		}
		// multi-file facade parts (FooKt__Bar) are synthetic but hold the declarations
		if c.Access&classfile.AccSynthetic != 0 && (c.Kotlin == nil || c.Kotlin.Kind != classfile.KindMultiFilePart) {
			continue
		}
		if c.Kotlin != nil {
			switch c.Kotlin.Kind {
			case classfile.KindFile, classfile.KindMultiFilePart:
				facades = append(facades, c)
				continue
			case classfile.KindClass:
			default:
				continue
			}
		}
		if _, mapped := javaToKotlin[c.Name]; mapped {
			continue
		}
		n := &node{internal: c.Name, cls: c}
		if i := strings.LastIndexByte(c.Name, '/'); i >= 0 {
			n.pkg = strings.ReplaceAll(c.Name[:i], "/", ".")
		}
		if c.Kotlin != nil {
			kc, err := classfile.DecodeClass(c.Kotlin)
			if err != nil {
				continue
			}
			if v := kc.Flags.Visibility(); v != classfile.VisPublic && v != classfile.VisProtected {
				continue
			}
			n.kc = kc
			n.simple = kc.Name[strings.LastIndexAny(kc.Name, "/.")+1:]
		} else {
			if c.Access&(classfile.AccPublic|classfile.AccProtected) == 0 {
				// nested classes carry their real visibility in InnerClasses
				pub := false
				for _, in := range c.Inners {
					if in.Name == c.Name && in.Access&(classfile.AccPublic|classfile.AccProtected) != 0 {
						pub = true
					}
				}
				if !pub {
					continue
				}
			}
			n.simple = c.Name[strings.LastIndexByte(c.Name, '/')+1:]
		}
		nodes[c.Name] = n
	}
	// nesting
	var tops []*node
	for _, n := range nodes {
		outer := ""
		simple := n.simple
		for _, in := range n.cls.Inners {
			if in.Name == n.internal {
				outer, simple = in.Outer, in.Simple
				if n.kc == nil {
					n.simple = simple
				}
			}
		}
		if n.kc != nil {
			// Kotlin: nested iff the fq name has a '.'
			fq := n.kc.Name
			pkgPart := ""
			if i := strings.LastIndexByte(fq, '/'); i >= 0 {
				pkgPart = fq[:i+1]
			}
			rel := fq[len(pkgPart):]
			if i := strings.LastIndexByte(rel, '.'); i >= 0 {
				outer = pkgPart + strings.ReplaceAll(rel[:i], ".", "$")
			} else {
				outer = ""
			}
		}
		if outer == "" {
			if strings.ContainsRune(n.simple, '$') || !validName(n.simple) {
				continue // anonymous / local / synthetic
			}
			tops = append(tops, n)
			continue
		}
		if simple == "" || !validName(simple) {
			continue
		}
		if p, ok := nodes[outer]; ok {
			p.children = append(p.children, n)
		}
	}
	markers := map[string]bool{}
	for _, n := range nodes {
		for _, a := range n.cls.Annotations {
			if isRequiresOptIn(a.Type) {
				markers[n.internal] = true
			}
		}
	}
	byPkg := map[string]*stubWriter{}
	writer := func(pkg string) *stubWriter {
		w, ok := byPkg[pkg]
		if !ok {
			w = &stubWriter{pkg: pkg, imports: map[string]bool{}, markers: markers}
			byPkg[pkg] = w
		}
		return w
	}
	sort.Slice(tops, func(i, j int) bool { return tops[i].internal < tops[j].internal })
	for _, n := range tops {
		w := writer(n.pkg)
		w.class(n, 0)
	}
	for _, bp := range builtinPkgs {
		writer(bp.pkg).facade(bp.p, nil)
	}
	sort.Slice(facades, func(i, j int) bool { return facades[i].Name < facades[j].Name })
	for _, c := range facades {
		p, err := classfile.DecodePackage(c.Kotlin)
		if err != nil {
			continue
		}
		pkg := ""
		if i := strings.LastIndexByte(c.Name, '/'); i >= 0 {
			pkg = strings.ReplaceAll(c.Name[:i], "/", ".")
		}
		if c.Kotlin.PN != "" {
			pkg = strings.ReplaceAll(c.Kotlin.PN, "/", ".")
		}
		w := writer(pkg)
		w.facade(p, c.Methods)
	}
	var out []Package
	for pkg, w := range byPkg {
		if w.body.Len() == 0 {
			continue
		}
		out = append(out, Package{Name: pkg, Source: w.source()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type stubWriter struct {
	pkg     string
	imports map[string]bool
	body    strings.Builder
	tps     []map[int]string   // type parameter scopes (Kotlin ids)
	markers map[string]bool    // internal names of opt-in marker classes of the jar
	methods []classfile.Member // compiled methods of the class or facade being written (annotations)
}

func (w *stubWriter) source() string {
	var b strings.Builder
	b.WriteString("// Generated by kotlin-lsp from compiled library classes. Declarations only.\n")
	if w.pkg != "" {
		b.WriteString("package " + w.pkg + "\n\n")
	}
	imps := make([]string, 0, len(w.imports))
	for i := range w.imports {
		imps = append(imps, i)
	}
	sort.Strings(imps)
	for _, i := range imps {
		b.WriteString("import " + i + "\n")
	}
	b.WriteString("\n")
	b.WriteString(w.body.String())
	return b.String()
}

func (w *stubWriter) line(depth int, s string) {
	w.body.WriteString(strings.Repeat("    ", depth))
	w.body.WriteString(s)
	w.body.WriteByte('\n')
}

// className renders a class reference ("a/b/C.D") and records the import it needs.
func (w *stubWriter) className(fq string) string {
	pkg, rel := "", fq
	if i := strings.LastIndexByte(fq, '/'); i >= 0 {
		pkg, rel = strings.ReplaceAll(fq[:i], "/", "."), fq[i+1:]
	}
	parts := strings.Split(rel, ".")
	for i, p := range parts {
		parts[i] = ident(p)
	}
	rel = strings.Join(parts, ".")
	switch pkg {
	case "kotlin", "kotlin.collections", "kotlin.ranges", "kotlin.sequences", "kotlin.text", "kotlin.annotation", "kotlin.io", "kotlin.comparisons":
		if pkg == "kotlin" || len(parts) == 1 {
			return rel
		}
	}
	if pkg != w.pkg && pkg != "" {
		// import the innermost class so its simple name resolves (`import a.b.Outer.Inner`)
		w.imports[pkg+"."+rel] = true
	} else if len(parts) > 1 {
		w.imports[pkg+"."+rel] = true
	}
	return rel
}

func (w *stubWriter) pushTypeParams(tps []classfile.TypeParam) {
	m := map[int]string{}
	for _, tp := range tps {
		m[tp.ID] = tp.Name
	}
	w.tps = append(w.tps, m)
}

func (w *stubWriter) pop() { w.tps = w.tps[:len(w.tps)-1] }

func (w *stubWriter) typeParamName(id int) string {
	for i := len(w.tps) - 1; i >= 0; i-- {
		if n, ok := w.tps[i][id]; ok {
			return n
		}
	}
	return "Any?"
}

// ktype renders a metadata type.
func (w *stubWriter) ktype(t *classfile.Type) string {
	if t == nil {
		return "Any?"
	}
	var s string
	switch {
	case t.IsParam && t.ParamName != "":
		s = t.ParamName
	case t.IsParam:
		s = w.typeParamName(t.TypeParam)
	case t.Class == "":
		s = "Any"
	default:
		if fn, ok := w.functionType(t); ok {
			if t.Nullable {
				return "(" + fn + ")?"
			}
			return fn
		}
		s = w.className(t.Class)
		if len(t.Args) > 0 {
			args := make([]string, len(t.Args))
			for i, a := range t.Args {
				args[i] = w.typeArg(a)
			}
			s += "<" + strings.Join(args, ", ") + ">"
		}
	}
	if t.Nullable && !strings.HasSuffix(s, "?") {
		s += "?"
	}
	return s
}

func (w *stubWriter) typeArg(a classfile.TypeArg) string {
	if a.Star {
		return "*"
	}
	s := w.ktype(a.Type)
	switch a.Variance {
	case 0:
		return "in " + s
	case 1:
		return "out " + s
	}
	return s
}

func (w *stubWriter) functionType(t *classfile.Type) (string, bool) {
	name := t.Class
	suspend := t.Suspend
	var n int
	switch {
	case strings.HasPrefix(name, "kotlin/Function"):
		v, err := strconv.Atoi(strings.TrimPrefix(name, "kotlin/Function"))
		if err != nil {
			return "", false
		}
		n = v
	case strings.HasPrefix(name, "kotlin/coroutines/SuspendFunction"):
		v, err := strconv.Atoi(strings.TrimPrefix(name, "kotlin/coroutines/SuspendFunction"))
		if err != nil {
			return "", false
		}
		n, suspend = v, true
	default:
		return "", false
	}
	if len(t.Args) != n+1 {
		return "", false
	}
	args := make([]string, n)
	for i := 0; i < n; i++ {
		args[i] = w.ktype(t.Args[i].Type)
	}
	ret := w.ktype(t.Args[n].Type)
	if suspend && n > 0 && strings.HasPrefix(args[n-1], "Continuation<") {
		args = args[:n-1] // Function(N+1) with a Continuation is how suspend lambdas are encoded
	}
	recv := ""
	if t.ExtFun && len(args) > 0 {
		recv = args[0]
		if strings.Contains(recv, "->") {
			recv = "(" + recv + ")"
		}
		recv += "."
		args = args[1:]
	}
	s := recv + "(" + strings.Join(args, ", ") + ") -> " + ret
	if suspend {
		s = "suspend " + s
	}
	return s, true
}

func (w *stubWriter) typeParams(tps []classfile.TypeParam) string {
	if len(tps) == 0 {
		return ""
	}
	parts := make([]string, len(tps))
	for i, tp := range tps {
		s := ident(tp.Name)
		if tp.Reified {
			s = "reified " + s
		}
		switch tp.Variance {
		case 0:
			s = "in " + s
		case 1:
			s = "out " + s
		}
		if len(tp.Bounds) == 1 {
			if b := w.ktype(tp.Bounds[0]); b != "Any?" {
				s += " : " + b
			}
		}
		parts[i] = s
	}
	return "<" + strings.Join(parts, ", ") + ">"
}

func (w *stubWriter) params(ps []classfile.Param) string {
	parts := make([]string, 0, len(ps))
	for _, p := range ps {
		s := ""
		typ := p.Type
		if p.Vararg != nil {
			s = "vararg "
			typ = p.Vararg
		}
		name := p.Name
		if !validName(name) {
			name = "p" + strconv.Itoa(len(parts))
		}
		s += ident(name) + ": " + w.ktype(typ)
		if p.HasDefault {
			s += " = default"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func visible(f classfile.Flags) bool {
	v := f.Visibility()
	return v == classfile.VisPublic || v == classfile.VisProtected
}

func (w *stubWriter) function(depth int, fn classfile.Function, inInterface bool) {
	if !visible(fn.Flags) || !validName(fn.Name) || fn.Flags.MemberKind() == 1 {
		return
	}
	as := w.methodAnnotations(fn)
	if hiddenAnnotations(as) {
		return
	}
	w.pushTypeParams(fn.TypeParams)
	defer w.pop()
	var mods []string
	if fn.Flags.Visibility() == classfile.VisProtected {
		mods = append(mods, "protected")
	}
	if fn.Flags.Bit(classfile.FunSuspend) {
		mods = append(mods, "suspend")
	}
	if fn.Flags.Bit(classfile.FunInline) {
		mods = append(mods, "inline")
	}
	if fn.Flags.Bit(classfile.FunOperator) {
		mods = append(mods, "operator")
	}
	if fn.Flags.Bit(classfile.FunInfix) {
		mods = append(mods, "infix")
	}
	s := strings.Join(append(mods, "fun"), " ")
	if tp := w.typeParams(fn.TypeParams); tp != "" {
		s += " " + tp
	}
	s += " "
	if fn.Receiver != nil {
		r := w.ktype(fn.Receiver)
		if strings.Contains(r, "->") {
			r = "(" + r + ")"
		}
		s += r + "."
	}
	s += ident(fn.Name) + "(" + w.params(fn.Params) + "): " + w.ktype(fn.Return)
	w.line(depth, w.annotations(as)+s)
}

func (w *stubWriter) property(depth int, p classfile.Property) {
	if !visible(p.Flags) || !validName(p.Name) || p.Flags.MemberKind() == 1 {
		return
	}
	as := w.propertyAnnotationList(p)
	if hiddenAnnotations(as) {
		return
	}
	w.pushTypeParams(p.TypeParams)
	defer w.pop()
	var mods []string
	if p.Flags.Visibility() == classfile.VisProtected {
		mods = append(mods, "protected")
	}
	if p.Flags.Bit(classfile.PropConst) {
		mods = append(mods, "const")
	}
	if p.Flags.Bit(classfile.PropLateinit) {
		mods = append(mods, "lateinit")
	}
	kw := "val"
	if p.Flags.Bit(classfile.PropVar) {
		kw = "var"
	}
	s := strings.Join(append(mods, kw), " ")
	if tp := w.typeParams(p.TypeParams); tp != "" {
		s += " " + tp
	}
	s += " "
	if p.Receiver != nil {
		r := w.ktype(p.Receiver)
		if strings.Contains(r, "->") {
			r = "(" + r + ")"
		}
		s += r + "."
	}
	s += ident(p.Name) + ": " + w.ktype(p.Return)
	w.line(depth, w.annotations(as)+s)
}

func (w *stubWriter) typeAlias(depth int, a classfile.TypeAlias) {
	if !visible(a.Flags) || !validName(a.Name) {
		return
	}
	w.pushTypeParams(a.TypeParams)
	defer w.pop()
	t := a.Expanded
	if a.Underlying != nil {
		t = a.Underlying
	}
	w.line(depth, "typealias "+ident(a.Name)+w.typeParams(a.TypeParams)+" = "+w.ktype(t))
}

func (w *stubWriter) facade(p *classfile.KPackage, methods []classfile.Member) {
	w.methods = methods
	defer func() { w.methods = nil }()
	for _, a := range p.TypeAliases {
		w.typeAlias(0, a)
	}
	for _, pr := range p.Properties {
		w.property(0, pr)
	}
	for _, fn := range p.Functions {
		w.function(0, fn, false)
	}
}

func (w *stubWriter) class(n *node, depth int) {
	if n.kc != nil {
		w.kotlinClass(n, depth)
	} else {
		w.javaClass(n, depth)
	}
}

func (w *stubWriter) kotlinClass(n *node, depth int) {
	kc := n.kc
	savedMethods := w.methods
	w.methods = n.cls.Methods
	defer func() { w.methods = savedMethods }()
	w.pushTypeParams(kc.TypeParams)
	defer w.pop()
	var mods []string
	if kc.Flags.Visibility() == classfile.VisProtected {
		mods = append(mods, "protected")
	}
	kind := kc.Flags.ClassKind()
	switch kc.Flags.Modality() {
	case 1:
		if kind == classfile.CKClass {
			mods = append(mods, "open")
		}
	case 2:
		if kind == classfile.CKClass {
			mods = append(mods, "abstract")
		}
	case 3:
		mods = append(mods, "sealed")
	}
	if kc.Flags.Bit(classfile.ClassInner) {
		mods = append(mods, "inner")
	}
	if kc.Flags.Bit(classfile.ClassData) {
		mods = append(mods, "data")
	}
	if kc.Flags.Bit(classfile.ClassValue) {
		mods = append(mods, "value")
	}
	if kc.Flags.Bit(classfile.ClassFun) {
		mods = append(mods, "fun")
	}
	word := "class"
	switch kind {
	case classfile.CKInterface:
		word = "interface"
	case classfile.CKEnumClass:
		word = "enum class"
	case classfile.CKAnnotation:
		word = "annotation class"
	case classfile.CKObject:
		word = "object"
	case classfile.CKCompanion:
		word = "companion object"
	case classfile.CKEnumEntry:
		return
	}
	head := strings.Join(append(mods, word), " ") + " " + ident(n.simple) + w.typeParams(kc.TypeParams)
	var primary *classfile.Function
	for i := range kc.Constructors {
		c := &kc.Constructors[i]
		if !c.Flags.Bit(4) && visible(c.Flags) { // not secondary
			primary = c
		}
	}
	if primary != nil && kind == classfile.CKClass || primary != nil && kind == classfile.CKAnnotation {
		head += "(" + w.params(primary.Params) + ")"
	}
	var supers []string
	for _, st := range kc.Supertypes {
		if st == nil || st.Class == "kotlin/Any" {
			continue
		}
		s := w.ktype(st)
		if kind == classfile.CKEnumClass && strings.HasPrefix(s, "Enum<") {
			continue
		}
		supers = append(supers, s)
	}
	if len(supers) > 0 {
		head += " : " + strings.Join(supers, ", ")
	}
	w.line(depth, w.annotations(n.cls.Annotations)+head+" {")
	if len(kc.EnumEntries) > 0 {
		names := make([]string, 0, len(kc.EnumEntries))
		for _, e := range kc.EnumEntries {
			if validName(e) {
				names = append(names, ident(e))
			}
		}
		w.line(depth+1, strings.Join(names, ", ")+";")
	}
	for i := range kc.Constructors {
		c := &kc.Constructors[i]
		if c == primary || !visible(c.Flags) {
			continue
		}
		if kind == classfile.CKClass {
			w.line(depth+1, "constructor("+w.params(c.Params)+")")
		}
	}
	for _, p := range kc.Properties {
		w.property(depth+1, p)
	}
	for _, fn := range kc.Functions {
		w.function(depth+1, fn, kind == classfile.CKInterface)
	}
	for _, a := range kc.TypeAliases {
		w.typeAlias(depth+1, a)
	}
	sort.Slice(n.children, func(i, j int) bool { return n.children[i].internal < n.children[j].internal })
	for _, c := range n.children {
		w.class(c, depth+1)
	}
	w.line(depth, "}")
}

// ---------------------------------------------------------------- Java classes

var javaPrims = map[byte]string{'Z': "Boolean", 'B': "Byte", 'C': "Char", 'S': "Short", 'I': "Int", 'J': "Long",
	'F': "Float", 'D': "Double", 'V': "Unit"}

// sigParser parses JVM descriptors and generic signatures.
type sigParser struct {
	s   string
	pos int
	w   *stubWriter
}

func (p *sigParser) peek() byte {
	if p.pos < len(p.s) {
		return p.s[p.pos]
	}
	return 0
}

func (p *sigParser) typ() string {
	c := p.peek()
	p.pos++
	switch c {
	case 'Z', 'B', 'C', 'S', 'I', 'J', 'F', 'D', 'V':
		return javaPrims[c]
	case '[':
		if e := p.peek(); e != 'L' && e != 'T' && e != '[' {
			p.pos++
			if e == 'V' {
				return "Any"
			}
			return javaPrims[e] + "Array"
		}
		return "Array<" + p.typ() + ">"
	case 'T':
		end := strings.IndexByte(p.s[p.pos:], ';')
		if end < 0 {
			p.pos = len(p.s)
			return "Any"
		}
		name := p.s[p.pos : p.pos+end]
		p.pos += end + 1
		return ident(name)
	case 'L':
		var name strings.Builder
		var args []string
		for p.pos < len(p.s) {
			ch := p.s[p.pos]
			if ch == ';' {
				p.pos++
				break
			}
			if ch == '<' {
				p.pos++
				args = nil
				for p.peek() != '>' && p.pos < len(p.s) {
					args = append(args, p.typeArg())
				}
				p.pos++
				continue
			}
			if ch == '.' { // inner class of a generic outer: Outer<T>.Inner
				name.WriteByte('$')
				p.pos++
				continue
			}
			name.WriteByte(ch)
			p.pos++
		}
		return p.w.javaClassRef(name.String(), args)
	case '*':
		return "*"
	}
	return "Any"
}

func (p *sigParser) typeArg() string {
	switch p.peek() {
	case '*':
		p.pos++
		return "*"
	case '+':
		p.pos++
		return "out " + p.typ()
	case '-':
		p.pos++
		return "in " + p.typ()
	}
	return p.typ()
}

// typeParams parses `<T:Ljava/lang/Object;U::Ljava/lang/Comparable<TU;>;>`.
func (p *sigParser) typeParams() string {
	if p.peek() != '<' {
		return ""
	}
	p.pos++
	var out []string
	for p.pos < len(p.s) && p.peek() != '>' {
		end := strings.IndexByte(p.s[p.pos:], ':')
		if end < 0 {
			p.pos = len(p.s)
			break
		}
		name := p.s[p.pos : p.pos+end]
		p.pos += end
		var bounds []string
		for p.peek() == ':' {
			p.pos++
			if p.peek() == ':' {
				continue // empty class bound
			}
			bounds = append(bounds, p.typ())
		}
		s := ident(name)
		if len(bounds) > 0 && bounds[0] != "Any" {
			s += " : " + bounds[0]
		}
		out = append(out, s)
	}
	p.pos++
	if len(out) == 0 {
		return ""
	}
	return "<" + strings.Join(out, ", ") + ">"
}

func (w *stubWriter) javaClassRef(internal string, args []string) string {
	if k, ok := javaToKotlin[internal]; ok {
		s := w.className(k)
		if len(args) > 0 {
			s += "<" + strings.Join(args, ", ") + ">"
		}
		return s
	}
	fq := internal
	if i := strings.LastIndexByte(fq, '/'); i >= 0 {
		fq = fq[:i+1] + strings.ReplaceAll(fq[i+1:], "$", ".")
	} else {
		fq = strings.ReplaceAll(fq, "$", ".")
	}
	s := w.className(fq)
	if len(args) > 0 {
		s += "<" + strings.Join(args, ", ") + ">"
	}
	return s
}

func (w *stubWriter) javaMethod(depth int, m classfile.Member, ctor bool) {
	sig := m.Signature
	if sig == "" {
		sig = m.Desc
	}
	p := &sigParser{s: sig, w: w}
	tps := p.typeParams()
	if p.peek() != '(' {
		p = &sigParser{s: m.Desc, w: w}
		tps = ""
	}
	p.pos++
	var params []string
	for p.pos < len(p.s) && p.peek() != ')' {
		t := p.typ()
		params = append(params, t)
	}
	p.pos++
	ret := p.typ()
	var ps []string
	for i, t := range params {
		if i == len(params)-1 && m.Access&classfile.AccVarargs != 0 && strings.HasPrefix(t, "Array<") {
			ps = append(ps, "vararg p"+strconv.Itoa(i)+": "+strings.TrimSuffix(strings.TrimPrefix(t, "Array<"), ">"))
			continue
		}
		if i == len(params)-1 && m.Access&classfile.AccVarargs != 0 && strings.HasSuffix(t, "Array") {
			ps = append(ps, "vararg p"+strconv.Itoa(i)+": "+strings.TrimSuffix(t, "Array"))
			continue
		}
		ps = append(ps, "p"+strconv.Itoa(i)+": "+t)
	}
	prot := ""
	if m.Access&classfile.AccProtected != 0 {
		prot = "protected "
	}
	an := w.annotations(m.Annotations)
	if ctor {
		w.line(depth, an+prot+"constructor("+strings.Join(ps, ", ")+")")
		return
	}
	s := prot + "fun "
	if tps != "" {
		s += tps + " "
	}
	w.line(depth, an+s+ident(m.Name)+"("+strings.Join(ps, ", ")+"): "+ret)
	// Kotlin synthetic property for Java getters: getFoo() -> foo, isFoo() -> isFoo
	if len(params) == 0 && ret != "Unit" && m.Access&classfile.AccStatic == 0 {
		prop := ""
		switch {
		case strings.HasPrefix(m.Name, "get") && len(m.Name) > 3 && isUpperASCII(m.Name[3]):
			prop = decapitalize(m.Name[3:])
		case strings.HasPrefix(m.Name, "is") && len(m.Name) > 2 && isUpperASCII(m.Name[2]) && ret == "Boolean":
			prop = m.Name
		}
		if prop != "" {
			w.line(depth, an+prot+"val "+ident(prop)+": "+ret)
		}
	}
}

func isUpperASCII(c byte) bool { return c >= 'A' && c <= 'Z' }

// decapitalize follows Kotlin's rule for synthetic properties: URL -> url, URLConnection -> urlConnection.
func decapitalize(s string) string {
	n := 0
	for n < len(s) && isUpperASCII(s[n]) {
		n++
	}
	switch {
	case n == 0:
		return s
	case n == 1 || n == len(s):
		return strings.ToLower(s[:n]) + s[n:]
	default:
		return strings.ToLower(s[:n-1]) + s[n-1:]
	}
}

func (w *stubWriter) javaField(depth int, f classfile.Member) {
	sig := f.Signature
	if sig == "" {
		sig = f.Desc
	}
	p := &sigParser{s: sig, w: w}
	kw := "var"
	if f.Access&classfile.AccFinal != 0 {
		kw = "val"
	}
	prot := ""
	if f.Access&classfile.AccProtected != 0 {
		prot = "protected "
	}
	w.line(depth, w.annotations(f.Annotations)+prot+kw+" "+ident(f.Name)+": "+p.typ())
}

func (w *stubWriter) javaClass(n *node, depth int) {
	c := n.cls
	isInterface := c.Access&classfile.AccInterface != 0
	isAnnotation := c.Access&classfile.AccAnnotation != 0
	isEnum := c.Access&classfile.AccEnum != 0
	access := c.Access
	for _, in := range c.Inners {
		if in.Name == c.Name {
			access = in.Access
		}
	}
	var supers []string
	tps := ""
	if c.Signature != "" {
		p := &sigParser{s: c.Signature, w: w}
		tps = p.typeParams()
		for p.pos < len(p.s) {
			if s := p.typ(); s != "Any" && !strings.HasPrefix(s, "Enum<") {
				supers = append(supers, s)
			}
		}
	} else {
		if c.Super != "" && c.Super != "java/lang/Object" && c.Super != "java/lang/Enum" {
			supers = append(supers, w.javaClassRef(c.Super, nil))
		}
		for _, i := range c.Interfaces {
			supers = append(supers, w.javaClassRef(i, nil))
		}
	}
	word := "open class"
	switch {
	case isAnnotation:
		word = "annotation class"
		supers = nil
	case isInterface:
		word = "interface"
	case isEnum:
		word = "enum class"
	case access&classfile.AccAbstract != 0:
		word = "abstract class"
	case access&classfile.AccFinal != 0:
		word = "class"
	}
	if access&classfile.AccProtected != 0 {
		word = "protected " + word
	}
	if depth > 0 && access&classfile.AccStatic == 0 && !isInterface && !isEnum && !isAnnotation {
		word = "inner " + word
	}
	head := word + " " + ident(n.simple) + tps
	if len(supers) > 0 {
		head += " : " + strings.Join(supers, ", ")
	}
	w.line(depth, w.annotations(c.Annotations)+head+" {")
	var statics []func()
	if isEnum {
		var entries []string
		for _, f := range c.Fields {
			if f.Access&classfile.AccEnum != 0 && validName(f.Name) {
				entries = append(entries, ident(f.Name))
			}
		}
		w.line(depth+1, strings.Join(entries, ", ")+";")
	}
	pub := func(a uint16) bool {
		return a&(classfile.AccPublic|classfile.AccProtected) != 0 && a&(classfile.AccSynthetic|classfile.AccBridge) == 0
	}
	seen := map[string]bool{}
	for _, f := range c.Fields {
		if !pub(f.Access) || !validName(f.Name) || f.Access&classfile.AccEnum != 0 {
			continue
		}
		if f.Access&classfile.AccStatic != 0 {
			f := f
			statics = append(statics, func() { w.javaField(depth+2, f) })
			continue
		}
		w.javaField(depth+1, f)
	}
	for _, m := range c.Methods {
		if !pub(m.Access) || m.Name == "<clinit>" {
			continue
		}
		if m.Name == "<init>" {
			if !isInterface && !isEnum && !isAnnotation {
				w.javaMethod(depth+1, m, true)
			}
			continue
		}
		if !validName(m.Name) {
			continue
		}
		key := m.Name + m.Desc
		if seen[key] {
			continue
		}
		seen[key] = true
		if m.Access&classfile.AccStatic != 0 {
			if isEnum && (m.Name == "values" || m.Name == "valueOf") {
				continue
			}
			m := m
			statics = append(statics, func() { w.javaMethod(depth+2, m, false) })
			continue
		}
		w.javaMethod(depth+1, m, false)
	}
	sort.Slice(n.children, func(i, j int) bool { return n.children[i].internal < n.children[j].internal })
	for _, ch := range n.children {
		w.class(ch, depth+1)
	}
	if len(statics) > 0 {
		// Java statics are reached as `Type.member`, like companion members
		w.line(depth+1, "companion object {")
		for _, s := range statics {
			s()
		}
		w.line(depth+1, "}")
	}
	w.line(depth, "}")
}

// pkgFileName returns a file name for a package's stub.
func pkgFileName(pkg string) string {
	if pkg == "" {
		return "_root_.kt"
	}
	return path.Clean(pkg) + ".kt"
}
