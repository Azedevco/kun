package hot

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Azedevco/kun/internal/project"
)

// TestLiteralOracle compares literal patches with the real compiler on whole modules, for
// thousands of random edits of all kinds of literals (helper/java/Oracle.java). Not one
// class may differ in anything but source positions.
//
//	KUN_ORACLE=/copy/of/a/project[:/another] [KUN_ORACLE_ROUNDS=6] [KUN_ORACLE_SEED=1] \
//	    go test ./internal/hot -run Oracle -v -timeout 60m
//
// KUN_ORACLE_KEEP=dir keeps both versions of the classes that differ.
// The sources are edited and restored: use copies.
func TestLiteralOracle(t *testing.T) {
	list := os.Getenv("KUN_ORACLE")
	if list == "" {
		t.Skip("set KUN_ORACLE")
	}
	env := func(name, def string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		return def
	}
	for _, dir := range filepath.SplitList(list) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			p, err := project.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			m, ok, err := p.Select("")
			if err != nil || !ok {
				t.Fatal("no single app: ", err)
			}
			tmp := t.TempDir()
			g := &Gradle{Root: p.Root, Env: []string{"ANDROID_SERIAL=none"}}
			model, err := loadModel(context.Background(), g, p, m, env("KUN_ORACLE_CACHE", tmp))
			if err != nil {
				t.Fatal(err)
			}
			java := project.FindJava()
			for i, k := range model.Kotlin {
				if !slices.ContainsFunc(k.Sources, func(s string) bool { return strings.HasSuffix(s, ".kt") }) {
					continue
				}
				work := filepath.Join(tmp, fmt.Sprint(i))
				if err := os.MkdirAll(work, 0o755); err != nil {
					t.Fatal(err)
				}
				args := slices.DeleteFunc(append(slices.Clone(k.Args), k.Java...), func(a string) bool { return a == "" })
				if err := os.WriteFile(filepath.Join(work, "args"), []byte(strings.Join(args, "\n")), 0o644); err != nil {
					t.Fatal(err)
				}
				cp := strings.Join(k.Compiler, string(filepath.ListSeparator))
				javac := filepath.Join(filepath.Dir(java), "javac")
				if out, err := exec.Command(javac, "-proc:none", "-nowarn", "-cp", cp, "-d", work, "../helper/java/Literals.java", "../helper/java/Oracle.java").CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				c := exec.Command(java, "-Xmx1500m", "-Xss4m", "-Dshow="+env("KUN_ORACLE_SHOW", "false"), "-Dkeep="+env("KUN_ORACLE_KEEP", ""), "-Djava.awt.headless=true", "-cp", work+string(filepath.ListSeparator)+cp,
					"Oracle", filepath.Join(work, "args"), k.Destination, work, env("KUN_ORACLE_ROUNDS", "6"), env("KUN_ORACLE_SEED", "1"))
				pipe, _ := c.StdoutPipe()
				c.Stderr = c.Stdout
				if err := c.Start(); err != nil {
					t.Fatal(err)
				}
				verdict := ""
				for sc := bufio.NewScanner(pipe); sc.Scan(); {
					t.Log(k.Task, sc.Text())
					if strings.HasPrefix(sc.Text(), "RESULT") {
						verdict = sc.Text()
					}
				}
				if err := c.Wait(); err != nil || !strings.HasSuffix(verdict, "wrong 0") {
					t.Errorf("%s: %v %s", k.Task, err, verdict)
				}
			}
		})
	}
}
