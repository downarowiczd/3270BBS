package bbs

import (
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// Short names for what every screen uses.
type (
	Panel    = tn3270.Panel
	Response = tn3270.Response
	Color    = tn3270.Color
)

const (
	blue      = tn3270.Blue
	red       = tn3270.Red
	pink      = tn3270.Pink
	green     = tn3270.Green
	turquoise = tn3270.Turquoise
	yellow    = tn3270.Yellow
	white     = tn3270.White

	blink     = tn3270.Blink
	reverse   = tn3270.Reverse
	underline = tn3270.Underline
)

// input adds an underlined entry field.
func input(p *Panel, name string, row, col, length int, value string, color Color) *tn3270.Input {
	in := p.Field(name, row, col, length, value, color)
	in.Attr.HL = underline
	return in
}

// secret adds an entry field that does not show its contents.
func secret(p *Panel, name string, row, col, length int) *tn3270.Input {
	in := input(p, name, row, col, length, "", red)
	in.Hidden = true
	return in
}

// title writes the white heading of a screen.
func title(p *Panel, s string) { p.Center(0, white, s) }

// rule draws a blue line of stars.
func rule(p *Panel, row int) { p.Text(row, 1, blue, strings.Repeat("*", p.Cols-2)) }

// dashes draws a blue line of hyphens.
func dashes(p *Panel, row int, c Color) { p.Text(row, 1, c, strings.Repeat("-", p.Cols-2)) }

// keys writes the function key line at the bottom.
func keys(p *Panel, c Color, s string) { p.Text(-1, 1, c, s) }

// message writes the red line above the function keys.
func message(p *Panel, s string) {
	if s != "" {
		p.Text(-3, 1, red, tn3270.Cut(s, p.Cols-2))
	}
}

// good writes the line that confirms an action.
func good(p *Panel, s string) {
	if s != "" {
		p.Text(-3, 1, green, tn3270.Cut(s, p.Cols-2), reverse)
	}
}

// popup draws a framed window over the panel. Lines that begin with "|"
// and a color letter use that color.
func popup(p *Panel, row, col, w int, frame Color, lines ...string) {
	colors := make([]Color, len(lines))
	text := make([]string, len(lines))
	for i, l := range lines {
		colors[i], text[i] = green, l
		if len(l) > 1 && l[0] == '|' {
			colors[i], text[i] = colorOf(l[1]), l[2:]
		}
	}
	inputs, r, c := p.Inputs, p.CRow, p.CCol
	p.WindowAt(row, col, w, frame, text, func(i int, _ string) Color { return colors[i] })
	_ = inputs
	p.Cursor(r, c)
}

// centered is popup in the middle of the screen.
func centered(p *Panel, w int, frame Color, lines ...string) {
	popup(p, (p.Rows-len(lines)-2)/2, (p.Cols-w)/2, w, frame, lines...)
}

func colorOf(b byte) Color {
	switch b {
	case 'B', 'b':
		return blue
	case 'R', 'r':
		return red
	case 'P', 'p':
		return pink
	case 'T', 't':
		return turquoise
	case 'Y', 'y':
		return yellow
	case 'W', 'w':
		return white
	}
	return green
}

// tell shows a window over a screen until a key is pressed.
func (s *Session) tell(p *Panel, w int, frame Color, lines ...string) Response {
	q := p.Clone()
	centered(q, w, frame, lines...)
	return s.Show(q)
}

// pages splits n rows into pages of size rows and keeps the page number *at
// within them.
func pages(n, size int, at *int) (first, last, count int) {
	size = max(size, 1)
	count = max(1, (n+size-1)/size)
	*at = min(max(*at, 0), count-1)
	return *at * size, min(n, (*at+1)*size), count
}

// field returns a trimmed input value.
func field(r Response, name string) string { return strings.TrimSpace(r.Values[name]) }

// selected returns the row number and the character typed in one of the
// one-character fields prefix0, prefix1 ... A character may stand anywhere.
func selected(r Response, prefix string) (row int, char string) {
	for i := 0; ; i++ {
		v, ok := r.Values[prefix+strconv.Itoa(i)]
		if !ok {
			return -1, ""
		}
		if v = strings.ToUpper(strings.Trim(v, " _.")); v != "" {
			return i, v
		}
	}
}

// dayTime formats a moment as 24Dec2026 12:36.
func dayTime(t time.Time) string { return t.Format("02Jan2006 15:04") }

func yes(b bool) string {
	if b {
		return "Y"
	}
	return "N"
}

func isYes(s string) bool {
	s = strings.ToUpper(strings.TrimSpace(s))
	return s == "Y" || s == "YES"
}

// textScreen shows lines of text that can be scrolled, until F3 or ENTER.
func (s *Session) textScreen(head string, lines []string, color func(i int, l string) Color) Response {
	top := 0
	for {
		p := s.panel()
		title(p, head)
		size := p.Rows - 4
		top = min(max(top, 0), max(0, len(lines)-size))
		for i := 0; i < size && top+i < len(lines); i++ {
			c := green
			if color != nil {
				c = color(top+i, lines[top+i])
			}
			p.Text(2+i, 1, c, tn3270.Cut(lines[top+i], p.Cols-2))
		}
		k := "F3=Return"
		if top > 0 {
			k += "  F7=Up"
		}
		if top+size < len(lines) {
			k += "  F8=Down"
		}
		keys(p, blue, k)
		p.Cursor(p.Rows-1, 1)
		r := s.Show(p)
		switch r.Key {
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			}
		case tn3270.F1, tn3270.PA1:
		default:
			return r
		}
	}
}
