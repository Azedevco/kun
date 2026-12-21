package analysis

// Regression tests for the false positives found by running `check` over real projects.

import (
	"strings"
	"testing"
)

func TestSmartCastAfterNotIsExit(t *testing.T) {
	check(t, "package p\nopen class A\nclass B : A() { val x = 1 }\nfun d(c: A) { if (c !is B) return; println(c.x) }\nfun d2(cs: List<A>) { for (c in cs) { if (c !is B) continue\n println(c.x) } }\nfun d3(c: A) { if (c !is B) throw IllegalStateException(); println(c.x) }\n")
}

func TestWhenSafeSubjectSmartCast(t *testing.T) {
	checkUnsafe(t, `class I { val action: String? = null; val data = "" }
fun e(i: I?) = when (i?.action) { "a" -> i.data; else -> null }
fun e2(i: I?) = when (i?.action) { "a", "b" -> i.data; null -> ""; else -> i.data }
fun e3(i: I?) { when (i?.action) { null -> i.data; else -> "" } }
`, "data")
}

func TestNullableAsBeforeNewline(t *testing.T) {
	check(t, "package p\nfun f4(s: Any?): Int { val a2 = s as String?\n    return a2?.length ?: 0 }\nfun f5(s: Any?) { val a = s as String?\n if (a != null) println(a.length) }\n")
	checkUnsafe(t, "fun f5(s: Any?) { val a = s as String?\n if (a != null) println(a.length) }\nfun f6(s: Any?) { val a = s as String?\n println(a.length) }\n", "length")
}

func TestNotNullGenericInference(t *testing.T) {
	checkUnsafe(t, `fun g(xs: List<String>, ys: List<String>) {
    val c = xs.mapNotNull { runCatching { findUser(1)!! }.getOrNull() }.filter { it.name.isEmpty() }
    val c2 = xs.mapNotNull { findUser(it.length) }.map { it.name }
    val b = listOfNotNull(xs.firstOrNull(), ys.firstOrNull()).map { it.length }
    val d = listOfNotNull(nullableName()).first().length
}
`)
}

func TestReceiverPropertyType(t *testing.T) {
	tmExpect(t, `
class Size(val width: Float, val height: Float)
class Offset(val x: Float, val y: Float)
interface DrawScope { val size: Size }
fun DrawScope.h() { val y = size.height / 2; Offset(0f, y) }
fun Canvas(onDraw: DrawScope.() -> Unit) {}
fun k() { Canvas { val y = size.height / 2; Offset(0f, y); Offset(size.width, 1f) } }
`, 0)
}

func checkMain(t *testing.T, files map[string]string, main string, want ...string) {
	t.Helper()
	all := map[string]string{"main.kt": main}
	for n, src := range files {
		all[n] = src
	}
	checkFiles(t, all, "main.kt", want...)
}

func TestNestedClassDoesNotShadowTopLevel(t *testing.T) {
	checkMain(t, map[string]string{"models.kt": "package m\ndata class Approval(val deciderId: String)\n"},
		"package m\nsealed interface Offer { data class Approval(val runId: String) : Offer }\nfun mayDecide(approval: Approval): String = approval.deciderId\n")
	// inside the outer class the nested one is meant
	checkMain(t, map[string]string{"models.kt": "package m\ndata class Approval(val deciderId: String)\n"},
		"package m\nsealed interface Offer { data class Approval(val runId: String) : Offer\n fun g(a: Approval) = a.runId }\n")
}

func TestQualifiedNestedType(t *testing.T) {
	checkMain(t, map[string]string{
		"c.kt": "package m\nsealed interface Step { data class Waiting(val paused: Boolean) : Step }\n"},
		"package m\nsealed interface Stopping { data class Waiting(val a: Long) : Stopping }\nfun drain(step: Step.Waiting) = step.paused\nfun drain2(s: Stopping.Waiting) = s.a\n")
}

func TestImportedOuterNested(t *testing.T) {
	checkMain(t, map[string]string{
		"a.kt": "package a\ninterface Interceptor { interface Chain { fun proceed(): Int } }\n",
		"b.kt": "package b\ninterface Interceptor { interface Chain { fun proceed(): String } }\n"},
		"package m\nimport b.Interceptor\nfun f(chain: Interceptor.Chain) { chain.proceed().length }\n")
}

func TestMemberTypeInDeclaringScope(t *testing.T) {
	checkMain(t, map[string]string{
		"a1.kt": "package a\ndata class Payout(val amount: String)\n",
		"a2.kt": "package a\ndata class Resp(val payouts: List<Payout>)\n",
		"b.kt":  "package b\nclass BigDecimal\ndata class Payout(val amount: BigDecimal)\n"},
		"package m\nimport b.Payout\nimport a.Resp\nfun String?.toMoney() = 0\nfun f(r: Resp) = r.payouts.map { Payout(it.amount.toMoney()) }\nfun g(r: Resp) = r.payouts.first().amount.toMoney()\n")
}

