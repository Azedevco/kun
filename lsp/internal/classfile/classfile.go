// Package classfile reads JVM class files: their public API and, for classes compiled by Kotlin,
// the @kotlin.Metadata annotation (decoded by metadata.go).
package classfile

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

// Access flags.
const (
	AccPublic     = 0x0001
	AccPrivate    = 0x0002
	AccProtected  = 0x0004
	AccStatic     = 0x0008
	AccFinal      = 0x0010
	AccInterface  = 0x0200
	AccAbstract   = 0x0400
	AccSynthetic  = 0x1000
	AccAnnotation = 0x2000
	AccEnum       = 0x4000
	AccBridge     = 0x0040
	AccVarargs    = 0x0080
)

// Member is a field or method.
type Member struct {
	Access     uint16
	Name       string
	Desc       string
	Signature  string
	Deprecated bool
	// Annotations holds the runtime-visible and runtime-invisible (binary retention, which is where
	// Kotlin puts opt-in markers) annotations.
	Annotations []Annotation
}

// Annotation is a JVM annotation. Type is an internal name (a/b/C$D); Args holds the flattened
// element values by name: enum constant names, strings, and class descriptors.
type Annotation struct {
	Type string
	Args map[string][]string
}

// Arg returns the first value of an element, or "".
func (a Annotation) Arg(name string) string {
	if v := a.Args[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Inner describes an InnerClasses entry.
type Inner struct {
	Name, Outer, Simple string
	Access              uint16
}

// Metadata is the raw @kotlin.Metadata annotation.
type Metadata struct {
	Kind int
	MV   []int
	D1   []string
	D2   []string
	XS   string
	PN   string
	XI   int
}

// Class is a parsed class file.
type Class struct {
	Access     uint16
	Name       string // internal name: a/b/C$D
	Super      string
	Interfaces []string
	Fields     []Member
	Methods    []Member
	Inners     []Inner
	Signature  string
	Deprecated bool
	Kotlin     *Metadata
	// Annotations: see Member.Annotations.
	Annotations []Annotation
}

type reader struct {
	b   []byte
	pos int
	err error
}

var errShort = errors.New("classfile: truncated")

func (r *reader) u1() int {
	if r.pos+1 > len(r.b) {
		r.err = errShort
		return 0
	}
	v := r.b[r.pos]
	r.pos++
	return int(v)
}

func (r *reader) u2() int {
	if r.pos+2 > len(r.b) {
		r.err = errShort
		return 0
	}
	v := binary.BigEndian.Uint16(r.b[r.pos:])
	r.pos += 2
	return int(v)
}

func (r *reader) u4() uint32 {
	if r.pos+4 > len(r.b) {
		r.err = errShort
		return 0
	}
	v := binary.BigEndian.Uint32(r.b[r.pos:])
	r.pos += 4
	return v
}

func (r *reader) bytes(n int) []byte {
	if n < 0 || r.pos+n > len(r.b) {
		r.err = errShort
		return nil
	}
	v := r.b[r.pos : r.pos+n]
	r.pos += n
	return v
}

type cpEntry struct {
	tag  int
	s    string // Utf8
	i    int32  // Integer
	idx  int    // Class/String name index
	raw  []byte // Utf8 raw (modified UTF-8)
	utf8 bool
}

// Parse parses a class file. When apiOnly is set, Code and other bulky attributes are skipped
// (they always are; the flag is reserved).
func Parse(data []byte) (*Class, error) {
	r := &reader{b: data}
	if r.u4() != 0xCAFEBABE {
		return nil, errors.New("classfile: bad magic")
	}
	r.u2()
	r.u2()
	n := r.u2()
	cp := make([]cpEntry, n)
	for i := 1; i < n; i++ {
		tag := r.u1()
		cp[i].tag = tag
		switch tag {
		case 1: // Utf8
			l := r.u2()
			cp[i].raw = r.bytes(l)
			cp[i].utf8 = true
		case 3: // Integer
			cp[i].i = int32(r.u4())
		case 4: // Float
			r.u4()
		case 5, 6: // Long, Double take two slots
			r.u4()
			r.u4()
			i++
		case 7, 8, 16, 19, 20: // Class, String, MethodType, Module, Package
			cp[i].idx = r.u2()
		case 9, 10, 11, 12, 17, 18: // refs, NameAndType, Dynamic, InvokeDynamic
			r.u2()
			r.u2()
		case 15: // MethodHandle
			r.u1()
			r.u2()
		default:
			return nil, errors.New("classfile: bad constant pool tag")
		}
		if r.err != nil {
			return nil, r.err
		}
	}
	str := func(i int) string {
		if i <= 0 || i >= len(cp) || !cp[i].utf8 {
			return ""
		}
		if cp[i].s == "" && len(cp[i].raw) > 0 {
			cp[i].s = string(decodeModifiedUTF8(cp[i].raw))
		}
		return cp[i].s
	}
	className := func(i int) string {
		if i <= 0 || i >= len(cp) || cp[i].tag != 7 {
			return ""
		}
		return str(cp[i].idx)
	}
	c := &Class{}
	c.Access = uint16(r.u2())
	c.Name = className(r.u2())
	c.Super = className(r.u2())
	for k, ni := 0, r.u2(); k < ni && r.err == nil; k++ {
		c.Interfaces = append(c.Interfaces, className(r.u2()))
	}
	readMembers := func() []Member {
		cnt := r.u2()
		out := make([]Member, 0, cnt)
		for k := 0; k < cnt && r.err == nil; k++ {
			m := Member{Access: uint16(r.u2()), Name: str(r.u2()), Desc: str(r.u2())}
			for a, na := 0, r.u2(); a < na && r.err == nil; a++ {
				name := str(r.u2())
				l := int(r.u4())
				body := r.bytes(l)
				switch name {
				case "Signature":
					if len(body) >= 2 {
						m.Signature = str(int(binary.BigEndian.Uint16(body)))
					}
				case "Deprecated":
					m.Deprecated = true
				case "RuntimeVisibleAnnotations", "RuntimeInvisibleAnnotations":
					m.Annotations = append(m.Annotations, readAnnotations(&reader{b: body}, cp, str, nil)...)
				}
			}
			out = append(out, m)
		}
		return out
	}
	c.Fields = readMembers()
	c.Methods = readMembers()
	for a, na := 0, r.u2(); a < na && r.err == nil; a++ {
		name := str(r.u2())
		l := int(r.u4())
		body := r.bytes(l)
		switch name {
		case "Signature":
			if len(body) >= 2 {
				c.Signature = str(int(binary.BigEndian.Uint16(body)))
			}
		case "Deprecated":
			c.Deprecated = true
		case "InnerClasses":
			br := &reader{b: body}
			for k, nk := 0, br.u2(); k < nk && br.err == nil; k++ {
				in := Inner{Name: className(br.u2()), Outer: className(br.u2())}
				in.Simple = str(br.u2())
				in.Access = uint16(br.u2())
				c.Inners = append(c.Inners, in)
			}
		case "RuntimeVisibleAnnotations":
			c.Annotations = append(c.Annotations, readAnnotations(&reader{b: body}, cp, str, func(br *reader) { c.Kotlin = readMetadata(br, cp, str) })...)
		case "RuntimeInvisibleAnnotations":
			c.Annotations = append(c.Annotations, readAnnotations(&reader{b: body}, cp, str, nil)...)
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return c, nil
}

// readAnnotations reads an annotations attribute. metadata, if set, consumes the body of a
// @kotlin.Metadata annotation (which is not returned).
func readAnnotations(br *reader, cp []cpEntry, str func(int) string, metadata func(*reader)) []Annotation {
	var out []Annotation
	for k, nk := 0, br.u2(); k < nk && br.err == nil; k++ {
		typ := str(br.u2())
		if typ == "Lkotlin/Metadata;" && metadata != nil {
			metadata(br)
			continue
		}
		a := Annotation{Type: strings.TrimSuffix(strings.TrimPrefix(typ, "L"), ";")}
		for e, ne := 0, br.u2(); e < ne && br.err == nil; e++ {
			name := str(br.u2())
			vals := readElementValue(br, str, nil)
			if len(vals) > 0 {
				if a.Args == nil {
					a.Args = map[string][]string{}
				}
				a.Args[name] = vals
			}
		}
		out = append(out, a)
	}
	return out
}

// readElementValue flattens an element value into strings (enum constant names, string values,
// class descriptors); numeric and nested annotation values yield nothing.
func readElementValue(r *reader, str func(int) string, out []string) []string {
	switch tag := r.u1(); tag {
	case 'B', 'C', 'D', 'F', 'I', 'J', 'S', 'Z':
		r.u2()
	case 's', 'c':
		out = append(out, str(r.u2()))
	case 'e':
		r.u2()
		out = append(out, str(r.u2()))
	case '@':
		r.u2()
		skipAnnotationBody(r)
	case '[':
		for k, n := 0, r.u2(); k < n && r.err == nil; k++ {
			out = readElementValue(r, str, out)
		}
	default:
		r.err = errShort
	}
	return out
}

func skipAnnotationBody(r *reader) {
	for k, n := 0, r.u2(); k < n && r.err == nil; k++ {
		r.u2()
		skipElementValue(r)
	}
}

func skipElementValue(r *reader) {
	switch r.u1() {
	case 'B', 'C', 'D', 'F', 'I', 'J', 'S', 'Z', 's', 'c':
		r.u2()
	case 'e':
		r.u2()
		r.u2()
	case '@':
		r.u2()
		skipAnnotationBody(r)
	case '[':
		for k, n := 0, r.u2(); k < n && r.err == nil; k++ {
			skipElementValue(r)
		}
	default:
		r.err = errShort
	}
}

func readMetadata(r *reader, cp []cpEntry, str func(int) string) *Metadata {
	m := &Metadata{}
	for k, n := 0, r.u2(); k < n && r.err == nil; k++ {
		name := str(r.u2())
		switch name {
		case "k", "xi":
			tag := r.u1()
			idx := r.u2()
			if tag == 'I' && idx < len(cp) {
				if name == "k" {
					m.Kind = int(cp[idx].i)
				} else {
					m.XI = int(cp[idx].i)
				}
			}
		case "xs", "pn":
			tag := r.u1()
			idx := r.u2()
			if tag == 's' {
				if name == "xs" {
					m.XS = str(idx)
				} else {
					m.PN = str(idx)
				}
			}
		case "d1", "d2", "mv", "bv":
			if r.u1() != '[' {
				r.err = errShort
				return m
			}
			cnt := r.u2()
			for e := 0; e < cnt && r.err == nil; e++ {
				tag := r.u1()
				idx := r.u2()
				switch {
				case tag == 's' && name == "d1":
					// d1 is binary data in strings: keep the raw UTF-16 code units
					m.D1 = append(m.D1, string(rawUnits(cp, idx)))
				case tag == 's' && name == "d2":
					m.D2 = append(m.D2, str(idx))
				case tag == 'I' && name == "mv" && idx < len(cp):
					m.MV = append(m.MV, int(cp[idx].i))
				}
			}
		default:
			skipElementValue(r)
		}
	}
	return m
}

// rawUnits returns the UTF-16 code units of a constant as runes (each < 0x10000), so that
// binary data stored in strings round-trips exactly.
func rawUnits(cp []cpEntry, idx int) []rune {
	if idx <= 0 || idx >= len(cp) || !cp[idx].utf8 {
		return nil
	}
	return decodeModifiedUTF8Units(cp[idx].raw)
}

// decodeModifiedUTF8Units decodes JVM modified UTF-8 into UTF-16 code units.
func decodeModifiedUTF8Units(b []byte) []rune {
	out := make([]rune, 0, len(b))
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c < 0x80:
			out = append(out, rune(c))
			i++
		case c&0xE0 == 0xC0 && i+1 < len(b):
			out = append(out, rune(c&0x1F)<<6|rune(b[i+1]&0x3F))
			i += 2
		case c&0xF0 == 0xE0 && i+2 < len(b):
			out = append(out, rune(c&0x0F)<<12|rune(b[i+1]&0x3F)<<6|rune(b[i+2]&0x3F))
			i += 3
		default:
			out = append(out, rune(c))
			i++
		}
	}
	return out
}

func decodeModifiedUTF8(b []byte) []rune {
	units := decodeModifiedUTF8Units(b)
	u16 := make([]uint16, len(units))
	for i, u := range units {
		u16[i] = uint16(u)
	}
	return utf16.Decode(u16)
}
