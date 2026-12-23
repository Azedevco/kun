package e2e

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// screenSource shows literals of all kinds and logs what it shows. count is the state that
// has to survive.
const screenSource = `
val accent = Color(0xFF336699)

@Composable
fun Screen() {
    var count by remember { mutableIntStateOf(0) }
    val size = 40.dp
    val color = Color(0xFF102030)
    val number = 7
    Log("shows ${title()} size=$size color=${color.toArgb().toUInt().toString(16)} accent=${accent.toArgb().toUInt().toString(16)} number=$number count=$count end")
    Column(
        modifier = Modifier.fillMaxSize().padding(24.dp).background(color),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(text = title())
        Text("plain words", color = accent)
        Card("card text")
        Box(Modifier.size(size).background(accent))
        Button(onClick = { count++ }) { Text(text = "Clicked $count times") }
    }
}

@Composable
fun Card(text: String) {
    val length = remember { "remembered $text" }
    Column { Text(length) }
}

fun title(): String = "title one"
`

const screenImports = `
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.unit.dp
`

// TestLiterals: edits of literals of all kinds, in turns with everything else that can
// happen to the app and the code.
func TestLiterals(t *testing.T) {
	for _, p := range []struct{ name, appID, script, src, text string }{
		{"sample", "dev.kun.literal", "app/build.gradle.kts", "app/src/main/java/dev/kun/sample/MainActivity.kt",
			"package dev.kun.sample\n\nimport android.os.Bundle\nimport androidx.activity.ComponentActivity\nimport androidx.activity.compose.setContent" + screenImports + `
class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent { MaterialTheme { Screen() } }
    }
}

fun Log(s: String) { android.util.Log.i("KunSample", s) }
` + screenSource},
		{"kmp", "dev.kun.literalkmp", "androidApp/build.gradle.kts", "shared/src/commonMain/kotlin/dev/kun/kmp/App.kt",
			"package dev.kun.kmp\n" + screenImports + "\n@Composable\nfun App() { MaterialTheme { Screen() } }\n\nfun Log(s: String) { println(s) }\n" + screenSource},
	} {
		t.Run(p.name, func(t *testing.T) {
			h := start(t, p.name, p.appID)
			b, err := os.ReadFile(filepath.Join(h.dir, p.script))
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(h.dir, p.script), regexp.MustCompile(`applicationId = "[^"]+"`).ReplaceAllString(string(b), `applicationId = "`+p.appID+`"`))
			write(t, filepath.Join(h.dir, p.src), p.text)
			literals(t, h, filepath.Join(h.dir, p.src))
		})
	}
}

func (h *harness) tap(text string) {
	h.t.Helper()
	dump := h.adb("exec-out", "uiautomator", "dump", "/dev/tty")
	m := regexp.MustCompile(`text="` + regexp.QuoteMeta(text) + `"[^>]*?bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"`).FindStringSubmatch(dump)
	if m == nil {
		h.t.Fatalf("%q is not on the screen", text)
	}
	var n [4]int
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	h.adb("shell", "input", "tap", fmt.Sprint((n[0]+n[2])/2), fmt.Sprint((n[1]+n[3])/2))
}

