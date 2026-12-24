package remote

import (
	"strings"
	"unicode/utf8"
)

// Buffer turns what another computer sends to a terminal into lines of text.
// Escape sequences are left out.
type Buffer struct {
	width int
	lines []string // finished ones
	cur   []rune
	col   int
	part  []byte // of a character that has not arrived completely
	state int
}

const keep = 500 // lines

const (
	plain = iota
	escape
	control   // ESC [ ...
	command   // ESC ] ... until BEL or ESC \
	commandSt // ESC within a command
	charset   // ESC ( x
)

func NewBuffer(width int) *Buffer { return &Buffer{width: width} }

func (b *Buffer) Write(p []byte) (int, error) {
	in := append(b.part, p...)
	for len(in) > 0 {
		if !utf8.FullRune(in) {
			break
		}
		r, n := utf8.DecodeRune(in)
		if r == utf8.RuneError && n == 1 {
			r = rune(in[0]) // Latin-1
		}
		in = in[n:]
		b.put(r)
	}
	b.part = append([]byte(nil), in...)
	return len(p), nil
}

func (b *Buffer) newline() {
	b.lines = append(b.lines, strings.TrimRight(string(b.cur), " "))
	if len(b.lines) > keep {
		b.lines = append([]string(nil), b.lines[keep/4:]...)
	}
	b.cur, b.col = nil, 0
}

func (b *Buffer) put(r rune) {
	switch b.state {
	case escape:
		switch r {
		case '[':
			b.state = control
		case ']', 'P', '^', '_':
			b.state = command
		case '(', ')', '*', '+', '#':
			b.state = charset
		default:
			b.state = plain
		}
		return
	case control:
		if r >= '@' && r <= '~' {
			b.state = plain
			if r == 'K' && b.col <= len(b.cur) {
				b.cur = b.cur[:b.col]
			}
		}
		return
	case command:
		if r == 7 {
			b.state = plain
		} else if r == 27 {
			b.state = commandSt
		}
		return
	case commandSt, charset:
		b.state = plain
		return
	}
	switch {
	case r == 27:
		b.state = escape
	case r == '\n':
		b.newline()
	case r == '\r':
		b.col = 0
	case r == '\b':
		b.col = max(b.col-1, 0)
	case r == '\t':
		for b.set(' '); b.col%8 != 0; {
			b.set(' ')
		}
	case r < 32 || r >= 127 && r < 160:
	default:
		b.set(r)
	}
}

func (b *Buffer) set(r rune) {
	if b.col >= b.width {
		b.newline()
	}
	for len(b.cur) <= b.col {
		b.cur = append(b.cur, ' ')
	}
	b.cur[b.col] = r
	b.col++
}

// Line is the unfinished last line, such as a prompt.
func (b *Buffer) Line() string { return string(b.cur) }

// Tail returns the last n lines, with the unfinished one at the end.
func (b *Buffer) Tail(n int) []string {
	l := append(append([]string(nil), b.lines[max(0, len(b.lines)-n):]...), b.Line())
	return l[max(0, len(l)-n):]
}
