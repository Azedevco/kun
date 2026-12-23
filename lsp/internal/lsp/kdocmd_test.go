package lsp

import (
	"strings"
	"testing"
)

func TestKdocToMarkdown(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"links", "Uses [Modifier] and [the label][Text] but not [x](http://a) or [a b].",
			"Uses `Modifier` and the label but not [x](http://a) or [a b]."},
		{"link before colon", "See [Foo]: nice", "See `Foo`: nice"},
		{"params", "Does it.\n@param a first\n  continued here\n@param b second\n@return the result\n@throws IllegalStateException when bad\n@see [Other]\n@sample pkg.Sample\n@since 1.2",
			"Does it.\n\n**Parameters:**\n- `a` — first continued here\n- `b` — second\n\n**Returns:** the result\n\n**Throws:** `IllegalStateException` when bad\n\n**See also:** `Other`\n\n**Sample:** `pkg.Sample`\n\n**Since:** 1.2"},
		{"javadoc inline", "Joins {@code a}, {@link java.util.List#size()} and {@link Foo#bar label}.{@literal <x>}",
			"Joins `a`, `java.util.List.size` and `label`.<x>"},
		{"html", "<p>First <b>bold</b> and <i>it</i> <code>x</code>.<p>Second<br>line &lt;T&gt; &amp; more\n<ul><li>one<li>two</ul>",
			"First **bold** and *it* `x`.\n\nSecond\nline <T> & more\n\n- one\n- two"},
		{"anchor", `See <a href="https://example.com/x">the docs</a> and <a name="y">anchor</a>.`, "See [the docs](https://example.com/x) and anchor."},
		{"pre", "Example:\n<pre>{@code\nfoo(List<String> x);\n}</pre>", "Example:\n\n```\nfoo(List<String> x);\n```"},
		{"generics survive", "Returns a List<String> or Map<K, V>.", "Returns a List<String> or Map<K, V>."},
		{"code untouched", "Use `[Name]` and `<p>` literally.\n```\n[Name] <p> @param x\n```", "Use `[Name]` and `<p>` literally.\n```\n[Name] <p> @param x\n```"},
		{"deprecated", "Old.\n@deprecated use [New]", "Old.\n\n**Deprecated:** use `New`"},
		{"annotation word not a tag", "Annotate with\n@Composable functions", "Annotate with\n@Composable functions"},
	}
	for _, c := range cases {
		if got := kdocToMarkdown(c.in); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
	if got := kdocToMarkdown(""); got != "" {
		t.Errorf("empty: %q", got)
	}
	if strings.Contains(kdocToMarkdown("<p>x</p>"), "<") {
		t.Error("html left")
	}
}
