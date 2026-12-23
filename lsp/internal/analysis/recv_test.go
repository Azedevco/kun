package analysis

import "testing"

// Tests for receiver typing: index operators, delegated properties, expression typing
// (operators, if/when/try values, run/let results), lambda parameters, data classes.
// Each case has a typo that must be reported and valid members that must not.

const recvDecls = `
package p
class Item(val name: String) { fun title(): String = name }
class Other(val label: String)
class MyList<T> { operator fun get(i: Int): T = TODO() }
class MyMap<K, V> { operator fun get(k: K): V? = null }
class Grid { operator fun get(x: Int, y: Int): Item = Item("") }
class Lazy2<T>
operator fun <T> Lazy2<T>.getValue(thisRef: Any?, p: kotlin.reflect.KProperty<*>): T = TODO()
fun <T> lazy2(init: () -> T): Lazy2<T> = Lazy2()
class State2<T>(val value: T)
operator fun <T> State2<T>.getValue(thisRef: Any?, p: kotlin.reflect.KProperty<*>): T = value
fun <T> stateOf(v: T): State2<T> = State2(v)
fun <T> remember2(calc: () -> T): T = calc()
fun mk(): Item = Item("")
fun <T> id(x: T): T = x
`

func TestIndexOperator(t *testing.T) {
	check(t, recvDecls+`
fun f(l: MyList<Item>, m: MyMap<String, Item>, g: Grid) {
    l[0].title()
    l[0].titleQz()
    g[1, 2].title()
    g[1, 2].titleQz()
    m["a"]?.title()
    m["a"]?.titleQz()
}`, "titleQz", "titleQz", "titleQz")
	// assignment through an index is untouched; an index on an unknown receiver stays unknown
	check(t, recvDecls+`
fun f(l: MyList<Item>, u: Unknown) {
    u[0].anything()
    l[0] = mk()
}`, "Unknown")
	// a nullable value from Map.get is not a member receiver for plain `.`
	check(t, recvDecls+`
fun f(l: MyList<Item?>) { l[0]?.title() }`)
}

func TestDelegatedProperty(t *testing.T) {
	check(t, recvDecls+`
fun f() {
    val a by lazy2 { Item("x") }
    a.title()
    a.titleQz()
    var b by remember2 { stateOf(Item("y")) }
    b.name
    b.nameQz
    val c by stateOf(Item("z"))
    c.titleQz()
}`, "nameQz", "titleQz", "titleQz")
	// declared type
	check(t, recvDecls+`
class C {
    val d: Item by lazy2 { Item("x") }
    fun g() { d.title(); d.titleQz() }
}`, "titleQz")
	// unbound type parameter: unknown
	check(t, recvDecls+`
fun f() {
    val e by lazy2 { id(null) }
    e.anything()
}`)
}

func TestExprTyping(t *testing.T) {
	check(t, recvDecls+`
fun f(c: Boolean, x: Item?, i: Int, d: Double) {
    (if (c) Item("a") else Item("b")).title()
    (if (c) Item("a") else Item("b")).titleQz()
    val v = if (c) mk() else null
    v?.title()
    v?.titleQz()
    val w = when (i) { 1 -> mk(); 2 -> Item("q"); else -> throw IllegalStateException() }
    w.title()
    w.titleQz()
    val y = try { mk() } catch (e: Exception) { Item("e") }
    y.title()
    y.titleQz()
    val z = x ?: mk()
    z.title()
    z.titleQz()
    (x as? Item)?.titleQz()
    (x!!).title()
    (x!!).titleQz()
}`, "titleQz", "titleQz", "titleQz", "titleQz", "titleQz", "titleQz", "titleQz")
	// branches of different types: no common type is assumed
	check(t, recvDecls+`
fun f(c: Boolean) {
    val v = if (c) mk() else Other("x")
    v.anything()
    val w = when { c -> mk(); else -> Other("o") }
    w.anything()
}`)
}

func TestRunLetResult(t *testing.T) {
	check(t, recvDecls+`
fun f(x: Item) {
    val a = x.let { it.name }
    val b = run { mk() }
    b.title()
    b.titleQz()
    val c = x.let { Item(it.name) }
    c.title()
    c.titleQz()
    val d = with(x) { Other(name) }
    d.label
    d.labelQz
}`, "labelQz", "titleQz", "titleQz")
}

func TestDataClassAndEnumMembers(t *testing.T) {
	check(t, recvDecls+`
data class Pt(val x: Int, val item: Item)
data class Wrap<T>(val v: T, val n: Int = 0)
enum class Mode { A, B }
fun f(p: Pt, w: Wrap<Item>, m: Mode) {
    p.copy(x = 2).item.title()
    p.copy(x = 2).item.titleQz()
    p.copy().xx
    p.component2().title()
    p.component2().titleQz()
    w.copy(n = 1).v.title()
    w.copy(n = 1).v.titleQz()
    m.nameQz
    Mode.valueOf("A").ordinalQz
}`, "nameQz", "ordinalQz", "titleQz", "titleQz", "titleQz", "xx")
}

