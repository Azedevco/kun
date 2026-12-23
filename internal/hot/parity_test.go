package hot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/project"
)

// TestParity compares the fast compiler with Gradle on a real project, without a device:
// the dex of every class has to be the same, byte for byte, after each edit.
//
//	KUN_PARITY=edits.txt go test ./internal/hot -run Parity -v -timeout 20m
//
// The file starts with the lines "project DIR" and optionally "module :app" (the project is
// edited and restored, use a copy). Then blocks: "edit FILE" (relative to the project),
// "expect fast|gradle|reinstall|error", "old TEXT" / "new TEXT" (one line each, \n = line
// break; several pairs are allowed). An edit builds on the previous ones; an edit with no
// "old" restores the file.
func TestParity(t *testing.T) {
	list := os.Getenv("KUN_PARITY")
	if list == "" {
		t.Skip("set KUN_PARITY")
	}
	b, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	type edit struct {
		file, expect string
		pairs        [][2]string
	}
	var dir, module string
	var edits []*edit
	for _, l := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(l, " ")
		v = strings.ReplaceAll(v, `\n`, "\n")
		switch k {
		case "project":
			dir = v
		case "module":
			module = v
		case "edit":
			edits = append(edits, &edit{file: v})
		case "expect":
			edits[len(edits)-1].expect = v
		case "old":
			e := edits[len(edits)-1]
			e.pairs = append(e.pairs, [2]string{v, ""})
		case "new":
			e := edits[len(edits)-1]
			e.pairs[len(e.pairs)-1][1] = v
		}
	}
	p, err := project.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := p.Select(module)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	g := &Gradle{Root: p.Root, Env: []string{"ANDROID_SERIAL=none"}}
	tmp := t.TempDir()
	sdk := project.FindSDK(p.Root)
	c := &FastCompiler{
		G:    &GradleCompiler{Gradle: g, Project: p, Module: m, D8: project.FindD8(sdk), Work: filepath.Join(tmp, "work")},
		Java: project.FindJava(), Cache: filepath.Join(tmp, "cache"), Wait: true,
		Log: func(s string) { t.Log("log:", s) }, Debug: func(s string) { t.Log("debug:", s) },
	}
	defer c.Close()
	original := map[string][]byte{}
	for _, e := range edits {
		if f := filepath.Join(p.Root, e.file); original[f] == nil {
			if original[f], err = os.ReadFile(f); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.WriteFile(f, original[f], 0o644) }()
		}
	}

	c.BeginInstall()
	if _, err := g.Run(ctx, m.Task("assembleDebug")); err != nil {
		t.Fatal(err)
	}
	if err := c.Baseline(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Prewarm(ctx); err != nil {
		t.Fatal(err)
	}
	<-c.warm
	if c.off != "" || c.unverified() {
		t.Fatal("not ready: ", c.off)
	}
	for i, e := range edits {
		f := filepath.Join(p.Root, e.file)
		s := string(original[f])
		if len(e.pairs) > 0 {
			b, _ := os.ReadFile(f)
			s = string(b)
		}
		for _, r := range e.pairs {
			if !strings.Contains(s, r[0]) {
				t.Fatalf("edit %d: %q is not in %s", i, r[0], e.file)
			}
			s = strings.Replace(s, r[0], r[1], 1)
		}
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		name := e.file + " " + strings.Join(func() (l []string) {
			for _, r := range e.pairs {
				l = append(l, r[1])
			}
			return
		}(), " ")
		if len(name) > 110 {
			name = name[:110]
		}
		t0 := time.Now()
		out, err := c.Compile(ctx, nil)
		took := time.Since(t0).Milliseconds()
		got := "fast"
		switch {
		case err != nil:
			got = "error"
		case out.Reinstall != "":
			got = "reinstall"
		case out.By != "":
			got = "gradle"
		}
		why := ""
		if out != nil {
			why = out.Why + out.Reinstall
		}
		if err != nil {
			why = err.Error()
		}
		if got != e.expect {
			t.Errorf("edit %d %q: %s, want %s (%s)", i, name, got, e.expect, why)
		}
		if got != "fast" {
			t.Logf("edit %d %q: %s in %d ms: %s", i, name, got, took, why)
			if got == "error" { // Gradle has to see the same errors
				_, gerr := c.G.Compile(ctx, nil)
				if gerr == nil || gerr.Error() != err.Error() {
					t.Errorf("Gradle says %v", gerr)
				}
			}
			continue
		}
		fast := map[string]Class{}
		for _, cl := range out.Classes {
			fast[cl.Sig] = cl
		}
		t0 = time.Now()
		ref, err := c.G.Compile(ctx, nil)
		if err != nil || ref.Reinstall != "" {
			t.Fatalf("Gradle: %v %+v", err, ref)
		}
		gt := time.Since(t0).Milliseconds()
		n := 0
		for _, cl := range ref.Classes {
			mine, ok := fast[cl.Sig]
			if !cl.Changed && !ok {
				continue
			}
			n++
			if !bytes.Equal(mine.Dex, cl.Dex) || mine.Changed != cl.Changed {
				t.Errorf("edit %d %q: %s differs from Gradle's (%d and %d bytes)", i, name, cl.Sig, len(mine.Dex), len(cl.Dex))
			}
			delete(fast, cl.Sig)
		}
		for sig, cl := range fast {
			if base, _ := c.G.base(ctx, sig); cl.Changed || !bytes.Equal(base, cl.Dex) {
				t.Errorf("edit %d: only the fast compiler changed %s", i, sig)
			}
		}
		t.Logf("edit %d %q: %d classes same; fast %d ms (compile %d, dex %d), Gradle %d ms", i, name, n, took, out.CompileTime.Milliseconds(), out.DexTime.Milliseconds(), gt)
	}
}
