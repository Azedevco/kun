package analysis

import (
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

const delegateLib = `package rt

import kotlin.reflect.KProperty

interface State<out T> { val value: T }
interface MutableState<T> : State<T> { override var value: T }
fun <T> mutableStateOf(v: T): MutableState<T> = TODO()
fun <T> remember(calc: () -> T): T = calc()

operator fun <T> State<T>.getValue(thisObj: Any?, property: KProperty<*>): T = value
operator fun <T> MutableState<T>.setValue(thisObj: Any?, property: KProperty<*>, value: T) { this.value = value }

class Box { operator fun getValue(r: Any?, p: KProperty<*>): Int = 1 }
class Cell {
    operator fun getValue(r: Any?, p: KProperty<*>): Int = 1
    operator fun setValue(r: Any?, p: KProperty<*>, v: Int) {}
}
class Prov
operator fun Prov.provideDelegate(r: Any?, p: KProperty<*>): Cell = Cell()
class Plain
`

func delegateProblems(app string, extra ...string) []string {
	w := New()
	w.Update(text.New("file:///rt.kt", 1, delegateLib), true)
	for i, s := range extra {
		w.Update(text.New("file:///x"+string(rune('a'+i))+".kt", 1, s), true)
	}
	f := w.Update(text.New("file:///app.kt", 1, app), true)
	var out []string
	for _, p := range w.NewResolver().DelegateChecks(f) {
		out = append(out, p.Func+"|"+f.AST.Src[p.Start:p.End]+"|"+strings.Join(p.Imports, ","))
	}
	return out
}

func wantDelegate(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestDelegateMissingBoth(t *testing.T) {
	wantDelegate(t, delegateProblems(`package app

import rt.mutableStateOf

fun f() {
    var x by mutableStateOf(1)
    println(x)
}
`), "getValue|mutableStateOf(1)|rt.getValue", "setValue|mutableStateOf(1)|rt.setValue")
}

func TestDelegateMissingGetValueVal(t *testing.T) {
	wantDelegate(t, delegateProblems(`package app

import rt.mutableStateOf

class A {
    val x by mutableStateOf("s")
}
val top by mutableStateOf(2)
`), `getValue|mutableStateOf("s")|rt.getValue`, "getValue|mutableStateOf(2)|rt.getValue")
}

func TestDelegateOnlySetValueMissing(t *testing.T) {
	wantDelegate(t, delegateProblems(`package app

import rt.mutableStateOf
import rt.getValue

fun f() {
    var x by mutableStateOf(1)
}
`), "setValue|mutableStateOf(1)|rt.setValue")
}

func TestDelegateValOnMutableStateNeedsOnlyGetValue(t *testing.T) {
	wantDelegate(t, delegateProblems(`package app

import rt.mutableStateOf
import rt.getValue

fun f() {
    val x by mutableStateOf(1)
}
`))
}

func TestDelegateNegatives(t *testing.T) {
	cases := map[string]string{
		"imported": `package app
import rt.mutableStateOf
import rt.getValue
import rt.setValue
fun f() { var x by mutableStateOf(1) }
`,
		"star import": `package app
import rt.*
fun f() { var x by mutableStateOf(1) }
`,
		"member operator": `package app
import rt.Cell
fun f() { var x by Cell(); val y by rt.Box() }
`,
		"lazy": `package app
fun f() { val x by lazy { 1 } }
`,
		"map": `package app
class C(val map: Map<String, Any?>) { val a: String by map }
`,
		"provideDelegate": `package app
import rt.Prov
import rt.provideDelegate
fun f() { val x by Prov() }
`,
		"unknown type": `package app
fun f() { var x by Unknown.make() }
`,
		"unresolved import": `package app
import rt.mutableStateOf
import nowhere.getValue
fun f() { val x by mutableStateOf(1) }
`,
		"uncertain generic": `package app
fun <T> g(t: T) { val x by t }
`,
	}
	for name, src := range cases {
		if got := delegateProblems(src); len(got) != 0 {
			t.Errorf("%s: unexpected %q", name, got)
		}
	}
}

func TestDelegateSamePackage(t *testing.T) {
	// extensions declared in the file's own package are visible without import
	w := New()
	w.Update(text.New("file:///rt.kt", 1, strings.Replace(delegateLib, "package rt", "package app", 1)), true)
	f := w.Update(text.New("file:///app.kt", 1, `package app

fun f() {
    var x by mutableStateOf(1)
}
`), true)
	if got := w.NewResolver().DelegateChecks(f); len(got) != 0 {
		t.Errorf("unexpected %+v", got)
	}
}

func TestDelegateNoCandidateAtAll(t *testing.T) {
	got := delegateProblems(`package app

import rt.Plain

fun f() {
    val x by Plain()
}
`)
	if len(got) != 1 || !strings.HasPrefix(got[0], "getValue|Plain()|") {
		t.Errorf("got %q", got)
	}
}

func TestDelegateRememberLambda(t *testing.T) {
	wantDelegate(t, delegateProblems(`package app

import rt.mutableStateOf
import rt.remember

fun f() {
    var x by remember { mutableStateOf(1) }
}
`), "getValue|remember { mutableStateOf(1) }|rt.getValue", "setValue|remember { mutableStateOf(1) }|rt.setValue")
}