// with the standard library indexed, String / Int / collections are complete receivers
func TestStdlibReceivers(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib")
	f := loadSrc(w, "t.kt", `package p
enum class Mode { A, B }
class Rec(val tags: List<String>, val m: Map<String, Int>, val arr: Array<String>)
fun f(r: Rec, m: Mode, c: Boolean, i: Int, l: Long, d: Double, s: String) {
    r.tags[0].length
    r.tags[0].lengthQz
    r.m["a"]?.toLong()
    r.m["a"]?.toLongQz()
    r.arr[1].length
    r.arr[1].lengthQz
    s[0].isDigit()
    s[0].isDigitQz()
    m.name.length
    m.name.lengthQz
    m.ordinal.toLong()
    m.ordinal.toLongQz()
    "a$s b".lengthQz
    (i + 1).toLong()
    (i + l).toInt()
    (i + l).toIntQz()
    (i * d).toInt()
    (i * d).toIntQz()
    (i < 3).not()
    (i < 3).notQz()
    (s + i).length
    (s + i).lengthQz
    (i + 1).lengthQz
    Mode.valueOf("A").name.lengthQz
    Mode.entries.first().name.lengthQz
}
`)
	got := flaggedNames(w, f)
	want := []string{"isDigitQz", "lengthQz", "lengthQz", "lengthQz", "lengthQz", "lengthQz", "lengthQz", "lengthQz", "lengthQz", "notQz", "toIntQz", "toIntQz", "toLongQz", "toLongQz"}
	if len(got) != len(want) {
		t.Fatalf("flagged %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("flagged %v, want %v", got, want)
		}
	}
}

func TestImplicitReceiverExtensionProperty(t *testing.T) {
	check(t, `package p
open class VM
class Scope { fun launch(block: Scope.() -> Unit) {}; fun doit() {} }
val VM.vmScope: Scope get() = Scope()
fun VM.mkScope(): Scope = Scope()
class MyVM : VM() {
    fun f() {
        vmScope.launch { doit(); doitQz() }
        vmScope.doitQz()
        mkScope().doitQz()
        mkScope().doit()
    }
}
class NotVM { fun g() { vmScope.launch { whatever() } } }
`, "doitQz", "doitQz", "doitQz")
}

func TestScopeMemberExtensionChain(t *testing.T) {
	check(t, `package p
class Chain { fun more(): Chain = this }
interface BoxScope { fun Chain.align(a: Int): Chain }
fun Box(content: BoxScope.() -> Unit) {}
fun use(c: Chain) {
    Box {
        c.align(1).more()
        c.align(1).moreQz()
        c.more().align(2).moreQz2()
    }
}
`, "moreQz", "moreQz2")
}

func TestCoroutineBuilderResult(t *testing.T) {
	check(t, `package kotlinx.coroutines
interface CoroutineScope
class Job
suspend fun <T> withContext(ctx: Int, block: suspend CoroutineScope.() -> Any?): T = TODO()
class Item { fun title() = "" }
suspend fun f() {
    val a = withContext(1) { Item() }
    a.title()
    a.titleQz()
}
`, "titleQz")
}

func TestSamConversion(t *testing.T) {
	check(t, recvDecls+`
fun interface Handler { fun handle(item: Item): Boolean }
interface Plain { fun handle(item: Item): Boolean }
fun register(h: Handler) {}
fun registerPlain(h: Plain) {}
fun f() {
    register { it.title(); it.titleQz(); true }
    register(Handler { x -> x.title(); x.titleQz(); true })
    register { item -> item.name; item.nameQz; false }
    registerPlain { it.anythingGoes() }
}`, "nameQz", "titleQz", "titleQz")
}

func TestSamConversionLibrary(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib", "android")
	f := loadSrc(w, "t.kt", `package p
import android.view.View
class Act { fun setOnClickListener(l: View.OnClickListener) {} }
class Rec(val name: String)
fun f(a: Act, cmp: Comparator<Rec>) {
    a.setOnClickListener { v -> v.isEnabled; v.isEnabledQz }
    val c = Comparator<Rec> { x, y -> x.name.length - y.name.lengthQz }
    val r = Runnable { println("x") }
    r.runQz()
}
`)
	got := flaggedNames(w, f)
	if len(got) != 3 || got[0] != "isEnabledQz" || got[1] != "lengthQz" || got[2] != "runQz" {
		t.Errorf("flagged %v", got)
	}
}

func TestThisLabelAndSuper(t *testing.T) {
	check(t, recvDecls+`
open class Base { fun baseFn() {} }
class Outer : Base() {
    fun outerFn() {}
    inner class In {
        fun g() {
            this@Outer.outerFn()
            this@Outer.outerFnQz()
            super@Outer.baseFn()
        }
    }
    override fun toString(): String {
        super.baseFn()
        super.baseFnQz()
        return ""
    }
}`, "baseFnQz", "outerFnQz")
}
