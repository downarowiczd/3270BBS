package outshine

import (
	"strconv"
	"strings"
)

// The grid is A1:IV999.
const (
	Cols = 256
	Rows = 999
)

// Ref is a cell of the grid, both parts counted from 0. The dollar signs
// keep a part when a formula is copied.
type Ref struct {
	Col, Row       int
	absCol, absRow bool
}

// ColName is the letters of a column counted from 0.
func ColName(c int) string {
	s := ""
	for c++; c > 0; c = (c - 1) / 26 {
		s = string(rune('A'+(c-1)%26)) + s
	}
	return s
}

// CellName is a cell's name without dollar signs.
func CellName(col, row int) string { return ColName(col) + strconv.Itoa(row+1) }

func (r Ref) String() string {
	var b strings.Builder
	if r.absCol {
		b.WriteByte('$')
	}
	b.WriteString(ColName(r.Col))
	if r.absRow {
		b.WriteByte('$')
	}
	b.WriteString(strconv.Itoa(r.Row + 1))
	return b.String()
}

func (r Ref) inside() bool { return r.Col >= 0 && r.Col < Cols && r.Row >= 0 && r.Row < Rows }

// ParseCol reads the letters of a column.
func ParseCol(s string) (int, bool) {
	if s == "" || len(s) > 3 {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i] &^ 0x20
		if c < 'A' || c > 'Z' {
			return 0, false
		}
		n = n*26 + int(c-'A') + 1
	}
	return n - 1, true
}

// refShape splits a text that looks like a cell name, wherever it is.
func refShape(s string) (r Ref, ok bool) {
	if strings.HasPrefix(s, "$") {
		r.absCol, s = true, s[1:]
	}
	i := 0
	for i < len(s) && (s[i]|0x20) >= 'a' && (s[i]|0x20) <= 'z' {
		i++
	}
	c, ok := ParseCol(s[:i])
	if !ok {
		return r, false
	}
	r.Col, s = c, s[i:]
	if strings.HasPrefix(s, "$") {
		r.absRow, s = true, s[1:]
	}
	if s == "" || len(s) > 7 {
		return r, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return r, false
		}
		n = n*10 + int(s[i]-'0')
	}
	r.Row = n - 1
	return r, true
}

// ParseRef reads the name of a cell of the grid.
func ParseRef(s string) (Ref, bool) {
	r, ok := refShape(s)
	return r, ok && r.inside()
}

// Range is a rectangle of cells, both corners included.
type Range struct{ C1, R1, C2, R2 int }

func (r Range) width() int  { return r.C2 - r.C1 + 1 }
func (r Range) height() int { return r.R2 - r.R1 + 1 }
func (r Range) size() int   { return r.width() * r.height() }

func (r Range) String() string {
	if r.C1 == r.C2 && r.R1 == r.R2 {
		return CellName(r.C1, r.R1)
	}
	return CellName(r.C1, r.R1) + ":" + CellName(r.C2, r.R2)
}

func rangeOf(a, b Ref) Range {
	return Range{min(a.Col, b.Col), min(a.Row, b.Row), max(a.Col, b.Col), max(a.Row, b.Row)}
}

// ParseRange reads a cell or a range such as A1:C9.
func ParseRange(s string) (Range, bool) {
	a, b, two := strings.Cut(s, ":")
	x, ok := ParseRef(a)
	if !ok {
		return Range{}, false
	}
	if !two {
		return rangeOf(x, x), true
	}
	y, ok := ParseRef(b)
	return rangeOf(x, y), ok
}
