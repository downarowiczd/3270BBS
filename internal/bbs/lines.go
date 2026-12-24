package bbs

import (
	"strings"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// console is a screen in line mode: output scrolls up and the user types on
// the line below it. The command line, BASIC and the assembler use it.
type lineMode struct {
	s     *Session
	color Color
	lines []string
	log   []string // everything since the start, for held output
	keep  bool     // fill log
	typed []string // for F12
	back  int
	keys  string // shown on the last row if not empty
}

const keptLines = 20000

// print adds lines of output.
func (l *lineMode) print(text ...string) {
	for _, t := range text {
		for x := range strings.SplitSeq(t, "\n") {
			r := []rune(x)
			for len(r) > 79 {
				l.add(string(r[:79]))
				r = r[79:]
			}
			l.add(string(r))
		}
	}
}

func (l *lineMode) add(t string) {
	l.lines = append(l.lines, t)
	if len(l.lines) > 500 {
		l.lines = l.lines[100:]
	}
	if l.keep && len(l.log) < keptLines {
		l.log = append(l.log, t)
	}
}

// clear empties the screen.
func (l *lineMode) clear() { l.lines = nil }

// panel draws the last lines. The field follows the output, after prompt.
func (l *lineMode) panel(prompt, value string, hidden bool) *Panel {
	p := l.s.panel()
	rows := p.Rows - 1
	if l.keys != "" {
		keys(p, blue, l.keys)
		rows--
	}
	show := l.lines[max(0, len(l.lines)-rows):]
	for i, t := range show {
		p.Text(i, 1, l.color, tn3270.Cut(t, p.Cols-1))
	}
	row := len(show)
	p.Text(row, 1, l.color, prompt)
	col := 1 + tn3270.Width(prompt)
	if prompt != "" {
		col++
	}
	if hidden {
		secret(p, "line", row, col, p.Cols-col)
	} else {
		p.Field("line", row, col, p.Cols-col, value, green)
	}
	return p.CursorAfter("line")
}

// read waits for a line. It returns the key as well; F12 brings back what was
// typed before.
func (l *lineMode) read(prompt string) (string, tn3270.AID) {
	return l.readWith(prompt, "", false)
}

func (l *lineMode) readWith(prompt, value string, hidden bool) (string, tn3270.AID) {
	for {
		r := l.s.Show(l.panel(prompt, value, hidden))
		text := strings.TrimRight(r.Values["line"], " ")
		switch r.Key {
		case tn3270.F12:
			if len(l.typed) == 0 {
				continue
			}
			l.back = (l.back + 1) % (len(l.typed) + 1)
			value = ""
			if l.back > 0 {
				value = l.typed[len(l.typed)-l.back]
			}
			continue
		case tn3270.PA1, tn3270.PA2, tn3270.KeyClear:
			return "", r.Key
		}
		l.back = 0
		if text != "" && !hidden && (len(l.typed) == 0 || l.typed[len(l.typed)-1] != text) {
			if l.typed = append(l.typed, text); len(l.typed) > 50 {
				l.typed = l.typed[1:]
			}
		}
		if !hidden {
			l.add(prompt + text)
		}
		return text, r.Key
	}
}
