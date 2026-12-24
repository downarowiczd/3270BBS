// Package tn3270 renders 80-column character panels as 3270 data streams and
// decodes what the terminal sends back. Telnet negotiation and code pages come
// from racingmars/go3270; everything after that is handled here, because the
// BBS needs refreshes that leave the user's typing alone, reads of the whole
// screen buffer, and input that can be waited for together with other events.
package tn3270

import (
	"strconv"
	"strings"

	"github.com/racingmars/go3270"
)

// Color and Highlight are the extended attributes of a cell.
type (
	Color     = go3270.Color
	Highlight = go3270.Highlight
	AID       = go3270.AID
)

const (
	Blue      = go3270.Blue
	Red       = go3270.Red
	Pink      = go3270.Pink
	Green     = go3270.Green
	Turquoise = go3270.Turquoise
	Yellow    = go3270.Yellow
	White     = go3270.White

	Blink     = go3270.Blink
	Reverse   = go3270.ReverseVideo
	Underline = go3270.Underscore
)

const (
	KeyNone  = go3270.AIDNone
	KeyEnter = go3270.AIDEnter
	KeyClear = go3270.AIDClear
	PA1      = go3270.AIDPA1
	PA2      = go3270.AIDPA2
	PA3      = go3270.AIDPA3
	F1       = go3270.AIDPF1
	F2       = go3270.AIDPF2
	F3       = go3270.AIDPF3
	F4       = go3270.AIDPF4
	F5       = go3270.AIDPF5
	F6       = go3270.AIDPF6
	F7       = go3270.AIDPF7
	F8       = go3270.AIDPF8
	F9       = go3270.AIDPF9
	F10      = go3270.AIDPF10
	F11      = go3270.AIDPF11
	F12      = go3270.AIDPF12
	F13      = go3270.AIDPF13
	F14      = go3270.AIDPF14
	F15      = go3270.AIDPF15
	F16      = go3270.AIDPF16
	F17      = go3270.AIDPF17
	F18      = go3270.AIDPF18
	F19      = go3270.AIDPF19
	F20      = go3270.AIDPF20
	F21      = go3270.AIDPF21
	F22      = go3270.AIDPF22
	F23      = go3270.AIDPF23
	F24      = go3270.AIDPF24
)

// Attr is the appearance of a cell.
type Attr struct {
	Color Color
	HL    Highlight
}

// Cell is one character position. A zero rune is an empty position.
type Cell struct {
	R rune
	Attr
}

// Input is an unprotected field. Col is the first data column; the attribute
// byte sits one column to the left, so Col must be at least 1.
type Input struct {
	Name   string
	Row    int
	Col    int
	Len    int
	Value  string
	Attr   Attr
	Hidden bool
	Mark   *Mark
	Attrs  []Attr // of single characters; a zero one is that of the field
}

// Mark highlights the columns From up to but not including To of a field.
type Mark struct {
	From, To int
	HL       Highlight
}

// Panel is a screen image: a grid of protected cells with input fields on top.
type Panel struct {
	Rows, Cols int
	Cells      []Cell
	Inputs     []*Input
	CRow, CCol int
	Alarm      bool
	// Buffer asks for the whole screen buffer after an attention key, so that
	// text typed in the middle of an empty field keeps its column.
	Buffer bool
	// Attention hands PA2 and PA3 to the program, which otherwise redraw the
	// screen.
	Attention bool
	// Busy leaves the keyboard locked: the program works, and another panel
	// follows.
	Busy bool
}

// NewPanel returns an empty panel.
func NewPanel(rows, cols int) *Panel {
	return &Panel{Rows: rows, Cols: cols, Cells: make([]Cell, rows*cols)}
}

// Clone returns an independent copy.
func (p *Panel) Clone() *Panel {
	q := *p
	q.Cells = append([]Cell(nil), p.Cells...)
	q.Inputs = make([]*Input, len(p.Inputs))
	for i, in := range p.Inputs {
		c := *in
		q.Inputs[i] = &c
	}
	return &q
}

// Text writes s at row, col in the given color. Negative rows count from the
// bottom. Text that would leave the row is cut.
func (p *Panel) Text(row, col int, color Color, s string, hl ...Highlight) *Panel {
	if row < 0 {
		row += p.Rows
	}
	if row < 0 || row >= p.Rows {
		return p
	}
	a := Attr{Color: color}
	if len(hl) > 0 {
		a.HL = hl[0]
	}
	for _, r := range s {
		if col >= p.Cols {
			break
		}
		if col >= 0 {
			if r < ' ' {
				r = ' '
			}
			p.Cells[row*p.Cols+col] = Cell{R: r, Attr: a}
		}
		col++
	}
	return p
}

// Center writes s centered on the row.
func (p *Panel) Center(row int, color Color, s string, hl ...Highlight) *Panel {
	return p.Text(row, max(1, (p.Cols-Width(s))/2), color, s, hl...)
}

// Right writes s so that it ends in the next to last column.
func (p *Panel) Right(row int, color Color, s string, hl ...Highlight) *Panel {
	return p.Text(row, p.Cols-1-Width(s), color, s, hl...)
}

