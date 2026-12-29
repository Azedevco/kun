package kotlin

import (
	"strings"
	"testing"
)

// kotlinconf-app: a parameter default that calls a function with explicit type arguments and a
// trailing lambda; the comma between the type arguments does not end the parameter.
func TestDefaultValueWithTypeArguments(t *testing.T) {
	src := `package a

fun screen(
    id: Int,
    vm: Vm =
        make<Vm, Vm.Factory> {
            create(id)
        },
    other: Int = pick<Map<String, Int>, Int>(1, 2),
) {
    println(vm)
}

fun screen2(vm: Vm = make<Vm, Vm.Factory> { create(1) }, x: Boolean = a < b, y: Boolean = c > d) {}
`
	f := Parse(src, false)
	for _, e := range f.Errors {
		t.Errorf("unexpected error %q at %q", e.Msg, src[e.Start:min(len(src), e.End+12)])
	}
	var params []string
	f.Walk(func(d *Decl) bool {
		if d.Kind == KindParameter {
			params = append(params, d.Name)
		}
		return true
	})
	want := []string{"id", "vm", "other", "vm", "x", "y"}
	if len(params) != len(want) {
		t.Fatalf("params = %v, want %v", params, want)
	}
	for i := range want {
		if params[i] != want[i] {
			t.Errorf("params = %v, want %v", params, want)
			break
		}
	}
}

// KoinPlugin.kt: the trailing lambda can start on the line after the call's arguments.
func TestTrailingLambdaAfterNewline(t *testing.T) {
	const initializer = `mk(
        name = "Koin",
        c = { Cfg() })
    {
        name = "x"
    }`
	src := "val koin =\n    " + initializer + "\nval next = 1"
	f := Parse(src, false)
	if len(f.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", f.Errors)
	}
	if len(f.Decls) != 2 || f.Decls[0].Name != "koin" || f.Decls[1].Name != "next" {
		t.Fatalf("property declarations = %v", f.Decls)
	}
	d := f.Decls[0]
	if d.Initializer != initializer || src[d.BodyStart:d.BodyEnd] != initializer {
		t.Errorf("initializer = %q, body = %q, want %q", d.Initializer, src[d.BodyStart:d.BodyEnd], initializer)
	}
}

func TestTrailingLambdaNeedsCallArguments(t *testing.T) {
	for _, init := range []string{"(value)", "items[0]", "mk();", "if (flag) (value)"} {
		src := "val x = " + init + "\n{ work() }"
		f := Parse(src, false)
		if len(f.Errors) == 0 {
			t.Errorf("expected a separate top-level block after %q", init)
		}
	}
}

// kotlinconf-app: a newline after the name of an infix function continues the expression.
func TestInfixCallContinuesAfterNewline(t *testing.T) {
	src := `package a

val spec =
    fadeIn(animationSpec = tween(220)) togetherWith
            fadeOut(animationSpec = tween(90))

val p = a to b
val q = 1

fun f() {
    if (x) value
    g()
}
`
	f := Parse(src, false)
	for _, e := range f.Errors {
		t.Errorf("unexpected error %q at %q", e.Msg, src[e.Start:min(len(src), e.End+12)])
	}
	var names []string
	for _, d := range f.Decls {
		names = append(names, d.Name)
	}
	if len(names) != 4 || names[0] != "spec" || names[1] != "p" || names[2] != "q" || names[3] != "f" {
		t.Errorf("top-level decls = %v", names)
	}
	if got := f.Decls[0].Initializer; !strings.Contains(got, "fadeOut") {
		t.Errorf("spec initializer = %q, want the whole infix expression", got)
	}
}
