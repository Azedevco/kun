package library

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/deps"
)

// ---------------------------------------------------------------- minimal class file writer

type cpool struct {
	buf  bytes.Buffer
	n    int
	idx  map[string]int
	tags map[string]byte
}

func newPool() *cpool { return &cpool{n: 1, idx: map[string]int{}} }

func (p *cpool) utf8(s string) int {
	if i, ok := p.idx["u"+s]; ok {
		return i
	}
	p.buf.WriteByte(1)
	binary.Write(&p.buf, binary.BigEndian, uint16(len(s)))
	p.buf.WriteString(s)
	p.idx["u"+s] = p.n
	p.n++
	return p.n - 1
}

func (p *cpool) class(name string) int {
	if i, ok := p.idx["c"+name]; ok {
		return i
	}
	u := p.utf8(name)
	p.buf.WriteByte(7)
	binary.Write(&p.buf, binary.BigEndian, uint16(u))
	p.idx["c"+name] = p.n
	p.n++
	return p.n - 1
}

type member struct {
	access      uint16
	name, desc  string
	signature   string
	isDeprecate bool
	annos       []annoSpec // RuntimeInvisibleAnnotations
}

// annoSpec is an annotation with an optional enum element (level = X).
type annoSpec struct {
	typ   string // internal name
	level string
}

func writeAnnos(p *cpool, b *bytes.Buffer, as []annoSpec) {
	var body bytes.Buffer
	u2(&body, len(as))
	for _, a := range as {
		u2(&body, p.utf8("L"+a.typ+";"))
		if a.level == "" {
			u2(&body, 0)
			continue
		}
		u2(&body, 1)
		u2(&body, p.utf8("level"))
		body.WriteByte('e')
		u2(&body, p.utf8("Lkotlin/RequiresOptIn$Level;"))
		u2(&body, p.utf8(a.level))
	}
	u2(b, p.utf8("RuntimeInvisibleAnnotations"))
	binary.Write(b, binary.BigEndian, uint32(body.Len()))
	b.Write(body.Bytes())
}

type classSpec struct {
	access     uint16
	name       string
	super      string
	interfaces []string
	signature  string
	annos      []annoSpec
	fields     []member
	methods    []member
}

func u2(b *bytes.Buffer, v int) { binary.Write(b, binary.BigEndian, uint16(v)) }

func buildClass(c classSpec) []byte {
	p := newPool()
	this, super := p.class(c.name), p.class(c.super)
	var ifs []int
	for _, i := range c.interfaces {
		ifs = append(ifs, p.class(i))
	}
	writeMembers := func(ms []member) []byte {
		var b bytes.Buffer
		u2(&b, len(ms))
		for _, m := range ms {
			u2(&b, int(m.access))
			u2(&b, p.utf8(m.name))
			u2(&b, p.utf8(m.desc))
			n := 0
			if m.signature != "" {
				n++
			}
			if len(m.annos) > 0 {
				n++
			}
			u2(&b, n)
			if m.signature != "" {
				u2(&b, p.utf8("Signature"))
				binary.Write(&b, binary.BigEndian, uint32(2))
				u2(&b, p.utf8(m.signature))
			}
			if len(m.annos) > 0 {
				writeAnnos(p, &b, m.annos)
			}
		}
		return b.Bytes()
	}
	fields, methods := writeMembers(c.fields), writeMembers(c.methods)
	var attrs bytes.Buffer
	nattr := 0
	if c.signature != "" {
		nattr++
	}
	if len(c.annos) > 0 {
		nattr++
	}
	u2(&attrs, nattr)
	if c.signature != "" {
		u2(&attrs, p.utf8("Signature"))
		binary.Write(&attrs, binary.BigEndian, uint32(2))
		u2(&attrs, p.utf8(c.signature))
	}
	if len(c.annos) > 0 {
		writeAnnos(p, &attrs, c.annos)
	}
	var out bytes.Buffer
	binary.Write(&out, binary.BigEndian, uint32(0xCAFEBABE))
	u2(&out, 0)
	u2(&out, 52)
	u2(&out, p.n)
	out.Write(p.buf.Bytes())
	u2(&out, int(c.access))
	u2(&out, this)
	u2(&out, super)
	u2(&out, len(ifs))
	for _, i := range ifs {
		u2(&out, i)
	}
	out.Write(fields)
	out.Write(methods)
	out.Write(attrs.Bytes())
	return out.Bytes()
}

