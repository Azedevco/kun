package analysis

import (
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/text"
)

const wcDecls = `package app
sealed interface Screen {
    data object Home : Screen
    data class Reader(val t: String) : Screen
    class Plain : Screen
    object Single : Screen
    class WithComp : Screen { companion object }
}
enum class Color { RED, GREEN }
interface Marker
open class Base
const val Limit = 1
`

func wcCheck(t *testing.T, body string) []WhenClassProblem {
	t.Helper()
	w := New()
	w.Update(text.New("file:///decls.kt", 1, wcDecls), true)
	f := w.Update(text.New("file:///use.kt", 1, "package app\n"+body), true)
	return w.NewResolver().WhenClassChecks(f)
}

func TestWhenClassPositive(t *testing.T) {
	src := "fun f(s: Screen) {\n    when (s) {\n        Screen.Home -> 1\n        Screen.Reader -> 2\n        else -> 3\n    }\n}\n"
	ps := wcCheck(t, src)
	if len(ps) != 1 {
		t.Fatalf("got %+v", ps)
	}
	p := ps[0]
	if p.Code != "NO_COMPANION_OBJECT" || p.Name != "Screen.Reader" ||
		!strings.Contains(p.Message, "Classifier 'Screen.Reader' does not have a companion object") ||
		!strings.Contains(p.Message, "Did you mean 'is Screen.Reader'?") {
		t.Errorf("%+v", p)
	}
	full := "package app\n" + src
	if full[p.Start:p.End] != "Screen.Reader" {
		t.Errorf("span %q", full[p.Start:p.End])
	}
	for name, body := range map[string]string{
		"comma list":  "fun f(s: Screen) = when (s) { Screen.Home, Screen.Plain -> 1\n else -> 2 }\n",
		"plain class": "fun f(s: Screen) = when (s) { Screen.Plain -> 1\n else -> 2 }\n",
		"interface":   "fun f(s: Any) = when (s) { Marker -> 1\n else -> 2 }\n",
		"open class":  "fun f(s: Any) = when (s) { Base -> 1\n else -> 2 }\n",
		"enum class":  "fun f(s: Any) = when (s) { Color -> 1\n else -> 2 }\n",
		"after body":  "fun f(s: Any) = when (s) {\n 1 -> \"a\"\n Base -> \"b\"\n else -> \"c\"\n}\n",
		"imported":    "import app.Screen.Reader\nfun f(s: Screen) = when (s) { Reader -> 1\n else -> 2 }\n",
		"val subject": "fun f(s: Screen) = when (val x = s) { Screen.Reader -> 1\n else -> 2 }\n",
	} {
		if got := wcCheck(t, body); len(got) < 1 {
			t.Errorf("%s: expected a problem", name)
		}
	}
	// two in a comma list
	if got := wcCheck(t, "fun f(s: Screen) = when (s) { Screen.Reader, Screen.Plain -> 1\n else -> 2 }\n"); len(got) != 2 {
		t.Errorf("both: %+v", got)
	}
}

func TestWhenClassNegatives(t *testing.T) {
	for name, body := range map[string]string{
		"is":            "fun f(s: Screen) = when (s) { is Screen.Reader -> 1\n else -> 2 }\n",
		"not is":        "fun f(s: Screen) = when (s) { !is Screen.Reader -> 1\n else -> 2 }\n",
		"data object":   "fun f(s: Screen) = when (s) { Screen.Home -> 1\n else -> 2 }\n",
		"object":        "fun f(s: Screen) = when (s) { Screen.Single -> 1\n else -> 2 }\n",
		"enum entry":    "fun f(c: Color) = when (c) { Color.RED -> 1\n else -> 2 }\n",
		"companion":     "fun f(s: Any) = when (s) { Screen.WithComp -> 1\n else -> 2 }\n",
		"call":          "fun f(s: Any) = when (s) { Screen.Reader(\"x\") -> 1\n else -> 2 }\n",
		"class ref":     "fun f(s: Any) = when (s) { Screen.Reader::class -> 1\n else -> 2 }\n",
		"member":        "fun f(s: Any) = when (s) { Screen.Reader.x -> 1\n else -> 2 }\n",
		"value":         "fun f(s: Int) = when (s) { Limit -> 1\n else -> 2 }\n",
		"local":         "fun f(s: Int, Base: Int) = when (s) { Base -> 1\n else -> 2 }\n",
		"no subject":    "fun f(s: Screen) = when { Screen.Reader == s -> 1\n else -> 2 }\n",
		"in body":       "fun f(s: Screen, b: Boolean) = when (s) { Screen.Home -> if (b) Base else null\n else -> null }\n",
		"in call args":  "fun f(s: Screen) = when (s) { Screen.Home -> g(Base, Base)\n else -> null }\nfun g(a: Any?, b: Any?) {}\n",
		"lambda param":  "fun f(s: Screen) = when (s) { Screen.Home -> { x: Int -> x }\n else -> null }\n",
		"unresolved":    "fun f(s: Any) = when (s) { Missing -> 1\n else -> 2 }\n",
		"unresolved q":  "fun f(s: Any) = when (s) { Screen.Missing -> 1\n else -> 2 }\n",
		"in":            "fun f(s: Any) = when (s) { in Base -> 1\n else -> 2 }\n",
		"expression":    "fun f(s: Any) = when (s) { Base.hashCode() -> 1\n else -> 2 }\n",
		"syntax error":  "fun f(s: Any) = when (s) { Base -> 1\n else -> \n",
		"string branch": "fun f(s: Any) = when (s) { \"Base\" -> 1\n else -> 2 }\n",
	} {
		if got := wcCheck(t, body); len(got) != 0 {
			t.Errorf("%s: unexpected %+v", name, got)
		}
	}
}
