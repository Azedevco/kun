package analysis

import (
	"sort"
	"strings"
	"testing"
)

const kmpBuild = `plugins {
    alias(libs.plugins.kotlinMultiplatform)
    alias(libs.plugins.androidLibrary)
}
kotlin {
    androidTarget()
    // js(IR) { browser() }   (commented out: not a target)
    jvm("desktop")
    listOf(iosX64(), iosArm64(), iosSimulatorArm64()).forEach { it.binaries.framework { baseName = "shared" } }
    sourceSets {
        val mobileMain by creating {
            dependsOn(commonMain.get())
        }
        androidMain.get().dependsOn(mobileMain)
        iosMain {
            dependsOn(mobileMain)
        }
    }
}
android { namespace = "a.b" }
`

func kmpWorkspace(t *testing.T, files map[string]string) (*Workspace, map[string]*File) {
	t.Helper()
	w := New()
	out := map[string]*File{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		out[n] = loadSrc(w, n, files[n])
	}
	return w, out
}

func setName(w *Workspace, f *File) string {
	ss, ok := w.SourceSet(f)
	if !ok {
		return "-"
	}
	return ss.Name + "[" + strings.Join(ss.Platforms, ",") + "]"
}

func TestSourceSetModel(t *testing.T) {
	w, fs := kmpWorkspace(t, map[string]string{
		"p/shared/build.gradle.kts":                         kmpBuild,
		"p/shared/src/commonMain/kotlin/a/Common.kt":        "package a\nexpect fun platform(): String\nfun common() = 1\n",
		"p/shared/src/mobileMain/kotlin/a/Mobile.kt":        "package a\nfun mobile() = 1\n",
		"p/shared/src/androidMain/kotlin/a/Platform.kt":     "package a\nactual fun platform(): String = \"android\"\nfun androidOnly() = 1\n",
		"p/shared/src/iosMain/kotlin/a/Platform.ios.kt":     "package a\nactual fun platform(): String = \"ios\"\n",
		"p/shared/src/desktopMain/kotlin/a/Platform.jvm.kt": "package a\nactual fun platform(): String = \"jvm\"\n",
		"p/shared/src/commonTest/kotlin/a/CommonTest.kt":    "package a\nfun t() = common()\n",
		"p/shared/src/androidUnitTest/kotlin/a/AT.kt":       "package a\nfun at() = androidOnly()\n",
		"p/app/src/main/kotlin/a/Main.kt":                   "package a\nfun main() = platform()\n",
	})
	common := fs["p/shared/src/commonMain/kotlin/a/Common.kt"]
	mobile := fs["p/shared/src/mobileMain/kotlin/a/Mobile.kt"]
	android := fs["p/shared/src/androidMain/kotlin/a/Platform.kt"]
	ios := fs["p/shared/src/iosMain/kotlin/a/Platform.ios.kt"]
	desktop := fs["p/shared/src/desktopMain/kotlin/a/Platform.jvm.kt"]
	ctest := fs["p/shared/src/commonTest/kotlin/a/CommonTest.kt"]
	atest := fs["p/shared/src/androidUnitTest/kotlin/a/AT.kt"]
	app := fs["p/app/src/main/kotlin/a/Main.kt"]

	for f, want := range map[*File]string{
		common:  "commonMain[android,iosArm64,iosSimulatorArm64,iosX64,jvm]",
		mobile:  "mobileMain[android,iosArm64,iosSimulatorArm64,iosX64]",
		android: "androidMain[android]",
		ios:     "iosMain[iosArm64,iosSimulatorArm64,iosX64]",
		desktop: "desktopMain[jvm]",
		ctest:   "commonTest[android,iosArm64,iosSimulatorArm64,iosX64,jvm]",
		app:     "-",
	} {
		if got := setName(w, f); got != want {
			t.Errorf("%s: source set %s, want %s", f.URI, got, want)
		}
	}
	type vis struct {
		from, to *File
		want     bool
	}
	for i, c := range []vis{
		{common, android, false}, {common, ios, false}, {common, mobile, false},
		{android, common, true}, {android, mobile, true}, {ios, mobile, true}, {ios, common, true},
		{desktop, mobile, false}, {desktop, common, true}, {android, ios, false}, {ios, android, false},
		{ctest, common, true}, {common, ctest, false}, {atest, android, true}, {atest, ctest, true}, {atest, ios, false},
		{app, android, true}, {app, ios, false}, {app, common, true},
	} {
		if got := w.FileVisible(c.from, c.to); got != c.want {
			t.Errorf("case %d: %s -> %s: visible %v, want %v", i, setName(w, c.from), setName(w, c.to), got, c.want)
		}
	}
	if !w.PlatformAPIHidden(common) || !w.PlatformAPIHidden(mobile) || w.PlatformAPIHidden(android) || w.PlatformAPIHidden(desktop) {
		t.Errorf("java/android API hidden: common %v mobile %v android %v desktop %v", w.PlatformAPIHidden(common),
			w.PlatformAPIHidden(mobile), w.PlatformAPIHidden(android), w.PlatformAPIHidden(desktop))
	}
	if w.PlatformLibsApply(ios) || !w.PlatformLibsApply(common) || !w.PlatformLibsApply(android) || !w.PlatformLibsApply(app) {
		t.Errorf("libraries apply: ios %v common %v android %v app %v", w.PlatformLibsApply(ios), w.PlatformLibsApply(common),
			w.PlatformLibsApply(android), w.PlatformLibsApply(app))
	}
}

