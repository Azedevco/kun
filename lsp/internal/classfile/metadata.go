package classfile

import (
	"errors"
	"strings"
)

// Kotlin metadata kinds (@Metadata.k).
const (
	KindClass           = 1
	KindFile            = 2
	KindSynthetic       = 3
	KindMultiFileFacade = 4
	KindMultiFilePart   = 5
)

// Visibility values in metadata flags.
const (
	VisInternal      = 0
	VisPrivate       = 1
	VisProtected     = 2
	VisPublic        = 3
	VisPrivateToThis = 4
	VisLocal         = 5
)

// Class kinds in metadata flags.
const (
	CKClass = iota
	CKInterface
	CKEnumClass
	CKEnumEntry
	CKAnnotation
	CKObject
	CKCompanion
)

// Flags is a metadata flags word.
type Flags int

// Visibility returns the declaration's visibility.
func (f Flags) Visibility() int { return int(f>>1) & 7 }

// Modality: 0 final, 1 open, 2 abstract, 3 sealed.
func (f Flags) Modality() int { return int(f>>4) & 3 }

// ClassKind returns the CK* kind of a class.
func (f Flags) ClassKind() int { return int(f>>6) & 7 }

// Bit tests flag bit n.
func (f Flags) Bit(n uint) bool { return f&(1<<n) != 0 }

// Class flag bits.
const (
	ClassInner = 9
	ClassData  = 10
	ClassValue = 13
	ClassFun   = 14
)

// Function flag bits.
const (
	FunOperator = 8
	FunInfix    = 9
	FunInline   = 10
	FunSuspend  = 13
)

// Property flag bits.
const (
	PropVar      = 8
	PropConst    = 11
	PropLateinit = 12
)

// MemberKind returns 0 declaration, 1 fake override, 2 delegation, 3 synthesized.
func (f Flags) MemberKind() int { return int(f>>6) & 3 }

// Type is a Kotlin type from metadata.
type Type struct {
	Class     string // "a/b/C.D" (empty for type parameters)
	TypeParam int    // id, when Class is empty and IsParam
	IsParam   bool
	ParamName string // for type parameters referenced by name
	Args      []TypeArg
	Nullable  bool
	Suspend   bool
	ExtFun    bool   // annotated @ExtensionFunctionType
	Alias     string // abbreviated (typealias) class name
}

// TypeArg is a type argument; Star means `*`.
type TypeArg struct {
	Variance int // 0 in, 1 out, 2 invariant
	Star     bool
	Type     *Type
}

// TypeParam is a declared type parameter.
type TypeParam struct {
	ID       int
	Name     string
	Reified  bool
	Variance int
	Bounds   []*Type
}

// Param is a value parameter.
type Param struct {
	Name       string
	Flags      Flags
	Type       *Type
	Vararg     *Type
	HasDefault bool
}

// Function is a function or constructor.
type Function struct {
	Name       string
	Flags      Flags
	TypeParams []TypeParam
	Receiver   *Type
	Context    []*Type
	Params     []Param
	Return     *Type
	// JvmName and JvmDesc identify the compiled method (JvmDesc is empty when not recorded).
	JvmName, JvmDesc string
}

// Property is a property.
type Property struct {
	Name  string
	Flags Flags
	// AnnotationsMethod is the name of the synthetic `...$annotations` method holding the
	// property's annotations ("" when not recorded).
	AnnotationsMethod string
	TypeParams        []TypeParam
	Receiver          *Type
	Return            *Type
}

// TypeAlias is a type alias.
type TypeAlias struct {
	Name       string
	Flags      Flags
	TypeParams []TypeParam
	Underlying *Type
	Expanded   *Type
}

// KClass is a decoded Kotlin class.
type KClass struct {
	Name         string // a/b/C.D
	Flags        Flags
	Companion    string // simple name of the companion object
	TypeParams   []TypeParam
	Supertypes   []*Type
	Nested       []string
	Constructors []Function
	Functions    []Function
	Properties   []Property
	TypeAliases  []TypeAlias
	EnumEntries  []string
}

// KPackage is a decoded file facade / multi-file part.
type KPackage struct {
	Functions   []Function
	Properties  []Property
	TypeAliases []TypeAlias
}

