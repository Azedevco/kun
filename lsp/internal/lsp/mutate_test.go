package lsp

import (
	"fmt"
	"io"
	"log"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/Azedevco/KotlineLSP/internal/analysis"
	"github.com/Azedevco/KotlineLSP/internal/kotlin"
	"github.com/Azedevco/KotlineLSP/internal/text"
)

// TestMutate is a mutation test of the unresolved-reference checks. It is skipped unless
// MUTATE_ROOT names a Gradle project. MUTATE_N (default 400) is the number of sampled
// identifier occurrences, MUTATE_SEED the seed, MUTATE_OUT an optional file receiving the misses.
// The project on disk is never modified: mutations only exist in the in-memory workspace.
func TestMutate(t *testing.T) {
	root := os.Getenv("MUTATE_ROOT")
	if root == "" {
		t.Skip("MUTATE_ROOT not set")
	}
	n, seed := 400, int64(1)
	if v, err := strconv.Atoi(os.Getenv("MUTATE_N")); err == nil && v > 0 {
		n = v
	}
	if v, err := strconv.ParseInt(os.Getenv("MUTATE_SEED"), 10, 64); err == nil {
		seed = v
	}
	s := NewServer(nil, io.Discard, log.New(io.Discard, "", 0))
	s.ws.LoadDir(root, 1<<30)
	s.loadLibrariesSync(root, func(string, ...any) {})
	if !s.libsReady {
		t.Fatal("libraries not loaded (is the dependency cache synced?)")
	}

	// false positives: the unmodified project must have no semantic errors
	type site struct {
		f     *analysis.File
		j     int
		class string
	}
	var sites []site
	baseline := map[string]map[string]bool{}
	gated := map[string]bool{}
	fp, gatedSites := 0, 0
	for _, f := range s.ws.Files() {
		if strings.HasSuffix(f.URI, ".kts") || strings.Contains(f.URI, "/build/") {
			continue
		}
		set := map[string]bool{}
		for _, d := range s.diagnostics(f) {
			if d.Severity == SevError && d.Code != "SYNTAX" {
				fp++
				t.Errorf("false positive: %s:%d: %s [%s]", f.URI, d.Range.Start.Line+1, d.Message, d.Code)
			}
			set[fmt.Sprintf("%v|%s", d.Range, d.Code)] = true
		}
		baseline[f.URI] = set
		gated[f.URI] = !s.ws.NewResolver().ImportsResolved(f)
		if gated[f.URI] {
			gatedSites += len(mutationSites(f))
			continue // the unresolved checks deliberately skip files whose imports are not all indexed
		}
		for _, j := range mutationSites(f) {
			sites = append(sites, site{f, j, siteClass(f.Code(), j)})
		}
	}
	t.Logf("unmodified project: %d false positives, %d candidate sites, %d files (%d sites) skipped: imports not resolvable from the cached libraries",
		fp, len(sites), countTrue(gated), gatedSites)

	rng := rand.New(rand.NewSource(seed))
	rng.Shuffle(len(sites), func(a, b int) { sites[a], sites[b] = sites[b], sites[a] })
	if len(sites) > n {
		sites = sites[:n]
	}
	type res struct{ total, hit int }
	stats := map[string]*res{}
	var misses []string
	for _, st := range sites {
		f := st.f
		tk := f.Code()[st.j]
		src := f.Doc.Text
		mut := src[:tk.End] + "Qz" + src[tk.End:]
		nf := s.ws.Update(text.New(f.URI, 1, mut), false)
		found := false
		for _, d := range s.diagnostics(nf) {
			if d.Severity != SevError || d.Code == "SYNTAX" {
				continue
			}
			a, b := nf.Doc.Offset(d.Range.Start), nf.Doc.Offset(d.Range.End)
			if a < tk.End+2 && b > tk.Start && !baseline[f.URI][fmt.Sprintf("%v|%s", d.Range, d.Code)] {
				found = true
			}
		}
		s.ws.Update(text.New(f.URI, 0, src), false)
		r := stats[st.class]
		if r == nil {
			r = &res{}
			stats[st.class] = r
		}
		r.total++
		if found {
			r.hit++
		} else {
			cls := st.class
			if cls == "member" && st.j >= 2 {
				cls += "/" + recvShape(f.Code(), st.j-2)
			}
			misses = append(misses, missLine(cls, f, tk))
		}
	}
	var classes []string
	for k := range stats {
		classes = append(classes, k)
	}
	sort.Strings(classes)
	for _, k := range classes {
		v := stats[k]
		t.Logf("%-9s %d/%d detected (%.0f%%)", k, v.hit, v.total, 100*float64(v.hit)/float64(max(v.total, 1)))
	}
	sort.Strings(misses)
	if out := os.Getenv("MUTATE_OUT"); out != "" {
		os.WriteFile(out, []byte(strings.Join(misses, "\n")+"\n"), 0o644)
	}
	for i, m := range misses {
		if i >= 40 {
			break
		}
		t.Log("miss: " + m)
	}
}

