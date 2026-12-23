package analysis

import "testing"

// Each case wraps its body in `fun f(x: User?, y: User?, s: String?, l: List<User>?) { ... }`.
// bad: the use of `x` (marked x.greet()) must be reported; good: it must not.

const flowHead = `fun f(x: User?, y: User?, s: String?, l: List<User>?, m: List<User>, n: Int) {
`

func flowSrc(body string) string { return flowHead + body + "\n}" }

func TestFlowReported(t *testing.T) {
	for name, body := range map[string]string{
		"guard ended":              `if (x != null) { }; x.greet()`,
		"guard else":               `if (x != null) { } else { x.greet() }`,
		"unrelated early return":   `if (y == null) return; x.greet()`,
		"unrelated guard":          `if (y != null) { x.greet() }`,
		"null branch":              `if (x == null) { x.greet() }`,
		"null branch no exit":      `if (x == null) { println("no") }; x.greet()`,
		"or wrong side":            `if (x == null && y == null) return; x.greet()`,
		"and not enough":           `if (x != null || y != null) { x.greet() }`,
		"and after":                `val ok = x != null && n > 1; x.greet()`,
		"or rhs":                   `if (x != null || x.greet().isEmpty()) {}`,
		"negation wrong":           `if (!(x != null)) { x.greet() }`,
		"elvis no jump":            `val z = x ?: y; x.greet()`,
		"elvis other":              `val z = y ?: return; x.greet()`,
		"bang on other":            `y!!; x.greet()`,
		"require other":            `requireNotNull(y); x.greet()`,
		"require unrelated":        `require(n > 0); x.greet()`,
		"when other":               `when (y) { null -> return; else -> {} }; x.greet()`,
		"when null branch":         `when (x) { null -> x.greet(); else -> {} }`,
		"when no exit":             `when (x) { null -> println(); else -> {} }; x.greet()`,
		"when cond branch":         `when { x == null -> x.greet(); else -> {} }`,
		"while body":               `while (y != null) { x.greet() }`,
		"after while":              `while (x != null) { println() }; x.greet()`,
		"let other":                `y?.let { x.greet() }`,
		"after let":                `x?.let { println(it) }; x.greet()`,
		"after is":                 `if (x is User) { }; x.greet()`,
		"is negated body":          `if (x !is User) { x.greet() }`,
		"nullable is":              `if (x is User?) { x.greet() }`,
		"isNullOrEmpty other":      `if (l.isNullOrEmpty()) return; x.greet()`,
		"nullorempty true branch":  `if (l.isNullOrEmpty()) { x.greet() }`,
		"safe call true":           `if (x?.name == null) { x.greet() }`,
		"return in else only":      `if (x != null) { println() } else { return }; y.greet(); x.greet()`,
		"loop break":               `for (i in 0..n) { if (x == null) break }; x.greet()`,
		"conditional return":       `if (n > 0) { if (x == null) return }; x.greet()`,
		"continue does not narrow": `for (i in 0..n) { if (n > 2) continue; x.greet() }`,
		"try body":                 `try { requireNotNull(x) } catch (e: Exception) { }; x.greet()`,
		"in lambda unrelated":      `m.forEach { if (y != null) x.greet() }`,
		"else branch of nonnull":   `if (x != null) println() else x.greet()`,
		"guard in other fun":       `fun g() { if (x == null) return }; x.greet()`,
		"assert ne":                `check(n > 0) { "x" }; x.greet()`,
	} {
		src := flowSrc(body)
		got := unsafeNames(src)
		found := false
		for _, g := range got {
			found = found || g == "greet"
		}
		if !found {
			t.Errorf("%s: expected UNSAFE_CALL on greet, got %v\n%s", name, got, src)
		}
	}
}

