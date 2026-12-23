package analysis

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

// flaggedNames runs the unresolved-reference checks the way the diagnostics pass does.
func flaggedNames(w *Workspace, f *File) []string {
	r := w.NewResolver()
	code := f.Code()
	var out []string
	for j, t := range code {
		if t.Kind != kotlin.Ident {
			continue
		}
		inHeader := t.Start >= f.AST.PackageStart && t.Start < f.AST.PackageEnd
		for _, im := range f.AST.Imports {
			inHeader = inHeader || t.Start >= im.Start && t.Start < im.End
		}
		if inHeader {
			continue
		}
		bad := false
		if IsQualified(code, j) {
			bad = r.UnresolvedMember(f, j)
		} else {
			bad = r.UnresolvedName(f, j)
		}
		if bad {
			out = append(out, t.Text)
		}
	}
	sort.Strings(out)
	return out
}

func check(t *testing.T, src string, want ...string) {
	t.Helper()
	w := New()
	f := w.Update(text.New("file:///t.kt", 1, src), true)
	got := flaggedNames(w, f)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("flagged %v, want %v", got, want)
	}
}

const themeDecls = `
package p
class Shapes { val large: Int = 1 }
object MaterialTheme { val shapes: Shapes = Shapes() }
`

func TestUnresolvedMemberTypo(t *testing.T) {
	check(t, themeDecls+"fun f() { val a = MaterialTheme.shapes.large }\n")
	check(t, themeDecls+"fun f() { val a = MaterialTheme.shapes.largeis }\n", "largeis")
}

func TestUnresolvedTopLevelName(t *testing.T) {
	check(t, "package p\nfun f() { val a = nothingHere + 1 }\n", "nothingHere")
	check(t, "package p\nfun f() { val nothingHere = 1; val a = nothingHere + 1 }\n")
}

func TestImportAliasNotFlagged(t *testing.T) {
	src := "package p\nimport com.x.R as forYouR\nimport com.x.Other\nfun f() { val a = forYouR.string.title; val b = Other.thing }\n"
	check(t, src)
	check(t, "package p\nfun f() { val a = forYouR.string.title }\n", "forYouR")
}

func TestImplicitReceiverLambdaNotFlagged(t *testing.T) {
	// unknown callee: its lambda may have a receiver
	check(t, "package p\ndata class Foo(val a: Int)\nfun f(x: Foo) { x.copy { deprecatedIds.clear(); deprecatedIds.add(1) } }\n")
	check(t, "package p\nfun <T> build(b: T.() -> Unit) {}\nfun f() { build { someMember = 1 } }\n")
	// a plain function-typed parameter has no receiver: a typo is still flagged
	check(t, "package p\nfun run2(block: () -> Unit) {}\nfun f() { run2 { typoName() } }\n", "typoName")
}

func TestProtoNames(t *testing.T) {
	proto := `syntax = "proto3";
option java_package = "a.b";
// message Commented { }
enum ThemeBrandProto { THEME_DEFAULT = 0; THEME_ANDROID = 1; }
message UserPreferences {
  reserved 2;
  repeated string deprecated_followed_topic_ids = 9;
  map<string, bool> followed_topic_ids = 13;
  ThemeBrandProto theme_brand = 16;
  message Inner { bool is_set = 1; }
  oneof choice { string a_name = 3; }
}
`
	got := map[string]bool{}
	for _, n := range ProtoNames(proto) {
		got[n] = true
	}
	for _, n := range []string{"ThemeBrandProto", "THEME_DEFAULT", "UNRECOGNIZED", "UserPreferences", "UserPreferencesKt", "userPreferences",
		"deprecatedFollowedTopicIds", "getDeprecatedFollowedTopicIdsList", "followedTopicIdsMap", "themeBrand", "Inner", "isSet", "aName"} {
		if !got[n] {
			t.Errorf("missing proto name %s", n)
		}
	}
	if got["Commented"] {
		t.Error("commented-out message registered")
	}
}

func TestProtoGeneratedNotFlagged(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src/main/proto"), 0o755)
	os.MkdirAll(filepath.Join(dir, "src/main/kotlin"), 0o755)
	os.WriteFile(filepath.Join(dir, "src/main/proto/a.proto"), []byte("syntax = \"proto3\";\nmessage UserPrefs { bool use_dynamic_color = 1; }\n"), 0o644)
	kt := filepath.Join(dir, "src/main/kotlin/a.kt")
	src := "package p\nfun f(x: UserPrefs) { val a = UserPrefs.getDefaultInstance(); val b = useDynamicColor }\nfun g() { val c = notGenerated }\n"
	os.WriteFile(kt, []byte(src), 0o644)
	w := New()
	w.LoadDir(dir, 100)
	f := w.Get(PathToURI(kt))
	if f == nil {
		t.Fatal("file not loaded")
	}
	got := flaggedNames(w, f)
	if strings.Join(got, ",") != "notGenerated" {
		t.Errorf("flagged %v, want [notGenerated]", got)
	}
}

// Without a platform jar, java.lang names (including those Kotlin maps to its own types) are
// not flagged, while a genuine typo still is.
func TestUnresolvedNameNoPlatform(t *testing.T) {
	check(t, `package p
fun f(): Int {
	val t = Thread.currentThread()
	val s = StringBuilder()
	val e: Exception = IllegalStateException("x")
	return Integer.MAX_VALUE + Math.max(1, 2) + System.currentTimeMillis().toInt() + Character.MAX_RADIX
}
`)
	check(t, `package p
fun f() { printlnQz("x") }
`, "printlnQz")
	// a locally declared class shadows nothing and is found
	check(t, `package p
class Thread2
fun f() = Thread2()
`)
}
