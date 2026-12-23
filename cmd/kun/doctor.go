package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/mirror"
	"github.com/Azedevco/kun/internal/project"
)

type finding struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, warn, fail
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// doctor checks everything a session needs. It changes nothing.
func doctor(ctx context.Context, c *cli) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	root, rootErr := project.FindRoot(c.dir())
	sdk := project.FindSDK(root)
	adbPath := project.FindADB(sdk)
	h := thisSystem()
	checks := []finding{checkJava(ctx, h), checkSDK(sdk, h), checkADB(ctx, adbPath, h), checkD8(sdk, h), checkScrcpy(ctx, h)}
	checks = append(checks, checkDevice(ctx, adbPath, c.opt.Device, h))
	checks = append(checks, checkProject(root, rootErr, c.opt.Module, len(c.args) > 0)...)

	bad := 0
	for _, f := range checks {
		color := green
		switch f.Status {
		case "warn":
			color = yellow
		case "fail":
			color = red
			bad++
		}
		c.say("%s %-11s %s", c.paint(color, fmt.Sprintf("[%-4s]", f.Status)), f.Name, f.Detail)
		if f.Fix != "" {
			c.say("                   fix: %s", f.Fix)
		}
	}
	c.add("checks", checks)
	if bad > 0 {
		return failf(exitFail, "%d problem%s", bad, plural(bad))
	}
	return nil
}

// system chooses the words for a fix.
type system struct {
	os     string // runtime.GOOS
	distro string // arch, debian, fedora or ""
}

func thisSystem() system {
	b, _ := os.ReadFile("/etc/os-release")
	return system{runtime.GOOS, distroOf(string(b))}
}

func distroOf(osRelease string) string {
	ids := ""
	for _, l := range strings.Split(osRelease, "\n") {
		if k, v, _ := strings.Cut(l, "="); k == "ID" || k == "ID_LIKE" {
			ids += " " + strings.Trim(v, `"'`)
		}
	}
	for _, id := range strings.Fields(ids) {
		switch id {
		case "arch", "debian", "fedora":
			return id
		case "ubuntu":
			return "debian"
		case "rhel":
			return "fedora"
		}
	}
	return ""
}

func (h system) key() string {
	if h.os == "linux" && h.distro != "" {
		return h.distro
	}
	return h.os
}

// fixes by tool and system; "" is the answer for the others.
var fixes = map[string]map[string]string{
	"jdk": {
		"arch":    "sudo pacman -S jdk17-openjdk",
		"debian":  "sudo apt install openjdk-17-jdk",
		"fedora":  "sudo dnf install java-latest-openjdk-devel",
		"darwin":  "brew install --cask temurin@17",
		"windows": "winget install EclipseAdoptium.Temurin.17.JDK",
		"":        "install a JDK 17 or newer and set JAVA_HOME",
	},
	"sdk": {
		"darwin":  "brew install --cask android-commandlinetools, then set ANDROID_HOME",
		"windows": "install the command line tools (https://developer.android.com/studio#command-line-tools-only) and set ANDROID_HOME to their folder",
		"":        "install the command line tools (https://developer.android.com/studio#command-line-tools-only) and set ANDROID_HOME, or write sdk.dir=... into local.properties",
	},
	"scrcpy": {
		"arch":    "sudo pacman -S scrcpy",
		"debian":  "sudo apt install scrcpy, or a newer one from https://github.com/Genymobile/scrcpy",
		"darwin":  "brew install scrcpy",
		"windows": "winget install Genymobile.scrcpy",
		"":        "install it from https://github.com/Genymobile/scrcpy",
	},
	"udev": {
		"arch":   "sudo pacman -S android-udev, then plug it in again",
		"debian": "sudo apt install android-sdk-platform-tools-common, then plug it in again",
		"":       "install the Android udev rules and plug it in again",
	},
}

func (h system) fix(tool string) string {
	if s := fixes[tool][h.key()]; s != "" {
		return s
	}
	return fixes[tool][""]
}

func output(ctx context.Context, name string, args ...string) string {
	b, _ := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(b)
}

func checkSDK(sdk string, h system) finding {
	if sdk == "" {
		return finding{"sdk", "fail", "Android SDK not found", h.fix("sdk")}
	}
	return finding{"sdk", "ok", sdk, ""}
}

func checkADB(ctx context.Context, path string, _ system) finding {
	if path == "" {
		return finding{"adb", "fail", "adb not found", `sdkmanager "platform-tools"`}
	}
	v := regexp.MustCompile(`(?m)^Version (\S+)`).FindStringSubmatch(output(ctx, path, "version"))
	if v == nil {
		return finding{"adb", "fail", path + " does not run", `reinstall it: sdkmanager "platform-tools"`}
	}
	return finding{"adb", "ok", v[1] + " (" + path + ")", ""}
}

func checkD8(sdk string, _ system) finding {
	p := project.FindD8(sdk)
	if p == "" {
		return finding{"build-tools", "fail", "not found, so nothing can be hot swapped", `sdkmanager "build-tools;36.0.0"`}
	}
	return finding{"build-tools", "ok", filepath.Base(filepath.Dir(p)), ""}
}

