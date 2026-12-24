package bbs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// mark is a character typed in front of a line of a list.
type mark struct {
	i  int
	ch string
}

// table is a list that is shown a page at a time.
type table struct {
	n      int // number of entries
	first  int // row of the first entry
	keep   int // rows below the list
	height int // rows per entry, 0 means 1
	page   int
	sel    Color // color of the selector fields, 0 for none
	draw   func(p *Panel, page, pages int)
	row    func(p *Panel, row, i int)
	cursor string // field that gets the cursor
	every  time.Duration
	wake   <-chan struct{}
	last   *Panel // as it was shown
}

// table shows t until a key other than F7 and F8 is pressed. It returns the
// marked entries and the entry under the cursor, or -1. A refresh returns
// tn3270.KeyNone.
func (s *Session) table(t *table) (r Response, marks []mark, under int) {
	h := max(t.height, 1)
	for {
		p := s.panel()
		size := max(1, (p.Rows-t.first-t.keep)/h)
		first, last, count := pages(t.n, size, &t.page)
		t.draw(p, t.page+1, count)
		for i := first; i < last; i++ {
			row := t.first + (i-first)*h
			if t.sel != 0 {
				input(p, "s"+strconv.Itoa(i-first), row, 1, 1, "", t.sel)
			}
			t.row(p, row, i)
		}
		switch {
		case p.Input(t.cursor) != nil:
			p.CursorTo(t.cursor)
		case p.Input("s0") != nil:
			p.CursorTo("s0")
		case len(p.Inputs) > 0:
			p.CursorTo(p.Inputs[0].Name)
		default:
			p.Cursor(p.Rows-1, 1)
		}
		t.last = p
		r, tick := s.ShowFor(p, t.every, t.wake)
		if tick {
			return Response{Key: tn3270.KeyNone, Values: r.Values}, nil, -1
		}
		under = -1
		if i := (r.Row - t.first) / h; r.Row >= t.first && first+i < last {
			under = first + i
		}
		switch r.Key {
		case tn3270.F7:
			t.page--
			continue
		case tn3270.F8:
			t.page++
			continue
		}
		for i := first; i < last && t.sel != 0; i++ {
			if v := strings.ToUpper(strings.Trim(r.Values["s"+strconv.Itoa(i-first)], " _.")); v != "" {
				marks = append(marks, mark{i, v})
			}
		}
		return r, marks, under
	}
}

// pick is the entry that is to be opened: the first marked one, or, when
// ENTER was pressed with nothing typed, the one under the cursor.
func pick(marks []mark, under int) int {
	if len(marks) > 0 {
		return marks[0].i
	}
	return under
}

// column is a list column that F11 can sort by.
type column[T any] struct {
	from, to int
	compare  func(a, b T) int
}

// sorting is the order chosen with F11.
type sorting struct {
	col  int // 0 is the original order, otherwise 1 + index of the column
	desc bool
}

// choose reacts to F11 with the cursor in a column. The same column again
// reverses the order.
func choose[T any](o *sorting, cols []column[T], at int) bool {
	for i, c := range cols {
		if at < c.from || at >= c.to {
			continue
		}
		if o.col == i+1 {
			o.desc = !o.desc
		} else {
			*o = sorting{col: i + 1}
		}
		return true
	}
	return false
}

func sortBy[T any](o sorting, cols []column[T], l []T) {
	if o.col == 0 {
		return
	}
	slices.SortStableFunc(l, func(a, b T) int {
		if c := cols[o.col-1].compare(a, b); !o.desc {
			return c
		} else {
			return -c
		}
	})
}

func byText(a, b string) int { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) }

// direction is the word that shows the order in the ruler under a heading.
func (o sorting) direction() string {
	if o.desc {
		return "*Desc"
	}
	return "*Asc"
}
