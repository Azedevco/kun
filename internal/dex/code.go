package dex

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
)

// Class is a class definition with what its code does, as far as calls go.
type Class struct {
	Sig, Super string // descriptors
	Interfaces []string
	Methods    []Method
}

// Method is a method that a class defines.
type Method struct {
	Name, Desc string
	// Sum is of the instructions with the names they refer to instead of index numbers, so
	// that it can be compared across files. Line numbers are not in it. Zero: no code.
	Sum   [32]byte
	Calls []Call
	Makes []string // types of the objects that it makes or takes from static fields
}

// Call is one call instruction.
type Call struct {
	Owner, Name, Desc string
	Exact             bool     // static, constructor, private or super: no other method can be meant
	Args              []string // types of those arguments that are in Makes
}

// Key names a method: "Lcom/x/Foo;->bar(I)V".
func Key(owner, name, desc string) string { return owner + "->" + name + desc }

// reader panics with errShort outside of the file; Code turns that into an error.
type reader struct {
	b                                       []byte
	strings, types, protos, fields, methods uint32
	names                                   map[uint32]string
}

func (r *reader) u16(off uint32) uint32 {
	if uint64(off)+2 > uint64(len(r.b)) {
		panic(errShort)
	}
	return uint32(binary.LittleEndian.Uint16(r.b[off:]))
}

func (r *reader) u32(off uint32) uint32 {
	if uint64(off)+4 > uint64(len(r.b)) {
		panic(errShort)
	}
	return binary.LittleEndian.Uint32(r.b[off:])
}

func (r *reader) uleb(off *uint32) uint32 {
	if uint64(*off) >= uint64(len(r.b)) {
		panic(errShort)
	}
	v, n := binary.Uvarint(r.b[*off:])
	if n <= 0 {
		panic(errShort)
	}
	*off += uint32(n)
	return uint32(v)
}

func (r *reader) sleb(off *uint32) int32 {
	var v int32
	for shift := 0; ; shift += 7 {
		if uint64(*off) >= uint64(len(r.b)) || shift > 28 {
			panic(errShort)
		}
		b := r.b[*off]
		*off++
		v |= int32(b&0x7f) << shift
		if b < 0x80 {
			if b&0x40 != 0 && shift < 25 {
				v |= -1 << (shift + 7)
			}
			return v
		}
	}
}

func (r *reader) str(i uint32) string {
	if s, ok := r.names[i]; ok {
		return s
	}
	s, err := str8(r.b, r.u32(r.strings+i*4))
	if err != nil {
		panic(err)
	}
	r.names[i] = s
	return s
}

func (r *reader) typ(i uint32) string { return r.str(r.u32(r.types + i*4)) }

func (r *reader) list(off uint32) (out []string) {
	if off == 0 {
		return nil
	}
	for i, n := uint32(0), r.u32(off); i < n; i++ {
		out = append(out, r.typ(r.u16(off+4+i*2)))
	}
	return out
}

func (r *reader) proto(i uint32) string {
	p := r.protos + i*12
	return "(" + strings.Join(r.list(r.u32(p+8)), "") + ")" + r.typ(r.u32(p+4))
}

func (r *reader) method(i uint32) (owner, name, desc string) {
	m := r.methods + i*8
	return r.typ(r.u16(m)), r.str(r.u32(m + 4)), r.proto(r.u16(m + 2))
}

func (r *reader) field(i uint32) (owner, name, typ string) {
	f := r.fields + i*8
	return r.typ(r.u16(f)), r.str(r.u32(f + 4)), r.typ(r.u16(f + 2))
}