// ---------------------------------------------------------------- protobuf wire format

type pbuf struct {
	b   []byte
	pos int
}

var errPB = errors.New("metadata: malformed protobuf")

func (p *pbuf) varint() (uint64, error) {
	var v uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if p.pos >= len(p.b) {
			return 0, errPB
		}
		c := p.b[p.pos]
		p.pos++
		v |= uint64(c&0x7F) << shift
		if c < 0x80 {
			return v, nil
		}
	}
	return 0, errPB
}

// field is one decoded field: varint value or bytes.
type field struct {
	num  int
	wire int
	v    uint64
	b    []byte
}

func fields(b []byte) ([]field, error) {
	p := &pbuf{b: b}
	var out []field
	for p.pos < len(p.b) {
		key, err := p.varint()
		if err != nil {
			return out, err
		}
		f := field{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case 0:
			if f.v, err = p.varint(); err != nil {
				return out, err
			}
		case 1:
			p.pos += 8
		case 2:
			l, err := p.varint()
			if err != nil || p.pos+int(l) > len(p.b) {
				return out, errPB
			}
			f.b = p.b[p.pos : p.pos+int(l)]
			p.pos += int(l)
		case 5:
			p.pos += 4
		default:
			return out, errPB
		}
		if p.pos > len(p.b) {
			return out, errPB
		}
		out = append(out, f)
	}
	return out, nil
}

// ints decodes a repeated int32 field (packed or not).
func ints(f field) []int {
	if f.wire == 0 {
		return []int{int(int32(f.v))}
	}
	p := &pbuf{b: f.b}
	var out []int
	for p.pos < len(p.b) {
		v, err := p.varint()
		if err != nil {
			break
		}
		out = append(out, int(int32(v)))
	}
	return out
}

// ---------------------------------------------------------------- d1 decoding

func decodeBytes(d1 []string) []byte {
	if len(d1) == 0 {
		return nil
	}
	first := []rune(d1[0])
	if len(first) > 0 && first[0] == 0 { // UTF-8 mode marker
		var out []byte
		for i, s := range d1 {
			rs := []rune(s)
			if i == 0 {
				rs = rs[1:]
			}
			for _, r := range rs {
				out = append(out, byte(r))
			}
		}
		return out
	}
	var raw []byte
	for i, s := range d1 {
		rs := []rune(s)
		if i == 0 && len(rs) > 0 && rs[0] == 0xFFFF {
			rs = rs[1:]
		}
		for _, r := range rs {
			raw = append(raw, byte(r))
		}
	}
	for i := range raw {
		raw[i] = (raw[i] + 0x7F) & 0x7F
	}
	n := 7 * len(raw) / 8
	out := make([]byte, n)
	byteIndex, bit := 0, uint(0)
	for i := 0; i < n && byteIndex+1 < len(raw); i++ {
		first := int(raw[byteIndex]) >> bit
		byteIndex++
		second := (int(raw[byteIndex]) & ((1 << (bit + 1)) - 1)) << (7 - bit)
		out[i] = byte(first + second)
		if bit == 6 {
			byteIndex++
			bit = 0
		} else {
			bit++
		}
	}
	return out
}

// ---------------------------------------------------------------- name resolver

var predefined = []string{
	"kotlin/Any", "kotlin/Nothing", "kotlin/Unit", "kotlin/Throwable", "kotlin/Number",
	"kotlin/Byte", "kotlin/Double", "kotlin/Float", "kotlin/Int", "kotlin/Long", "kotlin/Short", "kotlin/Boolean", "kotlin/Char",
	"kotlin/CharSequence", "kotlin/String", "kotlin/Comparable", "kotlin/Enum",
	"kotlin/Array", "kotlin/ByteArray", "kotlin/DoubleArray", "kotlin/FloatArray", "kotlin/IntArray", "kotlin/LongArray",
	"kotlin/ShortArray", "kotlin/BooleanArray", "kotlin/CharArray",
	"kotlin/Cloneable", "kotlin/Annotation",
	"kotlin/collections/Iterable", "kotlin/collections/MutableIterable", "kotlin/collections/Collection",
	"kotlin/collections/MutableCollection", "kotlin/collections/List", "kotlin/collections/MutableList",
	"kotlin/collections/Set", "kotlin/collections/MutableSet", "kotlin/collections/Map", "kotlin/collections/MutableMap",
	"kotlin/collections/Map.Entry", "kotlin/collections/MutableMap.MutableEntry",
	"kotlin/collections/Iterator", "kotlin/collections/MutableIterator",
	"kotlin/collections/ListIterator", "kotlin/collections/MutableListIterator",
}