// A call in commonMain resolves to the expect declaration; in a platform set to that set's actual.
func TestExpectActualResolution(t *testing.T) {
	w, fs := kmpWorkspace(t, map[string]string{
		"p/shared/build.gradle.kts":                     "plugins { kotlin(\"multiplatform\") }\nkotlin { androidTarget(); iosArm64() }\n",
		"p/shared/src/commonMain/kotlin/a/Common.kt":    "package a\nexpect fun platform(): String\nexpect class Clock() { fun now(): Long }\nfun use() = platform()\nfun c() = Clock().now()\n",
		"p/shared/src/androidMain/kotlin/a/Platform.kt": "package a\nactual fun platform(): String = \"a\"\nactual class Clock actual constructor() { actual fun now(): Long = 0 }\nfun use2() = platform()\nfun c2() = Clock()\n",
		"p/shared/src/iosMain/kotlin/a/Platform.kt":     "package a\nactual fun platform(): String = \"i\"\nactual class Clock actual constructor() { actual fun now(): Long = 1 }\n",
	})
	common := fs["p/shared/src/commonMain/kotlin/a/Common.kt"]
	android := fs["p/shared/src/androidMain/kotlin/a/Platform.kt"]
	r := w.NewResolver()
	at := func(f *File, needle string, nth int) []Target {
		off := -1
		for i := 0; i <= nth; i++ {
			off = strings.Index(f.Doc.Text[off+1:], needle) + off + 1
		}
		_, ts := r.ResolveAt(f, off+1)
		return ts
	}
	describe := func(ts []Target) string {
		var out []string
		for _, t := range ts {
			out = append(out, setName(w, t.File)+":"+strings.Join(t.Decl.Modifiers, " "))
		}
		return strings.Join(out, "; ")
	}
	if ts := at(common, "platform()", 1); len(ts) != 1 || ts[0].File != common {
		t.Errorf("commonMain call resolves to %s, want the expect", describe(ts))
	}
	if ts := at(android, "platform()", 1); len(ts) != 1 || ts[0].File != android {
		t.Errorf("androidMain call resolves to %s, want its actual", describe(ts))
	}
	if ts := at(common, "Clock()", 1); len(ts) == 0 || ts[0].File != common {
		t.Errorf("commonMain Clock resolves to %s, want the expect", describe(ts))
	}
	// expect <-> actual navigation
	exp := at(common, "platform", 0)
	if len(exp) != 1 {
		t.Fatalf("expect declaration: %s", describe(exp))
	}
	if cs := r.ExpectActualCounterparts(exp[0]); len(cs) != 2 {
		t.Errorf("actuals of expect fun: %s", describe(cs))
	}
	act := at(android, "platform", 0)
	if cs := r.ExpectActualCounterparts(act[0]); len(cs) != 1 || cs[0].File != common {
		t.Errorf("expect of actual fun: %s", describe(cs))
	}
	now := at(common, "now", 0)
	if cs := r.ExpectActualCounterparts(now[0]); len(cs) != 2 {
		t.Errorf("actuals of expect member: %s", describe(cs))
	}
	if got := flaggedNames(w, common); len(got) != 0 {
		t.Errorf("commonMain flagged %v", got)
	}
	// a function declared only in androidMain does not exist for commonMain
	common2 := loadSrc(w, "p/shared/src/commonMain/kotlin/a/Use.kt", "package a\nfun u() = use2()\nfun v() = use()\n")
	if got := flaggedNames(w, common2); strings.Join(got, ",") != "use2" {
		t.Errorf("commonMain using androidMain code: flagged %v, want [use2]", got)
	}
	android2 := loadSrc(w, "p/shared/src/androidMain/kotlin/a/Use.kt", "package a\nfun u2() = use2() + use()\n")
	if got := flaggedNames(w, android2); len(got) != 0 {
		t.Errorf("androidMain flagged %v", got)
	}
}