func TestScopedMemberType(t *testing.T) {
	checkMain(t, map[string]string{
		"u.kt": "package android.util\nclass Size(val width: Int, val height: Int)\n",
		"g.kt": "package geo\nclass Size(val width: Float, val height: Float) { fun isEmpty() = false }\n",
		"d.kt": "package draw\nimport geo.Size\ninterface DrawScope { val size: Size }\n"},
		"package m\nimport draw.DrawScope\nfun DrawScope.h() = size.isEmpty()\n")
}

func TestInheritedJavaStatics(t *testing.T) {
	w := New()
	w.SetLibraries([]LibSource{{Path: "/lib/android.view.kt", Source: "package android.view\nopen class ViewGroup {\n    open class LayoutParams {\n        companion object {\n            val WRAP_CONTENT: Int\n        }\n    }\n    open class MarginLayoutParams : ViewGroup.LayoutParams\n}\ninterface DialogInterface {\n    companion object {\n        val BUTTON_POSITIVE: Int\n    }\n}\nopen class AlertDialog : DialogInterface\nopen class DatePickerDialog : AlertDialog, DialogInterface\n"},
		{Path: "/lib/android.widget.kt", Source: "package android.widget\nimport android.view.ViewGroup\nopen class FrameLayout {\n    open class LayoutParams : ViewGroup.MarginLayoutParams\n}\n"}})
	f := loadSrc(w, "main.kt", "package m\nimport android.widget.FrameLayout\nimport android.view.DatePickerDialog\nval a = FrameLayout.LayoutParams.WRAP_CONTENT\nval b = DatePickerDialog.BUTTON_POSITIVE\nval c = DatePickerDialog.BUTTON_NOPE\n")
	if got := strings.Join(flaggedNames(w, f), ","); got != "BUTTON_NOPE" {
		t.Errorf("flagged %v, want BUTTON_NOPE", got)
	}
}

func TestWhenSafeSubjectConstantRef(t *testing.T) {
	checkUnsafe(t, `class I { val action: String? = null; val data = "" }
object K { const val VIEW = "v" }
fun e(i: I?) = when (i?.action) { K.VIEW -> i.data; else -> null }
`)
}

func TestAliasedSafeChainSilent(t *testing.T) {
	checkUnsafe(t, `fun f(u: User?) {
    val v = u?.nick?.also { }
    val w = v?.also { u.greet() }
}
fun g(u: User?) { u.greet() }
`, "greet")
}

func TestQualifiedSupertypeMembers(t *testing.T) {
	w := New()
	w.SetLibraries([]LibSource{{Path: "/lib/androidx.work.kt", Source: `package androidx.work
import java.util.concurrent.TimeUnit
class Constraints {
    class Builder {
        fun build(): Constraints
    }
}
class PeriodicWorkRequest : WorkRequest {
    class Builder : WorkRequest.Builder<PeriodicWorkRequest.Builder, PeriodicWorkRequest> {
        constructor(a: Long)
    }
}
abstract class WorkRequest {
    abstract class Builder<B : WorkRequest.Builder<B, *>, W : WorkRequest> {
        fun build(): W
        fun setConstraints(constraints: Constraints): B
    }
}
inline fun <reified W : Any> PeriodicWorkRequestBuilder(repeatInterval: Long): PeriodicWorkRequest.Builder
`}, {Path: "/lib/other.kt", Source: "package other\nclass A { class Builder }\nclass B { class Builder }\nclass C { class Builder }\nclass D { class Builder }\nclass E { class Builder }\n"}})
	f := loadSrc(w, "main.kt", "package m\nimport androidx.work.*\nfun s() {\n  val r = PeriodicWorkRequestBuilder<String>(15L)\n    .setConstraints(Constraints.Builder().build())\n    .build()\n  PeriodicWorkRequestBuilder<String>(1L).nope()\n}\n")
	if got := strings.Join(flaggedNames(w, f), ","); got != "nope" {
		t.Errorf("flagged %v, want nope", got)
	}
}

func TestIfBranchSmartCastValue(t *testing.T) {
	tmExpect(t, `
fun takeF(f: Float) {}
fun f(d: Float?, n: Float) {
    val a = if (d != null && d > n) d else n
    takeF(a)
    val b = if (d != null) d else n
    takeF(b)
    val c = if (d == null) n else d
    takeF(c)
}
`, 0)
}