func buildJar(t *testing.T, files map[string][]byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.jar")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	var names []string
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		w, _ := zw.Create(n)
		w.Write(files[n])
	}
	zw.Close()
	f.Close()
	return path
}

const (
	pub   = 0x0001
	prot  = 0x0004
	stat  = 0x0008
	fin   = 0x0010
	super = 0x0020
	varar = 0x0080
	iface = 0x0200
	abs   = 0x0400
	enum  = 0x4000
)

func greeterJar(t *testing.T) string {
	greeter := buildClass(classSpec{
		access: pub | super, name: "com/example/Greeter", super: "java/lang/Object", interfaces: []string{"java/lang/Runnable"},
		fields: []member{
			{access: pub | stat | fin, name: "MAX", desc: "I"},
			{access: pub, name: "label", desc: "Ljava/lang/String;"},
			{access: 0x0002, name: "hidden", desc: "I"},
		},
		methods: []member{
			{access: pub, name: "<init>", desc: "(Ljava/lang/String;)V"},
			{access: pub, name: "getName", desc: "()Ljava/lang/String;"},
			{access: pub, name: "setName", desc: "(Ljava/lang/String;)V"},
			{access: pub, name: "isReady", desc: "()Z"},
			{access: pub, name: "getURL", desc: "()Ljava/lang/String;"},
			{access: pub | stat, name: "add", desc: "(II)I"},
			{access: pub | varar, name: "tags", desc: "([Ljava/lang/String;)V"},
			{access: pub, name: "items", desc: "()Ljava/util/List;", signature: "()Ljava/util/List<Ljava/lang/String;>;"},
			{access: pub, name: "run", desc: "()V"},
			{access: 0x0002, name: "secret", desc: "()V"},
			{access: pub, name: "fun", desc: "()V"}, // keyword: must be escaped
		},
	})
	box := buildClass(classSpec{
		access: pub | super, name: "com/example/Box", super: "java/lang/Object",
		signature: "<T:Ljava/lang/Object;>Ljava/lang/Object;",
		methods: []member{
			{access: pub, name: "<init>", desc: "()V"},
			{access: pub, name: "get", desc: "()Ljava/lang/Object;", signature: "()TT;"},
			{access: pub, name: "put", desc: "(Ljava/lang/Object;)V", signature: "(TT;)V"},
		},
	})
	color := buildClass(classSpec{
		access: pub | fin | super | enum, name: "com/example/Color", super: "java/lang/Enum",
		fields: []member{
			{access: pub | stat | fin | enum, name: "RED", desc: "Lcom/example/Color;"},
			{access: pub | stat | fin | enum, name: "GREEN", desc: "Lcom/example/Color;"},
		},
		methods: []member{{access: pub | stat, name: "values", desc: "()[Lcom/example/Color;"}},
	})
	shape := buildClass(classSpec{
		access: pub | iface | abs, name: "com/example/Shape", super: "java/lang/Object",
		methods: []member{{access: pub | abs, name: "area", desc: "()D"}},
	})
	hidden := buildClass(classSpec{access: super, name: "com/example/PackagePrivate", super: "java/lang/Object"})
	other := buildClass(classSpec{access: pub | super, name: "org/other/Thing", super: "com/example/Greeter"})
	return buildJar(t, map[string][]byte{
		"com/example/Greeter.class":        greeter,
		"com/example/Box.class":            box,
		"com/example/Color.class":          color,
		"com/example/Shape.class":          shape,
		"com/example/PackagePrivate.class": hidden,
		"org/other/Thing.class":            other,
		"META-INF/MANIFEST.MF":             []byte("Manifest-Version: 1.0\n"),
	})
}

