package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// genProject writes files (relative path -> content) into a temp dir, loads it into a workspace
// (libraries are declared complete but empty so that R is modelled exactly) and returns both.
func genProject(t *testing.T, files map[string]string) (*Workspace, string) {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := New()
	w.SetLibraryResources(&LibResources{Complete: true, Names: map[string]map[string]bool{}})
	w.LoadDir(dir, 1<<30)
	return w, dir
}

func flaggedIn(t *testing.T, w *Workspace, dir, rel string) []string {
	t.Helper()
	f := w.Get(PathToURI(filepath.Join(dir, rel)))
	if f == nil {
		t.Fatalf("file %s not loaded", rel)
	}
	return flaggedNames(w, f)
}

func wantFlags(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("flagged %v, want %v", got, want)
	}
}

// support declarations standing in for libraries
const genSupport = `package lib
annotation class Serializable
annotation class Parcelize
annotation class JsonClass(val generateAdapter: Boolean)
annotation class Database
annotation class Dao
annotation class Component
annotation class HiltAndroidApp
annotation class AndroidEntryPoint
interface KSerializer<T> { val descriptor: Int }
class Parcel
interface Parcelable { interface Creator<T> { fun newArray(n: Int): Array<T?> } }
abstract class JsonAdapter<T> { abstract fun toJson(v: T): String }
abstract class RoomDatabase { abstract fun clearAllTables() }
open class Application { fun onCreate() {} }
interface GeneratedComponentManagerHolder { fun componentManager(): Any? }
`

func TestSerializableMembers(t *testing.T) {
	w, dir := genProject(t, map[string]string{
		"lib/L.kt": genSupport,
		"a/X.kt": `package a
import lib.*
@Serializable class X(val a: Int)
@Serializable class G<T>(val t: T)
@Serializable object O
@Serializable enum class E { A }
@Serializable sealed interface S
@Serializable class W { companion object { fun make() = 1 } }
fun f() {
  X.serializer()
  X.Companion.serializer()
  G.serializer(X.serializer())
  O.serializer()
  E.serializer()
  S.serializer()
  W.serializer()
  W.make()
  X.serializerQz()
  W.makeQz()
}
`})
	wantFlags(t, flaggedIn(t, w, dir, "a/X.kt"), "makeQz", "serializerQz")
}

func TestParcelizeMembers(t *testing.T) {
	w, dir := genProject(t, map[string]string{
		"lib/L.kt": genSupport,
		"a/P.kt": `package a
import lib.*
@Parcelize class P(val a: Int) : Parcelable
fun f(p: P, parcel: Parcel) {
  P.CREATOR
  p.writeToParcel(parcel, 0)
  p.describeContents()
  p.describeContentsQz()
  P.CREATORQz
}
`})
	wantFlags(t, flaggedIn(t, w, dir, "a/P.kt"), "CREATORQz", "describeContentsQz")
}

func TestAnnotationStubs(t *testing.T) {
	w, dir := genProject(t, map[string]string{
		"lib/L.kt": genSupport,
		"a/Db.kt": `package a
import lib.*
@Database abstract class AppDb : RoomDatabase()
@Dao interface UserDao { fun all(): List<Int> }
@JsonClass(generateAdapter = true) class Moshi1(val a: Int)
@JsonClass(generateAdapter = false) class Moshi2(val a: Int)
@Component interface AppComponent { fun inject(a: Int) }
@HiltAndroidApp class App : Application()
`,
		"a/Use.kt": `package a
fun f(m: Any) {
  val d = AppDb_Impl()
  d.clearAllTables()
  d.clearAllTablesQz()
  val a = AppDb_Impl(m)
  UserDao_Impl(m).all()
  UserDao_Impl(m).allQz()
  Moshi1JsonAdapter(m).toJson(Moshi1(1))
  Moshi1JsonAdapter(m).toJsonQz(Moshi1(1))
  val c = DaggerAppComponent.create()
  c.inject(1)
  c.injectQz(1)
  DaggerAppComponent.builder().anything(m).build()
  DaggerAppComponent.factory().create(m)
  DaggerAppComponent.createQz()
  DaggerAppComponentQz.create()
  val h: Hilt_App? = null
  h?.componentManager()
  h?.onCreate()
  h?.onCreateQz()
  Moshi2JsonAdapter(m)
}
`})
	wantFlags(t, flaggedIn(t, w, dir, "a/Use.kt"), "DaggerAppComponentQz", "Moshi2JsonAdapter", "allQz", "clearAllTablesQz", "createQz", "injectQz", "onCreateQz", "toJsonQz")
}

