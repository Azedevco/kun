package session

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/hot"
	"github.com/Azedevco/kun/internal/mirror"
)

// human prints events for people.
type human struct {
	mu      sync.Mutex
	w       io.Writer
	color   bool
	verbose bool
	keys    bool // the key help makes sense
	root    string
	greeted bool
}

const (
	red, green, yellow, dim, bold = "31", "32", "33", "2", "1"
)

func (h *human) paint(code, s string) string {
	if !h.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (h *human) stamp() string { return h.paint(dim, time.Now().Format("15:04:05")) + " " }

const keyHelp = "keys: r apply  R apply + restart activity  i reinstall  s mirror  l app log  h help  q quit"

func (h *human) put(p payload) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch e := p.(type) {
	case helloEvent:
		h.root = e.Project.Root
		fmt.Fprintf(h.w, "%s %s\n  project  %s (%s)\n  root     %s\n", h.paint(bold, "kun"), e.Version, e.Project.Name, e.Project.Module, e.Project.Root)
	case deviceEvent:
		switch e.Status {
		case "ready":
			fmt.Fprintf(h.w, "  device   %s (%s)\n", e.Model, e.Serial)
		case "lost":
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(yellow, "device "+e.Serial+" disconnected, waiting for it"))
		case "starting":
			fmt.Fprintf(h.w, "%sstarting emulator %s (a cold boot takes about a minute)\n", h.stamp(), e.Model)
		}
	case stateEvent:
		switch e.State {
		case StateInstalling:
			fmt.Fprintf(h.w, "%sbuilding and installing...\n", h.stamp())
		case StateWaitingDevice:
			fmt.Fprintf(h.w, "%swaiting for the device...\n", h.stamp())
		case StateWatching:
			if !h.greeted {
				h.greeted = true
				fmt.Fprintf(h.w, "%swatching for saved files\n", h.stamp())
				if h.keys {
					fmt.Fprintln(h.w, h.paint(dim, keyHelp))
				}
			}
		}
	case savedEvent:
		names := make([]string, 0, 3)
		for _, f := range e.Files {
			if len(names) == 3 {
				names = append(names, fmt.Sprintf("and %d more", len(e.Files)-3))
				break
			}
			names = append(names, filepath.Base(f))
		}
		fmt.Fprintf(h.w, "%ssaved %s\n", h.stamp(), strings.Join(names, ", "))
	case logEvent:
		switch {
		case e.Level == "debug" && !h.verbose:
		case e.Source == "logcat":
			fmt.Fprintln(h.w, e.Text)
		case e.Source != "hot":
			fmt.Fprintln(h.w, h.paint(dim, e.Text))
		case e.Level == "warn":
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(yellow, "warning: "+e.Text))
		case e.Level == "error":
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(red, e.Text))
		default:
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), e.Text)
		}
	case diagnosticsEvent:
		for _, d := range e.Diagnostics {
			// warnings of untouched files would come back on every full build
			if d.Severity == "error" || h.verbose {
				fmt.Fprintln(h.w, d.String())
			}
		}
	case resultEvent:
		fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.result(e.Result))
	case verifiedEvent:
		switch e.Outcome {
		case hot.Confirmed:
			if h.verbose {
				fmt.Fprintln(h.w, h.paint(dim, "the compiler confirms the literal edit ("+e.Compiler+", "+sec(e.Timings.Total)+")"))
			}
		case hot.Corrected:
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(yellow, "corrected "+classList(e.Classes)+": "+e.Reason))
		case hot.CompileError:
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(red, "the literal edit runs, but it does not compile"))
		default:
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(yellow, "the literal edit could not be compiled: "+e.Reason))
		}
	case mirrorEvent:
		switch e.State {
		case mirror.Off:
			if e.Detail != "" {
				fmt.Fprintf(h.w, "%smirror off (%s)%s\n", h.stamp(), e.Detail, h.hint("; s shows it again"))
			}
		case mirror.Failed:
			fmt.Fprintf(h.w, "%s%s\n", h.stamp(), h.paint(yellow, "no mirror: "+e.Detail))
		}
	case logcatEvent:
		if e.On {
			fmt.Fprintf(h.w, "%sapp log on\n", h.stamp())
		} else {
			fmt.Fprintf(h.w, "%sapp log off\n", h.stamp())
		}
	case errorEvent:
		fmt.Fprintln(h.w, h.paint(red, "error: "+e.Text))
	}
}

func (h *human) hint(s string) string {
	if h.keys {
		return s
	}
	return ""
}

func (h *human) result(r hot.Result) string {
	s := Summary(r)
	switch {
	case !r.OK && r.Outcome == hot.NotRunning:
		return h.paint(yellow, s+h.hint(" (r installs and starts it)"))
	case !r.OK:
		return h.paint(red, s)
	case r.Outcome == hot.NoChange:
		return s
	}
	return h.paint(green, s)
}

func sec(ms int64) string { return fmt.Sprintf("%.1f s", float64(ms)/1000) }

// Summary is a result in one line (plus the reason of a failed build).
func Summary(r hot.Result) string {
	t := r.Timings
	var parts []string
	add := func(name string, ms int64) {
		if ms > 0 {
			if ms < 1000 {
				parts = append(parts, fmt.Sprintf("%s %d ms", name, ms))
			} else {
				parts = append(parts, name+" "+sec(ms))
			}
		}
	}
	add("compile", t.Compile)
	add("dex", t.Dex)
	add("swap", t.Swap)
	add("recompose", t.Recompose)
	add("restart", t.Restart)
	add("install", t.Install)
	add("launch", t.Launch)
	detail := ""
	if len(parts) > 0 {
		detail = " (" + strings.Join(parts, ", ") + ")"
	}
	took := sec(t.Total)
	if t.SaveToLive > 0 {
		took = sec(t.SaveToLive) + " after the save"
	}
	note := ""
	if r.Note != "" {
		note = "\n  " + r.Note
	}
	if r.Remember == hot.RememberReset && r.Outcome == hot.Swapped {
		note += "\n  `remember` state was reset"
	}
	if r.Fallback != "" {
		note += "\n  compiled by Gradle: " + r.Fallback
	}
	switch r.Outcome {
	case hot.Swapped, hot.Restarted:
		n := len(r.Classes)
		kind := ""
		if r.Compiler == hot.Literal {
			kind = "literals of "
		}
		what := fmt.Sprintf("applied "+kind+"%d class%s in %s%s: %s", n, plural(n), took, detail, classList(r.Classes))
		if n == 0 {
			what = "no code change; activity restarted" + detail
		}
		return what + note
	case hot.Installed:
		if r.Reason != "" {
			return "reinstalled in " + took + detail + note
		}
		return "installed and started in " + took + detail + note
	case hot.NoChange:
		return "no code change" + detail
	case hot.CompileError:
		s := ""
		if r.Errors != 1 {
			s = "s"
		}
		return fmt.Sprintf("%d compile error%s; the running app was not touched", r.Errors, s)
	case hot.NotRunning:
		return "not applied: " + r.Reason
	case hot.Cancelled:
		return "cancelled"
	}
	return "failed: " + r.Reason
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}

func classList(c []string) string {
	if len(c) > 4 {
		return strings.Join(c[:4], ", ") + fmt.Sprintf(" and %d more", len(c)-4)
	}
	return strings.Join(c, ", ")
}