// Code reads the classes of a dex file with their methods.
func Code(b []byte) (out []Class, err error) {
	if len(b) < 0x70 || string(b[:4]) != "dex\n" {
		return nil, errors.New("not a dex file")
	}
	defer func() {
		if x := recover(); x != nil {
			e, ok := x.(error)
			if !ok {
				panic(x)
			}
			out, err = nil, fmt.Errorf("dex code: %w", e)
		}
	}()
	r := &reader{b: b, names: map[uint32]string{}}
	r.strings, r.types, r.protos = r.u32(0x3c), r.u32(0x44), r.u32(0x4c)
	r.fields, r.methods = r.u32(0x54), r.u32(0x5c)
	const none = 0xffffffff
	for i, n := uint32(0), r.u32(0x60); i < n; i++ {
		def := r.u32(0x64) + i*32
		c := Class{Sig: r.typ(r.u32(def)), Interfaces: r.list(r.u32(def + 12))}
		if s := r.u32(def + 8); s != none {
			c.Super = r.typ(s)
		}
		if off := r.u32(def + 24); off != 0 {
			fields := r.uleb(&off)
			fields += r.uleb(&off)
			direct, virtual := r.uleb(&off), r.uleb(&off)
			for ; fields > 0; fields-- {
				r.uleb(&off)
				r.uleb(&off)
			}
			for _, count := range []uint32{direct, virtual} {
				index := uint32(0)
				for ; count > 0; count-- {
					index += r.uleb(&off)
					r.uleb(&off)
					code := r.uleb(&off)
					m := Method{}
					_, m.Name, m.Desc = r.method(index)
					if code != 0 {
						r.code(code, &m)
					}
					c.Methods = append(c.Methods, m)
				}
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// units is the length of each instruction, in units of 16 bits.
var units = func() (n [256]uint8) {
	set := func(from, to int, v uint8) {
		for i := from; i <= to; i++ {
			n[i] = v
		}
	}
	set(0x00, 0xff, 1)
	for _, i := range []int{0x02, 0x05, 0x08, 0x13, 0x15, 0x16, 0x19, 0x1a, 0x1c, 0x1f, 0x20, 0x22, 0x23, 0x29, 0xfe, 0xff} {
		n[i] = 2
	}
	for _, i := range []int{0x03, 0x06, 0x09, 0x14, 0x17, 0x1b, 0x24, 0x25, 0x26, 0x2a, 0x2b, 0x2c, 0xfc, 0xfd} {
		n[i] = 3
	}
	n[0x18] = 5
	set(0x2d, 0x3d, 2)
	set(0x44, 0x6d, 2)
	set(0x6e, 0x72, 3)
	set(0x74, 0x78, 3)
	set(0x90, 0xaf, 2)
	set(0xd0, 0xe2, 2)
	set(0xfa, 0xfb, 4)
	return
}()

// result is the register that an instruction writes, -1 if it writes none.
func result(op, u0, u1 uint32) int {
	switch {
	case op == 0x03 || op == 0x06 || op == 0x09:
		return int(u1)
	case op == 0x02 || op == 0x05 || op == 0x08, op >= 0x0a && op <= 0x0d, op >= 0x13 && op <= 0x1c, op == 0x22,
		op >= 0x2d && op <= 0x31, op >= 0x44 && op <= 0x4a, op >= 0x60 && op <= 0x66, op >= 0x90 && op <= 0xaf,
		op >= 0xd8 && op <= 0xe2, op >= 0xfe:
		return int(u0 >> 8)
	case op == 0x01 || op == 0x04 || op == 0x07 || op == 0x12 || op == 0x20 || op == 0x21 || op == 0x23,
		op >= 0x52 && op <= 0x58, op >= 0x7b && op <= 0x8f, op >= 0xb0 && op <= 0xd7:
		return int(u0 >> 8 & 0xf)
	}
	return -1
}

// code reads a code_item.
func (r *reader) code(off uint32, m *Method) {
	h := sha256.New()
	tries, size := r.u16(off+6), r.u32(off+12)
	put(h, r.u16(off), tries, size)
	insns := off + 16
	if uint64(insns)+uint64(size)*2 > uint64(len(r.b)) {
		panic(errShort)
	}
	at := func(i uint32) uint32 { return r.u16(insns + i*2) }
	made := map[int]string{} // register → type of the new object in it
	add := func(reg int, t string) {
		made[reg] = t
		m.Makes = append(m.Makes, t)
	}
	for i := uint32(0); i < size; {
		u0 := at(i)
		op, n := u0&0xff, uint32(units[u0&0xff])
		if op == 0 && u0 != 0 { // tables, behind the code
			switch u0 >> 8 {
			case 1:
				n = at(i+1)*2 + 4
			case 2:
				n = at(i+1)*4 + 2
			case 3:
				n = (r.u32(insns+(i+2)*2)*at(i+1)+1)/2 + 4
			}
		}
		if n > size-i {
			panic(errShort)
		}
		ref, wide, second := "", false, "" // what the index at i+1 stands for
		u1 := uint32(0)
		if n > 1 {
			u1 = at(i + 1)
		}
		dst := result(op, u0, u1)
		if op == 0x07 || op == 0x08 || op == 0x09 {
			from := int(u1)
			if op == 0x07 {
				from = int(u0 >> 12)
			} else if op == 0x09 {
				from = int(at(i + 2))
			}
			if t := made[from]; t != "" {
				made[dst] = t
			} else {
				delete(made, dst)
			}
		} else if dst >= 0 {
			delete(made, dst)
		}
		switch {
		case op == 0x1a:
			ref = "\"" + r.str(u1)
		case op == 0x1b:
			ref, wide = "\""+r.str(u1|at(i+2)<<16), true
		case op == 0x1c || op == 0x1f || op == 0x20 || op >= 0x22 && op <= 0x25:
			ref = r.typ(u1)
			if op == 0x22 {
				add(dst, ref)
			}
		case op >= 0x52 && op <= 0x6d:
			owner, name, typ := r.field(u1)
			ref = owner + "->" + name + ":" + typ
			if op == 0x62 {
				add(dst, typ)
			}
		case op >= 0x6e && op <= 0x78, op == 0xfa, op == 0xfb:
			c := Call{Exact: op >= 0x6f && op <= 0x71 || op >= 0x75 && op <= 0x77}
			c.Owner, c.Name, c.Desc = r.method(u1)
			ref = Key(c.Owner, c.Name, c.Desc)
			var regs []uint32
			if u2 := at(i + 2); op >= 0x74 && op <= 0x78 || op == 0xfb {
				for k := uint32(0); k < u0>>8; k++ {
					regs = append(regs, u2+k)
				}
			} else {
				regs = []uint32{u2 & 0xf, u2 >> 4 & 0xf, u2 >> 8 & 0xf, u2 >> 12, u0 >> 8 & 0xf}[:min(u0>>12, 5)]
			}
			for _, x := range regs {
				if t := made[int(x)]; t != "" {
					c.Args = append(c.Args, t)
				}
			}
			m.Calls = append(m.Calls, c)
			if op >= 0xfa {
				second = r.proto(at(i + 3))
			}
		case op == 0xff:
			ref = r.proto(u1)
		}
		// 0xfc to 0xfe (call sites and method handles) keep their index: D8 only leaves them
		// in the code for new versions of Android, and an index that moved is a difference
		put(h, u0)
		_, _ = io.WriteString(h, ref+"\x00"+second+"\x00")
		for k := uint32(1); k < n; k++ {
			if ref != "" && (k == 1 || k == 2 && wide) || second != "" && k == 3 {
				continue
			}
			put(h, at(i+k))
		}
		i += n
	}
	if tries > 0 {
		r.handlers(h, insns+(size+size%2)*2, tries)
	}
	h.Sum(m.Sum[:0])
}

// handlers adds which exceptions are caught where.
func (r *reader) handlers(h hash.Hash, off, tries uint32) {
	base := off + tries*8
	for i := uint32(0); i < tries; i++ {
		t := off + i*8
		put(h, r.u32(t), r.u16(t+4))
		p := base + r.u16(t+6)
		n := r.sleb(&p)
		for k := max(n, -n); k > 0; k-- {
			_, _ = io.WriteString(h, r.typ(r.uleb(&p)))
			put(h, r.uleb(&p))
		}
		if n <= 0 {
			put(h, r.uleb(&p))
		}
	}
}

func put(h hash.Hash, v ...uint32) {
	var b [4]byte
	for _, x := range v {
		binary.LittleEndian.PutUint32(b[:], x)
		h.Write(b[:])
	}
}