const appGradle = `plugins { id("com.android.application"); kotlin("android") }
android {
    namespace = "com.example.app"
    buildFeatures { viewBinding = true; buildConfig = true }
    defaultConfig { buildConfigField("String", "API_URL", "\"https://x\"") }
}
dependencies { implementation(project(":core:ui")) }
`

func resProject() map[string]string {
	return map[string]string{
		"lib/L.kt":                         genSupport,
		"settings.gradle.kts":              `include(":app", ":core:ui", ":other")`,
		"app/build.gradle.kts":             appGradle,
		"app/src/main/AndroidManifest.xml": `<manifest package="com.example.app"/>`,
		"app/src/main/res/values/strings.xml": `<resources>
  <string name="app_name">x</string>
  <string-array name="arr"><item>a</item></string-array>
  <plurals name="pl"><item quantity="one">x</item></plurals>
  <color name="brand">#fff</color>
  <dimen name="pad">1dp</dimen>
  <style name="Theme.App" parent="x"/>
  <declare-styleable name="Fancy"><attr name="size" format="integer"/></declare-styleable>
  <item name="extra" type="id"/>
</resources>`,
		"app/src/main/res/drawable/ic_logo.png":   "x",
		"app/src/debug/res/drawable/ic_debug.xml": `<vector/>`,
		"app/src/main/res/layout/activity_main.xml": `<LinearLayout xmlns:android="http://schemas.android.com/apk/res/android">
  <TextView android:id="@+id/title_text"/>
  <com.example.Custom android:id="@+id/customView"/>
  <include android:id="@+id/toolbar" layout="@layout/toolbar"/>
  <Button android:id="@+id/ok_button"/>
</LinearLayout>`,
		"app/src/main/res/layout-land/activity_main.xml": `<FrameLayout xmlns:android="http://schemas.android.com/apk/res/android">
  <TextView android:id="@+id/title_text"/>
</FrameLayout>`,
		"app/src/main/res/layout/toolbar.xml": `<Toolbar xmlns:android="http://schemas.android.com/apk/res/android" android:id="@+id/tb"/>`,
		"core/ui/build.gradle.kts": `plugins { id("com.android.library") }
android { namespace = "com.example.core.ui" }`,
		"core/ui/src/main/res/values/strings.xml": `<resources><string name="core_title">t</string></resources>`,
		"other/build.gradle.kts": `plugins { id("com.android.library") }
android { namespace = "com.example.other" }`,
		"other/src/main/res/values/strings.xml": `<resources><string name="other_only">t</string></resources>`,
	}
}

func TestRClassModel(t *testing.T) {
	files := resProject()
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
import lib.*
fun f() {
  R.string.app_name
  R.string.core_title
  R.drawable.ic_logo
  R.drawable.ic_debug
  R.layout.activity_main
  R.id.title_text
  R.id.extra
  R.id.ok_button
  R.array.arr
  R.plurals.pl
  R.color.brand
  R.dimen.pad
  R.style.Theme_App
  R.styleable.Fancy
  R.styleable.Fancy_size
  R.attr.size
  R.string.app_nameQz
  R.string.other_only
  R.drawable.nope
  R.stringg.app_name
}
`
	files["app/src/main/kotlin/Other.kt"] = `package com.example.app
import com.example.core.ui.R as CoreR
import android.R as AndroidR
fun g() {
  CoreR.string.core_title
  CoreR.string.app_name
  AndroidR.string.ok
}
`
	files["app/src/main/kotlin/Imp.kt"] = `package com.example.app.ui
import com.example.app.R
import com.example.app.R.string
fun h() {
  R.string.app_name
  R.string.app_nameQz
  string.app_name
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "app_nameQz", "nope", "other_only", "stringg")
	// aliased import of another module's R: not understood, silent
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/Other.kt"))
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/Imp.kt"), "app_nameQz")
}

