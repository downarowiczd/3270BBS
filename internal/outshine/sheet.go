package outshine

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits of a sheet.
const (
	maxCells     = 50000
	maxEntry     = 1024    // characters of a cell
	maxTextBytes = 4 << 20 // of all cells
	maxArea      = 50000   // cells of a copy, format or colour
	maxWork      = 50000000
	maxEdges     = 2000000
	maxResults   = 16 << 20
	DefaultWidth = 9
	MaxWidth     = 50
)

// Key names a cell; keys sort by rows.
type Key int32

func key(col, row int) Key { return Key(row*Cols + col) }

func (k Key) cell() (col, row int) { return int(k) % Cols, int(k) / Cols }

func (k Key) String() string { return CellName(k.cell()) }

// Cell is one filled cell.
type Cell struct {
	Raw     string // as typed
	formula *node
	konst   Value
	value   Value
	Format  Format
}

// Formula says whether the cell calculates something.
func (c *Cell) Formula() bool { return c.formula != nil }

// Value is what the cell holds now.
func (c *Cell) Value() Value { return c.value }

// Sheet is a spreadsheet.
type Sheet struct {
	Name     string
	Order    DateOrder
	Modified bool
	// Circular are the cells of circular references.
	Circular []Key

	cells  map[Key]*Cell
	keys   []Key // sorted, or nil when not known
	widths [Cols]uint8
	clock  func() time.Time
	work   int
	at     time.Time // of the calculation going on
}

// New makes an empty sheet. clock gives the time in the user's zone.
func New(order DateOrder, clock func() time.Time) *Sheet {
	return &Sheet{Order: order, clock: clock, cells: map[Key]*Cell{}}
}

// SetClock changes where the sheet gets the time from.
func (s *Sheet) SetClock(f func() time.Time) { s.clock = f }

func (s *Sheet) now() float64 {
	t := s.at
	if t.IsZero() {
		t = s.clock()
	}
	return serialOf(t.Year(), int(t.Month()), t.Day()) +
		float64(t.Hour()*3600+t.Minute()*60+t.Second())/86400
}

// Cell is the cell at a place, or nil.
func (s *Sheet) Cell(col, row int) *Cell { return s.cells[key(col, row)] }

// Width is the width of a column.
func (s *Sheet) Width(col int) int {
	if w := s.widths[col]; w > 0 {
		return int(w)
	}
	return DefaultWidth
}

// SetWidth sets the widths of columns.
func (s *Sheet) SetWidth(from, to, w int) {
	for c := from; c <= to; c++ {
		s.widths[c] = uint8(w)
	}
	s.Modified = true
}

func (s *Sheet) sorted() []Key {
	if s.keys == nil {
		s.keys = slices.Sorted(maps.Keys(s.cells))
	}
	return s.keys
}

// Used is the range from A1 to the last filled row and column.
func (s *Sheet) Used() (Range, bool) {
	r := Range{}
	for k := range s.cells {
		c, w := k.cell()
		r.C2, r.R2 = max(r.C2, c), max(r.R2, w)
	}
	return r, len(s.cells) > 0
}

// dateFunctions make a formula that starts with them show a date.
var dateFunctions = map[string]FormatKind{"DATE": FmtDate, "TODAY": FmtDate, "EDATE": FmtDate,
	"EOMONTH": FmtDate, "WORKDAY": FmtDate, "NOW": FmtDateTime}

// constant reads a typed entry that is not a formula.
func constant(text string, o DateOrder) (Value, Format) {
	if rest, ok := strings.CutPrefix(text, "'"); ok {
		return Value{Kind: Text, Str: rest}, Format{}
	}
	t := strings.TrimSpace(text)
	switch {
	case strings.EqualFold(t, "TRUE"):
		return boolValue(true), Format{}
	case strings.EqualFold(t, "FALSE"):
		return boolValue(false), Format{}
	}
	if e, ok := parseErr(t); ok {
		return errValue(e), Format{}
	}
	if n, f, ok := parseNumber(t); ok {
		return numValue(n), f
	}
	if n, f, ok := parseDateTime(t, o); ok {
		return numValue(n), f
	}
	return Value{Kind: Text, Str: text}, Format{}
}