func pkgSource(t *testing.T, pkgs []Package, name string) string {
	t.Helper()
	for _, p := range pkgs {
		if p.Name == name {
			return p.Source
		}
	}
	t.Fatalf("package %q not generated; have %v", name, pkgs)
	return ""
}

func TestGenerateJavaStubsInMemory(t *testing.T) {
	jar := greeterJar(t)
	pkgs, err := Generate(jar)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 2 {
		t.Fatalf("want 2 packages, got %d", len(pkgs))
	}
	src := pkgSource(t, pkgs, "com.example")
	for _, want := range []string{
		"package com.example",
		"class Greeter : Runnable {",
		"constructor(p0: String)",
		"fun getName(): String",
		"val name: String",
		"fun setName(p0: String): Unit",
		"fun isReady(): Boolean",
		"val isReady: Boolean",
		"val url: String", // URL -> url synthetic property
		"fun tags(vararg p0: String): Unit",
		"fun items(): MutableList<String>",
		"fun run(): Unit",
		"var label: String",
		"companion object {",
		"fun add(p0: Int, p1: Int): Int",
		"val MAX: Int",
		"class Box<T",
		"fun get(): T",
		"fun put(p0: T): Unit",
		"enum class Color {",
		"RED, GREEN;",
		"interface Shape {",
		"fun area(): Double",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("stub missing %q\n%s", want, src)
		}
	}
	for _, bad := range []string{"hidden", "secret", "PackagePrivate", "fun values", "fun fun(", "extends"} {
		if strings.Contains(src, bad) {
			t.Errorf("stub should not contain %q\n%s", bad, src)
		}
	}
	if !strings.Contains(src, "`fun`") {
		t.Errorf("keyword method name must be backtick-escaped\n%s", src)
	}
	other := pkgSource(t, pkgs, "org.other")
	if !strings.Contains(other, "class Thing : com.example.Greeter") && !strings.Contains(other, "class Thing : Greeter") {
		t.Errorf("subclass stub:\n%s", other)
	}
}

func TestStubsCachesGeneratedFiles(t *testing.T) {
	jar := greeterJar(t)
	dir := t.TempDir()
	first := Stubs(dir, []string{jar}, nil)
	if len(first) != 2 {
		t.Fatalf("stubs = %d", len(first))
	}
	for _, s := range first {
		if _, err := os.Stat(s.Path); err != nil {
			t.Errorf("stub file missing: %v", err)
		}
	}
	second := Stubs(dir, []string{jar}, nil)
	if len(second) != len(first) {
		t.Fatalf("cached stubs = %d", len(second))
	}
	for i := range first {
		if first[i].Package != second[i].Package || first[i].Source != second[i].Source {
			t.Errorf("cached stub %s differs from generated", first[i].Package)
		}
	}
}

func TestDecapitalize(t *testing.T) {
	for in, want := range map[string]string{"Name": "name", "URL": "url", "URLConnection": "urlConnection", "X": "x", "": "", "already": "already", "IOError": "ioError"} {
		if got := decapitalize(in); got != want {
			t.Errorf("decapitalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPkgFileName(t *testing.T) {
	if pkgFileName("") != "_root_.kt" || pkgFileName("a.b") != "a.b.kt" {
		t.Error("pkgFileName")
	}
}

// ---------------------------------------------------------------- real jars (skipped without a cache)

func cached(t *testing.T, pattern string) string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(deps.CacheDir(), filepath.FromSlash(pattern)))
	sort.Strings(m)
	for i := len(m) - 1; i >= 0; i-- {
		l := strings.ToLower(m[i])
		if !strings.Contains(l, "alpha") && !strings.Contains(l, "beta") && !strings.Contains(l, "-rc") {
			return m[i]
		}
	}
	t.Skipf("%s not in cache %s", pattern, deps.CacheDir())
	return ""
}

func TestGenerateMaterial3(t *testing.T) {
	jar := cached(t, "maven/androidx/compose/material3/material3-android/*/*.classes.jar")
	pkgs, err := Generate(jar)
	if err != nil {
		t.Fatal(err)
	}
	src := pkgSource(t, pkgs, "androidx.compose.material3")
	for _, want := range []string{
		"object MaterialTheme {",
		"val shapes: Shapes",
		"val colorScheme: ColorScheme",
		"val typography: Typography",
		"class Shapes",
		"val large: ",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("material3 stub missing %q", want)
		}
	}
}

