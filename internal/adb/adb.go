// Package adb runs adb against one chosen device and follows the device list.
package adb

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/proc"
)

// Client is adb bound to a device. Serial is passed to every single call: with two devices
// plugged in, one forgotten -s would install on the wrong phone.
type Client struct {
	Path   string
	Serial string
}

// Cmd prepares `adb -s <serial> args…`.
func (c Client) Cmd(ctx context.Context, args ...string) *exec.Cmd {
	return proc.Command(ctx, c.Path, append([]string{"-s", c.Serial}, args...)...)
}

// Output runs a short command and returns its trimmed stdout.
func (c Client) Output(ctx context.Context, args ...string) (string, error) {
	out, err := c.Cmd(ctx, args...).Output()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			err = fmt.Errorf("adb %s: %s", args[0], strings.TrimSpace(string(ee.Stderr)))
		}
	}
	return s, err
}

// PID is the process id of the app's main process, "" if it is not running.
func (c Client) PID(ctx context.Context, appID string) string {
	out, err := c.Output(ctx, "shell", "pidof", appID)
	if err != nil {
		return ""
	}
	if f := strings.Fields(out); len(f) > 0 {
		return f[0]
	}
	return ""
}

// ForwardJDWP forwards a free local port to the debugger port of pid.
func (c Client) ForwardJDWP(ctx context.Context, pid string) (port int, remove func(), err error) {
	out, err := c.Output(ctx, "forward", "tcp:0", "jdwp:"+pid)
	if err != nil {
		return 0, nil, err
	}
	port, err = strconv.Atoi(out)
	if err != nil || port <= 0 {
		return 0, nil, fmt.Errorf("adb forward jdwp:%s: unexpected answer %q", pid, out)
	}
	return port, func() {
		// also when ctx was cancelled: a forward outlives us otherwise
		rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = c.Output(rctx, "forward", "--remove", fmt.Sprintf("tcp:%d", port))
	}, nil
}

// Launcher is the component of the app's launcher activity, "" if it has none.
func (c Client) Launcher(ctx context.Context, appID string) string {
	out, err := c.Output(ctx, "shell", "cmd", "package", "resolve-activity", "--brief", "-c", "android.intent.category.LAUNCHER", appID)
	if err != nil {
		return ""
	}
	lines := strings.Split(out, "\n")
	comp := strings.TrimSpace(lines[len(lines)-1])
	if !strings.Contains(comp, "/") {
		return ""
	}
	return comp
}

// Launch starts the app as its launcher icon would and waits until it has drawn (-W).
func (c Client) Launch(ctx context.Context, appID string) error {
	comp := c.Launcher(ctx, appID)
	if comp == "" {
		return fmt.Errorf("%s has no launcher activity", appID)
	}
	return c.amStart(ctx, "-W", "-n", comp, "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER")
}

func (c Client) amStart(ctx context.Context, args ...string) error {
	out, err := c.Output(ctx, append([]string{"shell", "am", "start"}, quote(args)...)...)
	if err != nil {
		return err
	}
	// am start exits with 0 for most failures
	if strings.Contains(out, "Error") || strings.Contains(out, "Exception") {
		return fmt.Errorf("am start: %s", out)
	}
	return nil
}

// quote protects arguments from the device's shell (inner classes have a '$').
func quote(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, "$ '\"") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return out
}

// Dumpable is the argument for `dumpsys activity` that names the app's resumed activity and
// nothing else. The application id alone also matches activity classes of other apps (the
// same app with an applicationIdSuffix, for example), and dumpsys waits 5 seconds for each
// one that is frozen in the background.
func (c Client) Dumpable(ctx context.Context, appID string) string {
	out, _ := c.Output(ctx, "shell", "dumpsys", "activity", "activities")
	if comp := ResumedActivity(out, appID); comp != "" {
		return quote([]string{comp})[0]
	}
	return appID
}

