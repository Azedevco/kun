package proc

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("PROC_PARENT") != "" {
		for _, outlive := range []bool{false, true} {
			c := Command(context.Background(), "sleep", "30")
			if outlive {
				Outlive(c)
			}
			if err := c.Start(); err != nil {
				panic(err)
			}
			println(c.Process.Pid)
		}
		time.Sleep(time.Minute)
	}
	os.Exit(m.Run())
}

// After kill -9 children end, except those that may outlive us.
func TestDieWithUs(t *testing.T) {
	self, _ := os.Executable()
	c := exec.Command(self)
	c.Env = append(os.Environ(), "PROC_PARENT=1")
	out, _ := c.StderrPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(out)
	var pids []int
	for range 2 {
		s, _ := r.ReadString('\n')
		n, _ := strconv.Atoi(strings.TrimSpace(s))
		pids = append(pids, n)
	}
	if !Alive(pids[0]) || !Alive(pids[1]) {
		t.Fatal("not started:", pids)
	}
	defer func() {
		if p, err := os.FindProcess(pids[1]); err == nil {
			p.Kill()
		}
	}()
	c.Process.Kill()
	c.Wait()
	for i := 0; Alive(pids[0]); i++ {
		if i == 40 {
			t.Fatal("the child runs on")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !Alive(pids[1]) {
		t.Error("Outlive")
	}
}
