package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/hot/hottest"
	"github.com/Azedevco/kun/internal/term"
)

func init() {
	ownTools["session"] = func() {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
		defer stop()
		os.Exit(Run(ctx, Options{Version: "test", Dir: os.Args[1], NoMirror: true, In: os.Stdin, Out: os.Stdout}))
	}
	ownTools["crash"] = func() {
		restore, _, _ := term.Keys(os.Stdin)
		guard.OnCrash(restore)
		fmt.Println("watching")
		guard.Go(func() { time.Sleep(300 * time.Millisecond); panic("boom") })
		select {}
	}
}

func ioctl(t *testing.T, f *os.File, req uintptr, p unsafe.Pointer) {
	t.Helper()
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(p)); e != 0 {
		t.Fatal(e)
	}
}

// Every way out must leave the terminal as it was.
func TestTerminalRestored(t *testing.T) {
	self, _ := os.Executable()
	for name, end := range map[string]func(tty *os.File, c *exec.Cmd){
		"q":       func(tty *os.File, _ *exec.Cmd) { tty.WriteString("q") },
		"ctrl+c":  func(tty *os.File, _ *exec.Cmd) { tty.Write([]byte{3}) },
		"SIGTERM": func(_ *os.File, c *exec.Cmd) { c.Process.Signal(syscall.SIGTERM) },
		"SIGHUP":  func(_ *os.File, c *exec.Cmd) { c.Process.Signal(syscall.SIGHUP) },
		"ctrl+\\": func(tty *os.File, _ *exec.Cmd) { tty.Write([]byte{28}) },
		"panic":   func(*os.File, *exec.Cmd) {},
	} {
		t.Run(name, func(t *testing.T) {
			w := hottest.New(t)
			master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
			if err != nil {
				t.Skip(err)
			}
			defer master.Close()
			var unlock, n int32
			ioctl(t, master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock))
			ioctl(t, master, syscall.TIOCGPTN, unsafe.Pointer(&n))
			tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer tty.Close()
			var before, during, after syscall.Termios
			ioctl(t, tty, syscall.TCGETS, unsafe.Pointer(&before))

			tool := "session"
			if name == "panic" {
				tool = "crash"
			}
			c := exec.Command(self, w.Root)
			c.Env = append(os.Environ(), "FAKE_TOOL="+tool)
			c.Stdin, c.Stdout, c.Stderr = tty, tty, tty
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			out := make(chan string, 1000)
			go func() {
				b := make([]byte, 4096)
				for {
					k, err := master.Read(b)
					if err != nil {
						return
					}
					out <- string(b[:k])
				}
			}()
			all := ""
			for deadline := time.After(20 * time.Second); !strings.Contains(all, "watching"); {
				select {
				case s := <-out:
					all += s
				case <-deadline:
					t.Fatalf("not watching: %s", all)
				}
			}
			ioctl(t, tty, syscall.TCGETS, unsafe.Pointer(&during))
			if during.Lflag&(syscall.ICANON|syscall.ECHO) != 0 || during.Lflag&syscall.ISIG == 0 {
				t.Error("keys are not read one by one, or Ctrl+C is off")
			}
			end(master, c)
			done := make(chan error, 1)
			go func() { done <- c.Wait() }()
			select {
			case err := <-done:
				if (err != nil) != (name == "panic") {
					t.Error("exit:", err)
				}
			case <-time.After(10 * time.Second):
				c.Process.Kill()
				t.Fatal("did not exit")
			}
			ioctl(t, tty, syscall.TCGETS, unsafe.Pointer(&after))
			if after != before {
				t.Errorf("terminal changed:\n%+v\n%+v", before, after)
			}
		})
	}
}