// build makes the cell of an entry, keeping the format of the old one.
func build(text string, old *Cell, o DateOrder) (*Cell, error) {
	if utf8.RuneCountInString(text) > maxEntry {
		return nil, fmt.Errorf("Longer than %d characters", maxEntry)
	}
	c := &Cell{Raw: text}
	if old != nil {
		c.Format = old.Format
	}
	var auto Format
	if strings.HasPrefix(text, "=") {
		n, err := parseFormula(text)
		if err != nil {
			return nil, err
		}
		c.Raw, c.formula = normalize(text), n
		if n.kind == nodeCall {
			auto.Kind = dateFunctions[n.fn.name]
		}
	} else {
		c.konst, auto = constant(text, o)
		c.value = c.konst
	}
	if auto.Kind != FmtGeneral && (c.Format.Kind == FmtGeneral || c.formula == nil) {
		auto.Color = c.Format.Color
		c.Format = auto
	}
	return c, nil
}

// change runs f and calculates the sheet again; when either fails the sheet
// stays as it was.
func (s *Sheet) change(f func() error) error {
	cells, widths, modified := maps.Clone(s.cells), s.widths, s.Modified
	err := f()
	s.keys = nil
	if err == nil {
		err = s.check()
	}
	if err == nil {
		err = s.Recalc()
	}
	if err != nil {
		s.cells, s.widths, s.Modified, s.keys = cells, widths, modified, nil
		s.Recalc()
		return err
	}
	s.Modified = true
	return nil
}

func (s *Sheet) check() error {
	if len(s.cells) > maxCells {
		return fmt.Errorf("Sheet full (%d cells)", maxCells)
	}
	n := 0
	for _, c := range s.cells {
		n += len(c.Raw)
	}
	if n > maxTextBytes {
		return errors.New("Sheet text limit reached")
	}
	return nil
}

// Set puts an entry into a cell. An empty entry empties the cell but leaves
// its format.
func (s *Sheet) Set(col, row int, text string) error {
	k := key(col, row)
	return s.change(func() error {
		old := s.cells[k]
		if text = strings.TrimSpace(text); text == "" {
			if old == nil {
				return nil
			}
			if old.Format == (Format{}) {
				delete(s.cells, k)
				return nil
			}
			s.cells[k] = &Cell{Format: old.Format}
			return nil
		}
		c, err := build(text, old, s.Order)
		if err != nil {
			return err
		}
		s.cells[k] = c
		if c.formula == nil && c.value.Kind == Number && c.Format.Kind >= FmtDate {
			if t, ok := c.Format.number(c.value.Num, s.Order); ok && len(t) > s.Width(col) {
				s.widths[col] = uint8(len(t))
			}
		}
		return nil
	})
}

// in lists the filled cells of a range.
func (s *Sheet) in(r Range) []Key {
	var out []Key
	for _, k := range s.sorted() {
		if c, w := k.cell(); c >= r.C1 && c <= r.C2 && w >= r.R1 && w <= r.R2 {
			out = append(out, k)
		}
	}
	return out
}

// Clear empties cells with their formats and colours.
func (s *Sheet) Clear(r Range) error {
	return s.change(func() error {
		for _, k := range s.in(r) {
			delete(s.cells, k)
		}
		return nil
	})
}

// moved is a cell as a copy dc columns and dr rows away.
func moved(c *Cell, dc, dr int) *Cell {
	n := *c
	if c.formula != nil {
		n.Raw = shiftFormula(c.Raw, dc, dr)
		if f, err := parseFormula(n.Raw); err == nil {
			n.formula = f
		} else {
			n.formula = &node{val: errValue(ErrRef)}
		}
	}
	return &n
}

// Copy copies from to a place or, when to is larger, over and over into it.
func (s *Sheet) Copy(from, to Range) error {
	to = PasteArea(from, to)
	if to.size() > maxArea {
		return errors.New("Paste area too large")
	}
	if to.C2 >= Cols || to.R2 >= Rows {
		return errors.New("Paste area leaves A1:IV999")
	}
	return s.change(func() error {
		src := map[Key]*Cell{}
		for _, k := range s.in(from) {
			src[k] = s.cells[k]
		}
		for w := to.R1; w <= to.R2; w++ {
			for c := to.C1; c <= to.C2; c++ {
				fc, fw := from.C1+(c-to.C1)%from.width(), from.R1+(w-to.R1)%from.height()
				if x := src[key(fc, fw)]; x != nil {
					s.cells[key(c, w)] = moved(x, c-fc, w-fw)
				} else {
					delete(s.cells, key(c, w))
				}
			}
		}
		return nil
	})
}

