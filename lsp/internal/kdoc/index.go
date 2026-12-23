// Package kdoc extracts documentation comments from library source jars and answers
// lookups for declarations of the generated library stubs.
package kdoc

import (
	"strconv"
	"strings"
)

// Declaration kinds used in keys.
const (
	KClass    = 'C' // class, interface, object, typealias, enum
	KFunction = 'F'
	KProperty = 'P' // property, field, enum entry
)

// Index maps declarations to documentation. Keys look like
//
//	C:pkg.Outer.Inner          classes
//	P:pkg.Outer.name           properties / fields / enum entries
//	F:pkg.Outer.name(String,Int)   functions with normalized parameter types
//	F:pkg.Outer.name/2         functions by parameter count (first documented overload)
//	F:pkg.Outer.name           functions by name (first documented overload)
//
// Documentation texts are stored once; keys refer to them by position.
type Index struct {
	Docs []string       `json:"docs"`
	Keys map[string]int `json:"keys"`
}

func newIndex() *Index { return &Index{Keys: map[string]int{}} }

func qualified(pkg string, path []string, name string) string {
	var b strings.Builder
	if pkg != "" {
		b.WriteString(pkg)
		b.WriteByte('.')
	}
	for _, p := range path {
		b.WriteString(p)
		b.WriteByte('.')
	}
	b.WriteString(name)
	return b.String()
}

// add records doc for a declaration. params is nil for non-functions.
func (ix *Index) add(kind byte, pkg string, path []string, name string, params []string, isFunc bool, doc string) {
	if doc == "" || name == "" {
		return
	}
	fq := qualified(pkg, path, name)
	id := -1
	put := func(key string) {
		if _, dup := ix.Keys[key]; dup {
			return
		}
		if id < 0 {
			id = len(ix.Docs)
			ix.Docs = append(ix.Docs, doc)
		}
		ix.Keys[key] = id
	}
	if !isFunc {
		put(string(kind) + ":" + fq)
		return
	}
	put("F:" + fq + "(" + strings.Join(params, ",") + ")")
	put("F:" + fq + "/" + strconv.Itoa(len(params)))
	put("F:" + fq)
}

// Lookup returns the documentation of a declaration: the kind, its package, the enclosing
// classes (outermost first) and name. For functions params holds the parameter types as in
// source (they are normalized here); the best matching overload wins.
func (ix *Index) Lookup(kind byte, pkg string, path []string, name string, params []string) string {
	if ix == nil {
		return ""
	}
	fq := qualified(pkg, path, name)
	var keys []string
	if kind == KFunction {
		norm := make([]string, len(params))
		for i, p := range params {
			norm[i] = NormType(p)
		}
		keys = []string{"F:" + fq + "(" + strings.Join(norm, ",") + ")", "F:" + fq + "/" + strconv.Itoa(len(params)), "F:" + fq}
	} else {
		keys = []string{string(kind) + ":" + fq}
	}
	for _, k := range keys {
		if id, ok := ix.Keys[k]; ok && id < len(ix.Docs) {
			return ix.Docs[id]
		}
	}
	return ""
}

// Len is the number of documented declarations.
func (ix *Index) Len() int { return len(ix.Docs) }

// NormType reduces a Kotlin or Java type to a comparable form: annotations, generics,
// nullability and package qualifiers are dropped, function types become "Function" and Java
// primitives are mapped to their Kotlin names.
func NormType(t string) string {
	t = strings.TrimSpace(t)
	for strings.HasPrefix(t, "@") {
		i := 1
		for i < len(t) && (isIdentByte(t[i]) || t[i] == '.') {
			i++
		}
		if i < len(t) && t[i] == '(' {
			depth := 0
			for ; i < len(t); i++ {
				if t[i] == '(' {
					depth++
				} else if t[i] == ')' {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
			}
		}
		t = strings.TrimSpace(t[i:])
	}
	// drop generic arguments
	var b strings.Builder
	depth := 0
	for i := 0; i < len(t); i++ {
		switch c := t[i]; {
		case c == '<':
			depth++
		case c == '>' && !(i > 0 && t[i-1] == '-'):
			if depth > 0 {
				depth--
			}
		case depth == 0:
			b.WriteByte(c)
		}
	}
	t = strings.TrimSpace(b.String())
	if strings.Contains(t, "->") {
		return "Function"
	}
	t = strings.ReplaceAll(t, "...", "[]")
	arr := 0
	for strings.HasSuffix(t, "[]") {
		t = strings.TrimSuffix(t, "[]")
		arr++
	}
	t = strings.TrimRight(strings.TrimSpace(t), "?")
	t = strings.TrimSpace(strings.TrimPrefix(t, "vararg "))
	t = strings.Trim(t, "() ")
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		t = t[i+1:]
	}
	if m, ok := javaPrims[t]; ok {
		t = m
	}
	if arr > 0 {
		if _, prim := primArrays[t]; prim && arr == 1 {
			return primArrays[t]
		}
		return "Array"
	}
	return t
}

var javaPrims = map[string]string{"int": "Int", "long": "Long", "short": "Short", "byte": "Byte", "char": "Char",
	"boolean": "Boolean", "float": "Float", "double": "Double", "void": "Unit", "Object": "Any", "Integer": "Int",
	"Character": "Char", "Void": "Unit"}

var primArrays = map[string]string{"Int": "IntArray", "Long": "LongArray", "Short": "ShortArray", "Byte": "ByteArray",
	"Char": "CharArray", "Boolean": "BooleanArray", "Float": "FloatArray", "Double": "DoubleArray"}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
