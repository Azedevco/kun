package analysis

import "testing"

const asDecls = `package p
import java.io.Closeable
open class Base { var inherited: Int = 0
    companion object { var shared = 1 } }
class Holder(var ctorProp: Int)
var topLevel = 0
`

func TestAssignUndeclared(t *testing.T) {
	check(t, asDecls+`fun f(s: String) {
    text = s.trim()
}`, "text")
	check(t, asDecls+`fun f(s: String) {
    text += s
}`, "text")
	check(t, asDecls+`fun f(s: String) {
    if (s.isEmpty()) {
        text = "a"
    }
}`, "text")
	check(t, asDecls+`fun f() {
    val a = 1; text = a
}`, "text")
	check(t, asDecls+`fun f(list: List<Int>) {
    list.forEach { x ->
        text = x
    }
}`, "text")
	check(t, asDecls+`class C {
    fun g() {
        text = 1
    }
}`, "text")
}

func TestAssignDeclaredNegatives(t *testing.T) {
	// locals, parameters, members, inherited members, companions, top-level
	check(t, asDecls+`fun f() {
    var text = ""
    text = "a"
    text += "b"
}`)
	check(t, asDecls+`fun f(p: Int) {
    var q = p
    q = 2
    topLevel = 3
}`)
	check(t, asDecls+`class C : Base() {
    var own = 0
    fun g(h: Holder) {
        own = 1
        inherited = 2
        shared = 3
        h.ctorProp = 4
    }
}`)
	check(t, asDecls+`class C(var prop: Int) {
    fun g() {
        prop = 1
    }
}`)
	check(t, asDecls+`class C {
    var x: Int = 0
        set(value) {
            field = value
        }
    fun g(list: List<Int>) {
        for (i in list) { x = i }
        list.forEach { it2 -> x = it2 }
        list.map { x = it }
    }
}`)
	// destructuring, catch, lambda parameters, loop variables
	check(t, asDecls+`fun f(pairs: List<Pair<Int, Int>>) {
    var n = 0
    for ((a, b) in pairs) { n = a + b }
    try { n = 1 } catch (e: Exception) { n = 2 }
}`)
	// an extension function assigns to members of its receiver
	check(t, asDecls+`fun Holder.bump() {
    ctorProp = 5
}`)
}

func TestAssignNotAStatement(t *testing.T) {
	// named arguments and default values are not assignments
	check(t, asDecls+`fun take(text: String = "") {}
fun f() {
    take(text = "a")
    take(
        text = "b"
    )
}`)
	// annotation arguments
	check(t, asDecls+`annotation class Ann(val text: String)
@Ann(text = "x")
fun f() {}`)
	// class body property declarations and constructor-call named args
	check(t, asDecls+`class D(val z: Int) {
    val q = 1
}
fun f() { D(z = 1) }`)
	// a builder lambda whose receiver is unknown may supply the name
	check(t, asDecls+`fun <T> build(block: T.() -> Unit) {}
fun f() {
    build<Holder> {
        ctorProp = 1
    }
    with(Holder(1)) {
        ctorProp = 2
    }
}`)
}

const fvDecls = `package p
class User(val name: String, val nick: String?)
class Order(val id: Int)
fun maybe(): String? = null
fun mkUser(): User = User("a", null)
`

func fvCount(t *testing.T, src string) int {
	t.Helper()
	n := 0
	for _, p := range callProblems(fvDecls + src) {
		if len(p) > 22 && p[:22] == "ARGUMENT_TYPE_MISMATCH" {
			n++
		}
	}
	return n
}

func TestFunctionValueArgs(t *testing.T) {
	pos := []string{
		`fun f(s: String?, onOpenFile: (String) -> Unit) { onOpenFile(s) }`,
		`fun f(u: User?, onOpenFile: (String) -> Unit) {
    val text = u?.name
    onOpenFile(text)
}`,
		`fun f(u: User?, onOpenFile: (String) -> Unit) {
    val text = u?.let { it.name }
    onOpenFile(text)
}`,
		`fun f(onOpenFile: (String) -> Unit) {
    val text = maybe()
    onOpenFile(text)
}`,
		`fun f(onOpenFile: (String) -> Unit) { onOpenFile(maybe()) }`,
		`class C(val onOpenFile: (String) -> Unit) { fun g(s: String?) { onOpenFile(s) } }`,
		`fun f(cb: (Order) -> Unit, u: User) { cb(u) }`,
		`fun f(u: User, cb: (String, Int) -> Unit) { cb("a", maybe()?.length) }`,
	}
	for _, src := range pos {
		if n := fvCount(t, src); n != 1 {
			t.Errorf("%s\n got %d problems, want 1", src, n)
		}
	}
	neg := []string{
		`fun f(s: String?, cb: (String) -> Unit) { if (s != null) cb(s) }`,
		`fun f(s: String?, cb: (String) -> Unit) { cb(s!!) }`,
		`fun f(s: String?, cb: (String) -> Unit) { cb(s ?: "") }`,
		`fun f(s: String?, cb: (String) -> Unit) {
    if (s == null) return
    cb(s)
}`,
		`fun f(s: String?, cb: (String) -> Unit) { s?.let { cb(it) } }`,
		`fun f(s: String?, cb: (String) -> Unit) { s?.let(cb) }`,
		`fun f(u: User?, cb: (String) -> Unit) {
    val text = u?.name ?: return
    cb(text)
}`,
		`fun f(s: String?, cb: (String?) -> Unit) { cb(s) }`,
		`fun f(s: String?, cb: (Any) -> Unit) { cb("x") }`,
		`fun f(u: User, cb: (Any) -> Unit) { cb(u) }`,
		`fun f(cb: ((String) -> Unit)?, s: String?) { cb?.invoke("a") }`,
		`fun f(cb: (String) -> Unit) { cb("a") }`,
		`fun f(s: String?, cb: (String) -> Unit) { val cb = { x: String? -> }
    cb(s) }`,
		`fun f(u: User, cb: (User) -> Unit) { cb(u) }`,
		`fun <T> f(x: T?, cb: (T) -> Unit) { cb(x!!) }`,
		`fun f(s: String?, cb: (String) -> Unit) { cb(s.orEmpty()) }`,
	}
	for _, src := range neg {
		if n := fvCount(t, src); n != 0 {
			t.Errorf("%s\n got %d problems, want 0", src, n)
		}
	}
}