// PasteArea is the place asked for when what is copied fits into it a whole
// number of times, and the size of the copied cells otherwise.
func PasteArea(from, to Range) Range {
	if w, h := from.width(), from.height(); to.width()%w != 0 || to.height()%h != 0 {
		to.C2, to.R2 = to.C1+w-1, to.R1+h-1
	}
	return to
}

// Move moves cells as they are.
func (s *Sheet) Move(from Range, col, row int) error {
	dc, dr := col-from.C1, row-from.R1
	if from.C2+dc >= Cols || from.R2+dr >= Rows {
		return errors.New("Move target leaves A1:IV999")
	}
	return s.change(func() error {
		src := map[Key]*Cell{}
		for _, k := range s.in(from) {
			src[k] = s.cells[k]
			delete(s.cells, k)
		}
		s.keys = nil
		for _, k := range s.in(Range{from.C1 + dc, from.R1 + dr, from.C2 + dc, from.R2 + dr}) {
			delete(s.cells, k)
		}
		for k, x := range src {
			c, w := k.cell()
			s.cells[key(c+dc, w+dr)] = x
		}
		return nil
	})
}

// restyle changes the formats of a range.
func (s *Sheet) restyle(r Range, what string, f func(*Format)) error {
	if r.size() > maxArea {
		return errors.New(what + " range too large")
	}
	return s.change(func() error {
		for w := r.R1; w <= r.R2; w++ {
			for c := r.C1; c <= r.C2; c++ {
				n := Cell{}
				if x := s.cells[key(c, w)]; x != nil {
					n = *x
				}
				if f(&n.Format); n.Raw == "" && n.Format == (Format{}) {
					delete(s.cells, key(c, w))
				} else {
					s.cells[key(c, w)] = &n
				}
			}
		}
		return nil
	})
}

// SetFormat formats a range and keeps its colours.
func (s *Sheet) SetFormat(r Range, f Format) error {
	return s.restyle(r, "FORMAT", func(x *Format) { x.Kind, x.Dec = f.Kind, f.Dec })
}

// SetColor colours a range.
func (s *Sheet) SetColor(r Range, c Color) error {
	return s.restyle(r, "/COLOR", func(x *Format) { x.Color = c })
}