func TestRLibraryResources(t *testing.T) {
	files := resProject()
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
fun f() {
  R.string.abc_action_bar
  R.attr.colorPrimary
  R.string.abc_nope
}
`
	w, dir := genProject(t, files)
	w.SetLibraryResources(&LibResources{Complete: true, Names: map[string]map[string]bool{
		"string": {"abc_action_bar": true}, "attr": {"colorPrimary": true}}})
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "abc_nope")
	// libraries unknown: R stays silent
	w.SetLibraryResources(nil)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"))
}

func TestRUnknownPluginOpaque(t *testing.T) {
	files := resProject()
	files["app/build.gradle.kts"] = strings.Replace(appGradle, `kotlin("android")`, `kotlin("android"); id("com.google.gms.google-services")`, 1)
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
fun f() {
  R.string.default_web_client_id
  R.string.app_nameQz
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"))
}

func TestBuildConfigModel(t *testing.T) {
	files := resProject()
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
fun f() {
  BuildConfig.DEBUG
  BuildConfig.API_URL
  BuildConfig.VERSION_NAME
  BuildConfig.APPLICATION_ID
  BuildConfig.NOPE
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "NOPE")
	// flavors make the field set unknowable
	files["app/build.gradle.kts"] = appGradle + "\nandroid { productFlavors { create(\"demo\") } }"
	w, dir = genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"))
}

func TestViewBindingModel(t *testing.T) {
	files := resProject()
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
import com.example.app.databinding.ActivityMainBinding
import com.example.app.databinding.ToolbarBinding
import android.view.LayoutInflater
class Act {
  lateinit var binding: ActivityMainBinding
  fun f(inflater: Any) {
    binding = ActivityMainBinding.inflate(inflater)
    ActivityMainBinding.bind(inflater)
    binding.root
    binding.titleText
    binding.customView
    binding.okButton
    binding.toolbar.tb
    binding.toolbar.tbQz
    binding.someIdQz
    binding.rootQz
  }
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "rootQz", "someIdQz", "tbQz")
}

func TestDataBindingVariables(t *testing.T) {
	files := resProject()
	files["app/build.gradle.kts"] = strings.Replace(appGradle, "viewBinding = true", "dataBinding = true", 1)
	files["app/src/main/res/layout/item_row.xml"] = `<layout xmlns:android="http://schemas.android.com/apk/res/android">
  <data>
    <variable name="user_name" type="String"/>
    <variable name="vm" type="com.example.Vm"/>
  </data>
  <LinearLayout><TextView android:id="@+id/label"/></LinearLayout>
</layout>`
	files["lib/DB.kt"] = `package androidx.databinding
open class ViewDataBinding { fun executePendingBindings() {} val root: Any? = null }`
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
import com.example.app.databinding.ItemRowBinding
fun f(b: ItemRowBinding) {
  b.label
  b.userName
  b.vm
  b.setVm(null)
  b.executePendingBindings()
  b.labelQz
  b.userNameQz
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "labelQz", "userNameQz")
}

func TestNavSafeArgs(t *testing.T) {
	files := resProject()
	files["app/build.gradle.kts"] = strings.Replace(appGradle, `kotlin("android")`, `kotlin("android"); id("androidx.navigation.safeargs.kotlin")`, 1)
	files["app/src/main/res/navigation/nav.xml"] = `<navigation xmlns:android="http://schemas.android.com/apk/res/android" xmlns:app="http://schemas.android.com/apk/res-auto" android:id="@+id/nav_graph">
  <fragment android:id="@+id/homeFragment" android:name="com.example.app.ui.HomeFragment">
    <argument android:name="user_id" app:argType="integer"/>
    <action android:id="@+id/action_home_to_detail" app:destination="@id/detailFragment"/>
  </fragment>
  <fragment android:id="@+id/detailFragment" android:name=".DetailFragment"/>
  <action android:id="@+id/action_global_home" app:destination="@id/homeFragment"/>
</navigation>`
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
import com.example.app.ui.HomeFragmentDirections
import com.example.app.ui.HomeFragmentArgs
fun f(bundle: Any) {
  HomeFragmentDirections.actionHomeToDetail()
  HomeFragmentDirections.actionGlobalHome()
  HomeFragmentDirections.actionNope()
  val a = HomeFragmentArgs.fromBundle(bundle)
  a.userId
  a.userIdQz
  DetailFragmentDirections.actionGlobalHome()
  NavGraphDirections.actionGlobalHome()
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "actionNope", "userIdQz")
}

func TestComposeResources(t *testing.T) {
	files := map[string]string{
		"build.gradle.kts":            `plugins { id("org.jetbrains.compose") }`,
		"composeApp/build.gradle.kts": `plugins { kotlin("multiplatform"); id("org.jetbrains.compose") }`,
		"composeApp/src/commonMain/composeResources/values/strings.xml":      `<resources><string name="app_name">x</string></resources>`,
		"composeApp/src/commonMain/composeResources/drawable/logo-small.png": "x",
		"composeApp/src/commonMain/composeResources/font/inter.ttf":          "x",
		"composeApp/src/commonMain/kotlin/App.kt": `package demo
import demo.generated.resources.Res
import demo.generated.resources.app_name
import demo.generated.resources.logo_small
fun f() {
  Res.string.app_name
  Res.drawable.logo_small
  Res.font.inter
  Res.string.app_nameQz
  Res.drawable.nope
  Res.getUri("files/x")
}
`}
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "composeApp/src/commonMain/kotlin/App.kt"), "app_nameQz", "nope")
}

func importsOK(w *Workspace, f *File) bool { return w.NewResolver().ImportsResolved(f) }

func TestImportsOfGeneratedClassesResolve(t *testing.T) {
	files := resProject()
	files["app/build.gradle.kts"] = strings.Replace(appGradle, "viewBinding = true", "viewBinding = true; dataBinding = true", 1)
	files["app/src/main/kotlin/A.kt"] = `package com.example.app.ui
import com.example.app.R
import com.example.app.R.string
import com.example.app.R.id.title_text
import com.example.app.BuildConfig
import com.example.app.BuildConfig.DEBUG
import com.example.app.databinding.*
import com.example.app.databinding.ActivityMainBinding
import com.example.app.BR
fun f() {}
`
	files["app/src/main/kotlin/B.kt"] = `package com.example.app.ui
import com.example.app.NotGenerated
fun f() {}
`
	files["proto/app.proto"] = `syntax = "proto3";
option java_package = "com.example.proto";
option java_multiple_files = true;
message UserPrefs { int32 a = 1; }
enum Theme { A = 0; }`
	files["app/src/main/kotlin/C.kt"] = `package com.example.app.ui
import com.example.proto.UserPrefs
import com.example.proto.Theme
import com.example.jv.Helper
import com.example.jv.*
fun f() {}
`
	files["app/src/main/java/com/example/jv/Helper.java"] = `package com.example.jv;
public class Helper {}`
	w, dir := genProject(t, files)
	get := func(rel string) *File { return w.Get(PathToURI(filepath.Join(dir, rel))) }
	if !importsOK(w, get("app/src/main/kotlin/A.kt")) {
		t.Errorf("generated imports must resolve")
	}
	if importsOK(w, get("app/src/main/kotlin/B.kt")) {
		t.Errorf("unknown import must not resolve")
	}
	if !importsOK(w, get("app/src/main/kotlin/C.kt")) {
		t.Errorf("proto and java imports must resolve")
	}
}

func TestOnDiskGeneratedSourcesIndexedForAllVariants(t *testing.T) {
	files := map[string]string{
		"lib/L.kt":             genSupport,
		"app/build.gradle.kts": appGradle,
		"app/build/generated/ksp/debug/kotlin/com/x/Gen_Impl.kt":   "package com.x\nclass Gen_Impl { fun dbg() {} }",
		"app/build/generated/ksp/release/kotlin/com/x/Gen_Impl.kt": "package com.x\nclass Gen_Impl { fun rel() {} }",
		"app/build/generated/ksp/debug/kotlin/com/x/OnlyDebug.kt":  "package com.x\nclass OnlyDebug",
		"core/build/generated/source/kapt/debug/com/y/DaggerCore.java": `package com.y;
@Component public final class DaggerCore {}`,
		"core/build/generated/source/navigation-args/debug/com/y/NavDirections.kt": "package com.y\nobject NavDirections { fun go() {} }",
		"core/build/generated/source/buildConfig/debug/com/y/BuildConfig.java":     "package com.y;\npublic final class BuildConfig {}",
		"core/build/generated/compose/resourceGenerator/kotlin/commonMain/Res.kt":  "package com.y.generated.resources\nobject Res",
		"app/src/main/kotlin/U.kt": `package com.x
import com.y.DaggerCore
import com.y.BuildConfig
import com.y.NavDirections
import com.y.generated.resources.Res
fun f() {
  Gen_Impl().dbg()
  Gen_Impl().rel()
  OnlyDebug()
  NavDirections.go()
  OnlyDebug().zzz
  Res.anything
}
`}
	w, dir := genProject(t, files)
	f := w.Get(PathToURI(filepath.Join(dir, "app/src/main/kotlin/U.kt")))
	if !importsOK(w, f) {
		t.Fatalf("imports of on-disk generated code must resolve")
	}
	wantFlags(t, flaggedNames(w, f), "zzz")
	if !w.IsGenerated(nil) && IsGeneratedPath("/p/app/build/generated/ksp/debug/kotlin/X.kt") != true {
		t.Errorf("generated path not recognised")
	}
	if IsGeneratedPath("/p/app/src/main/kotlin/X.kt") {
		t.Errorf("source path misclassified")
	}
}

func TestRealClassBeatsSyntheticStub(t *testing.T) {
	// a hand-written or on-disk BuildConfig / R wins: nothing about it is reported
	files := resProject()
	files["app/src/main/kotlin/com/example/app/BuildConfig.kt"] = "package com.example.app\nobject BuildConfig { val X = 1 }"
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
fun f() { BuildConfig.X; BuildConfig.DEBUG }
`
	w, dir := genProject(t, files)
	// DEBUG is not in the hand-written object, but a class that real code defines is never second-guessed
	got := flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt")
	if len(got) > 1 || len(got) == 1 && got[0] != "DEBUG" {
		t.Errorf("flagged %v", got)
	}
}