// KaMPKit-style manual hierarchy (`val iosMain by creating`), and a hierarchy template group.
func TestSourceSetCustomHierarchy(t *testing.T) {
	w, fs := kmpWorkspace(t, map[string]string{
		"p/a/build.gradle.kts": `plugins { kotlin("multiplatform") }
kotlin {
    jvm()
    iosX64()
    iosArm64()
    sourceSets {
        val commonMain by getting
        val iosMain by creating {
            dependsOn(commonMain)
        }
        val iosX64Main by getting { dependsOn(iosMain) }
        getByName("iosArm64Main").dependsOn(iosMain)
    }
}
`,
		"p/a/src/commonMain/kotlin/C.kt":        "package a\nfun c() = 1\n",
		"p/a/src/iosMain/kotlin/I.kt":           "package a\nfun i() = 1\n",
		"p/a/src/iosX64Main/kotlin/X.kt":        "package a\nfun x() = 1\n",
		"p/a/src/jvmMain/kotlin/J.kt":           "package a\nfun j() = 1\n",
		"p/b/build.gradle.kts":                  "plugins { kotlin(\"multiplatform\") }\nkotlin {\n  applyHierarchyTemplate {\n    common {\n      group(\"jvmAndAndroid\") {\n        withJvm()\n        withAndroidTarget()\n      }\n      group(\"web\") { withJs() }\n    }\n  }\n  jvm(); androidTarget(); js { browser() }\n}\n",
		"p/b/src/commonMain/kotlin/C.kt":        "package b\nfun c() = 1\n",
		"p/b/src/jvmAndAndroidMain/kotlin/S.kt": "package b\nfun s() = 1\n",
		"p/b/src/jvmMain/kotlin/J.kt":           "package b\nfun j() = 1\n",
		"p/b/src/jsMain/kotlin/W.kt":            "package b\nfun w() = 1\n",
	})
	f := func(n string) *File { return fs[n] }
	for i, c := range []struct {
		from, to string
		want     bool
	}{
		{"p/a/src/iosX64Main/kotlin/X.kt", "p/a/src/iosMain/kotlin/I.kt", true},
		{"p/a/src/iosMain/kotlin/I.kt", "p/a/src/iosX64Main/kotlin/X.kt", false},
		{"p/a/src/jvmMain/kotlin/J.kt", "p/a/src/iosMain/kotlin/I.kt", false},
		{"p/a/src/commonMain/kotlin/C.kt", "p/a/src/jvmMain/kotlin/J.kt", false},
		{"p/b/src/jvmMain/kotlin/J.kt", "p/b/src/jvmAndAndroidMain/kotlin/S.kt", true},
		{"p/b/src/jsMain/kotlin/W.kt", "p/b/src/jvmAndAndroidMain/kotlin/S.kt", false},
		{"p/b/src/commonMain/kotlin/C.kt", "p/b/src/jvmAndAndroidMain/kotlin/S.kt", false},
	} {
		if got := w.FileVisible(f(c.from), f(c.to)); got != c.want {
			t.Errorf("case %d: %s -> %s: %v, want %v", i, setName(w, f(c.from)), setName(w, f(c.to)), got, c.want)
		}
	}
	if got := setName(w, f("p/b/src/jvmAndAndroidMain/kotlin/S.kt")); got != "jvmAndAndroidMain[android,jvm]" {
		t.Errorf("template group: %s", got)
	}
	// jvmAndAndroid code may use the JVM API; commonMain (also JS) may not
	if w.PlatformAPIHidden(f("p/b/src/jvmAndAndroidMain/kotlin/S.kt")) || !w.PlatformAPIHidden(f("p/b/src/commonMain/kotlin/C.kt")) {
		t.Errorf("platform API visibility wrong")
	}
}

// A set we do not understand (a custom name with no visible dependsOn) is never hidden.
func TestSourceSetUnknownIsPermissive(t *testing.T) {
	w, fs := kmpWorkspace(t, map[string]string{
		"p/a/build.gradle.kts":              "plugins { id(\"my.kmp.convention\") }\n",
		"p/a/src/commonMain/kotlin/C.kt":    "package a\nfun c() = 1\n",
		"p/a/src/sharedJvmMain/kotlin/S.kt": "package a\nfun s() = 1\n",
		"p/a/src/androidMain/kotlin/A.kt":   "package a\nfun a() = 1\n",
	})
	c, s, a := fs["p/a/src/commonMain/kotlin/C.kt"], fs["p/a/src/sharedJvmMain/kotlin/S.kt"], fs["p/a/src/androidMain/kotlin/A.kt"]
	if !w.FileVisible(a, s) || !w.FileVisible(s, a) || !w.FileVisible(s, c) {
		t.Errorf("unknown set hidden")
	}
	if w.FileVisible(c, a) {
		t.Errorf("commonMain sees androidMain")
	}
	// the unknown set may be a non-JVM target: the JVM API is not hidden for sure, the libraries
	// are not trusted there
	if w.PlatformAPIHidden(c) {
		t.Errorf("platform API hidden without a known non-JVM target")
	}
	if w.PlatformLibsApply(s) {
		t.Errorf("libraries trusted in an unknown set")
	}
}