// Sort sorts the rows of a range by one of its columns; empty cells go last.
func (s *Sheet) Sort(r Range, col int, down bool) error {
	if col < r.C1 || col > r.C2 {
		return errors.New("SORT column must be inside the range")
	}
	return s.change(func() error {
		rows := make([]int, r.height())
		for i := range rows {
			rows[i] = r.R1 + i
		}
		at := func(row int) Value {
			if c := s.cells[key(col, row)]; c != nil {
				return c.value
			}
			return Value{}
		}
		slices.SortStableFunc(rows, func(a, b int) int {
			x, y := at(a), at(b)
			switch {
			case x.Kind == Blank || y.Kind == Blank:
				return boolInt(x.Kind == Blank) - boolInt(y.Kind == Blank)
			case down:
				return compare(y, x)
			}
			return compare(x, y)
		})
		cells := map[Key]*Cell{}
		for _, k := range s.in(r) {
			cells[k] = s.cells[k]
			delete(s.cells, k)
		}
		for i, from := range rows {
			for c := r.C1; c <= r.C2; c++ {
				if x := cells[key(c, from)]; x != nil {
					s.cells[key(c, r.R1+i)] = moved(x, 0, r.R1+i-from)
				}
			}
		}
		return nil
	})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Recalc calculates all formulas, each after those it needs.
func (s *Sheet) Recalc() error {
	s.work, s.at, s.Circular = 0, s.clock(), nil
	defer func() { s.at = time.Time{} }()
	var formulas []Key
	for _, k := range s.sorted() {
		if s.cells[k].formula != nil {
			formulas = append(formulas, k)
		}
	}
	needs := make(map[Key][]Key, len(formulas))
	edges := 0
	for _, k := range formulas {
		var list []Key
		s.cells[k].formula.refs(func(r Range) {
			if r.size() > len(formulas) {
				lo, _ := slices.BinarySearch(formulas, key(0, r.R1))
				for _, f := range formulas[lo:] {
					c, w := f.cell()
					if w > r.R2 {
						break
					}
					if c >= r.C1 && c <= r.C2 {
						list = append(list, f)
					}
				}
				return
			}
			for w := r.R1; w <= r.R2; w++ {
				for c := r.C1; c <= r.C2; c++ {
					if x := s.cells[key(c, w)]; x != nil && x.formula != nil {
						list = append(list, key(c, w))
					}
				}
			}
		})
		if edges += len(list); edges > maxEdges {
			return errors.New("Too many formula dependencies")
		}
		needs[k] = list
	}
	e := &eval{s}
	size := 0
	for _, g := range groups(formulas, needs) {
		if len(g) > 1 || slices.Contains(needs[g[0]], g[0]) {
			for _, k := range g {
				s.cells[k].put(errValue(ErrCirc), s, k)
			}
			s.Circular = append(s.Circular, g...)
			continue
		}
		v := e.result(s.cells[g[0]].formula)
		s.cells[g[0]].put(v, s, g[0])
		if size += len(v.Str); size > maxResults {
			return errors.New("Formula results hold too much text (over 16 MB)")
		}
		if s.work > maxWork {
			return errors.New("Sheet too complex to recalculate")
		}
	}
	slices.Sort(s.Circular)
	return nil
}

// put stores a result in a copy of the cell, because a snapshot may still
// hold the old one.
func (c *Cell) put(v Value, s *Sheet, k Key) {
	n := *c
	n.value = v
	s.cells[k] = &n
}

// groups gives the cells so that each comes after those it needs. Cells that
// need each other are one group (Tarjan's algorithm, without recursion).
func groups(cells []Key, needs map[Key][]Key) [][]Key {
	type state struct {
		index, low int
		on         bool
	}
	seen := make(map[Key]*state, len(cells))
	var out [][]Key
	var stack []Key
	type frame struct {
		k Key
		i int
	}
	enter := func(k Key) {
		seen[k] = &state{len(seen), len(seen), true}
		stack = append(stack, k)
	}
	for _, root := range cells {
		if seen[root] != nil {
			continue
		}
		enter(root)
		calls := []frame{{root, 0}}
		for len(calls) > 0 {
			f := &calls[len(calls)-1]
			me := seen[f.k]
			if f.i < len(needs[f.k]) {
				n := needs[f.k][f.i]
				f.i++
				if x := seen[n]; x == nil {
					enter(n)
					calls = append(calls, frame{n, 0})
				} else if x.on {
					me.low = min(me.low, x.index)
				}
				continue
			}
			calls = calls[:len(calls)-1]
			if len(calls) > 0 {
				up := seen[calls[len(calls)-1].k]
				up.low = min(up.low, me.low)
			}
			if me.low != me.index {
				continue
			}
			i := len(stack) - 1
			for stack[i] != f.k {
				i--
			}
			g := slices.Clone(stack[i:])
			stack = stack[:i]
			for _, k := range g {
				seen[k].on = false
			}
			out = append(out, g)
		}
	}
	return out
}

// rawOf is what a user would type for a value in a format; files don't keep
// what was typed.
func rawOf(v Value, f Format, o DateOrder) string {
	switch v.Kind {
	case Number:
		n := v.Num
		plain := func() string {
			s := tidyExp(fmt.Sprintf("%.17G", n))
			if t := generalString(n); parsesTo(t, n) {
				s = t
			} else if t := tidyExp(fmt.Sprintf("%.16G", n)); parsesTo(t, n) {
				s = t
			}
			return s
		}
		switch f.Kind {
		case FmtDate, FmtISO, FmtDateTime, FmtTime:
			if !validSerial(n) {
				break
			}
			day, sec := split(n)
			if math.Abs(day+float64(sec)/86400-n) > 1e-9 {
				break
			}
			if f.Kind == FmtTime && day == 0 {
				return timeText(sec)
			}
			if day < 1 || f.Kind == FmtTime || sec != 0 && f.Kind != FmtDateTime {
				break
			}
			d := dateText(day, o)
			if f.Kind == FmtISO {
				d = isoText(day)
			}
			if f.Kind != FmtDateTime {
				return d
			}
			return d + " " + strings.TrimPrefix(timeText(sec), "0")
		}
		return plain()
	case Text:
		if c, _ := constant(v.Str, o); strings.HasPrefix(v.Str, "=") || strings.HasPrefix(v.Str, "'") || c.Kind != Text {
			return "'" + v.Str
		}
		return v.Str
	}
	s := v.text0()
	if v.Kind == Failed {
		s = v.Err.String()
	}
	return s
}

func parsesTo(s string, want float64) bool {
	f, _, ok := parseNumber(s)
	return ok && f == want
}
