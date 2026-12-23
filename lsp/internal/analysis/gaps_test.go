package analysis

import (
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

// ---- generic argument mismatches ----

const gDecls = `
class Sink<in T>
class Src<out T>
fun takeLS(l: List<String>) {}
fun takeLN(l: List<Number>) {}
fun takeMLN(l: MutableList<Number>) {}
fun takeMLOut(l: MutableList<out Number>) {}
fun takeMLIn(l: MutableList<in Int>) {}
fun takeMLStar(l: MutableList<*>) {}
fun takeMap(m: Map<String, Number>) {}
fun takeBoxS(b: Box<String>) {}
fun takeBoxN(b: Box<Number>) {}
fun takeSinkInt(s: Sink<Int>) {}
fun takeSrcNum(s: Src<Number>) {}
fun takeSrcInt(s: Src<Int>) {}
fun takeLBase(l: List<Base>) {}
fun takeLOrder(l: List<Order>) {}
`

func TestGenericMismatchPositive(t *testing.T) {
	for _, src := range []string{
		`fun f(l: List<Int>) { takeLS(l) }`,
		`fun f(l: List<Int>) { val x: List<String> = l }`,
		`fun f(l: List<Int>): List<String> { return l }`,
		`fun f(l: List<Int>): List<String> = l`,
		`fun f(l: List<Int>, m: List<String>) { var x: List<String> = m
    x = l }`,
		`fun f(l: MutableList<Int>) { takeMLN(l) }`,
		`fun f(l: MutableList<String>) { takeMLOut(l) }`,
		`fun f(l: MutableList<String>) { takeMLIn(l) }`,
		`fun f(l: List<Int?>) { takeLN(l) }`,
		`fun f(l: ArrayList<Int>) { takeLS(l) }`,
		`fun f(m: Map<Int, Int>) { takeMap(m) }`,
		`fun f(m: HashMap<String, String>) { takeMap(m) }`,
		`fun f(b: Box<Int>) { takeBoxS(b) }`,
		`fun f(b: Box<Int>) { takeBoxN(b) }`,
		`fun f(i: Sink<Int>) { val x: Sink<Number> = i }`,
		`fun f(s: Src<Int>) { val x: Src<String> = s }`,
		`fun f(l: List<User>) { takeLOrder(l) }`,
		`fun f(l: List<Shape>) { takeLBase(l) }`,
		`fun f(l: Set<Int>) { val x: Collection<String> = l }`,
		`class H(val items: List<Int>) { fun g() { takeLS(items) } }`,
		`fun f(l: List<Int>) { takeLS(l!!) }`,
	} {
		got := tmCodesWith(t, gDecls, src)
		if len(got) != 1 {
			t.Errorf("source:\n%s\ngot %d problems, want 1:\n  %s", src, len(got), strings.Join(got, "\n  "))
		}
	}
}

func TestGenericMismatchNegative(t *testing.T) {
	for _, src := range []string{
		// declaration-site covariance
		`fun f(l: List<Int>) { takeLN(l); val a: List<Any> = l; val b: Collection<Int> = l; val c: Iterable<Number> = l }`,
		`fun f(l: List<User>, s: List<Circle>) { takeLBase(l); val x: List<Shape> = s }`,
		`fun f(m: Map<String, Int>) { takeMap(m) }`,
		`fun f(m: HashMap<String, Int>) { takeMap(m) }`,
		`fun f(l: ArrayList<Int>) { takeLN(l); val m: MutableList<Int> = l }`,
		`fun f(l: List<Int>) { val x: List<Int?> = l }`,
		`fun f(l: List<Nothing>) { takeLS(l) }`,
		// use-site projections
		`fun f(l: MutableList<Int>) { takeMLOut(l); takeMLStar(l); takeMLIn(l) }`,
		`fun f(l: MutableList<Number>) { takeMLIn(l); takeMLOut(l); takeMLN(l) }`,
		`fun f(l: MutableList<Any>) { takeMLIn(l) }`,
		// own variance
		`fun f(s: Sink<Number>) { takeSinkInt(s) }`,
		`fun f(s: Src<Int>) { takeSrcNum(s); takeSrcInt(s) }`,
		`fun f(b: Box<Int>) { val x: Box<Int> = b; val y: Box<*> = b }`,
		// inferred or generic: not certain
		`fun f() { val x: List<Long> = listOf(1, 2); val y: List<Number> = listOf(1) }`,
		`fun f() { takeLN(listOf(1)); takeLS(emptyList()) }`,
		`fun <T> f(l: List<T>) { val x: List<String> = l }`,
		`fun f(l: List<Int>) { takeLS(l.map { it.toString() }) }`,
		`fun f(l: List<Int>) { if (l is MutableList<Int>) takeMLN(l as MutableList<Number>) }`,
		`fun f(l: List<Order>, o: Order) { takeLOrder(l); takeLOrder(l + o) }`,
		// not both fully known / aliases / unknown classes
		`typealias Names = List<String>
fun f(l: List<Int>) { val x: Names = l }`,
		`typealias Ord = Order
fun f(l: List<Order>) { val x: List<Ord> = l; val y: MutableList<Ord> = l.toMutableList() }`,
		`fun f(l: List<Unknown>) { takeLS(l) }`,
		`class Q : Unknown()
fun f(l: List<Q>) { takeLBase(l) }`,
		`fun f(l: List<Int>) { val x: kotlin.collections.List<String> = l }`,
		`fun f(m: Map.Entry<String, Int>) { val x: Map.Entry<String, Number> = m }`,
	} {
		if got := tmCodesWith(t, gDecls, src); len(got) != 0 {
			t.Errorf("source:\n%s\nunexpected problems:\n  %s", src, strings.Join(got, "\n  "))
		}
	}
}

func TestGenericMismatchMessage(t *testing.T) {
	got := tmCodesWith(t, gDecls, `fun f(l: MutableList<String>) { takeMLIn(l) }`)
	if len(got) != 1 || !strings.Contains(got[0], "actual type is 'MutableList<String>', but 'MutableList<in Int>' was expected") {
		t.Errorf("message: %v", got)
	}
}

func TestTypeVarianceParse(t *testing.T) {
	ty := ParseType("MutableList<out Number>")
	if len(ty.Args) != 1 || ty.Args[0].Var != "out" || ty.Args[0].Name != "Number" {
		t.Fatalf("parsed %+v", ty)
	}
	if ty.String() != "MutableList<Number>" || ty.StringVar() != "MutableList<out Number>" {
		t.Errorf("render %q %q", ty.String(), ty.StringVar())
	}
	ty = ParseType("Map<in String, out List<in Int>>")
	if ty.Args[0].Var != "in" || ty.Args[1].Var != "out" || ty.Args[1].Args[0].Var != "in" {
		t.Errorf("nested variance: %+v", ty)
	}
	if ParseType("(in: Int) -> Unit").Func == nil {
		t.Error("function type with a parameter named in")
	}
}

func tmCodesWith(t *testing.T, decls, src string) []string {
	t.Helper()
	var out []string
	for _, p := range callProblems(tmDecls + decls + src) {
		if strings.Contains(p, "TYPE_MISMATCH") {
			out = append(out, p)
		}
	}
	return out
}

// ---- nullability of compound expressions ----

func TestCompoundNullablePositive(t *testing.T) {
	for _, src := range []string{
		`fun f(c: Boolean, s: String?) { takeStr(if (c) s else "a") }`,
		`fun f(c: Boolean) { takeStr(if (c) null else "a") }`,
		`fun f(c: Boolean, s: String?) { takeStr(if (c) "a" else if (!c) "b" else s) }`,
		`fun f(c: Boolean, s: String?) { takeStr(if (c) { println(); s } else "a") }`,
		`fun f(c: Int, s: String?) { takeStr(when (c) { 1 -> s; else -> "a" }) }`,
		`fun f(c: Int) { takeStr(when (c) { 1 -> null; else -> "a" }) }`,
		`fun f(s: String?, t: String?) { takeStr(s ?: t) }`,
		`fun f(x: Any) { takeStr(x as? String) }`,
		`fun f(x: Any) { takeStr(x as String?) }`,
		`fun f(x: Any) { takeStr((x as? String)) }`,
		`fun f(x: Any): String { return x as? String }`,
		`fun f(x: Any): String = x as? String`,
		`fun f(x: Any) { val s: String = x as? String }`,
		`fun f(c: Boolean, x: Any) { val s: String = if (c) x as? String else "" }`,
		`fun f(u: User?, c: Boolean) { takeStr(if (c) u?.name else "") }`,
		`fun f(u: User?) { takeStr(u?.name) }`,
		`fun f(u: User?, t: User) { takeStr(u?.name ?: t.nick) }`,
		`fun f(c: Boolean, s: String?) { takeStr(try { s } catch (e: Exception) { "" }) }`,
		`fun f(c: Boolean, s: String?) { var r: String = ""
    r = if (c) s else "a" }`,
		`fun f(c: Boolean, u: User) { takeStr(if (c) u.nick else "a") }`,
	} {
		if got := tmCodes(t, src); len(got) != 1 {
			t.Errorf("source:\n%s\ngot %d problems, want 1:\n  %s", src, len(got), strings.Join(got, "\n  "))
		}
	}
}

func TestCompoundNullableNegative(t *testing.T) {
	for _, src := range []string{
		`fun f(c: Boolean, s: String?) { takeStr(if (c) s ?: "" else "a") }`,
		`fun f(c: Boolean, s: String?) { takeStr(if (c) s!! else "a") }`,
		`fun f(c: Boolean) { takeStr(if (c) "a" else "b") }`,
		`fun f(c: Boolean, s: String?) { if (s != null) takeStr(if (c) s else "a") }`,
		`fun f(c: Boolean, s: String?) { takeStr(if (s != null) s else "a") }`,
		`fun f(c: Boolean, s: String?) { takeStr(if (s == null) "a" else s) }`,
		`fun f(s: String?) { if (s == null) return
    takeStr(if (true) s else "a") }`,
		`fun f(c: Int, s: String?) { takeStr(when (s) { null -> "a"; else -> s }) }`,
		`fun f(c: Int, s: String?) { takeStr(when { s == null -> "a"; else -> s }) }`,
		`fun f(s: String?) { takeStr(s ?: "") }`,
		`fun f(s: String?, t: String?) { takeStr(s ?: t ?: "") }`,
		`fun f(s: String?, t: String?) { takeStr(s ?: t!!) }`,
		`fun f(s: String?) { takeStr(s ?: return) }`,
		`fun f(x: Any) { takeStr(x as? String ?: "") }`,
		`fun f(x: Any) { takeStr((x as? String)!!) }`,
		`fun f(x: Any) { takeStr(x as String) }`,
		`fun f(x: Any) { if (x is String) takeStr(x as? String ?: "") }`,
		`fun f(x: Any) { val s: String? = x as? String }`,
		`fun f(c: Boolean, s: String?) { val t: String? = if (c) s else "a" }`,
		`fun f(u: User?) { takeStr(u?.name ?: "") }`,
		`fun f(u: User?) { if (u != null) takeStr(u?.name!!) }`,
		`fun f(c: Boolean, s: String?) { takeStr(try { s!! } catch (e: Exception) { "" }) }`,
		// a var may be smart cast and changed: silent
		`class A { var s: String? = null
  fun f(c: Boolean) { takeStr(if (c) s else "a") } }`,
		`fun f(c: Boolean) { takeStr(if (c) return else "a") }`,
	} {
		if got := tmCodes(t, src); len(got) != 0 {
			t.Errorf("source:\n%s\nunexpected problems:\n  %s", src, strings.Join(got, "\n  "))
		}
	}
}

// ---- local classes ----

func localFlagged(t *testing.T, files map[string]string, target string) []string {
	t.Helper()
	w := New()
	for name, src := range files {
		w.Update(text.New("file:///"+name, 1, src), true)
	}
	f := w.Update(text.New("file:///"+target, 1, files[target]), true)
	return flaggedNames(w, f)
}

func TestLocalClassMembers(t *testing.T) {
	const head = "package p\nclass Plain(val q: Int)\n"
	cases := []struct {
		src  string
		want string
	}{
		{`fun f() { class Loc(val a: Plain) { fun go(): Plain = a }
    val l = Loc(Plain(1))
    l.nope; l.go().nope2; l.a.nope3; l.a.q; l.go().q; l.a }`, "nope,nope2,nope3"},
		{`fun f() { class Loc(val a: Plain)
    fun use(l: Loc) { l.a.nope; l.zz }
    fun mk(): Loc = Loc(Plain(1))
    mk().a.q; mk().yy }`, "nope,yy,zz"},
		{`fun f() { abstract class Animal { abstract fun sound(): Plain }
    class Dog : Animal() { override fun sound() = Plain(1); fun fetch() {} }
    val d = Dog(); d.fetch(); d.sound(); d.bark()
    val a: Animal = d; a.sound(); a.fetch() }`, "bark,fetch"},
		{`fun f() { object Reg { val items = Plain(1) }
    Reg.items.q; Reg.items.nope; Reg.zz }`, "nope,zz"},
		{`fun f() { class Outer { inner class In { val v = Plain(1) }; val i = In() }
    Outer().i.v.q; Outer().i.v.nope }`, "nope"},
		{`fun f() { class Loc { fun x() = 1 }
    Loc().x(); Loc().y() }`, "y"},
		// members from a supertype of unknown shape stay silent
		{`fun f() { class Loc : Unknown() { fun x() = 1 }
    Loc().x(); Loc().whatever() }`, "Unknown"},
		// data classes / enums declared locally
		{`fun f() { data class D(val a: Int); val d = D(1); d.a; d.copy(a = 2); d.component1(); d.b }`, "b"},
	}
	for _, c := range cases {
		got := strings.Join(localFlagged(t, map[string]string{"t.kt": head + c.src}, "t.kt"), ",")
		w := strings.Split(c.want, ",")
		g := strings.Split(got, ",")
		if got != "" {
			sortStrings(g)
		}
		sortStrings(w)
		if strings.Join(g, ",") != strings.Join(w, ",") && !(got == "" && c.want == "") {
			t.Errorf("source:\n%s\nflagged %q, want %q", c.src, got, c.want)
		}
	}
}

func TestLocalClassNameIsNotGlobal(t *testing.T) {
	// a local `Item` of one file must not be what `Item` means in another file, nor in a function
	// of its own file that uses a different class of that name
	files := map[string]string{
		"a.kt": "package a\nclass Item(val real: Int)\n",
		"b.kt": "package b\nfun f() { class Item(val onlyLocal: Int); Item(1).onlyLocal }\n",
		"c.kt": "package c\nimport a.Item\nfun g(i: Item) { i.real; i.onlyLocal }\n",
	}
	if got := localFlagged(t, files, "c.kt"); strings.Join(got, ",") != "onlyLocal" {
		t.Errorf("c.kt flagged %v, want [onlyLocal] (the imported Item has no such member)", got)
	}
	files["c.kt"] = "package c\nimport a.Item\nfun g(i: Item) { i.real }\nfun h(i: Item) { i.real }\n"
	if got := localFlagged(t, files, "c.kt"); len(got) != 0 {
		t.Errorf("c.kt flagged %v", got)
	}
	// same file: a local class named like a class that another file declares
	files = map[string]string{
		"a.kt": "package p\nclass Item(val real: Int)\n",
		"b.kt": "package p\nfun f() { class Item(val onlyLocal: Int); Item(1).onlyLocal }\nfun g(i: Item) { i.real }\n",
	}
	if got := localFlagged(t, files, "b.kt"); len(got) != 0 {
		t.Errorf("b.kt flagged %v", got)
	}
	// a local class is not importable and does not satisfy an import
	files = map[string]string{
		"a.kt": "package a\nfun f() { class Hidden }\n",
		"b.kt": "package b\nimport a.Hidden\nfun g(h: Hidden) { h.x }\n",
	}
	w := New()
	for n, s := range files {
		w.Update(text.New("file:///"+n, 1, s), true)
	}
	f := w.Update(text.New("file:///b.kt", 1, files["b.kt"]), true)
	if w.NewResolver().ImportsResolved(f) {
		t.Error("import of a local class counted as resolved")
	}
}

// ---- overloads that differ in return type ----

const overloadLib = `package p
class K
class Sb
interface Subj { fun isEqualTo(x: Any?) }
interface CSubj : Subj { fun isLessThan(x: Any?) }
interface SSubj : Subj { fun contains(x: String) }
interface ISubj : Subj { fun hasSize(n: Int) }
object Tr {
    fun assertThat(a: Any?): Subj = TODO()
    fun assertThat(a: String?): SSubj = TODO()
    fun assertThat(a: Iterable<*>?): ISubj = TODO()
    fun <T : Comparable<*>> assertThat(a: T): CSubj = TODO()
}
interface Sel
interface Q1
class Dev {
    fun find(s: Sel): Q1 = TODO()
    fun find(s: String): Sb = TODO()
}
class SelImpl : Sel
`

func TestOverloadByArgumentType(t *testing.T) {
	flag := func(body string) string {
		w := New()
		w.Update(text.New("file:///lib.kt", 1, overloadLib), true)
		f := w.Update(text.New("file:///t.kt", 1, "package p\n"+body), true)
		return strings.Join(flaggedNames(w, f), ",")
	}
	// the argument is a K: not Iterable, not String, not Comparable: only assertThat(Any?) is left
	if got := flag(`fun f(k: K) { Tr.assertThat(k).isEqualTo(1); Tr.assertThat(k).isEqualToo(1) }`); got != "isEqualToo" {
		t.Errorf("flagged %q", got)
	}
	if got := flag(`fun f(k: K) { Tr.assertThat(k).hasSize(1) }`); got != "hasSize" {
		t.Errorf("flagged %q", got)
	}
	// an argument of unknown type leaves every overload: silent
	if got := flag(`fun f(k: Unknown) { Tr.assertThat(k).isEqualToo(1); Tr.assertThat(k).hasSize(1) }`); got != "Unknown,isEqualToo" {
		t.Errorf("flagged %q", got)
	}
	// a String fits several overloads (String?, Comparable, Any?): silent, nothing is guessed
	if got := flag(`fun f(s: String) { Tr.assertThat(s).contains("x"); Tr.assertThat(s).isLessThan(2) }`); got != "" {
		t.Errorf("flagged %q", got)
	}
	// a class implementing Comparable keeps the Comparable overload
	if got := flag(`class C : Comparable<C> { override fun compareTo(other: C) = 0 }
fun f(c: C) { Tr.assertThat(c).isLessThan(1) }`); got != "" {
		t.Errorf("flagged %q", got)
	}
	if got := flag(`fun f(d: Dev, s: SelImpl) { d.find(s).isEqual() }`); got != "isEqual" {
		t.Errorf("flagged %q", got)
	}
}

// ---- Compose-like chains and ranges ----

func TestModifierChainAfterScopeExtension(t *testing.T) {
	pre := "fun Modifier.pad(i: Int): Modifier = this\n"
	checkL(t, pre+`fun a() { Row { Modifier.weight(1f).pad(2) } }`)
	checkL(t, pre+`fun a() { Row { Modifier.weight(1f).padd(2) } }`, "padd")
	checkL(t, pre+`fun a() { Row { Modifier.weight(1f).pad(2).nope } }`, "nope")
	checkL(t, pre+`fun a() { Row { Modifier.pad(1).weight(1f).pad(2).nope } }`, "nope")
	checkL(t, pre+`fun a() { Row { Modifier.weight(1f).weight(2f).pad(1) } }`)
	// outside a Row the member extension does not apply: no guess about what follows
	checkL(t, pre+`fun a() { Column { Modifier.weight(1f).nope } }`)
	// a class name whose companion is not a value of the receiver type
	checkL(t, `class Plain { companion object }
fun a() { Row { Plain.weight(1f).nope } }`)
}

func TestRangeReceivers(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib", "annotation-jvm")
	f := loadSrc(w, "t.kt", `package app
fun a(n: Int, x: Int) {
    (0 until n).mapp { it }
    (0 until n).map { it }
    (0..n).foo
    (n downTo 0).filter { it > 1 }
    (x - 1).coerceAtLeastt(0)
    (x - 1).coerceAtLeast(0)
    (n to x).first
}
`)
	if !w.HasLibraries() {
		t.Skip("no libraries")
	}
	got := strings.Join(flaggedNames(w, f), ",")
	if got != "coerceAtLeastt,foo,mapp" {
		t.Errorf("flagged %q", got)
	}
}

// ---- overloads that cannot be narrowed: the member must exist in none of the results ----

func TestOverloadResultsUnion(t *testing.T) {
	lib := `package lib
open class Subject { fun isEqualTo(x: Any?) {} }
class StringSubject : Subject() { fun contains(s: String) {} }
class IterableSubject : Subject() { fun hasSize(n: Int) {} }
class Truth {
    companion object {
        fun assertThat(a: String): StringSubject = TODO()
        fun assertThat(a: Iterable<*>): IterableSubject = TODO()
        fun assertThat(a: Any): Subject = TODO()
    }
}
`
	flag := func(body string) string {
		w := New()
		w.Update(text.New("file:///lib.kt", 1, lib), true)
		f := w.Update(text.New("file:///t.kt", 1, "package app\nimport lib.Truth.assertThat\nclass M\n"+body), true)
		return strings.Join(flaggedNames(w, f), ",")
	}
	// exists on every result: fine; on one of them: fine; on none: reported
	if got := flag(`fun f(m: M) { assertThat(m).isEqualTo(1); assertThat(m).hasSize(1) }`); got != "hasSize" {
		t.Errorf("flagged %q", got)
	}
	if got := flag(`fun f(s: String, l: List<M>) { assertThat(s).isEqualTo(1); assertThat(s).contains("a") }`); got != "" {
		t.Errorf("flagged %q", got)
	}
	if got := flag(`fun f(s: String) { assertThat(s).isEqualToo(1) }`); got != "isEqualToo" {
		t.Errorf("flagged %q", got)
	}
	// a nested call's disagreement must not be mistaken for the outer call's
	if got := flag(`fun f(m: M) { assertThat(assertThat(m).toString()).isEqualToo(1) }`); got == "" {
		// outer call is assertThat(String): StringSubject, Subject... all lack isEqualToo
		t.Errorf("not flagged")
	}
	if got := flag(`fun f(m: M, x: Unknown) { assertThat(x).whatever(); assertThat(m).isEqualTo(1) }`); got != "Unknown,whatever" {
		t.Errorf("flagged %q", got)
	}
}
