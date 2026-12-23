package kotlin

import "testing"

func adjCount(src string) int {
	n := 0
	for _, e := range Parse(src, false).Errors {
		if e.Code == CodeAdjacentOperands {
			n++
		}
	}
	return n
}

func TestAdjacentOperandsPositive(t *testing.T) {
	for _, body := range []string{
		`println("Hello"2)`,
		`val x = "a" "b"`,
		`val x = 1 2`,
		`Text(x)s,`,
		`foo(a)b`,
		`val y = a[0]b`,
		`foo(bar(a)b)`,
		`foo(listOf(1)xs, 2)`,
		`val c = 'a' 'b'`,
		`foo("a"1)`,
	} {
		src := "fun f() {\n    " + body + "\n}\n"
		if adjCount(src) == 0 {
			t.Errorf("expected error: %s", body)
		}
	}
	if adjCount("fun f() {\n foo(a)b\n val x = 1 }") == 0 {
		t.Error("expected error before val")
	}
	if adjCount("fun f() { foo(\n  Text(x)s,\n) }") == 0 {
		t.Error("expected error in multi-line args")
	}
}

func TestAdjacentOperandsNegative(t *testing.T) {
	for _, body := range []string{
		`val x = a to b`,
		`if (x) y`,
		`if (x) y else z`,
		`while (c) i++`,
		`for (i in xs) f(i)`,
		`for (i in xs) i`,
		`do { i++ } while (c) `,
		`val a = foo() ?: bar`,
		`val a = list[0] to 1`,
		`val a = x(y) as T`,
		`val a = f() in s`,
		`val a = f() !in s`,
		`val a = f() is T`,
		`val a = f() by g`,
		`val a = x(y) shl 2`,
		`val a = when (x) { 1 -> "a"; else -> "b" }`,
		`when (x) { foo(1) -> a }`,
		"val a = \"a\"\n    val b = \"b\"",
		"val a = \"a\"\n    \"b\"",
		"val a = 1\n    2",
		"foo(x)\n    y",
		`val a = "${a}" + "b"`,
		`val a = "x${b("c")}y"`,
		`val a = """multi
line""" + "x"`,
		`try { } catch (e: E) { }`,
		`try { } catch (e: E) name`,
		`val a = x.map { it } `,
		"val a = foo(1) then\n        bar(2)",
		"val a = foo(1) then\n        \"x\"",
		`@Ann(1) val x = 1`,
		`@Ann(1) lateinit var x: Int`,
		`@Ann(1) foo`,
		`@field:Ann(1) foo`,
		`@kotlin.Ann(1) foo`,
		`val c = 'a'`,
		`outer@ for (i in xs) { break@outer }`,
		`foo(a) { it }`,
		`val a = foo(1) // comment`,
		`return foo(x)`,
		`if (a) return`,
		`val a = (b) -> c`,
		`foo(x) ; bar`,
		`val a: List<Int> = foo()`,
		`val x = f(a) where`,
		`val s = 1.5f`,
		`val s = 0x1F`,
		`val s = 1L`,
		`val s = 1..2`,
	} {
		src := "fun f() {\n    " + body + "\n}\n"
		if n := adjCount(src); n != 0 {
			t.Errorf("unexpected error (%d): %s", n, body)
		}
	}
	for _, src := range []string{
		"class A(val x: Int) name\n",
		"class A(val x: Int) : B(x)\n",
		"class A(val x: Int) where T : X\n",
		"class A(val x: Int) : B by c\n",
		"class A(val x: Int) { constructor(a: Int) : this(a) }\n",
		"class A { val x: Int get() = 1\n var y = 1\n  get() field\n  set(v) { field = v } }\n",
		"class A { init { foo() } }\n",
		"fun f(a: Int) name\n",
		"fun f(a: Int = 1) b\n",
		"fun <T> f(a: Int) where T : Any {}\n",
		"@Ann(1) class A\n",
		"@Ann(\"a\" \"b\") class A\n",
		"fun f(a: Int) = a\n",
		"enum class E(val x: Int) { A(1), B(2); }\n",
		"val f: (Int) -> Unit = {}\n",
		"typealias F = (Int) name\n",
		"fun f() { fun g(x: Int) h\n}\n",
		"fun main() {\n  val o = object : Foo(1) { override fun x() {} }\n}\n",
		"fun f() = x(y) infix z\n",
	} {
		if n := adjCount(src); n != 0 {
			t.Errorf("unexpected error (%d): %q", n, src)
		}
	}
}