func TestGenerateKotlinBuiltins(t *testing.T) {
	jar := cached(t, "maven/org/jetbrains/kotlin/kotlin-stdlib/2.*/kotlin-stdlib-*[0-9].jar")
	pkgs, err := Generate(jar)
	if err != nil {
		t.Fatal(err)
	}
	src := pkgSource(t, pkgs, "kotlin")
	if !strings.Contains(src, "class String") || !strings.Contains(src, "val length: Int") {
		t.Errorf("kotlin.String stub missing")
	}
	col := pkgSource(t, pkgs, "kotlin.collections")
	if !strings.Contains(col, "interface List<out E>") {
		t.Errorf("List stub missing")
	}
}

// TestStubAnnotations: opt-in markers (and what they mark) survive into the stubs; unrelated
// annotations do not.
func TestStubAnnotations(t *testing.T) {
	marker := buildClass(classSpec{
		access: pub | iface | abs | 0x2000, name: "com/example/ExperimentalThing", super: "java/lang/Object",
		interfaces: []string{"java/lang/annotation/Annotation"},
		annos:      []annoSpec{{typ: "kotlin/RequiresOptIn", level: "WARNING"}},
	})
	other := buildClass(classSpec{
		access: pub | iface | abs | 0x2000, name: "com/example/Plain", super: "java/lang/Object",
		interfaces: []string{"java/lang/annotation/Annotation"},
	})
	user := buildClass(classSpec{
		access: pub | super, name: "com/example/Widget", super: "java/lang/Object",
		annos: []annoSpec{{typ: "com/example/ExperimentalThing"}},
		methods: []member{
			{access: pub, name: "risky", desc: "()V", annos: []annoSpec{{typ: "com/example/ExperimentalThing"}, {typ: "com/example/Plain"}}},
			{access: pub, name: "safe", desc: "()V", annos: []annoSpec{{typ: "com/example/Plain"}}},
		},
	})
	jar := buildJar(t, map[string][]byte{
		"com/example/ExperimentalThing.class": marker, "com/example/Plain.class": other, "com/example/Widget.class": user})
	pkgs, err := Generate(jar)
	if err != nil {
		t.Fatal(err)
	}
	src := pkgSource(t, pkgs, "com.example")
	for _, want := range []string{
		"@kotlin.RequiresOptIn(level = WARNING) annotation class ExperimentalThing",
		"@com.example.ExperimentalThing open class Widget",
		"@com.example.ExperimentalThing fun risky()",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("stub missing %q:\n%s", want, src)
		}
	}
	if strings.Contains(src, "Plain fun") || strings.Contains(src, "@com.example.Plain") {
		t.Errorf("unrelated annotation emitted:\n%s", src)
	}
}

func TestGenerateMaterial3Annotations(t *testing.T) {
	jar := cached(t, "maven/androidx/compose/material3/material3-android/*/*.classes.jar")
	pkgs, err := Generate(jar)
	if err != nil {
		t.Fatal(err)
	}
	src := pkgSource(t, pkgs, "androidx.compose.material3")
	for _, want := range []string{
		"@kotlin.RequiresOptIn",
		"annotation class ExperimentalMaterial3Api",
		"@androidx.compose.material3.ExperimentalMaterial3Api fun ",
		"@androidx.compose.material3.ExperimentalMaterial3Api class SheetState(",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("material3 stub missing %q", want)
		}
	}
	// hidden-deprecated overloads (kept for binary compatibility) are not visible to callers
	if n := strings.Count(src, "fun TopAppBar("); n != 1 {
		t.Errorf("TopAppBar overloads = %d, want only the visible one", n)
	}
}
