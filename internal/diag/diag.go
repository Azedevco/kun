// Package diag turns the output of Gradle's compile tasks into file:line:col diagnostics.
package diag

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Diagnostic is one compiler message. Line and Col are 1-based; Col 0 = unknown.
type Diagnostic struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Severity string `json:"severity"` // "error" or "warning"
	Message  string `json:"message"`
}

// String is the format editors parse (vim's default errorformat, "%f:%l:%c: %m"). Further
// lines of a long message are indented so that they are not taken for new entries.
func (d Diagnostic) String() string {
	msg := strings.ReplaceAll(d.Message, "\n", "\n    ")
	if d.File == "" {
		return d.Severity + ": " + msg
	}
	return fmt.Sprintf("%s:%d:%d: %s: %s", d.File, d.Line, max(d.Col, 1), d.Severity, msg)
}

var (
	// Kotlin 1.9+: "e: file:///a/B.kt:3:9 Unresolved reference 'x'."; build scripts put a
	// colon after the column
	reKotlin = regexp.MustCompile(`^([ew]): (file://\S+?|/.+?|[A-Za-z]:[\\/].+?):(\d+):(\d+):? (.*)$`)
	// older Kotlin: "e: /a/B.kt: (3, 9): Unresolved reference: x"
	reKotlinOld = regexp.MustCompile(`^([ew]): (.+?): \((\d+), (\d+)\): (.*)$`)
	reKotlinAny = regexp.MustCompile(`^([ew]): (.*)$`)
	// javac: "/a/B.java:3: error: ';' expected", then the source line, then a caret
	reJava = regexp.MustCompile(`^(.+\.java):(\d+): (error|warning): (.*)$`)
	// AAPT / manifest merger: "ERROR: /a/strings.xml:3:5: AAPT: error: …", "/a/x.xml:3: error: …"
	reXML    = regexp.MustCompile(`^(?:ERROR: ?)?(\S.*\.xml):(\d+)(?::(\d+))?(?:-[\d:]+)?:? (?:AAPT: )?(?:[Ee]rror: ?)(.*)$`)
	reGroovy = regexp.MustCompile(`^(?:Build|Settings) file '(.+)' line: (\d+)`)
	reCaret  = regexp.MustCompile(`^(\s*)\^\s*$`)
)

// Parser is fed the build output line by line.
type Parser struct {
	list  []Diagnostic
	seen  map[string]bool
	open  bool // the last diagnostic is a Kotlin one that may continue on the next lines
	java  int  // lines since a javac message without a column yet (0 = none)
	wrong int  // 1 = inside "* What went wrong:"
	why   []string
	where *Diagnostic // "* Where: Build file '…' line: n" waiting for its message
}

// Line consumes one line of output.
func (p *Parser) Line(l string) {
	l = strings.TrimRight(l, "\r\n")
	if p.java > 0 {
		if m := reCaret.FindStringSubmatch(l); m != nil {
			p.list[len(p.list)-1].Col = len(m[1]) + 1
			p.java = 0
			return
		}
		if p.java++; p.java > 6 {
			p.java = 0
		}
	}
	switch {
	case l == "* What went wrong:":
		p.wrong, p.open = 1, false
		return
	case p.wrong == 1:
		if strings.HasPrefix(l, "* ") {
			p.wrong = 2
		} else if t := strings.TrimSpace(l); t != "" {
			p.why = append(p.why, t)
		}
		return
	}
	if m := reGroovy.FindStringSubmatch(l); m != nil {
		n, _ := strconv.Atoi(m[2])
		p.where = &Diagnostic{File: m[1], Line: n, Severity: "error"}
		return
	}
	if m := reKotlin.FindStringSubmatch(l); m != nil {
		p.add(m[1], m[2], m[3], m[4], m[5])
		return
	}
	if m := reKotlinOld.FindStringSubmatch(l); m != nil {
		p.add(m[1], m[2], m[3], m[4], m[5])
		return
	}
	if m := reJava.FindStringSubmatch(l); m != nil {
		p.add(m[3][:1], m[1], m[2], "0", m[4])
		p.open = false
		p.java = 1
		return
	}
	if m := reXML.FindStringSubmatch(l); m != nil {
		p.add("e", m[1], m[2], m[3], m[4])
		p.open = false
		return
	}
	if m := reKotlinAny.FindStringSubmatch(l); m != nil {
		p.add(m[1], "", "0", "0", m[2])
		return
	}
	if p.open {
		// e.g. the candidates of "None of the following candidates is applicable:"
		if l == "" || strings.HasPrefix(l, "> Task") || strings.HasPrefix(l, "FAILURE:") || strings.HasPrefix(l, "[") {
			p.open = false
			return
		}
		p.list[len(p.list)-1].Message += "\n" + strings.TrimSpace(l)
	}
}

func (p *Parser) add(sev, file, line, col, msg string) {
	d := Diagnostic{File: cleanPath(file), Severity: "error", Message: strings.TrimSpace(msg)}
	if strings.HasPrefix(sev, "w") {
		d.Severity = "warning"
	}
	d.Line, _ = strconv.Atoi(line)
	d.Col, _ = strconv.Atoi(col)
	// Kotlin Multiplatform compiles commonMain once per target and repeats its messages
	key := fmt.Sprint(d.File, d.Line, d.Severity, d.Message, d.Col)
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	p.open = !p.seen[key]
	if p.seen[key] {
		return
	}
	p.seen[key] = true
	p.list = append(p.list, d)
}

func cleanPath(s string) string {
	if strings.HasPrefix(s, "file:") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			s = u.Path
			if len(s) > 2 && s[0] == '/' && s[2] == ':' { // file:///C:/…
				s = s[1:]
			}
		} else {
			s = strings.TrimPrefix(s, "file://")
		}
		return filepath.FromSlash(s)
	}
	return s
}

// Diagnostics returns the messages, errors first.
func (p *Parser) Diagnostics() []Diagnostic {
	list := p.list
	if p.where != nil {
		d := *p.where
		d.Message = p.Failure()
		list = append(list[:len(list):len(list)], d)
	}
	var out []Diagnostic
	for _, sev := range []string{"error", "warning"} {
		for _, d := range list {
			if d.Severity == sev {
				out = append(out, d)
			}
		}
	}
	return out
}

// Errors counts the error diagnostics.
func Errors(ds []Diagnostic) (n int) {
	for _, d := range ds {
		if d.Severity == "error" {
			n++
		}
	}
	return
}

// Failure is Gradle's own "What went wrong" text, for failures that are not compile errors.
func (p *Parser) Failure() string { return strings.Join(p.why, "\n") }
