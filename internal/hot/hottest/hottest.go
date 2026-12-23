//go:build !windows

// Package hottest is a fake Android toolchain for tests: adb, gradlew and d8 that are the
// test binary itself, a project they understand, and a fake device. A "source file" has
// lines "class <signature> <code>", for the last class "method <name>", "const <A|B|C>
// <number>" and "note <text>" (an annotation), and "package …", "//…" and "inline fun …",
// which mean nothing here. Everything else is a syntax error.
//
// A class whose code starts with a quote ("a") has a literal: the fake JVM patches it.
//
// With World.Fast there is also a java that stands for the warm compiler JVM, and gradlew
// answers the question for the compiler arguments.
package hottest

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azedevco/kun/internal/classfile"
	"github.com/Azedevco/kun/internal/classfile/classtest"
	"github.com/Azedevco/kun/internal/dex/dextest"
	"github.com/Azedevco/kun/internal/jdwp/jdwptest"
)

// Serial is the fake device; AppID the app's id after installing (with a suffix that the
// build script does not show).
const (
	Serial = "FAKE1"
	AppID  = "com.x.app.debug"
)

// Main turns the test binary into the fake tools, or into one of the caller's own
// (selected with FAKE_TOOL=name). Call it from TestMain.
func Main(m *testing.M, own map[string]func()) {
	switch tool := os.Getenv("FAKE_TOOL"); tool {
	case "":
	case "adb":
		os.Exit(adbMain(os.Args[1:]))
	case "gradle":
		os.Exit(gradleMain(os.Args[1:]))
	case "d8":
		os.Exit(d8Main(os.Args[1:]))
	case "java":
		os.Exit(javaMain(os.Args[1:]))
	default:
		own[tool]()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// World is a project, an SDK and a device.
type World struct {
	t    testing.TB
	Dir  string // state shared with the fake tools
	Root string // the project
	SDK  string
	VM   *jdwptest.Server

	mu     sync.Mutex
	online bool
	conns  map[net.Conn]bool
}

// New creates the world; its app has the class Lcom/x/Main; with code "1".
func New(t testing.TB) *World {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	w := &World{t: t, Dir: dir, Root: filepath.Join(dir, "project"), SDK: filepath.Join(dir, "sdk"), VM: jdwptest.New(t), online: true, conns: map[net.Conn]bool{}}
	self, _ := os.Executable()
	tool := func(path, name string) {
		w.put(path, fmt.Sprintf("#!/bin/sh\n# race-instrumented programs sleep a second on exit by default\nGORACE=atexit_sleep_ms=0 FAKE_TOOL=%s FAKE_DIR='%s' exec '%s' \"$@\"\n", name, dir, self), 0o755)
	}
	tool("sdk/platform-tools/adb", "adb")
	tool("sdk/build-tools/36.0.0/d8", "d8")
	tool("project/gradlew", "gradle")
	tool("java", "java")
	w.Write("settings.gradle.kts", "rootProject.name = \"Fake\"\ninclude(\":phone\")")
	w.Write("phone/build.gradle.kts", "plugins { id(\"com.android.application\") }\nandroid {\n  defaultConfig {\n    applicationId = \"com.x.app\"\n  }\n}")
	w.Write("phone/src/main/res/values/s.xml", "<a/>")
	w.Code("Main.kt", "class Lcom/x/Main; 1")
	w.VM.Compose = true
	w.VM.Loaded["Lcom/x/Main;"] = 11

	t.Setenv("ANDROID_HOME", w.SDK)
	t.Setenv("ANDROID_SERIAL", "")
	t.Setenv("ANDROID_AVD_HOME", filepath.Join(dir, "no-avds"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("HOME", dir) // UserCacheDir on macOS
	w.serveDevices()
	return w
}

func (w *World) put(rel, s string, mode os.FileMode) {
	p := filepath.Join(w.Dir, rel)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		w.t.Fatal(err)
	}
}

// Write writes a project file.
func (w *World) Write(rel, s string) { w.put("project/"+rel, s, 0o644) }

// Code writes a source file and returns its path.
func (w *World) Code(name, s string) string {
	w.Write("phone/src/main/java/"+name, s)
	return filepath.Join(w.Root, "phone/src/main/java", name)
}

// Get reads a state file: "pid", "adb.log", "gradle.log", "slow" and "hold" (gradle
// sleeps so long before and after it reads the sources).
func (w *World) Get(name string) string {
	b, _ := os.ReadFile(filepath.Join(w.Dir, name))
	return strings.TrimSpace(string(b))
}

// Set writes a state file.
func (w *World) Set(name, s string) { w.put(name, s, 0o644) }

// Java is the fake compiler JVM. Its log is "java.log"; the state "java.do" makes the next
// compilation "crash", "throw" or "internal" (an internal compiler error), or all of them
// "differ" (another declaration) or be "wrong" (other code).
func (w *World) Java() string { return filepath.Join(w.Dir, "java") }

// Fast lets gradlew describe the compiler arguments. extra goes into the model of the
// app's compile task, taskType is an additional task of the module.
func (w *World) Fast(plugin, taskType string) {
	w.Set("model", plugin+" "+taskType)
	w.put("jars/compiler.jar", "", 0o644)
}

// Count is how often a line with sub is in a log.
func (w *World) Count(log, sub string) (n int) {
	for _, l := range strings.Split(w.Get(log), "\n") {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return
}

// Online plugs the device in or out.
func (w *World) Online(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.online = on
	for c := range w.conns {
		w.sendDevices(c)
	}
}

func (w *World) sendDevices(c net.Conn) {
	s := ""
	if w.online {
		s = Serial + "\tdevice model:Fake\n"
	}
	fmt.Fprintf(c, "%04x%s", len(s), s)
}

// serveDevices is an adb server with host:track-devices-l and the services of the device
// that the debugger connection needs.
func (w *World) serveDevices() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { l.Close() })
	w.t.Setenv("ANDROID_ADB_SERVER_PORT", strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go w.serve(c)
		}
	}()
}

func (w *World) serve(c net.Conn) {
	request := func() string {
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return ""
		}
		n, _ := strconv.ParseUint(string(b), 16, 16)
		b = make([]byte, n)
		io.ReadFull(c, b)
		return string(b)
	}
	fail := func(s string) { fmt.Fprintf(c, "FAIL%04x%s", len(s), s); c.Close() }
	switch request() {
	case "host:track-devices-l":
		w.mu.Lock()
		io.WriteString(c, "OKAY")
		w.sendDevices(c)
		w.conns[c] = true
		w.mu.Unlock()
		return
	case "host:transport:" + Serial:
		w.mu.Lock()
		on := w.online
		w.mu.Unlock()
		if !on {
			fail("device '" + Serial + "' not found")
			return
		}
		io.WriteString(c, "OKAY")
	default:
		fail("unknown host service")
		return
	}
	service := request()
	pid := w.Get("pid")
	switch {
	case service == "jdwp:"+pid && pid != "":
		io.WriteString(c, "OKAY")
		w.VM.Serve(c)
	case service == "exec:sh":
		io.WriteString(c, "OKAY")
		for sc := bufio.NewScanner(c); sc.Scan(); {
			w.Log("shell.log", sc.Text())
			if strings.HasPrefix(sc.Text(), "dumpsys activity '"+AppID+"/com.x.Main'") {
				w.VM.Wake()
			}
		}
		c.Close()
	case strings.HasPrefix(service, "shell:"):
		io.WriteString(c, "OKAY")
		switch {
		case strings.Contains(service, "pidof "+AppID+")") && pid != "":
			fmt.Fprintf(c, "%s\n%s (x y) S%s\nboot\n", pid, pid, strings.Repeat(" "+pid, 40))
		case strings.HasSuffix(service, "pm path "+AppID):
			b, _ := os.ReadFile(filepath.Join(w.Dir, "apk"))
			fmt.Fprintf(c, "package:/data/app/%s/base.apk\n", b)
		case strings.Contains(service, "dumpsys activity activities"):
			fmt.Fprintln(c, "topResumedActivity=ActivityRecord{1 u0 "+AppID+"/com.x.Main t1}")
		}
		c.Close()
	default:
		fail("closed")
	}
}