func TestFlowNotReported(t *testing.T) {
	for name, body := range map[string]string{
		"if then":              `if (x != null) { x.greet() }`,
		"if single":            `if (x != null) x.greet()`,
		"if else null":         `if (x == null) { println() } else { x.greet() }`,
		"if else expr":         `val z = if (x == null) 0 else x.greet().length`,
		"early return":         `if (x == null) return; x.greet()`,
		"early return block":   `if (x == null) { println("no"); return }; x.greet()`,
		"early throw":          `if (x == null) throw IllegalStateException(); x.greet()`,
		"early continue":       `for (i in 0..n) { if (x == null) continue; x.greet() }`,
		"early break":          `while (true) { if (x == null) break; x.greet() }`,
		"nothing call":         `if (x == null) error("no"); x.greet()`,
		"todo":                 `if (x == null) TODO(); x.greet()`,
		"and chain":            `if (x != null && x.greet().isEmpty()) {}`,
		"and two":              `if (x != null && y != null) { x.greet(); y.greet() }`,
		"or null":              `if (x == null || x.greet().isEmpty()) return`,
		"or then return":       `if (x == null || y == null) return; x.greet(); y.greet()`,
		"negation":             `if (!(x == null)) { x.greet() }`,
		"negation nested":      `if (!(x == null || y == null)) { x.greet() }`,
		"double negation":      `if (!!(x != null)) { x.greet() }`,
		"nested parens":        `if (((x != null))) { x.greet() }`,
		"not-eq in not":        `if (!(x == null) && n > 0) { x.greet() }`,
		"null on left":         `if (null != x) { x.greet() }`,
		"elvis return":         `x ?: return; x.greet()`,
		"val elvis return":     `val z = x ?: return; x.greet()`,
		"elvis throw":          `val z = x ?: throw IllegalStateException(); x.greet()`,
		"elvis continue":       `for (i in 0..n) { val z = x ?: continue; x.greet() }`,
		"elvis error":          `val z = x ?: error("x"); x.greet()`,
		"bang bang":            `x!!; x.greet()`,
		"bang bang chain":      `x!!.name; x.greet()`,
		"requireNotNull":       `requireNotNull(x); x.greet()`,
		"requireNotNull msg":   `requireNotNull(x) { "x" }; x.greet()`,
		"checkNotNull":         `checkNotNull(x); x.greet()`,
		"require ne":           `require(x != null); x.greet()`,
		"require ne msg":       `require(x != null) { "x" }; x.greet()`,
		"check ne":             `check(x != null); x.greet()`,
		"assert ne":            `assert(x != null); x.greet()`,
		"require and":          `require(x != null && y != null); x.greet(); y.greet()`,
		"when subject null":    `when (x) { null -> {}; else -> x.greet() }`,
		"when subject return":  `when (x) { null -> return; else -> {} }; x.greet()`,
		"when no subject":      `when { x == null -> return; else -> x.greet() }`,
		"when no subject end":  `when { x == null -> return }; x.greet()`,
		"when is":              `when (x) { is User -> x.greet(); else -> {} }`,
		"when not is":          `when (x) { !is User -> return; else -> {} }; x.greet()`,
		"when val subject":     `when (val z = x) { null -> {}; else -> x.greet() }`,
		"when and branch":      `when { y != null && x != null -> x.greet(); else -> {} }`,
		"when multi cond":      `when { x != null -> x.greet(); y != null -> y.greet() }`,
		"when else if":         `when { x == null -> {}; n > 0 -> x.greet(); else -> x.greet() }`,
		"is check":             `if (x is User) { x.greet() }`,
		"is and":               `if (x is User && x.greet().isEmpty()) {}`,
		"not is return":        `if (x !is User) return; x.greet()`,
		"while":                `while (x != null) { x.greet(); break }`,
		"while and":            `while (x != null && n > 0) { x.greet() }`,
		"while null":           `while (x == null) { println() }; x.greet()`,
		"safe let":             `x?.let { x.greet() }`,
		"safe also":            `x?.also { x.greet() }`,
		"safe let chain":       `x?.name?.let { x.greet() }`,
		"safe eq true":         `if (x?.name?.isNotEmpty() == true) x.greet()`,
		"safe ne null":         `if (x?.name != null) { x.greet() }`,
		"safe eq literal":      `if (x?.nick == "a") { x.greet() }`,
		"safe elvis false":     `if (x?.name?.isEmpty() ?: false) { x.greet() }`,
		"safe elvis return":    `x?.name ?: return; x.greet()`,
		"is null or empty":     `if (!l.isNullOrEmpty()) { l.size }`,
		"nullorempty return":   `if (l.isNullOrEmpty()) return; l.size`,
		"nullorblank":          `if (s.isNullOrBlank()) return; s.length`,
		"nullorblank else":     `if (s.isNullOrBlank()) println() else s.length`,
		"nested if":            `if (n > 0) { if (x != null) { if (n > 1) { x.greet() } } }`,
		"guard in lambda":      `m.forEach { if (x != null) x.greet() }`,
		"outer guard lambda":   `if (x != null) { m.forEach { x.greet() } }`,
		"outer guard local fn": `if (x != null) { fun g() = x.greet(); g() }`,
		"return guard lambda":  `if (x == null) return; m.forEach { x.greet() }`,
		"string template":      `if (x != null) println("${x.greet()}")`,
		"in call arg":          `if (x != null) println(x.greet())`,
		"else if":              `if (y == null) { } else if (x != null) { x.greet() }`,
		"else if return":       `if (n > 0) { return } else if (x == null) { return }; x.greet()`,
		"both branches":        `if (n > 0) { requireNotNull(x) } else { requireNotNull(x) }; x.greet()`,
		"branches exit":        `if (x == null) { if (n > 0) return else return }; x.greet()`,
		"try narrowing":        `try { requireNotNull(x); x.greet() } catch (e: Exception) { }`,
		"after loop":           `while (x == null) { return }; x.greet()`,
		"eq non null":          `if (x == y) { x.greet() }`,
		"labeled return":       `m.forEach { if (x == null) return@forEach; x.greet() }`,
		"dead code":            `return; x.greet()`,
		"do while":             `do { println() } while (x == null); x.greet()`,
		"when break":           `while (true) { when { x == null -> break }; break }`,
		"also mention":         `println(x); if (x == null) return; x.greet()`,
		"nullable is no":       `if (x is User) x.greet() else println()`,
		"smart in cond else":   `if (x == null) println() else if (n > 0) x.greet()`,
		"x equals":             `if (x == null) return else x.greet()`,
	} {
		src := flowSrc(body)
		if got := unsafeNames(src); len(got) != 0 {
			t.Errorf("%s: unexpected UNSAFE_CALL on %v\n%s", name, got, src)
		}
	}
}

