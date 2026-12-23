package classfile

import "testing"

func annNames(as []Annotation) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Type)
	}
	return out
}

func hasAnn(as []Annotation, typ string) (Annotation, bool) {
	for _, a := range as {
		if a.Type == typ {
			return a, true
		}
	}
	return Annotation{}, false
}

// TestAnnotationsReal checks that binary-retention Kotlin annotations (opt-in markers) are read
// from a real Material 3 class file: the marker class itself, a function and its JVM mapping.
func TestAnnotationsReal(t *testing.T) {
	m3 := cachedJar(t, m3Glob)
	marker := load(t, m3, "androidx/compose/material3/ExperimentalMaterial3Api.class")
	a, ok := hasAnn(marker.Annotations, "kotlin/RequiresOptIn")
	if !ok {
		t.Fatalf("marker annotations = %v", annNames(marker.Annotations))
	}
	// the level defaults to ERROR and is not recorded when left out
	if l := a.Arg("level"); l != "" && l != "ERROR" {
		t.Errorf("level = %q, want ERROR", l)
	}
	if a.Arg("message") == "" {
		t.Errorf("no message: %v", a.Args)
	}
	c := load(t, m3, "androidx/compose/material3/AppBarKt.class")
	p, err := DecodePackage(c.Kotlin)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fn := range p.Functions {
		if fn.Name != "TopAppBar" {
			continue
		}
		for _, m := range c.Methods {
			if m.Name == fn.JvmName && (fn.JvmDesc == "" || m.Desc == fn.JvmDesc) {
				if _, ok := hasAnn(m.Annotations, "androidx/compose/material3/ExperimentalMaterial3Api"); ok {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("no TopAppBar overload carries @ExperimentalMaterial3Api")
	}
}

func TestAnnotationsWarningLevel(t *testing.T) {
	jar := cachedJar(t, "maven/org/jetbrains/kotlinx/kotlinx-coroutines-core-jvm/1.10.2/kotlinx-coroutines-core-jvm-1.10.2.jar")
	c := load(t, jar, "kotlinx/coroutines/ExperimentalCoroutinesApi.class")
	a, ok := hasAnn(c.Annotations, "kotlin/RequiresOptIn")
	if !ok || a.Arg("level") != "WARNING" {
		t.Fatalf("annotations = %v %v", annNames(c.Annotations), a.Args)
	}
}
