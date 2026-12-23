package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/guard"
	"github.com/Azedevco/kun/internal/proc"
	"github.com/Azedevco/kun/internal/project"
)

// ask lets the user pick one of the options (0-based). It fails when nobody can answer.
type askFunc func(ctx context.Context, question string, options []string) (int, error)

var errNoTTY = errors.New("not a terminal")

// chooseDevice finds the device to work on: the named one (serial, or the name of an AVD
// to start), the only one, or the one the user picks. It never guesses between several.
func (s *Session) chooseDevice(ctx context.Context, want string, ask askFunc) (adb.Device, error) {
	list, err := adb.Devices(ctx, s.adb.Path)
	if err != nil {
		return adb.Device{}, err
	}
	avds := project.AVDs()
	if want != "" {
		for _, d := range list {
			if d.Serial == want {
				return s.usable(d)
			}
		}
		if slices.Contains(avds, want) {
			return s.startEmulator(ctx, want, list)
		}
		s.bus.emit(deviceEvent{Status: "none", Devices: list, AVDs: avds})
		return adb.Device{}, fmt.Errorf("device %q is not connected; connected: %s; emulators: %s", want, describe(list), orNone(avds))
	}
	var ready []adb.Device
	for _, d := range list {
		if d.Ready() {
			ready = append(ready, d)
		}
	}
	switch {
	case len(ready) == 1:
		return ready[0], nil
	case len(ready) > 1:
		var opts []string
		for _, d := range ready {
			opts = append(opts, fmt.Sprintf("%s (%s)", d.Model, d.Serial))
		}
		s.bus.emit(deviceEvent{Status: "choose", Devices: list, AVDs: avds})
		i, err := ask(ctx, "Several devices are connected:", opts)
		if errors.Is(err, errNoTTY) {
			return adb.Device{}, fmt.Errorf("several devices are connected, choose one with --device: %s", describe(ready))
		}
		if err != nil {
			return adb.Device{}, err
		}
		return ready[i], nil
	}
	s.bus.emit(deviceEvent{Status: "none", Devices: list, AVDs: avds})
	if len(list) > 0 {
		_, err := s.usable(list[0])
		return adb.Device{}, err
	}
	if len(avds) == 0 {
		return adb.Device{}, errors.New("no device: connect a phone with USB debugging switched on, or create an emulator (avdmanager create avd)")
	}
	i, err := ask(ctx, "No device is connected. Start an emulator?", avds)
	if errors.Is(err, errNoTTY) {
		return adb.Device{}, fmt.Errorf("no device is connected; start an emulator with --device NAME: %s", strings.Join(avds, ", "))
	}
	if err != nil {
		return adb.Device{}, err
	}
	return s.startEmulator(ctx, avds[i], list)
}

func (s *Session) usable(d adb.Device) (adb.Device, error) {
	switch d.State {
	case "device":
		return d, nil
	case "unauthorized":
		return d, fmt.Errorf("%s is not authorized: accept the USB debugging question on its screen", d.Serial)
	case "no permissions":
		return d, fmt.Errorf("no permission to use %s: install the Android udev rules (package android-udev or android-sdk-platform-tools-common) and plug it in again", d.Serial)
	}
	return d, fmt.Errorf("%s is %s: plug it in again or run `adb reconnect`", d.Serial, d.State)
}

func describe(list []adb.Device) string {
	var out []string
	for _, d := range list {
		x := d.Serial
		if d.Model != d.Serial {
			x += " (" + d.Model + ")"
		}
		if !d.Ready() {
			x += " [" + d.State + "]"
		}
		out = append(out, x)
	}
	return orNone(out)
}

func orNone(s []string) string {
	if len(s) == 0 {
		return "none"
	}
	return strings.Join(s, ", ")
}

// startEmulator boots an AVD. With the mirror on, the emulator runs headless and scrcpy is
// its screen; it is then stopped on exit, because nobody would see that it still runs.
func (s *Session) startEmulator(ctx context.Context, avd string, list []adb.Device) (adb.Device, error) {
	bin := project.FindEmulator(s.sdk)
	if bin == "" {
		return adb.Device{}, errors.New("the emulator is not installed (sdkmanager emulator)")
	}
	port := freeEmulatorPort(list)
	if port == 0 {
		return adb.Device{}, errors.New("no free emulator port")
	}
	d := adb.Device{Serial: "emulator-" + strconv.Itoa(port), Model: avd, State: "device"}
	args := []string{"-avd", avd, "-port", strconv.Itoa(port), "-no-boot-anim"}
	headless := s.mirror.Path != "" && !s.opt.NoMirror
	if headless {
		args = append(args, "-no-window", "-no-audio", "-gpu", "auto")
	}
	s.bus.emit(deviceEvent{Status: "starting", Serial: d.Serial, Model: avd})
	// not tied to ctx: a visible emulator belongs to the user from now on
	c := proc.Command(context.Background(), bin, args...)
	proc.Outlive(c)
	// Its output goes to a file, not to a pipe of ours: it keeps writing while it saves its
	// snapshot after we are gone.
	log, err := os.CreateTemp("", "kun-emulator-*.log")
	if err != nil {
		return d, err
	}
	s.cleanup = append(s.cleanup, func() { log.Close(); _ = os.Remove(log.Name()) })
	c.Stdout, c.Stderr = log, log
	if err := c.Start(); err != nil {
		return d, fmt.Errorf("the emulator did not start: %w", err)
	}
	died := make(chan string, 1)
	guard.Go(func() {
		err := c.Wait()
		why := "it exited"
		if err != nil {
			why = err.Error()
		}
		out, _ := os.ReadFile(log.Name())
		for _, l := range strings.Split(string(out), "\n") {
			if strings.Contains(l, "ERROR") || strings.Contains(l, "FATAL") {
				why = strings.TrimSpace(l)
			}
		}
		died <- why
	})
	stop := func() { s.stopEmulator(c, d.Serial) }
	if headless {
		s.cleanup = append(s.cleanup, stop)
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	booted := make(chan error, 1)
	guard.Go(func() { booted <- adb.Client{Path: s.adb.Path, Serial: d.Serial}.WaitBoot(wctx) })
	select {
	case why := <-died:
		return d, fmt.Errorf("the emulator stopped: %s", why)
	case err := <-booted:
		if err != nil && !headless {
			stop()
		}
		return d, err
	}
}

// stopEmulator asks the emulator to save its state and exit. That can take longer than a
// user wants to wait after "q", and it finishes without us.
func (s *Session) stopEmulator(c *exec.Cmd, serial string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := (adb.Client{Path: s.adb.Path, Serial: serial}).Output(ctx, "emu", "kill"); err != nil {
		_ = proc.Terminate(c)
	}
}

// freeEmulatorPort is an even console port with a free adb port next to it.
func freeEmulatorPort(list []adb.Device) int {
	for p := 5554; p <= 5680; p += 2 {
		used := slices.ContainsFunc(list, func(d adb.Device) bool { return d.Serial == "emulator-"+strconv.Itoa(p) })
		if !used && canBind(p) && canBind(p+1) {
			return p
		}
	}
	return 0
}

func canBind(port int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}
