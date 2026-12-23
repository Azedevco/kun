package main

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Azedevco/kun/internal/term"
)

// progress is one changing line on stderr. It exists only on a terminal.
type progress struct {
	w     *os.File
	label string
	start time.Time
	done  chan struct{}

	mu     sync.Mutex
	detail string
}

func (c *cli) progress(label string) *progress {
	if c.opt.JSON || c.opt.Verbose || os.Getenv("TERM") == "dumb" || !term.IsTerminal(c.err) || !term.IsTerminal(c.out) {
		return nil
	}
	p := &progress{w: c.err, label: label, start: time.Now(), done: make(chan struct{})}
	p.draw()
	go func() {
		t := time.NewTicker(time.Second / 4)
		defer t.Stop()
		for {
			select {
			case <-p.done:
				return
			case <-t.C:
				p.draw()
			}
		}
	}()
	return p
}

func (p *progress) draw() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.start.IsZero() {
		return
	}
	s := fmt.Sprintf("%s... %d s", p.label, int(time.Since(p.start).Seconds()))
	if p.detail != "" {
		s += "  " + p.detail
	}
	if utf8.RuneCountInString(s) > 76 { // must not wrap
		s = string([]rune(s)[:73]) + "..."
	}
	fmt.Fprintf(p.w, "\r%s\x1b[K", s)
}

// set changes what stands behind the label.
func (p *progress) set(detail string) {
	if p != nil {
		p.mu.Lock()
		p.detail = strings.TrimSpace(detail)
		p.mu.Unlock()
	}
}

// stop removes the line. It may be called more than once.
func (p *progress) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.start.IsZero() {
		close(p.done)
		p.start = time.Time{}
		fmt.Fprint(p.w, "\r\x1b[K")
	}
}