// RestartActivity recreates the resumed activity of the app; process and swapped classes
// survive: `am start -f FLAG_ACTIVITY_CLEAR_TOP` finishes and relaunches it. Falls back to
// the launcher activity when the resumed one is not ours or cannot be started from the
// shell (not exported).
func (c Client) RestartActivity(ctx context.Context, appID string) (string, error) {
	const clearTop = "0x04000000"
	out, _ := c.Output(ctx, "shell", "dumpsys", "activity", "activities")
	if comp := ResumedActivity(out, appID); comp != "" {
		if c.amStart(ctx, "-W", "-n", comp, "-f", clearTop) == nil {
			return comp, nil
		}
	}
	comp := c.Launcher(ctx, appID)
	if comp == "" {
		return "", fmt.Errorf("%s has no launcher activity", appID)
	}
	return comp, c.amStart(ctx, "-W", "-n", comp, "-f", clearTop)
}

// ResumedActivity finds the app's resumed activity in `dumpsys activity activities`.
func ResumedActivity(dump, appID string) string {
	for _, l := range strings.Split(dump, "\n") {
		if !strings.Contains(l, "ResumedActivity") {
			continue
		}
		for _, tok := range strings.Fields(l) {
			if strings.HasPrefix(tok, appID+"/") {
				return strings.TrimRight(tok, "}")
			}
		}
	}
	return ""
}

// Device is one line of `adb devices -l`.
type Device struct {
	Serial string `json:"serial"`
	State  string `json:"state"` // "device" = ready; "offline", "unauthorized", …
	Model  string `json:"model"`
}

// Ready reports whether the device accepts commands.
func (d Device) Ready() bool { return d.State == "device" }

// Emulator reports whether it is an Android emulator.
func (d Device) Emulator() bool { return strings.HasPrefix(d.Serial, "emulator-") }

// ParseDevices reads the body of `adb devices -l` / host:track-devices-l.
func ParseDevices(s string) []Device {
	var out []Device
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "List of devices") || strings.HasPrefix(l, "*") {
			continue
		}
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		d := Device{Serial: f[0], State: f[1], Model: f[0]}
		if f[1] == "no" { // "no permissions (missing udev rules? …)"
			d.State = "no permissions"
		}
		for _, x := range f[2:] {
			if m, ok := strings.CutPrefix(x, "model:"); ok {
				d.Model = strings.ReplaceAll(m, "_", " ")
			}
		}
		out = append(out, d)
	}
	return out
}

// Devices lists the connected devices (starting the adb server if needed).
func Devices(ctx context.Context, path string) ([]Device, error) {
	out, err := proc.Command(ctx, path, "devices", "-l").Output()
	if err != nil {
		return nil, fmt.Errorf("adb devices: %w", err)
	}
	return ParseDevices(string(out)), nil
}

func serverAddr() string {
	port := os.Getenv("ANDROID_ADB_SERVER_PORT")
	if port == "" {
		port = "5037"
	}
	host := os.Getenv("ANDROID_ADB_SERVER_ADDRESS")
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// Track sends the device list now and after every change until ctx ends. It is pushed by the
// adb server (host:track-devices-l), nothing is polled.
func Track(ctx context.Context, path string) <-chan []Device {
	ch := make(chan []Device, 8)
	guard.Go(func() {
		defer close(ch)
		for ctx.Err() == nil {
			_ = proc.Command(ctx, path, "start-server").Run()
			trackOnce(ctx, ch)
			select { // the server went away (adb kill-server, another adb version)
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	})
	return ch
}

func trackOnce(ctx context.Context, ch chan<- []Device) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", serverAddr())
	if err != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()
	const req = "host:track-devices-l"
	fmt.Fprintf(conn, "%04x%s", len(req), req)
	r := bufio.NewReader(conn)
	head := make([]byte, 4)
	if _, err := io.ReadFull(r, head); err != nil || string(head) != "OKAY" {
		return
	}
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return
		}
		n, err := strconv.ParseUint(string(head), 16, 32)
		if err != nil {
			return
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		select {
		case ch <- ParseDevices(string(body)):
		case <-ctx.Done():
			return
		}
	}
}

// WaitBoot waits until Android finished booting: an emulator is a "device" for adb long
// before its services run.
func (c Client) WaitBoot(ctx context.Context) error {
	for {
		if out, _ := c.Output(ctx, "shell", "getprop", "sys.boot_completed"); out == "1" {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s did not finish booting", c.Serial)
		case <-time.After(500 * time.Millisecond):
		}
	}
}
