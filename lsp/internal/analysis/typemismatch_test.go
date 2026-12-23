package analysis

import (
	"strings"
	"testing"
)

const tmDecls = `package p
open class Base
class User(val name: String, val nick: String?) : Base()
class Order(val id: Int)
interface Shape
class Circle : Shape
class Square : Shape
class Box<T>(val v: T)
fun takeOrder(o: Order) {}
fun takeStr(s: String) {}
fun takeShape(s: Shape) {}
fun takeBase(b: Base) {}
fun takeLong(l: Long) {}
fun takeAny(a: Any) {}
fun <T> takeT(t: T) {}
fun mkUser(): User = User("a", null)
fun maybe(): String? = null
`

func tmCodes(t *testing.T, src string) []string {
	t.Helper()
	var out []string
	for _, p := range callProblems(tmDecls + src) {
		if strings.Contains(p, "TYPE_MISMATCH") {
			out = append(out, p)
		}
	}
	return out
}

func tmExpect(t *testing.T, src string, n int) {
	t.Helper()
	got := tmCodes(t, src)
	if len(got) != n {
		t.Errorf("source:\n%s\ngot %d problems, want %d:\n  %s", src, len(got), n, strings.Join(got, "\n  "))
	}
}

func TestTypeMismatchPositive(t *testing.T) {
	tmExpect(t, `fun f(u: User) { takeOrder(u) }`, 1)
	tmExpect(t, `fun f() { takeOrder(mkUser()) }`, 1)
	tmExpect(t, `fun f(u: User) { val o: Order = u }`, 1)
	tmExpect(t, `fun f(u: User): Order { return u }`, 1)
	tmExpect(t, `fun f(u: User): Order = u`, 1)
	tmExpect(t, `fun f(u: User, o: Order) { var x: Order = o
    x = u }`, 1)
	tmExpect(t, `fun f(s: String?) { takeStr(s) }`, 1)
	tmExpect(t, `fun f() { takeStr(maybe()) }`, 1)
	tmExpect(t, `fun f(u: User) { takeStr(u.nick) }`, 1)
	tmExpect(t, `fun f(u: User) { takeStr(u) }`, 1)
	tmExpect(t, `fun f(o: Order) { takeStr(o) }`, 1)
	tmExpect(t, `fun f(s: String) { takeOrder(s) }`, 1)
	tmExpect(t, `fun f(c: Circle) { takeBase(c) }`, 1)
	tmExpect(t, `fun f(s: Shape) { takeOrder(s) }`, 1)
	tmExpect(t, `fun f(i: Int) { takeLong(i) }`, 1)
	tmExpect(t, `fun f(i: Int) { val s: String = i }`, 1)
	tmExpect(t, `fun f(b: Base) { takeShape(b) }`, 1)
}

func TestTypeMismatchNegative(t *testing.T) {
	tmExpect(t, `fun f(u: User) { takeBase(u); takeAny(u); takeT(u); val b: Base = u }`, 0)
	tmExpect(t, `fun f(c: Circle) { takeShape(c); val s: Shape = c; takeAny(c) }`, 0)
	tmExpect(t, `fun f(s: String?) { if (s != null) takeStr(s) }`, 0)
	tmExpect(t, `fun f(s: String?) { takeStr(s!!); takeStr(s ?: "") }`, 0)
	tmExpect(t, `fun f(s: String?) { if (s == null) return
    takeStr(s) }`, 0)
	tmExpect(t, `fun f(s: Shape) { if (s is Circle) takeShape(s) }`, 0)
	tmExpect(t, `fun f(b: Base) { if (b is User) { val u: User = b } }`, 0)
	tmExpect(t, `fun f(b: Base) { val u: User = b as User }`, 0)
	tmExpect(t, `fun f() { takeLong(1); val l: Long = 2; takeLong(1 + 2) }`, 0)
	tmExpect(t, `fun f(o: Order, x: Box<Int>) { val b: Box<String>? = null; takeAny(o) }`, 0)
	tmExpect(t, `fun f(u: User) { val s: String = u.name; val n: String? = u.nick }`, 0)
	tmExpect(t, `fun f(): Order = Order(1)
fun g(): Shape = Circle()
fun h(x: Int): Long = x.toLong()`, 0)
	tmExpect(t, `fun <T : Base> f(x: T): Base = x`, 0)
	tmExpect(t, `fun f(): Order { throw IllegalStateException() }`, 0)
	tmExpect(t, `fun f(l: List<Order>) { val c: Collection<Order> = l; val i: Iterable<Order> = l }`, 0)
	tmExpect(t, `fun f(l: Number) { val c: Any = l }`, 0)
	tmExpect(t, `fun f(i: Int) { val n: Number = i; val c: Comparable<Int> = i }`, 0)
	tmExpect(t, `fun f() { val run = Runnable { }; val r: Runnable = run }`, 0)
	tmExpect(t, `class A { var o: Order? = null
  fun f(x: Order) { o = x } }`, 0)
	// unknown supertypes keep the check silent
	tmExpect(t, `class Q : Unknown()
fun f(q: Q) { takeOrder(q) }`, 0)
	tmExpect(t, `typealias Ord = Order
fun f(o: Ord) { takeOrder(o) }`, 0)
}

func TestTypeMismatchOverloadAndExpect(t *testing.T) {
	src := tmDecls + `fun over(a: Order) {}
fun over(a: User) {}
fun f(u: User) { over(u) }`
	for _, p := range callProblems(src) {
		if strings.Contains(p, "MISMATCH") {
			t.Errorf("overload accepted the argument: %s", p)
		}
	}
}
