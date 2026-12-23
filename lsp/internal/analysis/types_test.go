package analysis

import (
	"testing"
)

func TestParseTypeRoundTrip(t *testing.T) {
	for in, want := range map[string]string{
		"String":                                  "String",
		"String?":                                 "String?",
		"a.b.C":                                   "a.b.C",
		"List<String>":                            "List<String>",
		"Map<String, List<Int?>>?":                "Map<String, List<Int?>>?",
		"Map.Entry<K, V>":                         "Map.Entry<K, V>",
		"List<*>":                                 "List<*>",
		"Comparable<in T>":                        "Comparable<T>",
		"@Composable RowScope.() -> Unit":         "RowScope.() -> Unit",
		"() -> Unit":                              "() -> Unit",
		"(Int, String) -> Boolean":                "(Int, String) -> Boolean",
		"(index: Int, T) -> R":                    "(Int, T) -> R",
		"suspend CoroutineScope.() -> Unit":       "suspend CoroutineScope.() -> Unit",
		"T.() -> R":                               "T.() -> R",
		"List<T>.(Int) -> Unit":                   "List<T>.(Int) -> Unit",
		"(() -> Unit)?":                           "(() -> Unit)?",
		"((Int) -> Unit)?":                        "((Int) -> Unit)?",
		"@Composable (() -> Unit)?":               "(() -> Unit)?",
		"Array<out Pair<A, B>>":                   "Array<Pair<A, B>>",
		"@Suppress(\"X\") Foo<Bar>":               "Foo<Bar>",
		"(Map.Entry<K, V>) -> Unit":               "(Map.Entry<K, V>) -> Unit",
		"`value`":                                 "value",
		"((A) -> B) -> (C) -> D":                  "((A) -> B) -> (C) -> D",
		"T & Any":                                 "T",
		"Function2<Int, Int, Int>":                "Function2<Int, Int, Int>",
		"LazyListScope.(Int) -> @Composable Unit": "LazyListScope.(Int) -> Unit",
		"@Composable (RowScope.() -> Unit)":       "RowScope.() -> Unit",
		"suspend (T) -> Unit":                     "suspend (T) -> Unit",
		"kotlin.collections.List<kotlin.String>?": "kotlin.collections.List<kotlin.String>?",
		"Pair<String, Int>":                       "Pair<String, Int>",
		"Result<Unit>":                            "Result<Unit>",
	} {
		got := ParseType(in)
		if got.String() != want {
			t.Errorf("ParseType(%q) = %q, want %q", in, got.String(), want)
		}
	}
}

func TestParseTypeInvalid(t *testing.T) {
	for _, in := range []string{"", "List<", "(Int", "->", "Foo<Bar", "a..b"} {
		if got := ParseType(in); got.Name != "" || got.Func != nil {
			t.Errorf("ParseType(%q) = %q, want unknown", in, got.String())
		}
	}
}

func TestTypeStructure(t *testing.T) {
	ft := ParseType("@Composable RowScope.() -> Unit")
	if ft.Func == nil || ft.Func.Recv == nil || ft.Func.Recv.Name != "RowScope" || len(ft.Func.Params) != 0 || ft.Func.Ret.Name != "Unit" {
		t.Fatalf("bad function type: %+v", ft)
	}
	if ft.Known() {
		t.Error("function type is not a Known class type")
	}
	n := ParseType("List<String?>?")
	if !n.Nullable || n.Name != "List" || len(n.Args) != 1 || !n.Args[0].Nullable || n.Args[0].Name != "String" {
		t.Fatalf("bad nullable type: %+v", n)
	}
	if !n.Fully() || n.NonNull().Nullable {
		t.Error("Fully/NonNull wrong")
	}
	if ParseType("Map<K, V>").MarkParams(func(s string) bool { return s == "K" }).Fully() {
		t.Error("type with a type parameter argument is not fully known")
	}
}

func TestSubst(t *testing.T) {
	isP := func(n string) bool { return n == "T" || n == "R" }
	ft := ParseType("T.(List<T>) -> R?").MarkParams(isP)
	got := ft.Subst(map[string]Type{"T": ParseType("String"), "R": ParseType("Int")})
	if got.String() != "String.(List<String>) -> Int?" {
		t.Errorf("subst = %q", got.String())
	}
	// a nullable parameter stays nullable
	if s := ParseType("T?").MarkParams(isP).Subst(map[string]Type{"T": ParseType("Foo")}); s.String() != "Foo?" {
		t.Errorf("T? subst = %q", s.String())
	}
	// a nullable binding makes plain T nullable
	if s := ParseType("T").MarkParams(isP).Subst(map[string]Type{"T": ParseType("Foo?")}); s.String() != "Foo?" {
		t.Errorf("T subst = %q", s.String())
	}
	// unbound parameters are kept
	if s := ParseType("Map<T, R>").MarkParams(isP).Subst(map[string]Type{"T": ParseType("A")}); s.String() != "Map<A, R>" || s.Fully() {
		t.Errorf("partial subst = %q", s.String())
	}
}

func TestAsSuperAndUnify(t *testing.T) {
	w := New()
	loadSrc(w, "a.kt", `package p
interface Base<X>
interface Mid<Y> : Base<List<Y>>
class Impl<Z> : Mid<Z>
class Plain : Mid<String>
`)
	r := w.NewResolver()
	got, ok := r.AsSuper(ParseType("Impl<Int>"), "Base")
	if !ok || got.String() != "Base<List<Int>>" {
		t.Errorf("AsSuper(Impl<Int>, Base) = %q, %v", got.String(), ok)
	}
	got, ok = r.AsSuper(ParseType("Plain"), "Mid")
	if !ok || got.String() != "Mid<String>" {
		t.Errorf("AsSuper(Plain, Mid) = %q, %v", got.String(), ok)
	}
	if _, ok := r.AsSuper(ParseType("Plain"), "Impl"); ok {
		t.Error("Plain is not an Impl")
	}
	// ArrayList<String> as Iterable<T> binds T = String through the builtin hierarchy
	bind := map[string]Type{}
	pat := ParseType("Iterable<T>").MarkParams(func(s string) bool { return s == "T" })
	r.unify(pat, ParseType("ArrayList<String>"), map[string]bool{"T": true}, bind)
	if bind["T"].String() != "String" {
		t.Errorf("unify bound T = %q", bind["T"].String())
	}
	// nullable pattern T? against String? binds String
	bind = map[string]Type{}
	r.unify(ParseType("T?").MarkParams(func(s string) bool { return s == "T" }), ParseType("String?"), map[string]bool{"T": true}, bind)
	if bind["T"].String() != "String" {
		t.Errorf("T? against String? bound %q", bind["T"].String())
	}
}