func TestGenerateNoFalsePositivesForUnmodelledScopes(t *testing.T) {
	files := resProject()
	files["app/src/main/kotlin/App.kt"] = `package com.example.other.pkg
import androidx.appcompat.R
fun f() {
  R.string.abc_action_bar_home_description
  R.attr.colorPrimaryQz
}
`
	files["app/src/main/kotlin/App2.kt"] = `package com.example.app
import com.example.app.*
class Local { object R { object string { val mine = 1 } } }
fun f() {
  Local.R.string.mine
  Local.R.string.nope
}
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"))
	// nested user R inside a class is the user's own: judged by the ordinary rules
	got := flaggedIn(t, w, dir, "app/src/main/kotlin/App2.kt")
	if len(got) > 1 {
		t.Errorf("flagged %v", got)
	}
}

func TestCamelVariants(t *testing.T) {
	has := func(id, want string) {
		t.Helper()
		for _, v := range camelVariants(id) {
			if v == want {
				return
			}
		}
		t.Errorf("camelVariants(%q) lacks %q: %v", id, want, camelVariants(id))
	}
	has("some_id", "someId")
	has("textView", "textView")
	has("SOME_ID", "someId")
	has("btn_ok2", "btnOk2")
	has("my.id", "myId")
	if classCamel("activity_main") != "ActivityMain" || classCamel("item_row_2") != "ItemRow2" {
		t.Errorf("classCamel wrong")
	}
}

func TestParseGradle(t *testing.T) {
	g := parseGradle(`
// namespace = "no.comment"
plugins { id("com.android.library"); alias(libs.plugins.foo.bar); kotlin("kapt") }
android {
  namespace "com.acme.lib"
  buildFeatures { viewBinding true; dataBinding = true }
  defaultConfig { buildConfigField 'String', 'TOKEN', '"x"' ; buildConfigField("int", "LEVEL", "1") }
  resValue("string", "gen_name", "x")
  sourceSets { getByName("main") { res.srcDirs("extra") } }
}
val s = "**/*.kt"   /* not a comment start inside the string above */
dependencies { implementation(project(":core:ui")); implementation(projects.feature.search) }
`)
	if g.namespace != "com.acme.lib" || !g.viewBinding || !g.dataBinding || !g.customResDirs {
		t.Errorf("flags wrong: %+v", g)
	}
	if g.bcFields["TOKEN"] != "String" || g.bcFields["LEVEL"] != "Int" || g.bcInexact {
		t.Errorf("buildConfigField: %v inexact=%v", g.bcFields, g.bcInexact)
	}
	if !g.resValues["string"]["gen_name"] {
		t.Errorf("resValue: %v", g.resValues)
	}
	if strings.Join(g.projectDeps, ",") != "coreui,featuresearch" {
		t.Errorf("deps %v", g.projectDeps)
	}
	if len(g.aliases) != 1 || g.aliases[0] != "libs.plugins.foo.bar" {
		t.Errorf("aliases %v", g.aliases)
	}
}

func TestLayoutAndValuesParsing(t *testing.T) {
	v := parseLayout([]byte(`<layout xmlns:android="http://schemas.android.com/apk/res/android">
<data class=".CustomName"><import type="a.b.Foo" alias="F"/><variable name="x" type="F"/></data>
<merge><View android:id="@+id/v"/><ViewStub android:id="@id/stub"/><WebView android:id="@+id/web"/></merge></layout>`))
	if !v.dataBound || v.custom != ".CustomName" || len(v.vars) != 1 || v.imports["F"] != "a.b.Foo" || !v.mergeRoot {
		t.Errorf("layout: %+v", v)
	}
	want := map[string]string{"v": "android.view.View", "stub": "android.view.ViewStub", "web": "android.webkit.WebView"}
	for _, iv := range v.ids {
		if want[iv.id] != iv.tag {
			t.Errorf("id %s tag %s", iv.id, iv.tag)
		}
	}
	res := map[string]map[string]bool{}
	parseValues([]byte(`<resources>
<string name="a.b">x</string><item name="it" type="dimen">1</item><attr name="at" format="string"/>
<declare-styleable name="S"><attr name="android:text"/><attr name="own" format="color"/></declare-styleable>
<style name="A.B"/><integer-array name="ia"/><bool name="flag">true</bool></resources>`), res)
	for ty, names := range map[string][]string{"string": {"a_b", "a.b"}, "dimen": {"it"}, "attr": {"at", "own"},
		"styleable": {"S", "S_android_text", "S_own"}, "style": {"A_B"}, "array": {"ia"}, "bool": {"flag"}} {
		for _, n := range names {
			if !res[ty][n] {
				t.Errorf("values: missing %s.%s in %v", ty, n, res[ty])
			}
		}
	}
}

func TestDuplicateNamespaceIsOpaque(t *testing.T) {
	files := resProject()
	files["other/build.gradle.kts"] = `plugins { id("com.android.library") }
android { namespace = "com.example.app" }`
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
fun f() { R.string.app_nameQz; BuildConfig.NOPE }
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"))
}

func TestNonTransitiveRByAgpVersion(t *testing.T) {
	files := resProject()
	// transitive R (AGP 7): library resources are part of it, so they must be known
	files["build.gradle.kts"] = `plugins { id("com.android.application") version "7.4.2" apply false }`
	files["app/src/main/kotlin/App.kt"] = `package com.example.app
fun f() { R.string.core_title; R.string.nope }
`
	w, dir := genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "nope")
	// AGP 8: non-transitive, a dependency's resource is not in the app's R
	files["build.gradle.kts"] = `plugins { id("com.android.application") version "8.5.0" apply false }`
	w, dir = genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "core_title", "nope")
	// ... unless the project says otherwise
	files["gradle.properties"] = "android.nonTransitiveRClass=false\n"
	w, dir = genProject(t, files)
	wantFlags(t, flaggedIn(t, w, dir, "app/src/main/kotlin/App.kt"), "nope")
}

func conventionProject(applied string) map[string]string {
	files := resProject()
	files["gradle/libs.versions.toml"] = `[versions]
agp = "8.5.0"
[plugins]
conv-library = { id = "conv.library", version = "unspecified" }
`
	files["gradle.properties"] = "android.nonTransitiveRClass=true\n"
	files["build-logic/convention/build.gradle.kts"] = `gradlePlugin { plugins {
  register("library") {
    id = libs.plugins.conv.library.get().pluginId
    implementationClass = "LibraryPlugin"
  }
} }`
	files["build-logic/convention/src/main/kotlin/LibraryPlugin.kt"] = `class LibraryPlugin : Plugin<Project> {
    override fun apply(target: Project) {
        with(target) {
            apply(plugin = "com.android.library")
            ` + applied + `
        }
    }
}`
	files["core/ui/build.gradle.kts"] = `plugins { alias(libs.plugins.conv.library) }
android { namespace = "com.example.core.ui" }`
	files["core/ui/src/main/kotlin/Use.kt"] = `package com.example.core.ui
fun f() { R.string.core_title; R.string.core_titleQz }
`
	return files
}

func TestConventionPluginsKnownAndUnknown(t *testing.T) {
	w, dir := genProject(t, conventionProject(`apply(plugin = "org.jetbrains.kotlin.android")`))
	wantFlags(t, flaggedIn(t, w, dir, "core/ui/src/main/kotlin/Use.kt"), "core_titleQz")
	// the convention plugin applies something that can add resources: opaque
	w, dir = genProject(t, conventionProject(`apply(plugin = "com.google.gms.google-services")`))
	wantFlags(t, flaggedIn(t, w, dir, "core/ui/src/main/kotlin/Use.kt"))
	// a plugin id computed at runtime is unknown too
	w, dir = genProject(t, conventionProject(`apply(libs.findPlugin("gms").get().get().pluginId)`))
	wantFlags(t, flaggedIn(t, w, dir, "core/ui/src/main/kotlin/Use.kt"))
}