func TestFlowProperties(t *testing.T) {
	pre := "class P(val owner: User?, val inner: Inner?) { fun m(i: Inner, n: Int) {\n"
	post := "\n} }\nclass Inner(val u: User?)\n"
	for name, c := range map[string]struct {
		body string
		bad  bool
	}{
		"prop guard":         {`if (owner != null) owner.greet()`, false},
		"prop guard this":    {`if (this.owner != null) owner.greet()`, false},
		"prop guard this 2":  {`if (owner != null) this.owner.greet()`, false},
		"prop unguarded":     {`owner.greet()`, true},
		"prop wrong branch":  {`if (owner != null) { } ; owner.greet()`, true},
		"path guard":         {`if (i.u != null) i.u.greet()`, false},
		"path guard 2":       {`val k = i.u ?: return; k.greet()`, false},
		"path unguarded":     {`i.u.greet()`, true},
		"path wrong guard":   {`if (i.u != null) { }; i.u.greet()`, true},
		"path other guarded": {`if (owner != null) i.u.greet()`, true},
		"path via safe":      {`if (inner?.u != null) inner.u.greet()`, false},
	} {
		got := unsafeNames("class User2\n" + pre + c.body + post)
		bad := false
		for _, g := range got {
			bad = bad || g == "greet"
		}
		if bad != c.bad {
			t.Errorf("%s: flagged=%v want %v (%v)\n%s", name, bad, c.bad, got, c.body)
		}
	}
}

func TestFlowVarStaysSilent(t *testing.T) {
	checkUnsafe(t, `fun f() { var u: User? = findUser(1); if (n() > 0) { u = null }; u.greet() }
fun n() = 1`)
}

func TestFlowShadowing(t *testing.T) {
	// a check on another variable with the same name does not count
	checkUnsafe(t, `fun f(u: User?, l: List<User?>) { l.forEach { u -> if (u != null) { } }; u.greet() }`, "greet")
	checkUnsafe(t, `fun f(l: List<User?>) { l.forEach { if (it != null) { } }; l.forEach { it.greet() } }`, "greet")
	checkUnsafe(t, `fun f(l: List<User?>) { l.forEach { if (it != null) it.greet() } }`)
}

func TestFlowNestedDeclarations(t *testing.T) {
	// facts about stable values carry into local functions, local classes and anonymous objects
	checkUnsafe(t, `fun f(x: User?) { if (x != null) { val o = object : Runnable { override fun run() { x.greet() } } } }`)
	checkUnsafe(t, `fun f(x: User?) { if (x == null) return; class L { fun m() = x.greet() } }`)
	checkUnsafe(t, `fun f(x: User?, y: User?) { if (y != null) { val o = object : Runnable { override fun run() { x.greet() } } } }`, "greet")
	checkUnsafe(t, `fun f(x: User?) { fun g() { x.greet() } }`, "greet")
	checkUnsafe(t, `fun f(x: User?) { if (x != null) { } ; val o = object : Runnable { override fun run() { x.greet() } } }`, "greet")
}

func TestFlowFallbackIsSilent(t *testing.T) {
	// a construct the flow parser does not understand falls back to the textual rule
	checkUnsafe(t, `fun f(x: User?) { if (x != null) { }; val v = @@@ ; x.greet() }`)
	// a contract-declaring helper silences instead of guessing
	checkUnsafe(t, `fun f(x: User?) { ensure(x); x.greet() }
fun ensure(u: User?) { contract { returns() implies (u != null) } }`)
}