type record struct {
	rng       int
	predef    int
	hasPredef bool
	str       string
	hasStr    bool
	substr    []int
	replace   []int
	op        int
}

type names struct {
	strs []string
	recs []record // expanded: one per string index
}

func readNames(b []byte, d2 []string) (*names, error) {
	fs, err := fields(b)
	if err != nil {
		return nil, err
	}
	n := &names{strs: d2}
	for _, f := range fs {
		if f.num != 1 || f.wire != 2 {
			continue
		}
		rf, _ := fields(f.b)
		rec := record{rng: 1}
		for _, x := range rf {
			switch x.num {
			case 1:
				rec.rng = int(x.v)
			case 2:
				rec.predef, rec.hasPredef = int(x.v), true
			case 6:
				rec.str, rec.hasStr = string(x.b), true
			case 3:
				rec.op = int(x.v)
			case 4:
				rec.substr = append(rec.substr, ints(x)...)
			case 5:
				rec.replace = append(rec.replace, ints(x)...)
			}
		}
		for k := 0; k < rec.rng; k++ {
			n.recs = append(n.recs, rec)
		}
	}
	return n, nil
}

// nameTable resolves string and class-name indexes of a metadata message.
type nameTable interface {
	str(i int) string
	cls(i int) string // "a/b/C.D"
}

func (n *names) cls(i int) string { return n.str(i) }

func (n *names) str(i int) string {
	if i < 0 {
		return ""
	}
	var s string
	var rec record
	if i < len(n.recs) {
		rec = n.recs[i]
	}
	switch {
	case rec.hasStr:
		s = rec.str
	case rec.hasPredef && rec.predef < len(predefined):
		s = predefined[rec.predef]
	case i < len(n.strs):
		s = n.strs[i]
	}
	if len(rec.substr) >= 2 {
		b, e := rec.substr[0], rec.substr[1]
		rs := []rune(s)
		if b >= 0 && b <= e && e <= len(rs) {
			s = string(rs[b:e])
		}
	}
	if len(rec.replace) >= 2 {
		s = strings.ReplaceAll(s, string(rune(rec.replace[0])), string(rune(rec.replace[1])))
	}
	switch rec.op {
	case 1: // INTERNAL_TO_CLASS_ID
		s = strings.ReplaceAll(s, "$", ".")
	case 2: // DESC_TO_CLASS_ID
		if len(s) >= 2 {
			s = s[1 : len(s)-1]
		}
		s = strings.ReplaceAll(s, "$", ".")
	}
	return s
}

// ---------------------------------------------------------------- messages

type decoder struct {
	n     nameTable
	table []*Type // current type table (resolved lazily)
	raw   [][]byte
	first int
}

func (d *decoder) withTable(b []byte) *decoder {
	nd := &decoder{n: d.n, first: -1}
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			nd.raw = append(nd.raw, f.b)
		case 2:
			nd.first = int(f.v)
		}
	}
	nd.table = make([]*Type, len(nd.raw))
	return nd
}

func (d *decoder) tableType(id int) *Type {
	if d == nil || id < 0 || id >= len(d.raw) {
		return nil
	}
	if d.table[id] == nil {
		d.table[id] = &Type{} // break cycles
		t := d.typ(d.raw[id], 0)
		if d.first >= 0 && id >= d.first {
			t.Nullable = true
		}
		d.table[id] = t
	}
	return d.table[id]
}

