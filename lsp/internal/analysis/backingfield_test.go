package analysis

import (
	"strings"
	"testing"
)

const flowDecls = `
package p
interface SF<T> { val value: T }
interface MSF<T> : SF<T> { override var value: T; fun emit(v: T) }
fun <T> MSF(v: T): MSF<T> = TODO()
inline fun <T> MSF<T>.update(f: (T) -> T) {}
class Item(val n: Int) { fun copy(): Item = this }
`

// kotlinconf-app: inside the class, a property with an explicit backing field (Kotlin 2.3) has
// the type of the field: `emit` is a member of the field's MutableStateFlow.
func TestExplicitBackingFieldType(t *testing.T) {
	check(t, flowDecls+`
class C {
    val a: SF<Boolean>
        field = MSF(false)
    val b: SF<List<Item>>
        field = MSF<List<Item>>(listOf())
    fun g() {
        a.emit(true)
        b.update { old -> old }
        b.value.first().copy()
        a.nothing()
    }
}
`, "nothing")
}

// kotlinconf-app: `flow { emit(x) }` infers its element type from the emit calls (builder
// inference); without modelling that, the element type is unknown, never a wrong one.
func TestBuilderInferenceUnknown(t *testing.T) {
	check(t, `
package p
interface FlowCollector<in T> { suspend fun emit(value: T) }
interface Flow<out T>
fun <T> flow(block: suspend FlowCollector<T>.() -> Unit): Flow<T> = TODO()
fun <T1, T2, R> combine(a: Flow<T1>, b: Flow<T2>, transform: suspend (T1, T2) -> R): Flow<R> = TODO()
class Lib(val name: String)
fun <T> T.also2(): T = this
class C {
    private val libs = flow { emit(Lib("a")) }
    private val other = flow { emit(1) }
    val a = combine(libs, other) { l, o -> l.name }
}
`)
}

func TestBuilderInferenceFlow(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib", "kotlinx-coroutines-core-jvm")
	f := loadSrc(w, "t.kt", `package app
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.flow
class Lib(val name: String)
class C {
    private val text = MutableStateFlow("")
    private val libs = flow { emit(listOf(Lib("a"))) }
    private val libs2: Flow<List<Lib>> = flow { emit(listOf<Lib>()) }
    val a = combine(libs, text) { l, s -> l.map { it.name } }
    val b = combine(libs2, text) { l, s -> l.map { it.name }; l.mapp }
}
`)
	if got := flaggedNames(w, f); strings.Join(got, ",") != "mapp" {
		t.Errorf("flagged %v, want [mapp]", got)
	}
}
