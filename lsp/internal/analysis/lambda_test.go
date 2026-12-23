package analysis

import (
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

// scopeLib is a tiny stand-in for a Compose-like library, declared in source.
const scopeLib = `
package ui
interface Modifier { companion object : Modifier }
interface RowScope {
    fun Modifier.weight(weight: Float): Modifier
    fun align(a: Int): Int
}
interface ColumnScope {
    fun Modifier.fillMaxHeight(): Modifier
}
interface LazyListScope {
    fun items(count: Int, itemContent: LazyItemScope.(Int) -> Unit)
    fun item(content: LazyItemScope.() -> Unit)
}
interface LazyItemScope { fun animateItem(): Int }
fun Row(modifier: Modifier = Modifier, content: @Composable RowScope.() -> Unit) {}
fun Column(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {}
fun LazyColumn(modifier: Modifier = Modifier, content: LazyListScope.() -> Unit) {}
fun Button(onClick: () -> Unit, content: @Composable () -> Unit) {}
fun Box(content: @Composable () -> Unit) {}
fun <T> remember(calc: () -> T): T
fun <T> T.myApply(block: T.() -> Unit): T
fun <T, R> myWith(receiver: T, block: T.() -> R): R
class Person(val name: String) { fun greet(): String = name }
class Box2<T>(val value: T) { fun get(): T = value }
fun <T> Box2<T>.each(action: (T) -> Unit) {}
fun unknownBuilder(body: Mystery.() -> Unit) {}
`

func lambdaWorkspace(src string) (*Workspace, *File) {
	w := New()
	w.Update(text.New("file:///lib.kt", 1, scopeLib), true)
	f := w.Update(text.New("file:///t.kt", 1, "package app\nimport ui.*\n"+src), true)
	return w, f
}

func checkL(t *testing.T, src string, want ...string) {
	t.Helper()
	w, f := lambdaWorkspace(src)
	got := flaggedNames(w, f)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("flagged %v, want %v\n%s", got, want, src)
	}
}

func TestLambdaReceiverFromParameterType(t *testing.T) {
	// unqualified typo inside a receiver lambda is reported now that RowScope is fully known
	checkL(t, `fun a() { Row { weightt(1f) } }`, "weightt")
	checkL(t, `fun a() { Row { align(1) } }`)
	// qualified: a typo on Modifier is reported, the real member extension is not
	checkL(t, `fun a() { Row { Modifier.weightt(1f) } }`, "weightt")
	checkL(t, `fun a() { Row { Modifier.weight(1f) } }`)
	// members of the other scope are not visible in a Row
	checkL(t, `fun a() { Row { Modifier.fillMaxHeight() } }`)
	// nested lambdas: the innermost receiver wins, outer members stay visible
	checkL(t, `fun a() { Row { Column { Modifier.fillMaxHeight(); align(2) } } }`)
	checkL(t, `fun a() { Column { Row { align(1); nopeX() } } }`, "nopeX")
	// lambda argument in parentheses / named
	checkL(t, `fun a() { Row(content = { alignn(1) }) }`, "alignn")
	checkL(t, `fun a() { Row(Modifier, { alignn(1) }) }`, "alignn")
	// `this` has the receiver type
	checkL(t, `fun a() { Row { this.align(1); this.alignn(1) } }`, "alignn")
	// LazyColumn { items(..) { ... } }
	checkL(t, `fun a() { LazyColumn { items(3) { animateItem(); animateItemm() } } }`, "animateItemm")
}

func TestLambdaWithoutReceiver(t *testing.T) {
	// `() -> Unit`: names are resolved normally
	checkL(t, `fun a() { Button({ }) { missingName() } }`, "missingName")
	checkL(t, `fun a() { Box { missingName() } }`, "missingName")
}

func TestLambdaReceiverUnknownStaysSuppressed(t *testing.T) {
	// receiver type Mystery does not exist: members are unknown
	checkL(t, `fun a() { unknownBuilder { whatever() } }`)
	// callee we cannot resolve
	checkL(t, `fun a() { somethingUndeclared { whatever() } }`, "somethingUndeclared")
	// trailing lambda of a constructor / invoke operator
	checkL(t, `fun a() { Person("x") { whatever() } }`)
}

func TestLambdaReceiverGenericExtension(t *testing.T) {
	// T bound from the receiver expression
	checkL(t, `fun a(p: Person) { p.myApply { greet(); greett() } }`, "greett")
	checkL(t, `fun a() { Person("x").myApply { greet(); greett() } }`, "greett")
	// from the first argument
	checkL(t, `fun a(p: Person) { myWith(p) { name; greett() } }`, "greett")
	// explicit receiver chain (a member's declared type)
	checkL(t, `fun a(b: Box2<Person>) { b.value.myApply { greet(); greett() } }`, "greett")
}

func TestLambdaParamTypes(t *testing.T) {
	checkL(t, `fun a(l: List<Person>) { l.forEach { it.name; it.namee } }`, "namee")
	checkL(t, `fun a(l: List<Person>) { l.map { it.name }.forEach { it.lengthh } }`) // String is a partial builtin here
	checkL(t, `fun a(l: List<Person>) { l.forEach { p -> p.greet(); p.greett() } }`, "greett")
	checkL(t, `fun a(b: Box2<Person>) { b.each { it.greet(); it.greett() } }`, "greett")
	checkL(t, `fun a(b: Box2<Person>) { b.get().greett() }`, "greett")
	checkL(t, `fun a(l: List<Person>) { l.filter { it.name.isNotEmpty() }.firstOrNull() }`)
	checkL(t, `fun a(l: List<List<Person>>) { l.forEach { inner -> inner.forEach { it.greett() } } }`, "greett")
	// explicit parameter types win
	checkL(t, `fun a(l: List<String>) { l.forEach { p: Person -> p.greett() } }`, "greett")
}