// Field adds an input field and returns it for further changes.
func (p *Panel) Field(name string, row, col, length int, value string, color Color) *Input {
	if row < 0 {
		row += p.Rows
	}
	in := &Input{Name: name, Row: row, Col: col, Len: length, Value: value, Attr: Attr{Color: color}}
	p.Inputs = append(p.Inputs, in)
	return in
}

// Cursor sets the cursor position.
func (p *Panel) Cursor(row, col int) *Panel {
	if row < 0 {
		row += p.Rows
	}
	p.CRow, p.CCol = row, col
	return p
}

// CursorTo puts the cursor on the first position of the named field.
func (p *Panel) CursorTo(name string) *Panel {
	if in := p.Input(name); in != nil {
		p.CRow, p.CCol = in.Row, in.Col
	}
	return p
}

// CursorAfter puts the cursor behind the text in the named field.
func (p *Panel) CursorAfter(name string) *Panel {
	if in := p.Input(name); in != nil {
		p.CRow, p.CCol = in.Row, in.Col+min(Width(in.Value), in.Len-1)
	}
	return p
}

// Input returns the named field or nil.
func (p *Panel) Input(name string) *Input {
	for _, in := range p.Inputs {
		if in.Name == name {
			return in
		}
	}
	return nil
}

// Freeze turns every input field into protected text.
func (p *Panel) Freeze() *Panel {
	for _, in := range p.Inputs {
		if !in.Hidden {
			p.Text(in.Row, in.Col, in.Attr.Color, in.Value, in.Attr.HL)
		}
	}
	p.Inputs = nil
	return p
}

// Box draws a framed window with its interior cleared. Row and col are those
// of the upper left corner, h and w include the frame.
func (p *Panel) Box(row, col, h, w int, color Color) *Panel {
	for r := row; r < row+h; r++ {
		s := "│" + strings.Repeat(" ", w-2) + "│"
		switch r {
		case row:
			s = "┌" + strings.Repeat("─", w-2) + "┐"
		case row + h - 1:
			s = "└" + strings.Repeat("─", w-2) + "┘"
		}
		p.Text(r, col, color, s)
	}
	return p
}

// Window freezes the panel and draws a centered window that holds lines. It
// returns the position of the first line.
func (p *Panel) Window(color Color, lines []string, lineColor func(i int, s string) Color) (row, col int) {
	w := 0
	for _, l := range lines {
		w = max(w, Width(l))
	}
	w = min(w+4, p.Cols-2)
	h := min(len(lines)+2, p.Rows)
	return p.WindowAt((p.Rows-h)/2, (p.Cols-w)/2, w, color, lines, lineColor)
}

// WindowAt is Window with the upper left corner and the width given.
func (p *Panel) WindowAt(row, col, w int, color Color, lines []string, lineColor func(i int, s string) Color) (int, int) {
	p.Freeze()
	h := min(len(lines)+2, p.Rows)
	p.Box(row, col, h, w, color)
	for i, l := range lines[:h-2] {
		c := Turquoise
		if lineColor != nil {
			c = lineColor(i, l)
		}
		p.Text(row+1+i, col+2, c, Cut(l, w-4))
	}
	p.Cursor(row+h-2, col+1)
	return row + 1, col + 2
}

// String renders the panel as plain text, for logs, screenshots and tests.
func (p *Panel) String() string {
	q := p.Clone().Freeze()
	var b strings.Builder
	for r := 0; r < q.Rows; r++ {
		b.WriteString(q.RowText(r))
		b.WriteByte('\n')
	}
	return b.String()
}

// RowText returns the protected text of a row without trailing blanks.
func (p *Panel) RowText(row int) string {
	line := make([]rune, p.Cols)
	for c := range line {
		if line[c] = p.Cells[row*p.Cols+c].R; line[c] == 0 {
			line[c] = ' '
		}
	}
	return strings.TrimRight(string(line), " ")
}

// Width is the number of screen positions s needs.
func Width(s string) int { return len([]rune(s)) }

// Cut shortens s to at most n positions.
func Cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:max(n, 0)])
	}
	return s
}

// Fit cuts or pads s to exactly n positions.
func Fit(s string, n int) string {
	w := Width(s)
	if w >= n {
		return Cut(s, n)
	}
	return s + strings.Repeat(" ", n-w)
}

// Ellipsis shortens s to n positions, ending in "..." when text was lost.
func Ellipsis(s string, n int) string {
	if Width(s) <= n {
		return s
	}
	if n < 4 {
		return Cut(s, n)
	}
	return strings.TrimRight(Cut(s, n-3), " ") + "..."
}

// KeyName is the name of an attention key, such as F12 or ENTER.
func KeyName(k AID) string {
	for i, x := range []AID{F1, F2, F3, F4, F5, F6, F7, F8, F9, F10, F11, F12, F13, F14, F15, F16, F17, F18, F19, F20, F21, F22, F23, F24} {
		if x == k {
			return "F" + strconv.Itoa(i+1)
		}
	}
	switch k {
	case KeyEnter:
		return "ENTER"
	case KeyClear:
		return "CLEAR"
	case PA1:
		return "PA1"
	case PA2:
		return "PA2"
	case PA3:
		return "PA3"
	}
	return "NONE"
}
