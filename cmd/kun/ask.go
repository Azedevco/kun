package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Azedevco/kun/internal/term"
)

var errNoTTY = errors.New("not a terminal")

// canAsk reports whether somebody can answer questions.
func (c *cli) canAsk() bool {
	return !c.opt.JSON && !c.opt.Yes && term.IsTerminal(c.in) && term.IsTerminal(c.out)
}

// readLine reads up to the end of the line and not a byte more.
func readLine(r io.Reader) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSpace(string(b)), nil
			}
			b = append(b, one[0])
		} else if err != nil {
			return "", failf(exitFail, "cancelled")
		}
	}
}

// ask repeats a question until check accepts the answer; def is the answer to Enter.
func ask(in io.Reader, out io.Writer, question, def string, check func(string) error) (string, error) {
	for {
		fmt.Fprint(out, question)
		if def != "" {
			fmt.Fprintf(out, " [%s]", def)
		}
		fmt.Fprint(out, ": ")
		s, err := readLine(in)
		if err != nil {
			fmt.Fprintln(out)
			return "", err
		}
		if s == "" {
			s = def
		}
		if err := check(s); err != nil {
			fmt.Fprintf(out, "  %v\n", err)
			continue
		}
		return s, nil
	}
}

// choose lets the user pick one of the options (0-based).
func (c *cli) choose(question string, options []string) (int, error) {
	if !c.canAsk() {
		return 0, errNoTTY
	}
	return pick(c.in, c.out, question, options, "")
}

func pick(in io.Reader, out io.Writer, question string, options []string, def string) (int, error) {
	w := bufio.NewWriter(out)
	fmt.Fprintln(w, question)
	for i, o := range options {
		fmt.Fprintf(w, "  %d) %s\n", i+1, o)
	}
	w.Flush()
	n := 0
	_, err := ask(in, out, fmt.Sprintf("Number 1-%d", len(options)), def, func(s string) error {
		var err error
		if n, err = strconv.Atoi(s); err != nil || n < 1 || n > len(options) {
			return fmt.Errorf("a number from 1 to %d", len(options))
		}
		return nil
	})
	return n - 1, err
}
