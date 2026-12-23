package analysis

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

// callProblems checks the last of the given sources (the others only declare things).
func callProblems(srcs ...string) []string {
	w := New()
	var f *File
	for i, s := range srcs {
		f = w.Update(text.New("file:///t"+string(rune('a'+i))+".kt", 1, s), true)
	}
	var out []string
	for _, p := range w.NewResolver().CallChecks(f) {
		out = append(out, p.Code+": "+f.Doc.Text[p.Start:p.End]+" | "+p.Message)
	}
	sort.Strings(out)
	return out
}

func expectCalls(t *testing.T, src string, want ...string) {
	t.Helper()
	got := callProblems(src)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("source:\n%s\ngot:\n  %s\nwant:\n  %s", src, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

const callDecls = `package p
fun two(a: Int, b: String) {}
fun dflt(a: Int, b: String = "x", c: Int = 1) {}
fun vara(first: Int, vararg rest: String) {}
fun lam(a: Int, block: () -> Unit) {}
fun lamDefault(a: Int = 0, block: () -> Unit) {}
class Box(val width: Int, val label: String = "") {
    constructor(w: Int, h: Int, l: String) : this(w, l)
    fun resize(w: Int, h: Int) {}
}
fun Box.ext(x: Int) {}
`

func TestCallNamedArgument(t *testing.T) {
	expectCalls(t, callDecls+`fun u() { two(a = 1, bb = "x") }`,
		"NAMED_PARAMETER_NOT_FOUND: bb | Cannot find a parameter with this name: bb")
	expectCalls(t, callDecls+`fun u() { Box(widht = 1) }`,
		"NAMED_PARAMETER_NOT_FOUND: widht | Cannot find a parameter with this name: widht")
	// valid named / mixed
	expectCalls(t, callDecls+`fun u() { two(b = "x", a = 1); two(1, b = "x"); dflt(1, c = 3); Box(label = "l", width = 2) }`)
}

func TestCallTooManyAndMissing(t *testing.T) {
	expectCalls(t, callDecls+`fun u() { two(1, "a", 3) }`,
		"TOO_MANY_ARGUMENTS: 3 | Too many arguments for 'fun two(a: Int, b: String)'")
	expectCalls(t, callDecls+`fun u() { two(1) }`,
		"NO_VALUE_FOR_PARAMETER: ) | No value passed for parameter 'b'")
	expectCalls(t, callDecls+`fun u() { two(b = "x") }`,
		"NO_VALUE_FOR_PARAMETER: ) | No value passed for parameter 'a'")
	expectCalls(t, callDecls+`fun u() { dflt() }`,
		"NO_VALUE_FOR_PARAMETER: ) | No value passed for parameter 'a'")
	expectCalls(t, callDecls+`fun u() { dflt(1, "a", 2, 3) }`,
		"TOO_MANY_ARGUMENTS: 3 | Too many arguments for 'fun dflt(a: Int, b: String, c: Int)'")
	// constructors: primary and secondary
	expectCalls(t, callDecls+`fun u() { Box() }`,
		"NO_VALUE_FOR_PARAMETER: ) | No value passed for parameter 'width'")
	expectCalls(t, callDecls+`fun u() { Box(1, 2, "x", 4) }`,
		"TOO_MANY_ARGUMENTS: 4 | Too many arguments for 'constructor Box(w: Int, h: Int, l: String)'")
	// trailing lambda fills the last parameter
	expectCalls(t, callDecls+`fun u() { lam(1) { }; lamDefault { }; lamDefault(1) { } }`)
	expectCalls(t, callDecls+`fun u() { lam(1, {}) { } }`,
		"TOO_MANY_ARGUMENTS: { } | Too many arguments for 'fun lam(a: Int, block: () -> Unit)'")
	expectCalls(t, callDecls+`fun u() { lam() { } }`,
		"NO_VALUE_FOR_PARAMETER: ) | No value passed for parameter 'a'")
}

func TestCallNegatives(t *testing.T) {
	// defaults, varargs, spread, extension functions
	expectCalls(t, callDecls+`fun u(arr: Array<String>) { dflt(1); dflt(1, "b"); vara(1); vara(1, "a", "b", "c"); vara(1, *arr); vara(first = 1) }`)
	expectCalls(t, callDecls+`fun u(b: Box) { b.ext(1); Box(1); Box(1, "l"); Box(1, 2, "l"); b.resize(1, 2) }`)
	// infix, operator and invoke on values are not calls to the declared function
	expectCalls(t, `package p
infix fun Int.pow(e: Int): Int = e
class Op { operator fun invoke(a: Int) {} }
fun u(f: (Int) -> Unit, op: Op) { 1 pow 2; f(1); op(1); op(1, 2) }`)
	// a function-typed property or parameter of that name could be the callee
	expectCalls(t, callDecls+`class H(val two: (Int, Int, Int) -> Unit) { fun u() { two(1, 2, 3) } }`)
	expectCalls(t, callDecls+`fun u() { val two = { a: Int, b: Int, c: Int -> }; two(1, 2, 3) }`)
	// another overload accepts it
	expectCalls(t, callDecls+`fun two(a: Int, b: String, c: Int) {}
fun u() { two(1, "a", 3) }`)
	// overloads in other files
	if got := callProblems(`package p
fun over(a: Int) {}`, `package p
fun over(a: Int, b: Int) {}
fun u() { over(1, 2) }`); len(got) != 0 {
		t.Errorf("overload in another file: %v", got)
	}
	// JvmOverloads, expect/actual: not judged
	expectCalls(t, `package p
@JvmOverloads fun jo(a: Int, b: Int = 1) {}
expect fun ex(a: Int)
fun u() { jo(1, 2, 3); ex(1, 2) }`)
	// unknown callees, builtins and synthesized members are skipped
	expectCalls(t, `package p
data class D(val a: Int)
fun u(d: D) { unknown(1, 2); listOf(1, 2, 3); d.copy(a = 1); d.copy(b = 2); println(1, 2) }`)
	// constructor calls of abstract/enum/interface-like types are not judged
	expectCalls(t, `package p
abstract class A(val x: Int)
enum class E(val v: Int) { X(1) }
fun u() { object : A(1, 2) {} }`)
	// declarations and supertype constructor calls with a class body are not trailing lambdas
	expectCalls(t, callDecls+`class S : Box(1, "l") { fun m() = two(1, "x") }
open class P(val a: Int)
class Q : P(1) {
    fun f() {}
}`)
	// a call followed by a block on the next line
	expectCalls(t, callDecls+`fun u() {
    if (true) two(1, "a")
    { println() }
}`)
	// angle brackets at top level make the argument split uncertain
	expectCalls(t, callDecls+`fun u(a: Int, b: Int) { two(a < b, c > (3)) }`)
	// receiver lambdas of unknown type may provide the callee
	expectCalls(t, callDecls+`fun u(x: UnknownType) { x.run { two(1) } }`)
	// annotations
	expectCalls(t, callDecls+`@Suppress("a", "b") fun u() {}`)
}

func TestCallQualified(t *testing.T) {
	expectCalls(t, callDecls+`fun u(b: Box) { b.resize(1) }`,
		"NO_VALUE_FOR_PARAMETER: ) | No value passed for parameter 'h'")
	expectCalls(t, callDecls+`fun u(b: Box) { b.resize(1, 2, 3) }`,
		"TOO_MANY_ARGUMENTS: 3 | Too many arguments for 'fun resize(w: Int, h: Int)'")
	expectCalls(t, callDecls+`fun u(b: Box) { b.resize(w = 1, hh = 2) }`,
		"NAMED_PARAMETER_NOT_FOUND: hh | Cannot find a parameter with this name: hh")
	expectCalls(t, callDecls+`fun u(b: Box) { b.ext(1, 2) }`,
		"TOO_MANY_ARGUMENTS: 2 | Too many arguments for 'fun ext(x: Int)'")
	// receiver of unknown type
	expectCalls(t, callDecls+`fun u(x: Foo) { x.resize(1) }`)
	// subclass overloads reached through smart casts
	expectCalls(t, callDecls+`open class B2 { fun m(a: Int) {} }
class C2 : B2() { fun m(a: Int, b: Int) {} }
fun u(x: B2) { if (x is C2) x.m(1, 2) }`)
}

func TestCallLiteralMismatch(t *testing.T) {
	d := `package p
fun f(i: Int, s: String, d: Double, l: Long, c: Char, b: Boolean, fl: Float, by: Byte) {}
fun g(i: Int?, s: String?) {}
class Foo
fun h(x: Foo) {}
typealias Count = Int
fun k(n: Count) {}
fun <T> gen(x: T) {}
class Gen<T> { fun put(x: T) {} }
fun many(vararg xs: Int) {}
fun anyArg(a: Any, b: Any?, c: CharSequence, d: Comparable<String>, n: Number) {}
`
	const mm = "ARGUMENT_TYPE_MISMATCH: "
	expectCalls(t, d+`fun u() { f("abc", "s", 1.0, 1L, 'c', true, 1f, 1) }`,
		mm+`"abc" | Argument type mismatch: actual type is 'String', but 'Int' was expected.`)
	expectCalls(t, d+`fun u() { f(1, 1, 1.0, 1L, 'c', true, 1f, 1) }`,
		mm+`1 | Argument type mismatch: actual type is 'Int', but 'String' was expected.`)
	expectCalls(t, d+`fun u() { f(1, "s", 1, 1L, 'c', true, 1f, 1) }`,
		mm+`1 | Argument type mismatch: actual type is 'Int', but 'Double' was expected.`)
	expectCalls(t, d+`fun u() { f(1.0, "s", 1.0, 1L, 'c', true, 1f, 1) }`,
		mm+`1.0 | Argument type mismatch: actual type is 'Double', but 'Int' was expected.`)
	expectCalls(t, d+`fun u() { f(1, "s", 1.0, 1L, 'c', true, 1.0, 1) }`,
		mm+`1.0 | Argument type mismatch: actual type is 'Double', but 'Float' was expected.`)
	expectCalls(t, d+`fun u() { f(1, "s", 1.0, 1L, 'c', 1, 1f, 1) }`,
		mm+`1 | Argument type mismatch: actual type is 'Int', but 'Boolean' was expected.`)
	expectCalls(t, d+`fun u() { f(1, "s", 1.0, 1L, "c", true, 1f, 1) }`,
		mm+`"c" | Argument type mismatch: actual type is 'String', but 'Char' was expected.`)
	expectCalls(t, d+`fun u() { f(1, "s", 1.0, 1L, 'c', true, 1f, 1L) }`,
		mm+`1L | Argument type mismatch: actual type is 'Long', but 'Byte' was expected.`)
	expectCalls(t, d+`fun u() { f(1, null, 1.0, 1L, 'c', true, 1f, 1) }`,
		"NULL_FOR_NONNULL_TYPE: null | Null can not be a value of a non-null type 'String'.")
	expectCalls(t, d+`fun u() { f(i = -1, s = "x\${1}y", d = -2.5, l = 3, c = 'x', b = false, fl = 2f, by = 3) }`)
	expectCalls(t, d+`fun u() { f(s = 5, i = 1, d = 1.0, l = 1L, c = 'c', b = true, fl = 1f, by = 1) }`,
		mm+`5 | Argument type mismatch: actual type is 'Int', but 'String' was expected.`)
	// widening of integer literals: Long/Byte/Short ok, Double/Float not
	expectCalls(t, d+`fun u() { f(1, "s", 1.0, 1, 'c', true, 1f, 1) }`)
	// nullable parameters
	expectCalls(t, d+`fun u() { g(null, null); g(1, "s") }`)
	expectCalls(t, d+`fun u() { g("x", 1) }`,
		mm+`"x" | Argument type mismatch: actual type is 'String', but 'Int?' was expected.`,
		mm+`1 | Argument type mismatch: actual type is 'Int', but 'String?' was expected.`)
	// supertypes accept literals
	expectCalls(t, d+`fun u() { anyArg(1, null, "s", "t", 3); anyArg("a", "b", "c", "d", 2.0) }`)
	// project types, aliases, generics
	expectCalls(t, d+`fun u() { h(1) }`, mm+`1 | Argument type mismatch: actual type is 'Int', but 'Foo' was expected.`)
	expectCalls(t, d+`fun u() { k("x") }`, mm+`"x" | Argument type mismatch: actual type is 'String', but 'Count' was expected.`)
	expectCalls(t, d+`fun u() { k(1); gen(1); gen("x"); Gen<Int>().put(1); many(1, 2, 3) }`)
	expectCalls(t, d+`fun u() { many(1, "x") }`, mm+`"x" | Argument type mismatch: actual type is 'String', but 'Int' was expected.`)
	// every overload must reject
	expectCalls(t, d+`fun over(a: Int) {}
fun over(a: String) {}
fun u() { over(1); over("s"); over(1.0) }`,
	// over(1.0): both overloads reject but with different expected types: not reported
	)
	// a project class shadowing a standard type name disables the check (we cannot tell which is meant)
	expectCalls(t, `package p
class Int
fun shadow(a: Int) {}
fun u() { shadow("x") }`)
	// string templates, raw strings and char/number lookalikes
	expectCalls(t, d+`fun u(n: Int) { f("a$n b", "s", 1.0, 1L, 'c', true, 1f, 1) }`,
		mm+`"a$n b" | Argument type mismatch: actual type is 'String', but 'Int' was expected.`)
	expectCalls(t, d+`fun u(n: Int) { f(n + 1, "s" + "t", 1.0, 1L, 'c', true, 1f, 1) }`)
}

func TestInitializerMismatch(t *testing.T) {
	const im = "INITIALIZER_TYPE_MISMATCH: "
	expectCalls(t, `package p
val a: Int = "abc"
val b: String = 1
val c: Double = 1
val d: Float = 1.0
val e: Long = 1
val f: Byte = 1
val g: Short = 1
val h: Double = 1.0
val i: Any = "x"
val j: String? = null
val k: Int? = null
val l: Comparable<String> = "x"
val m: Char = 'c'
val n: Boolean = true
val o = 1
fun u() { val x: Int = "abc"; val y: Long = 5; var z: String = 'c' }
`,
		im+`"abc" | Initializer type mismatch: expected 'Int', actual 'String'.`,
		im+`1 | Initializer type mismatch: expected 'String', actual 'Int'.`,
		im+`1 | Initializer type mismatch: expected 'Double', actual 'Int'.`,
		im+`1.0 | Initializer type mismatch: expected 'Float', actual 'Double'.`,
		im+`"abc" | Initializer type mismatch: expected 'Int', actual 'String'.`,
		im+`'c' | Initializer type mismatch: expected 'String', actual 'Char'.`)
	expectCalls(t, `package p
val a: Int = null
val s: String = null
`,
		"NULL_FOR_NONNULL_TYPE: null | Null can not be a value of a non-null type 'Int'.",
		"NULL_FOR_NONNULL_TYPE: null | Null can not be a value of a non-null type 'String'.")
	// type parameters and delegated properties
	expectCalls(t, `package p
class G<Int> { val x: Int = "a" }
val d: Int by lazy { 1 }
class Foo
val q: Foo = 1
typealias S = String
val r: S = 1
val ok: S = "x"
`,
		im+`1 | Initializer type mismatch: expected 'Foo', actual 'Int'.`,
		im+`1 | Initializer type mismatch: expected 'S', actual 'Int'.`)
}

// libStubs loads the cached stubs of the first directory matching prefix (skips when absent).
func libStubs(t *testing.T, w *Workspace, prefixes ...string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	var srcs []LibSource
	for _, prefix := range prefixes {
		dirs, _ := filepath.Glob(filepath.Join(home, ".cache", "kotlin-lsp", "stubs", prefix+"*"))
		if len(dirs) == 0 {
			t.Skipf("library stubs %s not cached", prefix)
		}
		files, _ := filepath.Glob(filepath.Join(dirs[0], "*.kt"))
		for _, p := range files {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Skip("cannot read stubs")
			}
			srcs = append(srcs, LibSource{Path: p, Source: string(data)})
		}
	}
	w.SetLibraries(srcs)
}

func TestCallLibrary(t *testing.T) {
	w := New()
	libStubs(t, w, "material3-android-1.4.0")
	src := `package p
import androidx.compose.material3.Surface
import androidx.compose.material3.Text

fun u() {
    Surface(colr = 1) { }
    Surface(modifier = 1, 2, 3, 4, 5, 6, 7, 8, 9) { }
    Surface(shadowElevation = 1) { }
    Surface { }
    Surface(onClick = { }) { }
}
`
	f := w.Update(text.New("file:///lib.kt", 1, src), true)
	var got []string
	for _, p := range w.NewResolver().CallChecks(f) {
		got = append(got, p.Code+":"+f.Doc.Text[p.Start:p.End])
	}
	if len(got) != 1 || got[0] != "NAMED_PARAMETER_NOT_FOUND:colr" {
		t.Errorf("got %v", got)
	}
	for _, g := range got {
		if strings.Contains(g, "shadowElevation") || strings.Contains(g, "onClick") {
			t.Errorf("false positive %v", g)
		}
	}
}

func TestCallNoStdlibAndModifiers(t *testing.T) {
	w := New()
	src := callDecls + `fun u() { two(1); Box(); Make() }
fun Make(a: Int) {}
fun v(cb: suspend (Int, Int) -> Unit, x: Thread) { Thread(1, 2) }
`
	f := w.Update(text.New("file:///n.kt", 1, src), true)
	var got []string
	for _, p := range w.NewResolver().CallChecksNoStdlib(f) {
		got = append(got, p.Code+":"+f.Doc.Text[p.Start:p.End])
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "NO_VALUE_FOR_PARAMETER:),NO_VALUE_FOR_PARAMETER:)" {
		t.Errorf("limited mode: %v", got)
	}
	// `suspend (` in a function type is not a call
	if g := callProblems(`package p
fun f(cb: suspend (Int, Int) -> Unit) {}
fun suspend(a: Int) {}`); len(g) != 0 {
		t.Errorf("suspend: %v", g)
	}
}
