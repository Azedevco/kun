package analysis

import (
	"strings"
)

// Protobuf / Wire generated code: the classes, builder DSL and accessors generated from
// .proto files never appear in sources or jars. ProtoNames extracts every name such code
// may expose so references to them are not reported as unresolved.

// ProtoNames parses .proto source and returns the simple names that generated Java/Kotlin
// code may declare: message/enum/service classes, `xxxKt`/`xxxOrBuilder` helpers, DSL
// functions, enum constants and the accessor and property names of every field.
func ProtoNames(src string) []string {
	toks := protoTokens(src)
	set := map[string]bool{}
	add := func(s string) {
		if s != "" {
			set[s] = true
		}
	}
	addType := func(name string) {
		add(name)
		add(name + "Kt")
		add(name + "OrBuilder")
		add(lowerFirst(name))
		add(name + "Dsl")
	}
	addField := func(name string) {
		camel := protoCamel(name)
		up := upperFirst(camel)
		add(camel)
		add(name)
		add(up)
		for _, p := range []string{"get", "set", "has", "clear", "add", "addAll", "put", "putAll", "remove", "contains", "mutable"} {
			add(p + up)
		}
		for _, s := range []string{"List", "Map", "Count", "Value", "Bytes", "OrBuilder", "ValueList", "ValueMap", "OrDefault", "OrThrow", "Case"} {
			add(camel + s)
			add("get" + up + s)
			add("set" + up + s)
		}
		for _, s := range []string{"Value", "Bytes", "Builder", "OrBuilder", "List", "Map", "Count"} {
			add("add" + up + s)
			add("put" + up + s)
			add("clear" + up + s)
		}
	}
	// stack of block kinds: "message", "enum", "oneof", "other"
	var stack []string
	var stmt []string
	flush := func() {
		defer func() { stmt = stmt[:0] }()
		if len(stmt) == 0 || len(stack) == 0 {
			return
		}
		switch stmt[0] {
		case "option", "reserved", "extensions", "syntax", "package", "import", "extend":
			return
		}
		eq := -1
		for i, t := range stmt {
			if t == "=" {
				eq = i
				break
			}
		}
		if eq <= 0 {
			return
		}
		name := stmt[eq-1]
		if !isProtoIdent(name) {
			return
		}
		if stack[len(stack)-1] == "enum" {
			add(name)
			add(name + "_VALUE")
			return
		}
		addField(name)
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch t {
		case ";":
			flush()
		case "{":
			kind, name := "other", ""
			if len(stmt) >= 2 {
				switch stmt[0] {
				case "message", "enum", "service", "oneof":
					kind, name = stmt[0], stmt[1]
				}
			}
			switch kind {
			case "message", "service":
				addType(name)
				add(name + "Kt")
				add("Builder")
				kind = "message"
			case "enum":
				addType(name)
				add("UNRECOGNIZED")
			case "oneof":
				add(protoCamel(name))
				add(upperFirst(protoCamel(name)) + "Case")
				add("get" + upperFirst(protoCamel(name)) + "Case")
				add("clear" + upperFirst(protoCamel(name)))
			}
			stack = append(stack, kind)
			stmt = stmt[:0]
		case "}":
			flush()
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		default:
			stmt = append(stmt, t)
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	return out
}

func isProtoIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// protoCamel converts snake_case to lowerCamelCase (as protoc does for Java accessors).
func protoCamel(s string) string {
	var b strings.Builder
	up := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' {
			up = true
			continue
		}
		if up && c >= 'a' && c <= 'z' {
			c -= 32
		}
		up = false
		b.WriteByte(c)
	}
	return b.String()
}

// protoTokens splits proto source into identifiers (dotted names kept whole) and
// punctuation, dropping comments and string literals.
func protoTokens(src string) []string {
	var out []string
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return out
			}
			i += end + 4
		case c == '"' || c == '\'':
			i++
			for i < len(src) && src[i] != c {
				if src[i] == '\\' {
					i++
				}
				i++
			}
			i++
			out = append(out, "\"\"")
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-':
			j := i
			for j < len(src) && (src[j] == '_' || src[j] == '.' || src[j] == '-' || src[j] >= 'a' && src[j] <= 'z' ||
				src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9') {
				j++
			}
			out = append(out, src[i:j])
			i = j
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		default:
			out = append(out, string(c))
			i++
		}
	}
	return out
}
