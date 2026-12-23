package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// FindSDK locates the Android SDK: the environment, the project's local.properties, the
// usual install locations. "" if there is none.
func FindSDK(root string) string {
	var c []string
	for _, k := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		c = append(c, os.Getenv(k))
	}
	if root != "" {
		if b, err := os.ReadFile(filepath.Join(root, "local.properties")); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(strings.TrimSpace(l), "sdk.dir="); ok {
					// a .properties file escapes ':' and '\'
					c = append(c, strings.NewReplacer(`\:`, ":", `\\`, `\`).Replace(v))
				}
			}
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		c = append(c, filepath.Join(h, "Android", "Sdk"), filepath.Join(h, "Library", "Android", "sdk"))
	}
	if l := os.Getenv("LOCALAPPDATA"); l != "" {
		c = append(c, filepath.Join(l, "Android", "Sdk"))
	}
	c = append(c, "/opt/android-sdk", "/usr/lib/android-sdk")
	for _, d := range c {
		if d == "" {
			continue
		}
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

// FindADB prefers the SDK's adb: Gradle's installDebug uses that one, and two adb versions
// keep killing each other's server.
func FindADB(sdk string) string {
	if sdk != "" {
		if p := filepath.Join(sdk, "platform-tools", exe("adb")); exists(p) {
			return p
		}
	}
	p, _ := exec.LookPath("adb")
	return p
}

// FindEmulator is the SDK's emulator binary, "" if it is not installed.
func FindEmulator(sdk string) string {
	if sdk != "" {
		if p := filepath.Join(sdk, "emulator", exe("emulator")); exists(p) {
			return p
		}
	}
	p, _ := exec.LookPath("emulator")
	return p
}

// FindD8 is d8 of the newest installed build-tools.
func FindD8(sdk string) string {
	if sdk == "" {
		return ""
	}
	name := "d8"
	if runtime.GOOS == "windows" {
		name = "d8.bat"
	}
	all, _ := filepath.Glob(filepath.Join(sdk, "build-tools", "*", name))
	sort.Slice(all, func(i, j int) bool {
		return versionLess(filepath.Base(filepath.Dir(all[j])), filepath.Base(filepath.Dir(all[i])))
	})
	if len(all) == 0 {
		return ""
	}
	return all[0]
}

// versionLess compares "35.0.1" and "36.0.0-rc1" by their numbers (9.0.0 < 36.0.0).
func versionLess(a, b string) bool {
	x, y := strings.FieldsFunc(a, notDigit), strings.FieldsFunc(b, notDigit)
	for i := 0; i < len(x) && i < len(y); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m < n
		}
	}
	return len(x) < len(y)
}

func notDigit(r rune) bool { return r < '0' || r > '9' }

// AVDs lists the emulators created on this machine.
func AVDs() []string {
	dir := os.Getenv("ANDROID_AVD_HOME")
	if dir == "" {
		base := os.Getenv("ANDROID_USER_HOME")
		if base == "" {
			h, err := os.UserHomeDir()
			if err != nil {
				return nil
			}
			base = filepath.Join(h, ".android")
		}
		dir = filepath.Join(base, "avd")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.ini"))
	var out []string
	for _, f := range files {
		out = append(out, strings.TrimSuffix(filepath.Base(f), ".ini"))
	}
	sort.Strings(out)
	return out
}

// FindJava is the java that Gradle and d8 will use: JAVA_HOME, else PATH.
func FindJava() string {
	if h := os.Getenv("JAVA_HOME"); h != "" {
		if p := filepath.Join(h, "bin", exe("java")); exists(p) {
			return p
		}
	}
	p, _ := exec.LookPath("java")
	return p
}
