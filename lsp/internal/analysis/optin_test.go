package analysis

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/deps"
	"github.com/Azedevco/KotlineLSP/internal/library"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

const optInLib = `package lib

@RequiresOptIn(message = "Tooling API is experimental.", level = RequiresOptIn.Level.ERROR)
annotation class ExperimentalTool

@RequiresOptIn(level = RequiresOptIn.Level.WARNING)
annotation class SoftTool

@ExperimentalTool
fun risky(x: Int) {}

@SoftTool
fun soft() {}

fun fine() {}

// every overload is marked
@ExperimentalTool
fun both(a: Int) {}
@ExperimentalTool
fun both(a: String) {}

// only one overload is marked: the call may mean the other one
@ExperimentalTool
fun mixed(a: Int) {}
fun mixed(a: String) {}

@ExperimentalTool
class Gadget(val n: Int) {
    fun go() {}
}

class Holder {
    @ExperimentalTool
    fun member() {}
}
`

func optInProblems(global []string, all bool, srcs ...string) []string {
	w := New()
	w.SetGlobalOptIns(global, all)
	var f *File
	for i, s := range srcs {
		f = w.Update(text.New("file:///t"+string(rune('a'+i))+".kt", 1, s), true)
	}
	var out []string
	for _, p := range w.NewResolver().OptInChecks(f, false) {
		out = append(out, p.Code+": "+f.Doc.Text[p.Start:p.End]+" | "+p.Message)
	}
	sort.Strings(out)
	return out
}

func expectOptIn(t *testing.T, src string, want ...string) {
	t.Helper()
	expectOptInGlobal(t, nil, false, src, want...)
}