func (d *decoder) typ(b []byte, depth int) *Type {
	t := &Type{}
	if depth > 20 {
		return t
	}
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			t.Suspend = f.v&1 != 0
		case 2:
			af, _ := fields(f.b)
			a := TypeArg{Variance: 2}
			for _, x := range af {
				switch x.num {
				case 1:
					a.Variance = int(x.v)
					if a.Variance == 3 {
						a.Star = true
					}
				case 2:
					a.Type = d.typ(x.b, depth+1)
				case 3:
					a.Type = d.tableType(int(x.v))
				}
			}
			t.Args = append(t.Args, a)
		case 3:
			t.Nullable = f.v != 0
		case 6:
			t.Class = d.n.cls(int(f.v))
		case 7:
			t.TypeParam, t.IsParam = int(f.v), true
		case 9:
			t.ParamName, t.IsParam = d.n.str(int(f.v)), true
		case 12:
			t.Class = d.n.cls(int(f.v))
		case 13:
			if a := d.typ(f.b, depth+1); a.Class != "" {
				t.Alias = a.Class
			}
		case 14:
			if a := d.tableType(int(f.v)); a != nil && a.Class != "" {
				t.Alias = a.Class
			}
		case 100: // JvmProtoBuf.typeAnnotation
			af, _ := fields(f.b)
			for _, x := range af {
				if x.num == 1 && d.n.cls(int(x.v)) == "kotlin/ExtensionFunctionType" {
					t.ExtFun = true
				}
			}
		}
	}
	return t
}

func (d *decoder) typeParam(b []byte) TypeParam {
	tp := TypeParam{Variance: 2}
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			tp.ID = int(f.v)
		case 2:
			tp.Name = d.n.str(int(f.v))
		case 3:
			tp.Reified = f.v != 0
		case 4:
			tp.Variance = int(f.v)
		case 5:
			tp.Bounds = append(tp.Bounds, d.typ(f.b, 0))
		case 6:
			for _, id := range ints(f) {
				tp.Bounds = append(tp.Bounds, d.tableType(id))
			}
		}
	}
	return tp
}

func (d *decoder) param(b []byte) Param {
	var p Param
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			p.Flags = Flags(f.v)
			p.HasDefault = f.v&2 != 0
		case 2:
			p.Name = d.n.str(int(f.v))
		case 3:
			p.Type = d.typ(f.b, 0)
		case 5:
			p.Type = d.tableType(int(f.v))
		case 4:
			p.Vararg = d.typ(f.b, 0)
		case 6:
			p.Vararg = d.tableType(int(f.v))
		}
	}
	return p
}

func (d *decoder) function(b []byte) Function {
	fn := Function{Flags: 6}
	fs, _ := fields(b)
	dd := d
	for _, f := range fs {
		if f.num == 30 {
			dd = d.withTable(f.b)
		}
	}
	hasNew := false
	for _, f := range fs {
		switch f.num {
		case 9:
			fn.Flags, hasNew = Flags(f.v), true
		case 1:
			if !hasNew {
				fn.Flags = Flags(f.v)
			}
		case 2:
			fn.Name = dd.n.str(int(f.v))
		case 3:
			fn.Return = dd.typ(f.b, 0)
		case 7:
			fn.Return = dd.tableType(int(f.v))
		case 4:
			fn.TypeParams = append(fn.TypeParams, dd.typeParam(f.b))
		case 5:
			fn.Receiver = dd.typ(f.b, 0)
		case 8:
			fn.Receiver = dd.tableType(int(f.v))
		case 6:
			fn.Params = append(fn.Params, dd.param(f.b))
		case 10:
			fn.Context = append(fn.Context, dd.typ(f.b, 0))
		case 11:
			for _, id := range ints(f) {
				fn.Context = append(fn.Context, dd.tableType(id))
			}
		case 100:
			fn.JvmName, fn.JvmDesc = dd.jvmSig(f.b)
		}
	}
	if fn.JvmName == "" {
		fn.JvmName = fn.Name
	}
	return fn
}

func (d *decoder) constructor(b []byte) Function {
	fn := Function{Flags: 6, Name: "<init>"}
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			fn.Flags = Flags(f.v)
		case 2:
			fn.Params = append(fn.Params, d.param(f.b))
		case 100:
			fn.JvmName, fn.JvmDesc = d.jvmSig(f.b)
		}
	}
	if fn.JvmName == "" {
		fn.JvmName = "<init>"
	}
	return fn
}

