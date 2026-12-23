package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/emulator"
	"github.com/Azedevco/kun/internal/project"
)

func devices(ctx context.Context, c *cli) error {
	root, _ := project.FindRoot(c.dir())
	path := project.FindADB(project.FindSDK(root))
	if path == "" {
		return failf(exitSetup, "adb not found (see `kun doctor`)")
	}
	list, err := adb.Devices(ctx, path)
	if err != nil {
		return failf(exitSetup, "%v", err)
	}
	avds := project.AVDs()
	c.add("devices", append([]adb.Device{}, list...))
	c.add("avds", append([]string{}, avds...))
	if len(list) == 0 {
		c.say("no device is connected")
	}
	for _, d := range list {
		state := d.State
		if d.Ready() {
			state = "ready"
		}
		c.say("%-24s %-12s %s", d.Serial, state, d.Model)
	}
	var running []emulator.Instance
	if m, err := manager("", path); err == nil && !c.opt.JSON && slices.ContainsFunc(list, adb.Device.Emulator) {
		running, _ = m.Running(ctx)
	}
	for _, a := range avds {
		if slices.ContainsFunc(running, func(r emulator.Instance) bool { return r.AVD == a }) {
			continue
		}
		c.say("%-24s %-12s start it with `kun emulator start %s`", a, "emulator", a)
	}
	return nil
}

func emulators(ctx context.Context, c *cli) error {
	verb, name := "list", ""
	if len(c.args) > 0 {
		verb = c.args[0]
	}
	if len(c.args) > 1 {
		name = c.args[1]
	}
	if verb != "list" && verb != "start" && verb != "stop" || verb == "list" && name != "" {
		return failf(exitUsage, "kun emulator [list|start [NAME]|stop [NAME]]")
	}
	if c.opt.Headless && verb != "start" {
		return failf(exitUsage, "--headless is for `kun emulator start`")
	}
	root, _ := project.FindRoot(".")
	sdk := project.FindSDK(root)
	path := project.FindADB(sdk)
	if path == "" {
		return failf(exitSetup, "adb not found (see `kun doctor`)")
	}
	m, err := manager(sdk, path)
	if err != nil {
		return err
	}
	running, err := m.Running(ctx)
	if err != nil {
		return failf(exitSetup, "%v", err)
	}
	avds := project.AVDs()
	switch verb {
	case "start":
		return startAVD(ctx, c, m, name, avds, running)
	case "stop":
		return stopAVD(ctx, c, m, name, running)
	}
	type entry struct {
		Name    string `json:"name"`
		Running bool   `json:"running"`
		Serial  string `json:"serial"`
		ByKun   bool   `json:"started_by_kun"`
	}
	list := []entry{}
	for _, r := range running {
		if !slices.Contains(avds, r.AVD) { // of another user, or still booting
			avds = append(avds, r.AVD)
		}
	}
	for _, a := range avds {
		e := entry{Name: a}
		for _, r := range running {
			if r.AVD == a {
				e.Running, e.Serial, e.ByKun = true, r.Serial, r.PID > 0
			}
		}
		list = append(list, e)
		state := "stopped"
		if e.Running {
			state = "running as " + e.Serial
			if e.ByKun {
				state += ", started by kun"
			}
		}
		c.say("%-24s %s", orUnknown(a), state)
	}
	if len(list) == 0 {
		c.say("no emulators; create one: avdmanager create avd -n NAME -k \"system-images;android-36;google_apis;x86_64\"")
	}
	c.add("emulators", list)
	return nil
}

func orUnknown(s string) string {
	if s == "" {
		return "(booting)"
	}
	return s
}

func startAVD(ctx context.Context, c *cli, m *emulator.Manager, name string, avds []string, running []emulator.Instance) error {
	switch {
	case len(avds) == 0:
		return failf(exitSetup, "no emulators; create one: avdmanager create avd -n NAME -k \"system-images;android-36;google_apis;x86_64\"")
	case name == "" && len(avds) == 1:
		name = avds[0]
	case name == "":
		return failf(exitUsage, "which one? kun emulator start NAME: %s", strings.Join(avds, ", "))
	case !slices.Contains(avds, name):
		return failf(exitUsage, "there is no emulator %q: %s", name, strings.Join(avds, ", "))
	}
	for _, r := range running {
		if r.AVD == name {
			c.add("name", name)
			c.add("serial", r.Serial)
			c.add("already_running", true)
			c.say("%s already runs as %s", name, r.Serial)
			return nil
		}
	}
	start := time.Now()
	i, err := c.startEmulator(ctx, m, name, c.opt.Headless)
	if err != nil {
		return err
	}
	c.add("name", name)
	c.add("serial", i.Serial)
	c.add("already_running", false)
	c.say("%s", c.paint(green, fmt.Sprintf("%s runs as %s (%s)", name, i.Serial, since(start))))
	return nil
}

func stopAVD(ctx context.Context, c *cli, m *emulator.Manager, name string, running []emulator.Instance) error {
	var stop []emulator.Instance
	for _, r := range running {
		if name != "" && (r.Serial == name || r.AVD == name) || name == "" && r.PID > 0 {
			stop = append(stop, r)
		}
	}
	stopped := []string{}
	if len(stop) == 0 && name != "" {
		return failf(exitFail, "%s does not run", name)
	}
	if len(stop) == 0 {
		msg := "no emulator that kun started runs"
		for _, r := range running {
			msg += fmt.Sprintf("; stop another one by its name: kun emulator stop %s", r.Serial)
			break
		}
		c.say("%s", msg)
	}
	for _, i := range stop {
		p := c.progress("stopping " + i.Serial)
		err := m.Stop(ctx, i)
		p.stop()
		if err != nil {
			return err
		}
		stopped = append(stopped, i.Serial)
		c.say("stopped %s (%s)", orUnknown(i.AVD), i.Serial)
	}
	c.add("stopped", stopped)
	return nil
}
