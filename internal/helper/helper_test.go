package helper

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/project"
)

// The jar is built by hand (java/build.sh), so nothing else notices when it is forgotten.
func TestJarIsCurrent(t *testing.T) {
	var src []byte
	for _, n := range []string{"KunHelper", "Literals"} {
		b, err := os.ReadFile("java/" + n + ".java")
		if err != nil {
			t.Fatal(err)
		}
		src = append(src, b...)
	}
	z, err := zip.NewReader(bytes.NewReader(jar), int64(len(jar)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open("source.sha256")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	if sum := sha256.Sum256(src); strings.TrimSpace(string(b)) != hex.EncodeToString(sum[:]) {
		t.Error("helper.jar was built from other sources: run internal/helper/java/build.sh")
	}
}

func startReal(t *testing.T) *Client {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("no java")
	}
	d8 := project.FindD8(project.FindSDK(t.TempDir())) // the script next to lib/d8.jar
	r8 := filepath.Join(filepath.Dir(d8), "lib", "d8.jar")
	if _, err := os.Stat(r8); err != nil {
		t.Skip("no Android build-tools: the helper does not load without D8")
	}
	c, err := Start(java, t.TempDir(), []string{r8}, true, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func ended(t *testing.T, c *Client) {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the JVM still runs")
	}
}

func TestProtocol(t *testing.T) {
	c := startReal(t)
	ctx := context.Background()
	for range 3 {
		if _, err := c.Call(ctx, "ping"); err != nil {
			t.Fatal(err)
		}
	}
	// a request it cannot serve is an error, not the end
	var he *Error
	if _, err := c.Call(ctx, "nonsense"); !errors.As(err, &he) {
		t.Errorf("%v", err)
	}
	if _, _, err := c.Compile(ctx, []string{"x.kt"}); !errors.As(err, &he) {
		t.Errorf("without a compiler: %v", err)
	}
	if _, err := c.Call(ctx, "ping"); err != nil {
		t.Error(err)
	}
}

// When we are killed the pipe closes: nothing may stay behind.
func TestEndsWithItsParent(t *testing.T) {
	c := startReal(t)
	if _, err := c.Call(context.Background(), "ping"); err != nil {
		t.Fatal(err)
	}
	c.in.Close()
	ended(t, c)
	if c.Crashed() {
		t.Error("counts as a crash")
	}
	if _, err := c.Call(context.Background(), "ping"); !errors.Is(err, ErrDied) {
		t.Errorf("%v", err)
	}
}

func TestKilled(t *testing.T) {
	c := startReal(t)
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(context.Background(), "ping"); !errors.Is(err, ErrDied) {
		t.Errorf("%v", err)
	}
	ended(t, c)
	if !c.Crashed() {
		t.Error("does not count as a crash")
	}
}

func TestIdle(t *testing.T) {
	defer func(d time.Duration) { idle = d }(idle)
	idle = 300 * time.Millisecond
	c := startReal(t)
	if _, err := c.Call(context.Background(), "ping"); err != nil {
		t.Fatal(err)
	}
	ended(t, c)
	if c.Crashed() {
		t.Error("counts as a crash")
	}
}

func TestPairs(t *testing.T) {
	b := func(s ...string) (out [][]byte) {
		for _, x := range s {
			out = append(out, []byte(x))
		}
		return
	}
	m, rest, err := pairs(b("1", "k", "v", "0"))
	if err != nil || string(m["k"]) != "v" || len(rest) != 1 {
		t.Error(m, rest, err)
	}
	for _, x := range [][][]byte{nil, b("x"), b("-1"), b("2", "a", "b")} {
		if _, _, err := pairs(x); err == nil {
			t.Errorf("%q accepted", x)
		}
	}
}
