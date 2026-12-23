// Package text holds document contents and converts between byte offsets and
// LSP positions (zero-based line, UTF-16 code unit column).
package text

import (
	"sort"
	"unicode/utf16"
	"unicode/utf8"
)

// Position is an LSP position.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range is an LSP range.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Contains reports whether p lies within r (end inclusive).
func (r Range) Contains(p Position) bool {
	return !Less(p, r.Start) && !Less(r.End, p)
}

// Less reports whether a is before b.
func Less(a, b Position) bool {
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	return a.Character < b.Character
}

// Document is an immutable snapshot of a text file.
type Document struct {
	URI        string
	Version    int
	Text       string
	lineStarts []int
}

// New builds a document.
func New(uri string, version int, content string) *Document {
	d := &Document{URI: uri, Version: version, Text: content}
	d.lineStarts = computeLineStarts(content)
	return d
}

func computeLineStarts(s string) []int {
	starts := []int{0}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\n':
			starts = append(starts, i+1)
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		}
	}
	return starts
}

// LineCount returns number of lines.
func (d *Document) LineCount() int { return len(d.lineStarts) }

// LineStart returns the byte offset of a line start.
func (d *Document) LineStart(line int) int {
	if line < 0 {
		return 0
	}
	if line >= len(d.lineStarts) {
		return len(d.Text)
	}
	return d.lineStarts[line]
}

// LineEnd returns the byte offset of the end of the line, excluding the line terminator.
func (d *Document) LineEnd(line int) int {
	if line+1 >= len(d.lineStarts) {
		return len(d.Text)
	}
	end := d.lineStarts[line+1]
	if end > 0 && d.Text[end-1] == '\n' {
		end--
	}
	if end > 0 && d.Text[end-1] == '\r' {
		end--
	}
	return end
}

// Line returns the text of the line without terminator.
func (d *Document) Line(line int) string {
	return d.Text[d.LineStart(line):d.LineEnd(line)]
}

// Offset converts an LSP position into a byte offset (clamped).
func (d *Document) Offset(p Position) int {
	if p.Line < 0 {
		return 0
	}
	if p.Line >= len(d.lineStarts) {
		return len(d.Text)
	}
	off := d.lineStarts[p.Line]
	end := d.LineEnd(p.Line)
	units := 0
	for off < end && units < p.Character {
		r, size := utf8.DecodeRuneInString(d.Text[off:])
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
		off += size
	}
	return off
}

// Position converts a byte offset into an LSP position.
func (d *Document) Position(off int) Position {
	if off < 0 {
		off = 0
	}
	if off > len(d.Text) {
		off = len(d.Text)
	}
	line := sort.Search(len(d.lineStarts), func(i int) bool { return d.lineStarts[i] > off }) - 1
	if line < 0 {
		line = 0
	}
	return Position{Line: line, Character: UTF16Len(d.Text[d.lineStarts[line]:off])}
}

// Range converts a byte span into an LSP range.
func (d *Document) Range(start, end int) Range {
	return Range{Start: d.Position(start), End: d.Position(end)}
}

// UTF16Len returns the length of s in UTF-16 code units.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

var _ = utf16.IsSurrogate

// Change is a content change event.
type Change struct {
	Range *Range `json:"range,omitempty"`
	Text  string `json:"text"`
}

// Apply applies content changes, returning a new document.
func (d *Document) Apply(version int, changes []Change) *Document {
	cur := d
	for _, c := range changes {
		if c.Range == nil {
			cur = New(d.URI, version, c.Text)
			continue
		}
		s := cur.Offset(c.Range.Start)
		e := cur.Offset(c.Range.End)
		if e < s {
			s, e = e, s
		}
		cur = New(d.URI, version, cur.Text[:s]+c.Text+cur.Text[e:])
	}
	cur.Version = version
	return cur
}
