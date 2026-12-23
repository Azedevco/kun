package analysis

import (
	"strings"
	"testing"
)

func nfProblems(src string) []string {
	var out []string
	for _, p := range callProblems(src) {
		if strings.HasPrefix(p, "FUNCTION_EXPECTED") || strings.HasPrefix(p, "ARGUMENT_TYPE_MISMATCH") {
			out = append(out, p)
		}
	}
	return out
}

func nfExpect(t *testing.T, src string, n int) []string {
	t.Helper()
	got := nfProblems(src)
	if len(got) != n {
		t.Errorf("source:\n%s\ngot %d problems, want %d:\n  %s", src, len(got), n, strings.Join(got, "\n  "))
	}
	return got
}

func TestInvokeNonFunctionPositive(t *testing.T) {
	got := nfExpect(t, `package p
fun Screen(onBack: Unit) {
    onBack()
}
`, 1)
	if len(got) == 1 && !strings.Contains(got[0], "Expression 'onBack' of type 'Unit' cannot be invoked as a function. Function 'invoke()' is not found") {
		t.Errorf("message: %s", got[0])
	}
	nfExpect(t, "package p\nfun f(s: String) { s() }\n", 1)
	nfExpect(t, "package p\ndata class Cfg(val a: Int)\nfun f(c: Cfg) { c() }\n", 1)
	nfExpect(t, "package p\nclass H { val cb: Unit = Unit\n fun run() { cb() } }\n", 1)
	nfExpect(t, "package p\nfun f() { val n: Int = 3\n n() }\n", 1)
}

func TestInvokeNonFunctionNegative(t *testing.T) {
	nfExpect(t, "package p\nfun f(cb: () -> Unit) { cb() }\n", 0)
	nfExpect(t, "package p\nfun f(cb: (() -> Unit)?) { cb?.invoke() }\n", 0)
	nfExpect(t, "package p\nfun <T> f(x: T) { x() }\n", 0)
	nfExpect(t, "package p\nclass Op { operator fun invoke() {} }\nfun f(o: Op) { o() }\n", 0)
	nfExpect(t, "package p\nclass Op\noperator fun Op.invoke() {}\nfun f(o: Op) { o() }\n", 0)
	nfExpect(t, "package p\ntypealias CB = () -> Unit\nfun f(cb: CB) { cb() }\n", 0)
	nfExpect(t, "package p\nfun onBack() {}\nfun f(onBack: Unit) { onBack() }\n", 0)
	nfExpect(t, "package p\nfun f(x: Mystery) { x() }\n", 0)
	nfExpect(t, "package p\nfun f(x: Any) { x() }\n", 0)
	nfExpect(t, "package p\nclass B { operator fun invoke() {} }\nclass D : B()\nfun f(d: D) { d() }\n", 0)
}

func TestLambdaToNonFunctionParam(t *testing.T) {
	got := nfExpect(t, `package p
fun Screen(onBack: Unit) {}
fun use() {
    Screen() { println() }
}
`, 1)
	if len(got) == 1 && !strings.Contains(got[0], "Argument type mismatch: actual type is '() -> Unit', but 'Unit' was expected.") {
		t.Errorf("message: %s", got[0])
	}
	nfExpect(t, "package p\nfun Take(onBack: Unit) {}\nfun use() { Take(onBack = { println() }) }\n", 1)
	nfExpect(t, "package p\ndata class Cfg(val a: Int)\nfun Take(c: Cfg) {}\nfun use() { Take({ 1 }) }\n", 1)
	nfExpect(t, "package p\nfun Take(s: String) {}\nfun use() { Take() { 1 } }\n", 1)
}

func TestLambdaToNonFunctionParamNegative(t *testing.T) {
	nfExpect(t, "package p\nfun Take(f: () -> Unit) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun Take(f: (Int) -> Unit) {}\nfun use() { Take() { x -> } }\n", 0)
	nfExpect(t, "package p\nfun Take(f: Any) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun Take(f: Any?) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun <T> Take(f: T) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun interface Cb { fun run() }\nfun Take(f: Cb) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\ninterface Cb { fun run() }\nfun Take(f: Cb) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\ntypealias CB = () -> Unit\nfun Take(f: CB) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun Take(f: Runnable) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun Take(f: Mystery) {}\nfun use() { Take() { } }\n", 0)
	nfExpect(t, "package p\nfun Take(f: String) {}\nfun Take(f: () -> Unit) {}\nfun use() { Take() { } }\n", 0)
}
