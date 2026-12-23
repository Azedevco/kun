package analysis

import (
	"strings"
	"testing"
)

// Tests for the typing improvements found by the mutation test (internal/lsp/mutate_test.go):
// each case has a misspelled member or name that must be reported and a valid one that must not.

func checkFiles(t *testing.T, srcs map[string]string, main string, want ...string) {
	t.Helper()
	w := New()
	for name, src := range srcs {
		if name != main {
			loadSrc(w, name, src)
		}
	}
	f := loadSrc(w, main, srcs[main])
	if got := flaggedNames(w, f); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("flagged %v, want %v", got, want)
	}
}

const connDecls = `
package p
class Conn { fun disconnect() {} }
open class Base
fun mk(): Base = Base()
class Box<T>(val v: T) : Iterable<T>
`

func TestCertainCastInitializer(t *testing.T) {
	check(t, connDecls+`
fun f() {
    val c = mk() as Conn
    c.disconnect()
    c.disconnectQz()
}`, "disconnectQz")
}

func TestCertainElvisInitializer(t *testing.T) {
	check(t, connDecls+`
fun f(x: Conn?) {
    val c = x ?: return
    c.disconnect()
    c.zork()
}
fun g(x: Conn?) {
    val c = x ?: Conn()
    c.disconnect()
    c.zork2()
}
fun h(x: Conn?, y: Base) {
    val c = x ?: y
    c.anything()
}`, "zork", "zork2")
}

func TestForLoopVariableType(t *testing.T) {
	check(t, connDecls+`
fun f(b: Box<Conn>) {
    for (c in b) {
        c.disconnect()
        c.zork()
    }
}`, "zork")
}

func TestVarargElementBinding(t *testing.T) {
	check(t, connDecls+`
fun <T> pick(vararg xs: T): T = xs[0]
fun f() {
    val c = pick(Conn(), Conn())
    c.disconnect()
    c.zork()
    val d = pick(Conn(), Base())
    d.anything()
}`, "zork")
}

func TestMostSpecificExtensionWins(t *testing.T) {
	check(t, `
package p
open class A
class B : A() { fun bm() {} }
fun A.name(): A = this
fun B.name(): B = this
fun f(b: B) {
    b.name().bm()
    b.name().zork()
}`, "zork")
}

func TestLambdaWithoutReceiverWhenCalleeUnknown(t *testing.T) {
	check(t, `
package p
class Unk
fun Unk.each(block: (Int) -> Unit) {}
fun Unk.build(block: Unk.() -> Unit) {}
val ok = 1
fun f(u: Unknown) {
    u.each { ok; zork }
    u.build { zork2 }
}`, "Unknown", "zork")
}

func TestImplicitReceiverLambdaAddsNothing(t *testing.T) {
	check(t, `
package p
fun <T, R> T.runIt(block: T.() -> R): R = block()
fun <R> runIt(block: () -> R): R = block()
class K {
    fun m() {}
    fun n() { runIt { m(); zork() } }
}`, "zork")
}

func TestOverloadChosenByArgumentType(t *testing.T) {
	check(t, `
package p
class Bag<T>
class Item { val code = 1 }
class Grid { fun items(count: Int, f: (Int) -> Unit) {} }
fun <T> Grid.items(xs: Bag<T>, f: (T) -> Unit) {}
fun f(g: Grid, b: Bag<Item>) {
    g.items(b) { x -> x.code; x.zork() }
}`, "zork")
}

func TestAssignmentToUnknownName(t *testing.T) {
	check(t, `
package p
fun foo(bar: Int) {}
fun f() {
    var a = 1
    a = 2
    azz = 3
    foo(bar = 1)
    foo(qux = 1)
}`, "azz")
}

func TestPlatformClassPreferredOverBundledStub(t *testing.T) {
	w := New()
	loadSrc(w, "jl.kt", "package java.util\nclass ArrayList<E> { fun add(e: E) {} }\n")
	cands, ok := w.NewResolver().classCandidates("ArrayList")
	if !ok || len(cands) != 1 || w.PackageOf(cands[0].File) != "java.util" {
		t.Errorf("ArrayList candidates = %v, want only java.util.ArrayList", cands)
	}
}

func TestQualifiedTypeInIsCheck(t *testing.T) {
	check(t, `
package p
class Outer { class Inner }
fun f(x: Any) {
    if (x is Outer.Inner) {}
    if (x is Outer.InnerQz) {}
}`, "InnerQz")
}

func TestJavaAccessorIsSyntheticProperty(t *testing.T) {
	check(t, `
package p
class J { fun getName(): String = ""; fun setSize(n: Int) {} }
fun f(j: J) {
    j.name
    j.size
    j.nameQz
}`, "nameQz")
}

func TestReceiverTypeScopedToDeclaringFile(t *testing.T) {
	checkFiles(t, map[string]string{
		"a.kt": "package a\nclass Item { fun real() {} }\nclass Holder(val item: Item)\n",
		"b.kt": "package b\nclass Outer { annotation class Item }\n",
		"c.kt": `package c
import a.Holder
fun f(h: Holder) {
    h.item.real()
    h.item.zork()
}`}, "c.kt", "zork")
}
