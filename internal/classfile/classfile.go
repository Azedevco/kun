// Package classfile reads what other classes can see of a .class file: everything except
// the method bodies and debug information.
package classfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Class is the shape of one class.
type Class struct {
	Name       string // "com/x/Foo"
	SourceFile string // "Foo.kt"
	// Uses are the names of the classes that its code and declarations mention.
	Uses      []string
	Interface bool

	// What the Compose compiler wrote down or looked up about the stability of classes.
	Inferred   bool     // the class has a StabilityInferred annotation
	Stability  int      // its bits: one per type parameter that matters, above them "stable"
	TypeParams int      // the number of type parameters
	StableRefs []string // classes whose `$stable` the code reads
	Composable []string // classes in the signatures of composable functions, declared or called

	header  string            // access flags, superclass, interfaces
	members map[string]string // "method name desc" / "field name desc" → access flags
	abi     []string          // everything that can matter to the compiler of another file
}

// Annotations that describe the code inside a class (line numbers, source offsets): they
// change with every edit and mean nothing to other classes.
var bodyAnnotations = map[string]bool{
	"Landroidx/compose/runtime/internal/FunctionKeyMeta;":           true,
	"Landroidx/compose/runtime/internal/FunctionKeyMeta$Container;": true,
	"Landroidx/compose/runtime/internal/FunctionKeyMetaClass;":      true,
	"Lkotlin/jvm/internal/SourceDebugExtension;":                    true,
	"Lkotlin/coroutines/jvm/internal/DebugMetadata;":                true,
}

// Attributes that say nothing about the declarations.
var bodyAttributes = map[string]bool{
	"Code": true, "SourceDebugExtension": true, "BootstrapMethods": true, "LineNumberTable": true,
}

const accPrivate = 0x0002

type reader struct {
	b   []byte
	off int
	cp  []any // index → string (Utf8), ref, number text
	err error
}

// ref is a constant that names other constants.
type ref struct {
	tag  byte
	a, b int
}

var errShort = errors.New("truncated class file")

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || r.off+n > len(r.b) {
		r.err = errShort
		return make([]byte, max(0, min(n, 8)))
	}
	r.off += n
	return r.b[r.off-n : r.off]
}

func (r *reader) u1() int { return int(r.take(1)[0]) }
func (r *reader) u2() int { return int(binary.BigEndian.Uint16(r.take(2))) }
func (r *reader) u4() int { return int(binary.BigEndian.Uint32(r.take(4))) }

// text renders a constant; indexes differ between compilations, the text does not.
func (r *reader) text(i int) string {
	if i == 0 {
		return ""
	}
	if i < 0 || i >= len(r.cp) {
		r.err = errors.New("bad constant pool index")
		return ""
	}
	switch c := r.cp[i].(type) {
	case string:
		return c
	case ref:
		if c.tag == 12 { // NameAndType
			return r.utf(c.a) + " " + r.utf(c.b)
		}
		return r.utf(c.a)
	}
	return ""
}

func (r *reader) utf(i int) string {
	if i > 0 && i < len(r.cp) {
		if s, ok := r.cp[i].(string); ok {
			return s
		}
	}
	return ""
}