func checkJava(ctx context.Context, h system) finding {
	p := project.FindJava()
	if p == "" {
		return finding{"jdk", "fail", "no Java in JAVA_HOME or PATH", h.fix("jdk")}
	}
	out := output(ctx, p, "-version")
	m := regexp.MustCompile(`version "(?:1\.)?(\d+)`).FindStringSubmatch(out)
	if m == nil {
		return finding{"jdk", "fail", p + " does not run", "check JAVA_HOME"}
	}
	c := finding{"jdk", "ok", "Java " + m[1] + " (" + p + ")", ""}
	if n, _ := strconv.Atoi(m[1]); n < 17 {
		c.Status, c.Fix = "warn", "the Android Gradle plugin 8 and newer needs Java 17: "+h.fix("jdk")+", and set JAVA_HOME"
	}
	if exe := filepath.Join(filepath.Dir(p), "javac"); os.Getenv("JAVA_HOME") != "" && filepath.Separator == '/' {
		if _, err := os.Stat(exe); err != nil {
			c.Status, c.Detail, c.Fix = "warn", c.Detail+", without javac", "this is a runtime only: "+h.fix("jdk")
		}
	}
	return c
}

func checkScrcpy(ctx context.Context, h system) finding {
	p := mirror.Find()
	if p == "" {
		return finding{"scrcpy", "warn", "not installed: the app works, but without the device window", h.fix("scrcpy")}
	}
	m := regexp.MustCompile(`scrcpy (\d+)(\S*)`).FindStringSubmatch(output(ctx, p, "--version"))
	if m == nil {
		return finding{"scrcpy", "warn", p + " does not run", h.fix("scrcpy")}
	}
	c := finding{"scrcpy", "ok", m[1] + m[2] + " (" + p + ")", ""}
	if n, _ := strconv.Atoi(m[1]); n < 2 {
		c.Status, c.Fix = "warn", "version 2.0 or newer is needed: "+h.fix("scrcpy")
	}
	return c
}

func checkDevice(ctx context.Context, path, want string, h system) finding {
	const connect = "connect a phone with USB debugging on, or start an emulator: kun emulator start NAME"
	if path == "" {
		return finding{"device", "fail", "unknown without adb", ""}
	}
	list, err := adb.Devices(ctx, path)
	if err != nil {
		return finding{"device", "fail", err.Error(), "adb kill-server, then try again"}
	}
	if want == "" {
		want = os.Getenv("ANDROID_SERIAL")
	}
	var ready []string
	for _, d := range list {
		switch {
		case want != "" && d.Serial != want:
		case d.State == "unauthorized":
			return finding{"device", "fail", d.Serial + " is not authorized", "accept the USB debugging question on its screen"}
		case d.State == "no permissions":
			return finding{"device", "fail", "no permission to use " + d.Serial, h.fix("udev")}
		case !d.Ready():
			return finding{"device", "fail", d.Serial + " is " + d.State, "plug it in again or run `adb reconnect`"}
		default:
			ready = append(ready, d.Serial+" ("+d.Model+")")
		}
	}
	switch {
	case len(ready) == 0 && want != "":
		return finding{"device", "fail", want + " is not connected", connect}
	case len(ready) == 0:
		fix := connect
		if a := project.AVDs(); len(a) > 0 {
			fix += " (" + strings.Join(a, ", ") + ")"
		}
		return finding{"device", "fail", "no device is connected", fix}
	case len(ready) > 1:
		return finding{"device", "warn", "several: " + strings.Join(ready, ", "), "choose one with --device or ANDROID_SERIAL"}
	}
	return finding{"device", "ok", ready[0], ""}
}

func checkProject(root string, rootErr error, module string, named bool) []finding {
	if rootErr != nil && !named { // the tools can be checked anywhere
		return []finding{{"project", "warn", "the current folder is not in a project", "create one with `kun new`, or go into yours"}}
	}
	if rootErr != nil {
		return []finding{{"project", "fail", rootErr.Error(), "pass the folder of a project"}}
	}
	p, err := project.Load(root)
	if err != nil {
		return []finding{{"project", "fail", err.Error(), ""}}
	}
	out := []finding{{"project", "ok", p.Name + " (" + root + ")", ""}}
	if _, err := os.Stat(filepath.Join(root, "gradlew")); err != nil {
		c := finding{"gradle", "warn", "no Gradle wrapper, the `gradle` in PATH is used", "run `gradle wrapper` in the project"}
		if _, err := exec.LookPath("gradle"); err != nil {
			c = finding{"gradle", "fail", "no Gradle wrapper and no gradle in PATH", "add the wrapper (gradlew) to the project"}
		}
		out = append(out, c)
	}
	m, ok, err := p.Select(module)
	switch {
	case err != nil:
		out = append(out, finding{"module", "fail", err.Error(), ""})
	case !ok:
		var names []string
		for _, a := range p.Apps {
			names = append(names, a.Label())
		}
		out = append(out, finding{"module", "warn", "several apps: " + strings.Join(names, ", "), "choose one with --module"})
	default:
		out = append(out, finding{"module", "ok", m.Label() + " " + m.AppID, ""})
		if regexp.MustCompile(`(?m)^\s*(productFlavors|flavorDimensions)\b`).MatchString(p.BuildScript(m)) {
			out = append(out, finding{"flavors", "fail", "the module has product flavors; only a plain `debug` variant is supported", ""})
		}
	}
	return out
}
