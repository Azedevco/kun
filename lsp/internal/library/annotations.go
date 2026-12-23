package library

import (
	"strings"

	"github.com/Azedevco/KotlineLSP/internal/classfile"
)

// Annotations are emitted into stubs only when they may be opt-in markers (annotation classes
// annotated @RequiresOptIn), which the analysis uses to report missing opt-ins. A marker is
// recognised exactly when its class is in the same jar, and by name when it lives in another
// jar (the analysis re-checks the marker's own @RequiresOptIn, so a false guess is harmless).

func isRequiresOptIn(typ string) bool {
	return typ == "kotlin/RequiresOptIn" || typ == "androidx/annotation/RequiresOptIn"
}

// markerNameHints are fragments of the simple names of opt-in markers.
var markerNameHints = []string{"Experimental", "Delicate", "Internal", "Unstable", "Restricted", "Obsolete",
	"Preview", "Beta", "Alpha", "Unsafe", "Incubating"}

func looksLikeMarker(typ string) bool {
	simple := typ[strings.LastIndexAny(typ, "/$")+1:]
	if strings.HasSuffix(simple, "Api") {
		return true
	}
	for _, h := range markerNameHints {
		if strings.Contains(simple, h) {
			return true
		}
	}
	return false
}

// fqAnnotation renders an annotation class's internal name as a dotted name.
func fqAnnotation(typ string) string {
	return strings.NewReplacer("/", ".", "$", ".").Replace(typ)
}

// annotations renders the marker-relevant annotations as a prefix ("@a.B @c.D ") for a declaration.
func (w *stubWriter) annotations(as []classfile.Annotation) string {
	var b strings.Builder
	seen := map[string]bool{}
	for _, a := range as {
		if seen[a.Type] {
			continue
		}
		switch {
		case isRequiresOptIn(a.Type):
			b.WriteString("@" + fqAnnotation(a.Type))
			var args []string
			if m := a.Arg("message"); m != "" {
				args = append(args, "message = "+kotlinString(m))
			}
			if l := a.Arg("level"); l == "WARNING" || l == "ERROR" {
				args = append(args, "level = "+l)
			}
			if len(args) > 0 {
				b.WriteString("(" + strings.Join(args, ", ") + ")")
			}
			b.WriteByte(' ')
		case w.markers[a.Type] || looksLikeMarker(a.Type):
			b.WriteString("@" + fqAnnotation(a.Type) + " ")
		default:
			continue
		}
		seen[a.Type] = true
	}
	return b.String()
}

// findMethod returns the annotations of the compiled method a Kotlin function maps to.
func findMethod(ms []classfile.Member, name, desc string) []classfile.Annotation {
	var found []classfile.Annotation
	n := 0
	for _, m := range ms {
		if m.Name != name || (desc != "" && m.Desc != desc) {
			continue
		}
		found = m.Annotations
		n++
	}
	if n == 1 {
		return found
	}
	if n > 1 {
		// ambiguous without a descriptor: only trust annotations all candidates agree on
		var common []classfile.Annotation
		first := true
		for _, m := range ms {
			if m.Name != name || (desc != "" && m.Desc != desc) {
				continue
			}
			if first {
				common, first = m.Annotations, false
				continue
			}
			var keep []classfile.Annotation
			for _, a := range common {
				for _, b := range m.Annotations {
					if a.Type == b.Type {
						keep = append(keep, a)
						break
					}
				}
			}
			common = keep
		}
		return common
	}
	return nil
}

func (w *stubWriter) methodAnnotations(fn classfile.Function) []classfile.Annotation {
	if w.methods == nil {
		return nil
	}
	return findMethod(w.methods, fn.JvmName, fn.JvmDesc)
}

func (w *stubWriter) propertyAnnotationList(p classfile.Property) []classfile.Annotation {
	if w.methods == nil {
		return nil
	}
	name := p.AnnotationsMethod
	if name == "" {
		if p.Name == "" {
			return nil
		}
		name = "get" + strings.ToUpper(p.Name[:1]) + p.Name[1:] + "$annotations"
	}
	return findMethod(w.methods, name, "")
}

// hiddenAnnotations reports @Deprecated(level = HIDDEN) among as: such declarations are invisible
// to Kotlin callers (kept only for binary compatibility).
func hiddenAnnotations(as []classfile.Annotation) bool {
	for _, a := range as {
		if a.Type == "kotlin/Deprecated" && a.Arg("level") == "HIDDEN" {
			return true
		}
	}
	return false
}

// kotlinString renders s as a single-line Kotlin string literal.
func kotlinString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\', '$':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
