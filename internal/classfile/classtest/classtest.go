// Package classtest builds small class files for tests.
package classtest

import (
	"encoding/binary"
	"strings"
)

// Class describes a class file.
type Class struct {
	Name    string // "com/x/Foo"
	Source  string // SourceFile
	Super   string // "" = java/lang/Object
	Methods []string
	Consts  map[string]int32 // static final fields; a name with a leading '-' is private
	Code    string           // the body of all methods
	Line    int              // debug information
	Inner   []string         // nested classes a body mentions
	Note    string           // value of an annotation that matters
	Offset  string           // value of one that does not
}

type pool struct {
	b []byte
	n int
	m map[string]int
}

func (p *pool) add(key string, b []byte) int {
	if i, ok := p.m[key]; ok {
		return i
	}
	p.n++
	p.m[key] = p.n
	p.b = append(p.b, b...)
	return p.n
}

func u2(i int) []byte { return binary.BigEndian.AppendUint16(nil, uint16(i)) }
func u4(i int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(i)) }

func cat(l ...[]byte) (out []byte) {
	for _, b := range l {
		out = append(out, b...)
	}
	return
}

func (p *pool) utf(s string) int { return p.add("u"+s, cat([]byte{1}, u2(len(s)), []byte(s))) }
func (p *pool) class(s string) int {
	i := p.utf(s)
	return p.add("c"+s, cat([]byte{7}, u2(i)))
}
func (p *pool) attr(name string, body []byte) []byte {
	return cat(u2(p.utf(name)), u4(len(body)), body)
}
func (p *pool) note(typ, val string) []byte {
	return cat(u2(p.utf(typ)), u2(1), u2(p.utf("value")), []byte{'s'}, u2(p.utf(val)))
}

// Build makes the class file.
func Build(c Class) []byte {
	p := &pool{m: map[string]int{}}
	if c.Super == "" {
		c.Super = "java/lang/Object"
	}
	// different indexes for different bodies, as in real life
	p.utf("body " + c.Code)
	this, super := p.class(c.Name), p.class(c.Super)
	var fields, methods [][]byte
	for _, n := range []string{"A", "B", "C"} { // fixed order
		for _, private := range []bool{false, true} {
			flags, key := 0x19, n
			if private {
				flags, key = 0x1a, "-"+n
			}
			if v, ok := c.Consts[key]; ok {
				i := p.add("i"+key, cat([]byte{3}, u4(int(v))))
				fields = append(fields, cat(u2(flags), u2(p.utf(n)), u2(p.utf("I")), u2(1), p.attr("ConstantValue", u2(i))))
			}
		}
	}
	for _, m := range append([]string{"<init>"}, c.Methods...) {
		body := cat(u2(1), u2(1), u4(len(c.Code)), []byte(c.Code), u2(0), u2(1), p.attr("LineNumberTable", cat(u2(1), u2(0), u2(c.Line))))
		methods = append(methods, cat(u2(1), u2(p.utf(m)), u2(p.utf("()V")), u2(1), p.attr("Code", body)))
	}
	attrs := [][]byte{p.attr("SourceFile", u2(p.utf(c.Source)))}
	var inner []byte
	for _, i := range c.Inner {
		outer, simple, _ := strings.Cut(i, "$")
		inner = cat(inner, u2(p.class(i)), u2(p.class(outer)), u2(p.utf(simple)), u2(1))
	}
	if inner != nil {
		attrs = append(attrs, p.attr("InnerClasses", cat(u2(len(c.Inner)), inner)))
	}
	attrs = append(attrs, p.attr("RuntimeInvisibleAnnotations", cat(u2(2),
		p.note("Landroidx/compose/runtime/internal/FunctionKeyMeta;", c.Offset), p.note("Lcom/x/Note;", c.Note))))
	out := cat(u4(0xCAFEBABE), u2(0), u2(61), u2(p.n+1), p.b, u2(0x21), u2(this), u2(super), u2(0))
	out = cat(out, u2(len(fields)), cat(fields...), u2(len(methods)), cat(methods...))
	return cat(out, u2(len(attrs)), cat(attrs...))
}