// recvShape describes the syntactic shape of the receiver expression ending at code token k.
func recvShape(code []kotlin.Token, k int) string {
	switch code[k].Kind {
	case kotlin.RParen:
		return "call)"
	case kotlin.RBracket:
		return "index]"
	case kotlin.RBrace:
		return "lambda}"
	case kotlin.Ident:
		if k >= 1 && code[k-1].Kind == kotlin.Op && (code[k-1].Text == "." || code[k-1].Text == "?.") {
			return "chain.ident"
		}
		return "ident"
	case kotlin.StringEnd:
		return "string"
	case kotlin.Op:
		return "op" + code[k].Text
	}
	return "other"
}

func countTrue(m map[string]bool) int {
	n := 0
	for _, v := range m {
		if v {
			n++
		}
	}
	return n
}

func missLine(class string, f *analysis.File, tk kotlin.Token) string {
	src := f.Doc.Text
	line := strings.Count(src[:tk.Start], "\n") + 1
	ls := strings.LastIndexByte(src[:tk.Start], '\n') + 1
	le := strings.IndexByte(src[tk.Start:], '\n')
	if le < 0 {
		le = len(src)
	} else {
		le += tk.Start
	}
	return fmt.Sprintf("%-16s %s:%d [%s] %s", class, f.URI[strings.LastIndex(f.URI, "/")+1:], line, tk.Text, strings.TrimSpace(src[ls:le]))
}

// siteClass: "member" after `.`/`?.`, "named-arg" for `name = value` labels, otherwise "name".
func siteClass(code []kotlin.Token, j int) string {
	if j > 0 && code[j-1].Kind == kotlin.Op && (code[j-1].Text == "." || code[j-1].Text == "?.") {
		return "member"
	}
	if j > 0 && j+1 < len(code) && (code[j-1].Kind == kotlin.LParen || code[j-1].Text == ",") &&
		code[j+1].Kind == kotlin.Op && code[j+1].Text == "=" {
		return "named-arg"
	}
	return "name"
}

// mutationSites returns the indexes of identifier tokens whose renaming would be a Kotlin
// error: references, not declarations, labels, imports or the package header.
func mutationSites(f *analysis.File) []int {
	code := f.Code()
	decl := map[int]bool{}
	f.AST.Walk(func(d *kotlin.Decl) bool {
		if d.NameEnd > d.NameStart {
			decl[d.NameStart] = true
		}
		return true
	})
	// lambda parameters / destructuring entries before `->`
	for j, tk := range code {
		if tk.Kind == kotlin.Op && tk.Text == "->" {
			for k := j - 1; k >= 0; k-- {
				c := code[k]
				if c.Kind == kotlin.LBrace {
					break
				}
				if c.Kind == kotlin.Ident {
					decl[c.Start] = true
				} else if !(c.Kind == kotlin.RParen || c.Kind == kotlin.LParen || c.Kind == kotlin.Op && (c.Text == "," || c.Text == ":" || c.Text == "<" || c.Text == ">" || c.Text == "?" || c.Text == ".")) {
					break
				}
			}
		}
	}
	var out []int
	for j, tk := range code {
		if tk.Kind != kotlin.Ident || decl[tk.Start] || len(tk.Text) < 2 || strings.HasPrefix(tk.Text, "`") {
			continue
		}
		if softModifiers[tk.Text] {
			continue // modifiers and soft keywords lex as identifiers
		}
		if tk.Start < f.AST.PackageEnd {
			continue
		}
		inImport := false
		for _, im := range f.AST.Imports {
			if tk.Start >= im.Start && tk.Start < im.End {
				inImport = true
			}
		}
		if inImport {
			continue
		}
		prev, next := kotlin.Token{}, kotlin.Token{}
		if j > 0 {
			prev = code[j-1]
		}
		if j+1 < len(code) {
			next = code[j+1]
		}
		if prev.Kind == kotlin.At || next.Kind == kotlin.At || prev.Text == "@" || next.Text == "@" {
			continue // labels and annotations
		}
		// `x: T` is a declaration (parameter, property, catch parameter); `val (a, b)` and `for (x in` too
		if next.Kind == kotlin.Op && next.Text == ":" && siteClass(code, j) != "named-arg" {
			continue
		}
		if prev.Kind == kotlin.Keyword && (prev.Text == "val" || prev.Text == "var" || prev.Text == "fun" || prev.Text == "class" ||
			prev.Text == "object" || prev.Text == "interface" || prev.Text == "typealias") {
			continue
		}
		if next.Kind == kotlin.Keyword && next.Text == "in" && prev.Kind == kotlin.LParen {
			continue
		}
		out = append(out, j)
	}
	return out
}

var softModifiers = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`by catch constructor delegate dynamic file finally get import init param property receiver set
		setparam where actual abstract annotation companion const crossinline data enum expect external final infix inline inner
		internal lateinit noinline open operator out override private protected public reified sealed suspend tailrec vararg value`) {
		m[w] = true
	}
	return m
}()