// Parse reads a class file.
func Parse(b []byte) (*Class, error) {
	r := &reader{b: b}
	if r.u4() != 0xCAFEBABE {
		return nil, errors.New("not a class file")
	}
	r.take(4)
	n := r.u2()
	r.cp = make([]any, max(n, 1))
	for i := 1; i < n && r.err == nil; i++ {
		switch tag := r.u1(); tag {
		case 1:
			r.cp[i] = string(r.take(r.u2()))
		case 3:
			r.cp[i] = fmt.Sprintf("int %d", int32(r.u4()))
		case 4:
			r.cp[i] = fmt.Sprintf("float %08x", r.u4())
		case 5:
			hi, lo := r.u4(), r.u4()
			r.cp[i] = fmt.Sprintf("long %08x%08x", hi, lo)
			i++
		case 6:
			hi, lo := r.u4(), r.u4()
			r.cp[i] = fmt.Sprintf("double %x", math.Float64frombits(uint64(hi)<<32|uint64(lo)))
			i++
		case 7, 8, 16, 19, 20:
			r.cp[i] = ref{byte(tag), r.u2(), 0}
		case 9, 10, 11, 12, 17, 18:
			a := r.u2()
			r.cp[i] = ref{byte(tag), a, r.u2()}
		case 15:
			r.u1()
			r.cp[i] = ref{byte(tag), r.u2(), 0}
		default:
			return nil, fmt.Errorf("unknown constant %d", tag)
		}
	}
	c := &Class{members: map[string]string{}}
	for i := range r.cp {
		if x, ok := r.cp[i].(ref); ok && x.tag == 7 {
			c.Uses = append(c.Uses, r.utf(x.a))
		}
	}
	c.compose(r)
	access := r.u2()
	c.Interface = access&0x0200 != 0
	c.Name = r.text(r.u2())
	super := r.text(r.u2())
	var ifaces []string
	for range r.u2() {
		ifaces = append(ifaces, r.text(r.u2()))
	}
	c.header = fmt.Sprintf("%x extends %s implements %s", access, super, strings.Join(ifaces, ","))
	c.abi = append(c.abi, c.header)
	for _, kind := range []string{"field", "method"} {
		for range r.u2() {
			if r.err != nil {
				return nil, r.err
			}
			flags := r.u2()
			key := kind + " " + r.text(r.u2())
			key += " " + r.text(r.u2())
			c.members[key] = fmt.Sprintf("%x", flags)
			c.attributes(r, key, flags&accPrivate != 0)
			c.abi = append(c.abi, fmt.Sprintf("%s %x", key, flags))
		}
	}
	c.attributes(r, "class", false)
	if r.err != nil {
		return nil, r.err
	}
	// neither the order of members nor of attributes means anything
	sort.Strings(c.abi)
	return c, nil
}

// compose fills StableRefs and Composable from the constants.
func (c *Class) compose(r *reader) {
	refs, sigs := map[string]bool{}, map[string]bool{}
	for _, x := range r.cp {
		switch x := x.(type) {
		case ref:
			if x.tag == 9 && r.text(x.b) == "$stable I" {
				refs[r.text(x.a)] = true
			}
		case string:
			if !strings.HasPrefix(x, "(") || !strings.Contains(x, "Landroidx/compose/runtime/Composer;") {
				continue
			}
			for _, t := range strings.Split(x, ";") {
				if i := strings.IndexByte(t, 'L'); i >= 0 { // `(I[Lcom/x/Foo`: what precedes are primitives
					sigs[t[i+1:]] = true
				}
			}
		}
	}
	c.StableRefs, c.Composable = slices.Sorted(maps.Keys(refs)), slices.Sorted(maps.Keys(sigs))
}

// typeParams counts the type parameters that a class signature declares:
// `<T:Ljava/lang/Object;K::Lcom/x/I<TT;>;>Ljava/lang/Object;` has two.
func typeParams(sig string) int {
	if !strings.HasPrefix(sig, "<") {
		return 0
	}
	n, depth, name := 0, 0, true // name: a type parameter's name can start here
	for i := 1; i < len(sig); i++ {
		switch sig[i] {
		case '<':
			depth++
		case '>':
			if depth == 0 {
				return n
			}
			depth--
		case ':':
			if depth == 0 && name {
				n++
				name = false
			}
		case ';':
			if depth == 0 {
				// another bound of the same parameter starts with a colon
				name = i+1 < len(sig) && sig[i+1] != ':'
			}
		}
	}
	return n
}