func TestLambdaSigDescription(t *testing.T) {
	w, f := lambdaWorkspace(`fun a(l: List<String>) { Row { l.forEach { println(it) } } }`)
	r := w.NewResolver()
	off := strings.Index(f.Doc.Text, "println")
	got := r.DescribeLambdas(f, off)
	if len(got) != 2 || !strings.Contains(got[0], "no receiver params(String)") || !strings.Contains(got[1], "receiver RowScope") {
		t.Errorf("DescribeLambdas = %q", got)
	}
}

func TestLambdaReceiverVisible(t *testing.T) {
	w, f := lambdaWorkspace("fun a() { Row { \n  } }")
	r := w.NewResolver()
	off := strings.Index(f.Doc.Text, "{ \n") + 3
	names := map[string]bool{}
	for _, v := range r.Visible(f, off) {
		names[v.Decl.Name] = true
	}
	if !names["align"] || names["animateItem"] {
		t.Errorf("Visible inside Row { } should offer RowScope members only: align=%v animateItem=%v", names["align"], names["animateItem"])
	}
	// Lookup resolves the receiver member too
	if got := r.Lookup(f, off, "align"); len(got) != 1 || got[0].Decl.Parent == nil || got[0].Decl.Parent.Name != "RowScope" {
		t.Errorf("Lookup(align) = %v", got)
	}
}

func TestLambdaLibraryCompose(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib", "foundation-layout-android", "runtime-android", "ui-android")
	f := loadSrc(w, "t.kt", `package app
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier

@Composable
fun A() {
    Row {
        Modifier.weightt(1f)
        weightt(1f)
        Text("x", Modifier.weight(1f))
    }
    Column { Modifier.weight(1f) }
}
`)
	if !w.HasLibraries() {
		t.Skip("no libraries")
	}
	got := flaggedNames(w, f)
	want := []string{"weightt", "weightt"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("flagged %v, want %v", got, want)
	}
}

func TestLambdaParamTypesStdlib(t *testing.T) {
	w := cachedLib(t, "kotlin-stdlib")
	f := loadSrc(w, "t.kt", `package app
class Person(val name: String)
fun a(l: List<String>, m: Map<String, Person>, ps: List<Person>, n: String?) {
    l.forEach { it.length; it.lengthh }
    ps.map { it.name }.forEach { it.lengthhh }
    m.forEach { (k, v) -> k.lengthk; v.namee }
    m.forEach { e -> e.key.lengthe; e.value.name }
    ps.filter { it.name.isNotEmpty() }.forEach { it.nme }
    buildString { append("x"); appendd("y") }
    with(l) { size; sizee }
    n?.let { it.lengthl }
    ps.firstOrNull()?.let { it.name; it.nm }
    ps.groupBy { it.name }.forEach { (key, value) -> key.lengthg; value.size; value.sizee }
}
`)
	got := flaggedNames(w, f)
	want := "lengthh,lengthhh,lengthk,namee,lengthe,nme,sizee,lengthl,nm,lengthg,sizee"
	wantList := strings.Split(want, ",")
	// buildString's receiver (java.lang.StringBuilder) may not be a known hierarchy here: not required
	var filtered []string
	for _, g := range got {
		if g != "appendd" {
			filtered = append(filtered, g)
		}
	}
	sortStrings(wantList)
	if strings.Join(filtered, ",") != strings.Join(wantList, ",") {
		t.Errorf("flagged %v, want %v", filtered, wantList)
	}
}

func sortStrings(s []string) { sort.Strings(s) }

func TestForeignAnyExtensionDoesNotApply(t *testing.T) {
	w := New()
	loadSrc(w, "proto.kt", `package proto
class Any
class Dsl { fun set(): Int = 1 }
fun Any.copy(block: Dsl.() -> Unit): Any = this
`)
	f := loadSrc(w, "t.kt", `package app
import proto.*
class Data(val x: Int)
fun f(d: Data) { d.copy { nothing() } }
`)
	r := w.NewResolver()
	got := r.DescribeLambdas(f, strings.Index(f.Doc.Text, "nothing"))
	if len(got) != 1 || !strings.HasSuffix(got[0], ": unknown") {
		t.Errorf("a protobuf-style `Any.copy` must not give the lambda a receiver: %q", got)
	}
	if flagged := flaggedNames(w, f); len(flagged) != 0 {
		t.Errorf("flagged %v", flagged)
	}
}

func TestSelfAliasedPlatformClass(t *testing.T) {
	w := New()
	loadSrc(w, "kt.kt", "package kotlin.text\ntypealias Sb = Sb\n")
	loadSrc(w, "jl.kt", "package java.lang\nclass Sb : CharSequence { fun append(s: String): Sb }\n")
	r := w.NewResolver()
	cands, ok := r.classCandidates("Sb")
	if !ok || len(cands) != 1 || cands[0].Decl.Kind.String() != "class" {
		t.Errorf("classCandidates(Sb) = %v, %v", cands, ok)
	}
}