// jvmSig decodes a JvmProtoBuf.JvmMethodSignature: (name, desc), each a string table index.
func (d *decoder) jvmSig(b []byte) (name, desc string) {
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			name = d.n.str(int(f.v))
		case 2:
			desc = d.n.str(int(f.v))
		}
	}
	return
}

func (d *decoder) property(b []byte) Property {
	p := Property{Flags: 518}
	fs, _ := fields(b)
	hasNew := false
	for _, f := range fs {
		switch f.num {
		case 11:
			p.Flags, hasNew = Flags(f.v), true
		case 1:
			if !hasNew {
				p.Flags = Flags(f.v)
			}
		case 2:
			p.Name = d.n.str(int(f.v))
		case 3:
			p.Return = d.typ(f.b, 0)
		case 9:
			p.Return = d.tableType(int(f.v))
		case 4:
			p.TypeParams = append(p.TypeParams, d.typeParam(f.b))
		case 5:
			p.Receiver = d.typ(f.b, 0)
		case 10:
			p.Receiver = d.tableType(int(f.v))
		case 100:
			// JvmPropertySignature: field=1, getter=2, setter=3, synthetic_method=4
			ps, _ := fields(f.b)
			for _, x := range ps {
				if x.num == 4 {
					p.AnnotationsMethod, _ = d.jvmSig(x.b)
				}
			}
		}
	}
	return p
}

func (d *decoder) typeAlias(b []byte) TypeAlias {
	a := TypeAlias{Flags: 6}
	fs, _ := fields(b)
	for _, f := range fs {
		switch f.num {
		case 1:
			a.Flags = Flags(f.v)
		case 2:
			a.Name = d.n.str(int(f.v))
		case 3:
			a.TypeParams = append(a.TypeParams, d.typeParam(f.b))
		case 4:
			a.Underlying = d.typ(f.b, 0)
		case 5:
			a.Underlying = d.tableType(int(f.v))
		case 6:
			a.Expanded = d.typ(f.b, 0)
		case 7:
			a.Expanded = d.tableType(int(f.v))
		}
	}
	return a
}

// split reads the delimited StringTableTypes and returns the name resolver and the rest.
func split(m *Metadata) (*names, []byte, error) {
	data := decodeBytes(m.D1)
	p := &pbuf{b: data}
	l, err := p.varint()
	if err != nil || p.pos+int(l) > len(data) {
		return nil, nil, errPB
	}
	n, err := readNames(data[p.pos:p.pos+int(l)], m.D2)
	if err != nil {
		return nil, nil, err
	}
	return n, data[p.pos+int(l):], nil
}

// DecodeClass decodes the metadata of a Kotlin class (k == 1).
func DecodeClass(m *Metadata) (*KClass, error) {
	if m == nil || m.Kind != KindClass {
		return nil, errors.New("metadata: not a class")
	}
	n, rest, err := split(m)
	if err != nil {
		return nil, err
	}
	return decodeClass(n, rest)
}

func decodeClass(n nameTable, rest []byte) (*KClass, error) {
	fs, err := fields(rest)
	if err != nil && len(fs) == 0 {
		return nil, err
	}
	d := &decoder{n: n, first: -1}
	for _, f := range fs {
		if f.num == 30 {
			d = d.withTable(f.b)
		}
	}
	c := &KClass{Flags: 6}
	for _, f := range fs {
		switch f.num {
		case 1:
			c.Flags = Flags(f.v)
		case 3:
			c.Name = n.cls(int(f.v))
		case 4:
			c.Companion = n.str(int(f.v))
		case 5:
			c.TypeParams = append(c.TypeParams, d.typeParam(f.b))
		case 6:
			c.Supertypes = append(c.Supertypes, d.typ(f.b, 0))
		case 2:
			for _, id := range ints(f) {
				c.Supertypes = append(c.Supertypes, d.tableType(id))
			}
		case 7:
			for _, id := range ints(f) {
				c.Nested = append(c.Nested, n.str(id))
			}
		case 8:
			c.Constructors = append(c.Constructors, d.constructor(f.b))
		case 9:
			c.Functions = append(c.Functions, d.function(f.b))
		case 10:
			c.Properties = append(c.Properties, d.property(f.b))
		case 11:
			c.TypeAliases = append(c.TypeAliases, d.typeAlias(f.b))
		case 13:
			ef, _ := fields(f.b)
			for _, x := range ef {
				if x.num == 1 {
					c.EnumEntries = append(c.EnumEntries, n.str(int(x.v)))
				}
			}
		}
	}
	return c, nil
}