func literals(t *testing.T, h *harness, src string) {
	started := time.Now()
	stdin, exited := h.run("--verbose")
	r := h.result()
	if r.Outcome != "installed" {
		t.Fatal(r.raw)
	}
	installed := time.Now()
	pid := h.adb("shell", "pidof", h.appID)
	text, _ := os.ReadFile(src)
	cur := string(text)

	// change saves an edit without waiting for anything
	change := func(edits ...string) time.Time {
		t.Helper()
		for i := 0; i < len(edits); i += 2 {
			if strings.Count(cur, edits[i]) != 1 {
				t.Fatalf("%q is there %d times", edits[i], strings.Count(cur, edits[i]))
			}
			cur = strings.Replace(cur, edits[i], edits[i+1], 1)
		}
		at := time.Now()
		write(t, src, cur)
		return at
	}
	checked := func(want string) event {
		t.Helper()
		return h.wait("the compiler's verdict", 2*time.Minute, func(e event) bool {
			if e.Event == "result" {
				t.Fatalf("unexpected result: %s", e.raw)
			}
			if e.Event == "verified" && e.Outcome != want {
				t.Fatalf("want %s: %s", want, e.raw)
			}
			return e.Event == "verified"
		})
	}
	var times []time.Duration
	literal := func(name, remember, shows string, edits ...string) event {
		t.Helper()
		at := change(edits...)
		r := h.result()
		if r.Outcome != "swapped" || r.Compiler != "literal" || r.Verify != "pending" || r.Note != "" {
			t.Fatalf("%s: %s", name, r.raw)
		}
		if r.Remember != remember {
			t.Errorf("%s: remember %q, want %q", name, r.Remember, remember)
		}
		d := h.seen(shows, at)
		times = append(times, d)
		t.Logf("%-28s %4d ms to new code, reported %v, remember %s", name, d.Milliseconds(), r.Timings, r.Remember)
		if p := h.adb("shell", "pidof", h.appID); p != pid {
			t.Fatalf("%s: process %s, was %s", name, p, pid)
		}
		return r
	}

	// how early: edits from the moment the app is started, until one goes the fast way
	n := 0
	old := `"title one"`
	for {
		n++
		next := fmt.Sprintf("\"title early %d\"", n)
		change(old, next)
		old = next
		r := h.result()
		if r.Outcome != "swapped" {
			t.Fatal(r.raw)
		}
		h.seen(strings.Trim(next, `"`), time.Now())
		if r.Compiler == "literal" {
			break
		}
		t.Logf("%.1f s after the install: %s, because %v", time.Since(installed).Seconds(), r.Compiler, r.Skipped)
		if n == 40 {
			t.Fatal("never")
		}
	}
	t.Logf("the first literal edit was applied %.1f s after the start, %.1f s after the app was installed", time.Since(started).Seconds(), time.Since(installed).Seconds())
	checked("confirmed")

	h.screen("Clicked 0 times")
	h.tap("Clicked 0 times")
	h.tap("Clicked 1 times")
	h.screen("Clicked 2 times")

	literal("text in a function", "kept", "title one size=40.0.dp color=ff102030 accent=ff336699 number=7 count=2", old, `"title one"`)
	checked("confirmed")
	literal("text of a composable", "kept", "title one", `"plain words"`, `"other words"`)
	h.screen("other words")
	literal("argument that is remembered", "kept", "title one", `"card text"`, `"new text"`)
	h.screen("remembered new text")
	literal("dp", "kept", "title one size=64.0.dp color=ff102030 accent=ff336699 number=7 count=2", "40.dp", "64.dp")
	literal("dp again", "kept", "title one size=72.0.dp", "64.dp", "72.dp")
	literal("colour", "kept", "title one size=72.0.dp color=ff405060", "0xFF102030", "0xFF405060")
	literal("number", "kept", "title one size=72.0.dp color=ff405060 accent=ff336699 number=8 count=2", "number = 7", "number = 8")
	literal("undo", "kept", "title one size=40.0.dp color=ff102030 accent=ff336699 number=7 count=2", "72.dp", "40.dp", "0xFF405060", "0xFF102030", "number = 8", "number = 7")
	checked("confirmed")
	literal("several at once", "kept", "title 2 size=41.0.dp color=ff102031 accent=ff336699 number=9 count=2", `"title one"`, `"title 2"`, "40.dp", "41.dp", "0xFF102030", "0xFF102031", "number = 7", "number = 9")
	h.screen("Clicked 2 times")
	literal("a top-level colour", "kept", "title 2 size=41.0.dp color=ff102031 accent=ff884400 number=9 count=2", "0xFF336699", "0xFF884400")
	checked("confirmed")
	h.screen("other words")

	// everything else in between. A save that is not a literal edit says why.
	other := func(name, outcome, compiler, shows string, edits ...string) event {
		t.Helper()
		at := change(edits...)
		r := h.result()
		if r.Outcome != outcome || r.Compiler != compiler || r.Note != "" || len(r.Skipped) == 0 || r.Skipped[0].Compiler != "literal" {
			t.Fatalf("%s: want %s by %s: %s", name, outcome, compiler, r.raw)
		}
		if shows != "" {
			t.Logf("%-28s %4d ms to new code by %s, %v", name, h.seen(shows, at).Milliseconds(), compiler, r.Skipped)
		}
		return r
	}
	select {
	case <-h.ready:
	case <-time.After(3 * time.Minute):
		t.Fatal("the fast compiler is not ready")
	}
	if os.Getenv("KUN_E2E_RELEASE") != "" { // for measurements: edits at the pace of a person
		report := func(what string) {
			load, _ := os.ReadFile("/proc/loadavg")
			slices.Sort(times)
			t.Logf("%s: %d edits, median %d ms, %d to %d ms, load %s", what, len(times), times[len(times)/2].Milliseconds(), times[0].Milliseconds(), times[len(times)-1].Milliseconds(), load)
		}
		report("in a hurry")
		time.Sleep(20 * time.Second)
		times = nil
		text := `"title 2"`
		for i := range 8 {
			literal("paced, text", "kept", fmt.Sprintf("title %d ", i+10), text, fmt.Sprintf(`"title %d"`, i+10))
			text = fmt.Sprintf(`"title %d"`, i+10)
			checked("confirmed")
			time.Sleep(2 * time.Second)
			literal("paced, dp", "kept", fmt.Sprintf("title %d size=%d.0.dp", i+10, i+42), fmt.Sprintf("%d.dp", i+41), fmt.Sprintf("%d.dp", i+42))
			checked("confirmed")
			time.Sleep(2 * time.Second)
			literal("paced, colour", "kept", fmt.Sprintf("title %d size=%d.0.dp color=ff10203%d", i+10, i+42, i+2), fmt.Sprintf("0xFF10203%d", i+1), fmt.Sprintf("0xFF10203%d", i+2))
			checked("confirmed")
			time.Sleep(2 * time.Second)
		}
		report("paced")
		times = nil
		literal("back", "kept", "title 2 size=41.0.dp color=ff102031", `"title 17"`, `"title 2"`, "49.dp", "41.dp", "0xFF102039", "0xFF102031")
		checked("confirmed")
	}
	other("body", "swapped", "fast", "title 3 size=41.0.dp", `"title 2"`, `"title " + 3.toString()`)
	literal("literal after a body", "kept", "title 3 size=42.0.dp color=ff102031 accent=ff884400 number=9", "41.dp", "42.dp")
	other("compile error", "compile_error", "fast", "", "3.toString()", "nonsense")
	h.screen("other words")
	literal("fixed, and a literal", "kept", "title 3 size=43.0.dp color=ff102031 accent=ff884400 number=9", "nonsense", "3.toString()", "42.dp", "43.dp")
	other("body before the verdict", "swapped", "fast", "title 4 size=43.0.dp color=ff102031 accent=ff884400 number=9", "3.toString()", "(2 + 2).toString()")
	r = other("new function", "installed", "gradle", "title 5 size=43.0.dp color=ff102031 accent=ff884400 number=9 count=0", `"title " + (2 + 2).toString()`, "extra()\n\nfun extra(): String = \"title 5\"")
	pid = h.adb("shell", "pidof", h.appID)

	// until edits are literal again: edits number, which was old
	again := func(what string, since time.Time, from int) int {
		t.Helper()
		for n := from + 1; ; n++ {
			at := change(fmt.Sprintf("number = %d\n", n-1), fmt.Sprintf("number = %d\n", n))
			r := h.result()
			if r.Outcome != "swapped" || n > from+40 {
				t.Fatal(r.raw)
			}
			h.seen(fmt.Sprintf("title 5 size=43.0.dp color=ff102031 accent=ff884400 number=%d ", n), at)
			if r.Compiler == "literal" {
				t.Logf("%s: literal edits work after %.1f s", what, time.Since(since).Seconds())
				return n
			}
			t.Logf("%s, after %.1f s: %s, because %v", what, time.Since(since).Seconds(), r.Compiler, r.Skipped)
		}
	}
	number := again("reinstalled", time.Now(), 9)
	checked("confirmed")

	// a new process has the installed code: the next edit brings the earlier ones along
	h.adb("shell", "am", "force-stop", h.appID)
	h.adb("shell", "monkey", "-p", h.appID, "-c", "android.intent.category.LAUNCHER", "1")
	h.seen("title 5 size=43.0.dp color=ff102031 accent=ff884400 number=9 ", time.Now())
	pid = h.adb("shell", "pidof", h.appID)
	port := h.adb("forward", "tcp:0", "jdwp:"+pid) // another debugger is faster
	taken, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(taken, "JDWP-Handshake")
	if _, err := io.ReadFull(taken, make([]byte, 14)); err != nil {
		t.Fatal(err)
	}
	change("43.dp", "45.dp")
	r = h.result()
	t.Logf("with another debugger: %s", r.raw)
	if r.OK || !strings.Contains(r.raw, "debugger") {
		t.Error("want a failure that names the debugger")
	}
	taken.Close()
	h.adb("forward", "--remove", "tcp:"+port)
	h.idle()
	at := change("45.dp", "44.dp")
	r = h.result()
	t.Logf("after an app restart: %4d ms to new code by %s, %v", h.seen(fmt.Sprintf("title 5 size=44.0.dp color=ff102031 accent=ff884400 number=%d ", number), at).Milliseconds(), r.Compiler, r.Skipped)
	change("44.dp", "43.dp")
	h.result()

	// kun is killed at any moment, also in the middle of a push: the app goes on, and the
	// next session goes on from there
	alive := func() {
		t.Helper()
		h.screen("Clicked 0 times")
		h.tap("Clicked 0 times")
		h.screen("Clicked 1 times")
		for i := 0; len(h.helpers()) > 0; i++ {
			if i == 20 {
				t.Fatalf("left behind: %v", h.helpers())
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	for _, after := range []time.Duration{-1, 120, 200, 280} {
		if after >= 0 {
			change(fmt.Sprintf("number = %d\n", number), fmt.Sprintf("number = %d\n", number+1))
			number++
			time.Sleep(after * time.Millisecond)
		}
		h.cmd.Process.Kill()
		<-exited
		alive()
		began := time.Now()
		stdin, exited = h.run("--verbose")
		r := h.result()
		t.Logf("session after a kill: %s (%s) after %.1f s", r.Outcome, r.Reason, time.Since(began).Seconds())
		number = again("new session", began, number)
	}

	stdin.Close()
	select {
	case <-exited:
	case <-time.After(15 * time.Second):
		t.Fatal("still running after stdin was closed")
	}
	alive()
	slices.Sort(times)
	t.Logf("%d literal edits: median %d ms, %d to %d ms", len(times), times[len(times)/2].Milliseconds(), times[0].Milliseconds(), times[len(times)-1].Milliseconds())
}