// Log appends a line to a state file.
func (w *World) Log(name, line string) {
	f, err := os.OpenFile(filepath.Join(w.Dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

// Process ends the app's process and starts the one with the given pid, none if it is "".
func (w *World) Process(pid string) {
	w.Set("pid", pid)
	w.VM.Kick()
	time.Sleep(50 * time.Millisecond) // the engine sees the end of its connection
}

// ---- the tools -------------------------------------------------------------------------

func state(name string) string { return filepath.Join(os.Getenv("FAKE_DIR"), name) }

func read(name string) string {
	b, _ := os.ReadFile(state(name))
	return strings.TrimSpace(string(b))
}

func logTo(name string, args []string) {
	f, err := os.OpenFile(state(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
}

func adbMain(a []string) int {
	logTo("adb.log", a)
	switch a[0] {
	case "devices":
		list := read("devices")
		if list == "" {
			list = Serial + " device model:Fake"
		}
		fmt.Println("List of devices attached\n" + list)
		return 0
	case "start-server":
		return 0
	}
	if len(a) < 3 || a[0] != "-s" || a[1] != Serial {
		fmt.Fprintln(os.Stderr, "no device chosen")
		return 1
	}
	line := strings.Join(a[2:], " ")
	switch {
	case line == "shell getprop sys.boot_completed":
		fmt.Println("1")
	case line == "shell pidof "+AppID:
		if read("pid") == "" {
			return 1
		}
		fmt.Println(read("pid"))
	case strings.Contains(line, "resolve-activity"):
		if read("installed") == "" {
			fmt.Println("No activity found")
			return 0
		}
		fmt.Println("priority=0\n" + AppID + "/com.x.Main")
	case line == "shell dumpsys activity activities":
		fmt.Println("topResumedActivity=ActivityRecord{1 u0 " + AppID + "/com.x.Main t1}")
	case strings.HasPrefix(line, "shell am start") && strings.Contains(line, "MAIN"):
		if read("pid") == "" { // a new process for every install
			os.WriteFile(state("pid"), []byte(strconv.Itoa(1000+len(read("gradle.log")))), 0o644)
		}
	case strings.HasPrefix(line, "logcat --pid"):
		fmt.Println("I/App(1): hello from " + a[3])
		time.Sleep(time.Minute)
	}
	return 0
}

func gradleMain(a []string) int {
	logTo("gradle.log", a)
	if os.Getenv("ANDROID_SERIAL") != Serial {
		fmt.Println("ANDROID_SERIAL is not set")
		return 1
	}
	if d, err := time.ParseDuration(read("slow")); err == nil {
		time.Sleep(d)
	}
	mod := filepath.Join(os.Getenv("FAKE_DIR"), "project", "phone")
	src := filepath.Join(mod, "src/main/java")
	files, _ := os.ReadDir(src)
	fmt.Println("> Task :phone:compileDebugKotlin")
	out := filepath.Join(mod, "build/intermediates/project_dex_archive/debug/dexBuilderDebug/out")
	built := map[string][]byte{}
	classDir := filepath.Join(mod, classesDir)
	os.RemoveAll(classDir)
	os.MkdirAll(classDir, 0o755)
	var sources []string
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".kt" {
			sources = append(sources, filepath.Join(src, f.Name()))
		}
	}
	for _, f := range sources {
		list, line := parseSource(f)
		if line > 0 {
			fmt.Printf("e: file://%s:%d:1 Expecting a top level declaration\n\nFAILURE: Build failed with an exception.\n", f, line)
			return 1
		}
		classes := map[string]string{}
		for _, c := range list {
			writeClass(classDir, c)
			classes["L"+c.Name+";"] = c.Code
		}
		built[strings.TrimSuffix(filepath.Base(f), ".kt")] = dextest.Build(classes)
	}
	if d, err := time.ParseDuration(read("hold")); err == nil {
		time.Sleep(d)
	}
	os.RemoveAll(out)
	os.MkdirAll(out, 0o755)
	for n, b := range built {
		os.WriteFile(filepath.Join(out, n+".dex"), b, 0o644)
	}
	if a[0] == ":phone:kunModel" {
		m := strings.Split(read("model")+"  ", " ")
		if m[0] == "" {
			fmt.Println("* What went wrong:\nno model")
			return 1
		}
		jar := filepath.Join(os.Getenv("FAKE_DIR"), "jars/compiler.jar")
		args := append([]string{"-classpath", jar, "-d", classDir, "-Xplugin=/x/" + m[0]}, sources...)
		b, _ := json.Marshal(map[string]any{
			"tasks":  []any{map[string]any{"project": mod, "path": ":phone:x", "type": m[1]}},
			"kotlin": []any{map[string]any{"task": ":phone:compileDebugKotlin", "project": mod, "args": args, "sources": sources, "destination": classDir, "compiler": []string{jar}}},
			"dex":    map[string]any{"minApi": 26, "debuggable": true},
			"d8":     jar, "projectClasses": []string{classDir},
		})
		os.WriteFile(os.Getenv("KUN_MODEL"), b, 0o644)
		return 0
	}
	if a[0] == ":phone:installDebug" {
		meta, _ := json.Marshal(map[string]any{"applicationId": AppID, "variantName": "debug", "minSdkVersionForDexing": 26})
		apk := filepath.Join(mod, "build/outputs/apk/debug")
		os.MkdirAll(apk, 0o755)
		os.WriteFile(filepath.Join(apk, "output-metadata.json"), meta, 0o644)
		os.WriteFile(state("installed"), []byte("1"), 0o644)
		os.Remove(state("pid")) // installing kills the app
	}
	return 0
}

func d8Main(a []string) int {
	logTo("d8.log", a)
	out := ""
	for i := 0; i < len(a); i++ {
		switch {
		case a[i] == "--output":
			out = a[i+1]
			i++
		case strings.HasSuffix(a[i], ".dex"):
			b, err := os.ReadFile(a[i])
			if err != nil {
				fmt.Println(err)
				return 1
			}
			for sig, code := range dextest.Parse(b) {
				p := filepath.Join(out, strings.Trim(sig, "L;")+".dex")
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.WriteFile(p, dextest.Build(map[string]string{sig: code}), 0o644)
			}
		}
	}
	return 0
}

const classesDir = "build/classes"

// parseSource reads the classes of a source file; line > 0 is the place of a syntax error.
func parseSource(path string) (out []classtest.Class, line int) {
	b, _ := os.ReadFile(path)
	return parseText(path, string(b))
}

func parseText(path, text string) (out []classtest.Class, line int) {
	for i, l := range strings.Split(text, "\n") {
		w := strings.Fields(l)
		switch {
		case len(w) == 0 || w[0] == "package" || w[0] == "inline" || strings.HasPrefix(l, "//"):
		case w[0] == "class" && len(w) == 3:
			out = append(out, classtest.Class{Name: strings.Trim(w[1], "L;"), Source: filepath.Base(path), Code: w[2], Line: i, Consts: map[string]int32{}})
		case len(out) == 0:
			return nil, i + 1
		case w[0] == "method" && len(w) == 2:
			out[len(out)-1].Methods = append(out[len(out)-1].Methods, w[1])
		case w[0] == "const" && len(w) == 3:
			n, _ := strconv.Atoi(w[2])
			out[len(out)-1].Consts[w[1]] = int32(n)
		case w[0] == "note" && len(w) == 2:
			out[len(out)-1].Note = w[1]
		default:
			return nil, i + 1
		}
	}
	return
}

func writeClass(dir string, c classtest.Class) {
	p := filepath.Join(dir, c.Name+".class")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, classtest.Build(c), 0o644)
}

// javaMain speaks the protocol of KunHelper.
func javaMain(a []string) int {
	logTo("java.log", []string{"start"})
	in, out := bufio.NewReader(os.Stdin), bufio.NewWriter(os.Stdout)
	num := func() int {
		b := make([]byte, 4)
		if _, err := io.ReadFull(in, b); err != nil {
			os.Exit(0)
		}
		return int(binary.BigEndian.Uint32(b))
	}
	for {
		id := num()
		req := make([]string, num())
		for i := range req {
			b := make([]byte, num())
			io.ReadFull(in, b)
			req[i] = string(b)
		}
		reply := []string{"ok"}
		pairs := func(m map[string][]byte) {
			reply = append(reply, strconv.Itoa(len(m)))
			for k, v := range m {
				reply = append(reply, k, string(v))
			}
		}
		switch req[0] {
		case "compile":
			logTo("java.log", []string{"compile", filepath.Base(req[len(req)-1])})
			do := read("java.do")
			if do != "" && do != "differ" && do != "wrong" {
				os.Remove(state("java.do"))
			}
			if do == "slow" {
				time.Sleep(700 * time.Millisecond)
			}
			switch do {
			case "crash":
				return 134
			case "throw":
				reply = []string{"error", "java.lang.IllegalStateException: boo\n\tat X"}
			case "internal":
				reply = append(reply, "INTERNAL_ERROR", "e: java.lang.AssertionError\n")
			default:
				dst, code, text := "", "OK", ""
				for i, x := range req {
					if x == "-d" {
						dst = req[i+1]
					}
					if !strings.HasSuffix(x, ".kt") {
						continue
					}
					list, line := parseSource(x)
					if line > 0 {
						code, text = "COMPILATION_ERROR", fmt.Sprintf("e: file://%s:%d:1 Expecting a top level declaration\n", x, line)
					}
					for _, c := range list {
						if do == "differ" {
							c.Note += "x"
						}
						if do == "wrong" {
							c.Code += "!"
						}
						writeClass(dst, c)
					}
				}
				reply = append(reply, code, text)
			}
		case "dex":
			m := map[string][]byte{}
			for _, f := range req {
				if b, err := os.ReadFile(f); err == nil && strings.HasSuffix(f, ".class") {
					sig, _, d := classDex(b)
					m[sig] = d
				}
			}
			pairs(m)
			pairs(m)
		case "literal":
			logTo("java.log", []string{"literal"})
			if read("java.do") == "slow" {
				os.Remove(state("java.do"))
				time.Sleep(700 * time.Millisecond)
			}
			reply = append(reply, fakeLiteral(fields{req[1:]})...)
		case "merge":
			reply = append(reply, fakeMerge(fields{req[1:]})...)
		case "split":
			m := map[string][]byte{}
			for _, f := range req[2:] {
				b, _ := os.ReadFile(f)
				for sig, code := range dextest.Parse(b) {
					m[sig] = dextest.Build(map[string]string{sig: code})
				}
			}
			pairs(m)
		}
		binary.Write(out, binary.BigEndian, []uint32{uint32(id), uint32(len(reply))})
		for _, x := range reply {
			binary.Write(out, binary.BigEndian, uint32(len(x)))
			out.WriteString(x)
		}
		out.Flush()
	}
}

// classDex is the class's descriptor, its code (the Utf8 constant "body …") and its dex.
func classDex(b []byte) (sig, code string, d []byte) {
	_, rest, _ := strings.Cut(string(b), "body ")
	n := int(b[bytes.Index(b, []byte("body "))-1]) - len("body ")
	k, _ := classfile.Parse(b)
	sig = "L" + k.Name + ";"
	return sig, rest[:n], dextest.Build(map[string]string{sig: rest[:n]})
}

type fields struct{ l []string }

func (f *fields) str() string {
	s := f.l[0]
	f.l = f.l[1:]
	return s
}

func (f *fields) num() int {
	n, _ := strconv.Atoi(f.str())
	return n
}

func (f *fields) options() {
	f.num()
	for range 4 {
		for n := f.num(); n > 0; n-- {
			f.str()
		}
	}
}

var literal = regexp.MustCompile(`"[^"\n]*"`)

// fakeLiteral patches the quoted code of classes. The groups to compose again are 1 and 2.
func fakeLiteral(in fields) []string {
	in.options()
	for n := in.num(); n > 0; n-- {
		in.str()
	}
	for n := in.num(); n > 0; n-- { // names of constants
		in.str()
	}
	in.str() // complete
	var out []string
	count := 0
	for n := in.num(); n > 0; n-- {
		before, after := in.str(), in.str()
		if literal.ReplaceAllString(before, "") != literal.ReplaceAllString(after, "") {
			return []string{"refused", "more than literals changed"}
		}
		a, b := literal.FindAllString(before, -1), literal.FindAllString(after, -1)
		changed, found := 0, 0
		for i := range a {
			if a[i] != b[i] {
				changed++
			}
		}
		compiled, _ := parseText("", after)
		for k := in.num(); k > 0; k-- {
			name, data := in.str(), []byte(in.str())
			_, code, _ := classDex(data)
			for i := range a {
				if a[i] != b[i] && code == a[i] {
					for _, c := range compiled {
						if c.Name == name {
							c.Source = filepath.Base(name) + ".kt"
							data = classtest.Build(c)
						}
					}
					_, _, d := classDex(data)
					out = append(out, name, string(data), string(d))
					found++
					count++
					break
				}
			}
		}
		if found != changed {
			return []string{"refused", "a constant was not found"}
		}
	}
	return append([]string{"groups", "2", "1", "2", "0", "0", strconv.Itoa(count)}, out...)
}

// fakeMerge compares the code of classes. Group 3 is where they are used.
func fakeMerge(in fields) []string {
	in.options()
	n := in.num()
	out := []string{"groups", "1", "3", strconv.Itoa(n)}
	for ; n > 0; n-- {
		name, live, compiled := in.str(), in.str(), in.str()
		_, a, _ := classDex([]byte(live))
		_, b, d := classDex([]byte(compiled))
		o, _ := classfile.Parse([]byte(live))
		n, _ := classfile.Parse([]byte(compiled))
		if a == b && classfile.SameABI(o, n) {
			out = append(out, name, "same", "", compiled, "")
		} else {
			out = append(out, name, "code", "f", compiled, string(d))
		}
	}
	return out
}
