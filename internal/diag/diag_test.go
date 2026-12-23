package diag

import (
	"reflect"
	"strings"
	"testing"
)

func parse(s string) []Diagnostic {
	var p Parser
	for _, l := range strings.Split(s, "\n") {
		p.Line(l)
	}
	return p.Diagnostics()
}

func TestDiagnostics(t *testing.T) {
	for name, c := range map[string]struct {
		in   string
		want []Diagnostic
	}{
		"kotlin, repeated by a second target": {
			"> Task :app:compileDebugKotlin FAILED\ne: file:///w/My%20App/A.kt:12:5 Unresolved reference 'x'.\ne: file:///w/My%20App/A.kt:12:5 Unresolved reference 'x'.\nw: file:///w/B.kt:1:2 'f' is deprecated.",
			[]Diagnostic{{"/w/My App/A.kt", 12, 5, "error", "Unresolved reference 'x'."}, {"/w/B.kt", 1, 2, "warning", "'f' is deprecated."}},
		},
		"errors come first": {
			"w: file:///B.kt:1:2 old\ne: file:///A.kt:3:4 bad",
			[]Diagnostic{{"/A.kt", 3, 4, "error", "bad"}, {"/B.kt", 1, 2, "warning", "old"}},
		},
		"candidates on the next lines": {
			"e: file:///A.kt:3:4 None of the following candidates is applicable:\nfun f(a: Int): Unit\nfun f(a: String): Unit\n\n> Task :x",
			[]Diagnostic{{"/A.kt", 3, 4, "error", "None of the following candidates is applicable:\nfun f(a: Int): Unit\nfun f(a: String): Unit"}},
		},
		"old kotlin":          {"e: /w/A.kt: (3, 9): Unresolved reference: x", []Diagnostic{{"/w/A.kt", 3, 9, "error", "Unresolved reference: x"}}},
		"build script":        {"e: file:///w/build.gradle.kts:7:1: Unresolved reference 'foo'.", []Diagnostic{{"/w/build.gradle.kts", 7, 1, "error", "Unresolved reference 'foo'."}}},
		"windows":             {`e: C:\w\A.kt:3:9 bad`, []Diagnostic{{`C:\w\A.kt`, 3, 9, "error", "bad"}}},
		"javac with caret":    {"/w/A.java:5: error: ';' expected\n        int x = 1\n                 ^\n1 error", []Diagnostic{{"/w/A.java", 5, 18, "error", "';' expected"}}},
		"aapt":                {"ERROR: /w/res/values/strings.xml:5:9: AAPT: error: resource string/x not found.", []Diagnostic{{"/w/res/values/strings.xml", 5, 9, "error", "resource string/x not found."}}},
		"compiler, no place":  {"e: java.lang.OutOfMemoryError: heap", []Diagnostic{{"", 0, 0, "error", "java.lang.OutOfMemoryError: heap"}}},
		"nothing":             {"> Task :app:compileDebugKotlin\nBUILD SUCCESSFUL in 1s", nil},
		"groovy build script": {"* Where:\nBuild file '/w/app/build.gradle' line: 12\n\n* What went wrong:\nCould not find method x()\n\n* Try:\n> Run", []Diagnostic{{"/w/app/build.gradle", 12, 0, "error", "Could not find method x()"}}},
	} {
		if got := parse(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, c.want)
		}
	}
}

func TestFormat(t *testing.T) {
	d := Diagnostic{"/a/B.kt", 3, 0, "error", "one\ntwo"}
	if got := d.String(); got != "/a/B.kt:3:1: error: one\n    two" {
		t.Error(got)
	}
}

func TestFailure(t *testing.T) {
	var p Parser
	for _, l := range strings.Split("FAILURE: Build failed with an exception.\n\n* What went wrong:\nExecution failed for task ':app:installDebug'.\n> INSTALL_FAILED_INSUFFICIENT_STORAGE\n\n* Try:\n> Run with --info", "\n") {
		p.Line(l)
	}
	if got := p.Failure(); got != "Execution failed for task ':app:installDebug'.\n> INSTALL_FAILED_INSUFFICIENT_STORAGE" {
		t.Error(got)
	}
}