// kotlinconf-app: `configure(listOf(iosMain, jvmMain, webMain)) { get().dependsOn(nonAndroidMain) }`.
func TestSourceSetConfigureList(t *testing.T) {
	w, fs := kmpWorkspace(t, map[string]string{
		"p/a/build.gradle.kts": `plugins { alias(libs.plugins.kotlinMultiplatform) }
kotlin {
    androidTarget()
    jvm()
    iosArm64()
    js { browser() }
    applyDefaultHierarchyTemplate()
    sourceSets {
        val nonAndroidMain = create("nonAndroidMain") {
            dependsOn(commonMain.get())
        }
        configure(listOf(iosMain, jvmMain, webMain)) {
            get().dependsOn(nonAndroidMain)
        }
        listOf(androidMain, jvmMain).forEach { it.dependsOn(sharedJvm) }
    }
}
`,
		"p/a/src/nonAndroidMain/kotlin/N.kt": "package a\nfun n() = 1\n",
		"p/a/src/jsMain/kotlin/J.kt":         "package a\nfun j() = 1\n",
		"p/a/src/androidMain/kotlin/A.kt":    "package a\nfun a() = 1\n",
	})
	n, j, a := fs["p/a/src/nonAndroidMain/kotlin/N.kt"], fs["p/a/src/jsMain/kotlin/J.kt"], fs["p/a/src/androidMain/kotlin/A.kt"]
	if got := setName(w, n); got != "nonAndroidMain[iosArm64,js,jvm]" {
		t.Errorf("nonAndroidMain: %s", got)
	}
	if !w.FileVisible(j, n) || w.FileVisible(a, n) {
		t.Errorf("jsMain -> nonAndroidMain %v (want true), androidMain -> nonAndroidMain %v (want false)", w.FileVisible(j, n), w.FileVisible(a, n))
	}
}

// kotlinconf-app: the shared module (Android + iOS) uses a `core` module that has a JVM target but
// no Android one. Across modules source sets match by name; Android code may use the JVM variant.
func TestSourceSetAcrossModules(t *testing.T) {
	w, fs := kmpWorkspace(t, map[string]string{
		"p/core/build.gradle.kts":              "plugins { kotlin(\"multiplatform\") }\nkotlin { jvm(); iosArm64() }\n",
		"p/core/src/commonMain/kotlin/C.kt":    "package c\nclass SessionId\n",
		"p/core/src/jvmMain/kotlin/J.kt":       "package c\nfun j() = 1\n",
		"p/core/src/iosMain/kotlin/I.kt":       "package c\nfun i() = 1\n",
		"p/shared/build.gradle.kts":            "plugins { kotlin(\"multiplatform\") }\nkotlin { androidTarget(); iosArm64() }\n",
		"p/shared/src/commonMain/kotlin/S.kt":  "package s\nfun s() = 1\n",
		"p/shared/src/androidMain/kotlin/A.kt": "package s\nfun a() = 1\n",
		"p/shared/src/iosMain/kotlin/I.kt":     "package s\nfun i() = 1\n",
		"p/app/src/main/kotlin/M.kt":           "package m\nfun m() = 1\n",
	})
	f := func(n string) *File { return fs[n] }
	for i, c := range []struct {
		from, to string
		want     bool
	}{
		{"p/shared/src/commonMain/kotlin/S.kt", "p/core/src/commonMain/kotlin/C.kt", true},
		{"p/shared/src/androidMain/kotlin/A.kt", "p/core/src/commonMain/kotlin/C.kt", true},
		{"p/shared/src/androidMain/kotlin/A.kt", "p/core/src/jvmMain/kotlin/J.kt", true},
		{"p/shared/src/commonMain/kotlin/S.kt", "p/core/src/jvmMain/kotlin/J.kt", false},
		{"p/shared/src/iosMain/kotlin/I.kt", "p/core/src/iosMain/kotlin/I.kt", true},
		{"p/shared/src/androidMain/kotlin/A.kt", "p/core/src/iosMain/kotlin/I.kt", false},
		{"p/app/src/main/kotlin/M.kt", "p/core/src/commonMain/kotlin/C.kt", true},
		{"p/app/src/main/kotlin/M.kt", "p/shared/src/iosMain/kotlin/I.kt", false},
	} {
		if got := w.FileVisible(f(c.from), f(c.to)); got != c.want {
			t.Errorf("case %d: %s -> %s: %v, want %v", i, c.from, c.to, got, c.want)
		}
	}
}
