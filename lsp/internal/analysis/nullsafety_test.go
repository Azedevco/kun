package analysis

import (
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

const nullPrelude = `
package app
class User(val name: String, val nick: String?) { fun greet(): String = name; var mutableNick: String? = null }
fun findUser(id: Int): User? = null
fun nullableName(): String? = null
fun <T> T?.orDefault(d: T): T = this ?: d
fun String?.orEmpty2(): String = this ?: ""
fun String.shout(): String = this
fun <T : Any> T.nonNullOnly(): T = this
`

// unsafeNames returns the member names flagged as UNSAFE_CALL in src.
func unsafeNames(src string) []string {
	w := New()
	w.Update(text.New("file:///prelude.kt", 1, nullPrelude), true)
	f := w.Update(text.New("file:///t.kt", 1, "package app\n"+src), true)
	return unsafeIn(w, f)
}

func unsafeIn(w *Workspace, f *File) []string {
	r := w.NewResolver()
	code := f.Code()
	var out []string
	for j, t := range code {
		if t.Kind != kotlin.Ident {
			continue
		}
		if _, bad := r.UnsafeCall(f, j); bad {
			out = append(out, t.Text)
		}
	}
	sort.Strings(out)
	return out
}

func checkUnsafe(t *testing.T, src string, want ...string) {
	t.Helper()
	got := unsafeNames(src)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("unsafe %v, want %v\n%s", got, want, src)
	}
}

func TestUnsafeCallReported(t *testing.T) {
	checkUnsafe(t, `fun f(u: User?) { u.greet() }`, "greet")
	checkUnsafe(t, `fun f(u: User) { u.nick.length }`, "length")
	checkUnsafe(t, `fun f(u: User) { val n = u.nick; n.length }`, "length")
	checkUnsafe(t, `fun f() { findUser(1).greet() }`, "greet")
	checkUnsafe(t, `fun f() { val u = findUser(1); u.greet() }`, "greet")
	checkUnsafe(t, `fun f() { val u: User? = findUser(1); println(u.name) }`, "name")
	checkUnsafe(t, `fun f(l: List<User?>) { l.forEach { it.greet() } }`, "greet")
	checkUnsafe(t, `fun f(l: List<User>) { l.firstOrNull().greet() }`, "greet")
	checkUnsafe(t, `class C(val owner: User?) { fun m() { owner.greet() } }`, "greet")
	checkUnsafe(t, `fun f(u: User?) { val x = u.let { it.greet() } }`, "greet") // `it` is User? in a plain let
	checkUnsafe(t, `fun f(u: User?, v: User?) { u.greet(); v.greet() }`, "greet", "greet")
}

func TestUnsafeCallNotReported(t *testing.T) {
	for name, src := range map[string]string{
		"safe call":         `fun f(u: User?) { u?.greet() }`,
		"non-null":          `fun f(u: User) { u.greet() }`,
		"bang bang":         `fun f(u: User?) { u!!.greet() }`,
		"if not null":       `fun f(u: User?) { if (u != null) { u.greet() } }`,
		"if not null &&":    `fun f(u: User?) { if (u != null && u.greet().isEmpty()) {} }`,
		"null != x":         `fun f(u: User?) { if (null != u) u.greet() }`,
		"early return":      `fun f(u: User?) { if (u == null) return; u.greet() }`,
		"early throw":       `fun f(u: User?) { if (u == null) throw IllegalStateException(); u.greet() }`,
		"elvis return":      `fun f(u: User?) { val v = u ?: return; v.greet(); u.greet() }`,
		"requireNotNull":    `fun f(u: User?) { requireNotNull(u); u.greet() }`,
		"checkNotNull":      `fun f(u: User?) { checkNotNull(u) { "x" }; u.greet() }`,
		"when subject":      `fun f(u: User?) { when (u) { null -> {} else -> u.greet() } }`,
		"when branch":       `fun f(u: User?) { when { u == null -> {}; else -> u.greet() } }`,
		"is check":          `fun f(u: User?) { if (u is User) u.greet() }`,
		"let scoping":       `fun f(u: User?) { u?.let { it.greet(); u.greet() } }`,
		"var property":      `class C { var u: User? = null; fun m() { u.greet() } }`,
		"local var":         `fun f() { var u: User? = findUser(1); u.greet() }`,
		"initializer cast":  `fun f() { val u: User? = User("a", null); u.greet() }`,
		"nullable ext":      `fun f(s: String?) { s.orEmpty2(); s.orDefault("x") }`,
		"any members":       `fun f(u: User?) { u.toString(); u.hashCode(); u.equals(u) }`,
		"let on nullable":   `fun f(u: User?) { u.let { println(it) } }`,
		"non-null ext":      `fun f(u: User?) { u.greet2() }`,
		"smart cast before": `fun f(u: User?) { while (u == null) { return }; u.greet() }`,
		"unknown type":      `fun f(u: Mystery?) { u.something() }`,
		"safe chain":        `fun f(u: User?) { u?.name.greet() }`,
		"lambda var":        `fun f(l: List<User?>) { l.forEach { if (it != null) it.greet() } }`,
		"isNullOrEmpty":     `fun f(l: List<User>?) { if (!l.isNullOrEmpty()) l.size }`,
	} {
		if got := unsafeNames(src); len(got) != 0 {
			t.Errorf("%s: unexpected UNSAFE_CALL on %v\n%s", name, got, src)
		}
	}
}

func TestUnsafeCallMessage(t *testing.T) {
	got := UnsafeCallMessage(ParseType("String?"))
	want := "Only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type 'String?'."
	if got != want {
		t.Errorf("message = %q", got)
	}
}

func TestUnsafeCallStdlib(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib")
	f := loadSrc(w, "t.kt", `package app
class P(val name: String)
fun a(s: String?, m: Map<String, P>, l: List<P>, p: P?) {
    s.length
    s.isNullOrEmpty()
    s.orEmpty().length
    s?.length
    if (s != null) s.length
    m.get("k").name
    m["k"]?.name
    l.firstOrNull().name
    l.firstOrNull { it.name == "x" }.name
    l.find { true }?.name
    p.name
    p?.name
    val q = l.lastOrNull()
    q.name
    if (q == null) return
    q.name
}
`)
	got := unsafeIn(w, f)
	r := w.NewResolver()
	var lines []int
	for j, tk := range f.Code() {
		if tk.Kind == kotlin.Ident {
			if _, bad := r.UnsafeCall(f, j); bad {
				lines = append(lines, f.Doc.Position(tk.Start).Line+1)
			}
		}
	}
	wantLines := []int{4, 9, 11, 12, 14, 17}
	if len(lines) != len(wantLines) {
		t.Fatalf("flagged lines %v (names %v), want %v", lines, got, wantLines)
	}
	for i := range lines {
		if lines[i] != wantLines[i] {
			t.Fatalf("flagged lines %v, want %v", lines, wantLines)
		}
	}
}

func TestUnsafeCallLetAfterSmartCast(t *testing.T) {
	// `it` is User? in a plain let, but not when x was smart-cast before
	checkUnsafe(t, `fun f(u: User?) { if (u != null) u.let { it.greet() } }`)
	checkUnsafe(t, `fun f(u: User?) { if (u == null) return; u.let { it.greet() } }`)
	checkUnsafe(t, `fun f(u: User?) { u.let { it.greet() } }`, "greet")
	checkUnsafe(t, `fun f(u: User?) { u?.let { it.greet() } }`)
	checkUnsafe(t, `fun f(u: User?) { u!!.let { it.greet() } }`)
}