func (c *Class) attributes(r *reader, owner string, private bool) {
	for range r.u2() {
		if r.err != nil {
			return
		}
		name := r.text(r.u2())
		size := r.u4()
		end := r.off + size
		if end > len(r.b) {
			r.err = errShort
			return
		}
		add := func(s string) { c.abi = append(c.abi, owner+" "+name+" "+s) }
		switch name {
		case "SourceFile":
			c.SourceFile = r.text(r.u2())
		case "ConstantValue":
			// other files have copies of a `const val`, but not of a private one
			if v := r.text(r.u2()); !private {
				add(v)
			}
		case "Signature", "NestHost":
			v := r.text(r.u2())
			if name == "Signature" && owner == "class" {
				c.TypeParams = typeParams(v)
			}
			add(v)
		case "Exceptions", "PermittedSubclasses", "NestMembers":
			var l []string
			for range r.u2() {
				l = append(l, r.text(r.u2()))
			}
			sort.Strings(l)
			add(strings.Join(l, ","))
		case "InnerClasses":
			// also lists nested classes of others that a method body mentions
			for range r.u2() {
				inner, outer, simple, flags := r.text(r.u2()), r.text(r.u2()), r.text(r.u2()), r.u2()
				if inner == c.Name || outer == c.Name {
					add(fmt.Sprintf("%s %s %s %x", inner, outer, simple, flags))
				}
			}
		case "EnclosingMethod":
			add(r.text(r.u2()) + " " + r.text(r.u2()))
		case "MethodParameters":
			for i := range r.u1() {
				add(fmt.Sprintf("%d %s %x", i, r.text(r.u2()), r.u2()))
			}
		case "RuntimeVisibleAnnotations", "RuntimeInvisibleAnnotations":
			for range r.u2() {
				t, s := r.annotation(0)
				if !bodyAnnotations[t] {
					add(s)
				}
				if t == "Landroidx/compose/runtime/internal/StabilityInferred;" && owner == "class" {
					_, v, _ := strings.Cut(s, "parameters=Iint ")
					v, _, _ = strings.Cut(v, ";")
					if n, err := strconv.Atoi(v); err == nil {
						c.Inferred, c.Stability = true, n
					}
				}
			}
		case "RuntimeVisibleParameterAnnotations", "RuntimeInvisibleParameterAnnotations":
			for i := range r.u1() {
				for range r.u2() {
					_, s := r.annotation(0)
					add(fmt.Sprintf("%d %s", i, s))
				}
			}
		case "AnnotationDefault":
			add(r.element(0))
		default:
			if !bodyAttributes[name] {
				// type annotations and whatever is new: a difference that is none only
				// costs time
				add(fmt.Sprintf("%x", r.take(size)))
			}
		}
		if r.off > end {
			r.err = errShort
		}
		r.off = end
	}
}

func (r *reader) annotation(depth int) (typ, all string) {
	typ = r.text(r.u2())
	var s strings.Builder
	s.WriteString("@" + typ + "(")
	for range r.u2() {
		if r.err != nil {
			break
		}
		name := r.text(r.u2())
		fmt.Fprintf(&s, "%s=%s;", name, r.element(depth+1))
	}
	s.WriteString(")")
	return typ, s.String()
}

func (r *reader) element(depth int) string {
	if depth > 50 {
		r.err = errors.New("annotations nested too deeply")
	}
	if r.err != nil {
		return ""
	}
	switch tag := r.u1(); tag {
	case 'e':
		return r.text(r.u2()) + "." + r.text(r.u2())
	case '@':
		_, s := r.annotation(depth + 1)
		return s
	case '[':
		var l []string
		for range r.u2() {
			if r.err != nil {
				break
			}
			l = append(l, fmt.Sprintf("%q", r.element(depth+1)))
		}
		return "[" + strings.Join(l, ",") + "]"
	default:
		return string(rune(tag)) + r.text(r.u2())
	}
}

// Structural names a difference that ART cannot apply to a loaded class (its hierarchy, a
// method or a field, their flags), "" if there is none.
func Structural(old, new *Class) string {
	if old.header != new.header {
		return "class declaration changed: " + short(new.Name)
	}
	diff := func(a, b map[string]string, what string) string {
		var l []string
		for k := range a {
			if _, ok := b[k]; !ok {
				l = append(l, k)
			}
		}
		if len(l) == 0 {
			return ""
		}
		sort.Strings(l)
		w := strings.Fields(l[0])
		return fmt.Sprintf("%s %s: %s.%s", w[0], what, short(new.Name), w[1])
	}
	if s := diff(new.members, old.members, "added"); s != "" {
		return s
	}
	if s := diff(old.members, new.members, "removed"); s != "" {
		return s
	}
	for k, f := range new.members {
		if old.members[k] != f {
			return "modifiers changed: " + short(new.Name) + "." + strings.Fields(k)[1]
		}
	}
	return ""
}

// SameABI reports whether nothing changed that code in other files was compiled against.
// Inline functions are not covered: their callers contain copies of the body.
func SameABI(old, new *Class) bool {
	if old.Name != new.Name || len(old.abi) != len(new.abi) {
		return false
	}
	for i := range old.abi {
		if old.abi[i] != new.abi[i] {
			return false
		}
	}
	return true
}

func short(name string) string { return name[strings.LastIndexByte(name, '/')+1:] }