func TestStrayCommaInBlock(t *testing.T) {
	bad := []string{
		"fun f() { g {\n    Bar(title = { T(\"x\") }),\n    actions = { }\n} }\n",
		"fun f() { a(1), b(2) }\n",
	}
	for _, src := range bad {
		if n := adjCount(src); n != 1 {
			t.Errorf("%q: %d errors, want 1", src, n)
		}
	}
	good := []string{
		"fun f() { g { a, b -> a + b } }\n",
		"fun f() { g { (a, b), c -> a } }\n",
		"fun f(x: Int) { when (x) { f(1), f(2) -> 1\n else -> 2 } }\n",
		"fun f() { val m: Map<String, Int> = mapOf() }\n",
		"fun f() { val m: Map<Pair<A, B>, C> = mapOf() }\n",
		"fun f() { val (a, b) = p }\n",
		"fun f() { listOf(1, 2).forEach { } }\n",
		"enum class E { A(1), B(2) }\n",
		"fun f() { class L : A(), B }\n",
		"fun f() { foo<List<Int>, String>(1) }\n",
	}
	for _, src := range good {
		if n := adjCount(src); n != 0 {
			t.Errorf("%q: %d errors, want 0", src, n)
		}
	}
}

func missingCommaCount(src string) int {
	n := 0
	for _, e := range Parse(src, false).Errors {
		if e.Code == CodeMissingComma {
			n++
		}
	}
	return n
}

func TestMissingArgumentComma(t *testing.T) {
	bad := []string{
		"fun f() { TopAppBar(title = { Text(\"Oxu\") }\n    actions = { }) }\n",
		"fun f() { g(a = 1\n b = 2) }\n",
		"fun f() { g(a = x b = 2) }\n",
		"fun f() { g(\"a\"\n \"b\") }\n",
		"fun f() { g(h(1)\n 2) }\n",
	}
	for _, src := range bad {
		if n := missingCommaCount(src); n != 1 {
			t.Errorf("%q: %d errors, want 1", src, n)
		}
	}
	good := []string{
		"fun f() { g(a = 1,\n b = 2) }\n",
		"fun f() { g(a = 1, b = 2,) }\n",
		"fun f() { g(a\n .b) }\n",
		"fun f() { g(x +\n 1) }\n",
		"fun f() { g(if (c) 1\n else 2) }\n",
		"fun f() { g(a == b) }\n",
		"fun f() { g { x = 1 } }\n",
		"fun f() { g(h { x = 1\n y = 2 }) }\n",
		"fun f() { if (a) b = 1 }\n",
		"fun f() { while (x) y = 2 }\n",
		"@A(x = 1) fun f() {}\n",
		"fun f(a: Int = 1\n, b: Int = 2) {}\n",
		"class C(val a: Int = 1, b: Int = 2)\n",
		"fun f() { g(\"a\" +\n \"b\") }\n",
		"fun f() { for (i in 0 until n) x = i }\n",
	}
	for _, src := range good {
		if n := missingCommaCount(src); n != 0 {
			t.Errorf("%q: %d errors, want 0", src, n)
		}
	}
}

func colonCount(src string) []Error {
	var out []Error
	for _, e := range Parse(src, false).Errors {
		if e.Code == CodeNamedArgColon {
			out = append(out, e)
		}
	}
	return out
}

func TestNamedArgColonPositive(t *testing.T) {
	for _, body := range []string{
		`ReaderScreen(openedText, innerPadding: innerPadding)`,
		`foo(a: 1)`,
		`foo(a = 1, b: 2)`,
		"foo(\n    a = 1,\n    b: 2,\n)",
		`val x = foo(bar(a, b: c))`,
		`Text(text = "a", modifier: Modifier)`,
		`foo(a, { it }, b: 2)`,
		`obj.method(x: 1)`,
		`foo(a: 1, b: 2)`,
	} {
		src := "fun f() {\n    " + body + "\n}\n"
		es := colonCount(src)
		if len(es) == 0 {
			t.Errorf("expected error: %s", body)
			continue
		}
		for _, e := range es {
			if src[e.Start:e.End] != ":" {
				t.Errorf("%s: span %q", body, src[e.Start:e.End])
			}
		}
	}
	src := "fun f() {\n    ReaderScreen(openedText, innerPadding: innerPadding)\n}\n"
	if es := colonCount(src); len(es) != 1 || es[0].Msg != "Syntax error: use '=' for named arguments, not ':'" ||
		src[es[0].Start-12:es[0].Start] != "innerPadding" {
		t.Errorf("got %+v", es)
	}
	if es := colonCount("fun f() { foo(a: 1, b: 2) }"); len(es) != 2 {
		t.Errorf("two: %+v", es)
	}
}