// DecodePackage decodes a file facade or multi-file part (k == 2 or 5).
func DecodePackage(m *Metadata) (*KPackage, error) {
	if m == nil || (m.Kind != KindFile && m.Kind != KindMultiFilePart) {
		return nil, errors.New("metadata: not a package part")
	}
	n, rest, err := split(m)
	if err != nil {
		return nil, err
	}
	return decodePackage(n, rest)
}

func decodePackage(n nameTable, rest []byte) (*KPackage, error) {
	fs, err := fields(rest)
	if err != nil && len(fs) == 0 {
		return nil, err
	}
	d := &decoder{n: n, first: -1}
	for _, f := range fs {
		if f.num == 30 {
			d = d.withTable(f.b)
		}
	}
	p := &KPackage{}
	for _, f := range fs {
		switch f.num {
		case 3:
			p.Functions = append(p.Functions, d.function(f.b))
		case 4:
			p.Properties = append(p.Properties, d.property(f.b))
		case 5:
			p.TypeAliases = append(p.TypeAliases, d.typeAlias(f.b))
		}
	}
	return p, nil
}

// ---------------------------------------------------------------- .kotlin_builtins

// builtinNames resolves names of a BuiltIns PackageFragment (StringTable + QualifiedNameTable).
type builtinNames struct {
	strs  []string
	quals []struct{ parent, short, kind int }
}

func (b *builtinNames) str(i int) string {
	if i >= 0 && i < len(b.strs) {
		return b.strs[i]
	}
	return ""
}

func (b *builtinNames) cls(i int) string {
	var pkg, cls []string
	for depth := 0; i >= 0 && i < len(b.quals) && depth < 64; depth++ {
		q := b.quals[i]
		if q.kind == 1 { // PACKAGE
			pkg = append([]string{b.str(q.short)}, pkg...)
		} else {
			cls = append([]string{b.str(q.short)}, cls...)
		}
		i = q.parent
	}
	s := strings.Join(cls, ".")
	if len(pkg) > 0 {
		s = strings.Join(pkg, "/") + "/" + s
	}
	return s
}

// DecodeBuiltins decodes a .kotlin_builtins file of the Kotlin standard library: the classes
// (Any, String, Int, List, ...) the compiler knows natively, plus package members.
func DecodeBuiltins(data []byte) ([]*KClass, *KPackage, error) {
	if len(data) < 4 {
		return nil, nil, errPB
	}
	n := int(data[0])<<24 | int(data[1])<<16 | int(data[2])<<8 | int(data[3])
	off := 4 + 4*n
	if n < 0 || n > 16 || off > len(data) {
		return nil, nil, errPB
	}
	fs, err := fields(data[off:])
	if err != nil && len(fs) == 0 {
		return nil, nil, err
	}
	names := &builtinNames{}
	for _, f := range fs {
		switch f.num {
		case 1:
			sf, _ := fields(f.b)
			for _, x := range sf {
				if x.num == 1 {
					names.strs = append(names.strs, string(x.b))
				}
			}
		case 2:
			qf, _ := fields(f.b)
			for _, x := range qf {
				if x.num != 1 {
					continue
				}
				q := struct{ parent, short, kind int }{-1, 0, 1}
				ef, _ := fields(x.b)
				for _, e := range ef {
					switch e.num {
					case 1:
						q.parent = int(int32(e.v))
					case 2:
						q.short = int(e.v)
					case 3:
						q.kind = int(e.v)
					}
				}
				names.quals = append(names.quals, q)
			}
		}
	}
	var classes []*KClass
	var pkg *KPackage
	for _, f := range fs {
		switch f.num {
		case 3:
			pkg, _ = decodePackage(names, f.b)
		case 4:
			if c, err := decodeClass(names, f.b); err == nil {
				classes = append(classes, c)
			}
		}
	}
	return classes, pkg, nil
}