func expectOptInGlobal(t *testing.T, global []string, all bool, src string, want ...string) {
	t.Helper()
	got := optInProblems(global, all, optInLib, src)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("source:\n%s\ngot:\n  %s\nwant:\n  %s", src, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestOptInReported(t *testing.T) {
	const head = "package app\nimport lib.*\n"
	expectOptIn(t, head+"fun u() { risky(1) }",
		"OPT_IN_USAGE_ERROR: risky | Tooling API is experimental.")
	// WARNING level
	expectOptIn(t, head+"fun u() { soft() }",
		"OPT_IN_USAGE: soft | This declaration needs opt-in. Its usage must be marked with '@lib.SoftTool' or '@OptIn(lib.SoftTool::class)'")
	// an explicit import works too, and every overload being marked is enough
	expectOptIn(t, "package app\nimport lib.both\nfun u() { both(1); both(\"s\") }",
		"OPT_IN_USAGE_ERROR: both | Tooling API is experimental.", "OPT_IN_USAGE_ERROR: both | Tooling API is experimental.")
	// a marked class: its constructor and members
	expectOptIn(t, head+"fun u() { val g = Gadget(1); g.go() }",
		"OPT_IN_USAGE_ERROR: Gadget | Tooling API is experimental.", "OPT_IN_USAGE_ERROR: go | Tooling API is experimental.")
	// members of an unmarked class
	expectOptIn(t, head+"fun u(h: Holder) { h.member() }",
		"OPT_IN_USAGE_ERROR: member | Tooling API is experimental.")
}

func TestOptInCovered(t *testing.T) {
	const head = "package app\nimport lib.*\n"
	for name, src := range map[string]string{
		"function":      head + "@OptIn(ExperimentalTool::class)\nfun u() { risky(1) }",
		"class":         head + "@OptIn(ExperimentalTool::class)\nclass C { fun u() { risky(1) } }",
		"property":      head + "class C {\n @OptIn(ExperimentalTool::class)\n val v: Unit = risky(1)\n}",
		"file":          "@file:OptIn(ExperimentalTool::class)\n" + head + "fun u() { risky(1) }",
		"multiple args": head + "@OptIn(SoftTool::class, ExperimentalTool::class)\nfun u() { risky(1) }",
		"qualified":     head + "@OptIn(lib.ExperimentalTool::class)\nfun u() { risky(1) }",
		"propagation":   head + "@ExperimentalTool\nfun u() { risky(1) }",
		"propagate cls": head + "@ExperimentalTool\nclass C { fun u() { risky(1) } }",
		"statement":     head + "fun u() {\n @OptIn(ExperimentalTool::class)\n val x = risky(1)\n}",
		"statement lam": head + "fun u() {\n @OptIn(ExperimentalTool::class)\n val x = run {\n  risky(1)\n }\n}",
		"suppress":      head + "@Suppress(\"OPT_IN_USAGE_ERROR\")\nfun u() { risky(1) }",
		"alias":         "package app\nimport lib.ExperimentalTool as Exp\nimport lib.risky\n@OptIn(Exp::class)\nfun u() { risky(1) }",
		"use-site":      head + "@get:OptIn(ExperimentalTool::class)\nfun u() { risky(1) }",
		"marked class":  head + "@OptIn(ExperimentalTool::class)\nfun u() { Gadget(1).go() }",
		"nested":        head + "fun outer() {\n @OptIn(ExperimentalTool::class)\n fun inner() { risky(1) }\n}",
	} {
		if got := optInProblems(nil, false, optInLib, src); len(got) != 0 {
			t.Errorf("%s: unexpected %v\n%s", name, got, src)
		}
	}
	// opting in to another marker does not help
	expectOptIn(t, head+"@OptIn(SoftTool::class)\nfun u() { risky(1) }",
		"OPT_IN_USAGE_ERROR: risky | Tooling API is experimental.")
}

func TestOptInStaysSilentWhenUnsure(t *testing.T) {
	const head = "package app\nimport lib.*\n"
	// the other overload is not marked
	expectOptIn(t, head+"fun u() { mixed(1) }")
	// a local function / parameter of that name wins
	expectOptIn(t, head+"fun u() { fun risky(x: Int) {}; risky(1) }")
	expectOptIn(t, head+"fun u(risky: (Int) -> Unit) { risky(1) }")
	// not imported: another `risky` could be meant
	expectOptIn(t, "package app\nfun u() { risky(1) }")
	// unmarked callee
	expectOptIn(t, head+"fun u() { fine() }")
	// imports and annotations are not uses
	expectOptIn(t, "package app\nimport lib.risky\nimport lib.ExperimentalTool\n@ExperimentalTool\nfun u() {}")
	// callable reference and declarations
	expectOptIn(t, head+"fun u() { val r = ::risky }\nfun risky2() {}")
}

func TestOptInGradleGlobal(t *testing.T) {
	const head = "package app\nimport lib.*\n"
	src := head + "fun u() { risky(1); soft() }"
	expectOptInGlobal(t, []string{"lib.ExperimentalTool"}, false, src,
		"OPT_IN_USAGE: soft | This declaration needs opt-in. Its usage must be marked with '@lib.SoftTool' or '@OptIn(lib.SoftTool::class)'")
	expectOptInGlobal(t, []string{"lib.ExperimentalTool", "lib.SoftTool"}, false, src)
	// unreadable build opt-ins: everything is considered opted in
	expectOptInGlobal(t, nil, true, src)
}

// TestOptInMaterial3 runs the checks against stubs generated from the real Material 3 jar.
func TestOptInMaterial3(t *testing.T) {
	m, _ := filepath.Glob(filepath.Join(deps.CacheDir(), "maven/androidx/compose/material3/material3-android/1.4.0/*.classes.jar"))
	if len(m) == 0 {
		t.Skip("material3 1.4.0 not cached")
	}
	pkgs, err := library.Generate(m[0])
	if err != nil {
		t.Fatal(err)
	}
	var srcs []LibSource
	for _, p := range pkgs {
		srcs = append(srcs, LibSource{Path: "/lib/" + p.Name + ".kt", Source: p.Source})
	}
	run := func(src string) []string {
		w := New()
		w.SetLibraries(srcs)
		f := w.Update(text.New("file:///app.kt", 1, src), true)
		var out []string
		for _, p := range w.NewResolver().OptInChecks(f, false) {
			out = append(out, p.Code+": "+f.Doc.Text[p.Start:p.End]+" | "+p.Message)
		}
		return out
	}
	const head = "package app\nimport androidx.compose.material3.*\n"
	got := run(head + "fun u() { val s = rememberBottomSheetScaffoldState() }")
	want := "OPT_IN_USAGE_ERROR: rememberBottomSheetScaffoldState | This material API is experimental and is likely to change or to be removed in the future."
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %v, want [%s]", got, want)
	}
	for _, src := range []string{
		"@OptIn(ExperimentalMaterial3Api::class)\nfun u() { val s = rememberBottomSheetScaffoldState() }",
		"@ExperimentalMaterial3Api\nfun u() { val s = rememberBottomSheetScaffoldState() }",
		"@OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)\nfun u() { val s = rememberBottomSheetScaffoldState() }",
		"@file:OptIn(ExperimentalMaterial3Api::class)\n",
	} {
		if strings.HasPrefix(src, "@file") {
			src += "package app\nimport androidx.compose.material3.*\nfun u() { val s = rememberBottomSheetScaffoldState() }"
			if g := run(src); len(g) != 0 {
				t.Errorf("file opt-in: %v", g)
			}
			continue
		}
		if g := run(head + src); len(g) != 0 {
			t.Errorf("%s: unexpected %v", src, g)
		}
	}
	// the stable TopAppBar overload is the only visible one: no report
	if g := run(head + "fun u() { TopAppBar(title = {}) }"); len(g) != 0 {
		t.Errorf("TopAppBar: %v", g)
	}
}