func TestNamedArgColonNegative(t *testing.T) {
	for _, src := range []string{
		"fun f(a: Int, b: String) {}",
		"fun g(cb: (x: Int) -> Unit) {}",
		"fun g(cb: (a: Int, b: Int) -> Unit) {}",
		"fun g(cb: ((x: Int) -> Unit)?) {}",
		"val f: (x: Int) -> Unit = {}",
		"val f: (a: Int, b: Int) -> Unit = { _, _ -> }",
		"val f: ((a: Int) -> Unit)? = null",
		"val f: suspend (a: Int) -> Unit = {}",
		"val f: Int.(a: Int) -> Unit = {}",
		"fun f() { val g = x as (a: Int) -> Unit }",
		"fun f() { val g = foo<(a: Int) -> Unit>() }",
		"fun f() { val g = listOf<(a: Int, b: Int) -> Unit>() }",
		"typealias F = (x: Int) -> Unit",
		"fun f(): (x: Int) -> Unit = {}",
		"class A(val a: Int, var b: String)",
		"class A(a: Int) : B(a)",
		"fun f() { val (a: Int, b: String) = p }",
		"fun f() { for ((a: Int, b: String) in xs) {} }",
		"fun f() { foo { (a: Int, b: Int) -> a } }",
		"fun f() { foo { x, (a: Int, b: Int) -> a } }",
		"fun f() { try { } catch (e: Exception) { } }",
		"fun f() { if (a is B) {} }",
		"fun f() { foo(fun(a: Int): Int = a) }",
		"fun f() { foo(fun(a: Int, b: Int) {}) }",
		"fun f() { foo(object : Runnable { override fun run() {} }) }",
		"fun f() { foo(1, object : Runnable { override fun run() {} }) }",
		"fun f() { foo(x ?: y) }",
		"fun f() { foo(a, x ?: y) }",
		"fun f() { foo(a, b::c) }",
		"fun f() { foo(a, b) { c: Int -> c } }",
		"fun f() { foo(a, { c: Int -> c }) }",
		"fun f() { foo(a, if (x) 1 else 2) }",
		"fun f() { foo(label@ a) }",
		"fun f() { when (x) { 1 -> foo(a) } }",
		"@Ann(a = 1) fun f() {}",
		"@Suppress(\"x\") val a = 1",
		"context(a: A) fun f() {}",
		"fun f() { foo(\"${a}: ${b}\") }",
		"fun f() { foo(a, \"b: c\") }",
		"fun f() { foo(a, 'c') }",
		"interface I { fun m(a: Int, cb: (b: Int) -> Unit) }",
		"class C { constructor(a: Int, b: Int) : this(a) }",
		"fun f() { val x = foo(a)\n  y: Int }",
		"fun f() { foo(a = 1, b = 2) }",
		"fun f() { outer@ for (i in xs) { foo(i) } }",
		"enum class E(val a: Int) { A(1), B(2) }",
		"val x = foo(a)  // b: c\n",
		"fun f() { foo(a, b /* c: d */) }",
		"fun f(vararg a: Int, b: Int) {}",
		"fun <T : Any> f(a: T) {}",
		"fun f() { val m = mapOf(a to b) }",
		"fun f() { val g: (Int) -> Unit = { x: Int -> } }",
		"fun f() { foo(bar(\n  a, \n  b = c)) }",
		"fun <T : Any, R: Any>\n        A<T, R>.multiple(number: Int): B<T, R> = x",
		"fun <T> List<T>\n    .name(a: Int, b: Int) {}",
		"fun f() { val s = (a: Int, b) }", // not a call argument list shape we know: the paren has no callee
	} {
		if es := colonCount(src); len(es) != 0 {
			t.Errorf("unexpected error in %q: %+v", src, es)
		}
	}
}
