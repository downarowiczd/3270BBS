package outshine

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func noon() time.Time { return time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) }

// pairs reads a file with two columns with a tab between them.
func pairs(t *testing.T, file string) [][2]string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]string
	for l := range strings.Lines(string(b)) {
		a, v, _ := strings.Cut(strings.TrimSuffix(l, "\n"), "\t")
		out = append(out, [2]string{a, v})
	}
	return out
}

func set(t *testing.T, s *Sheet, cell, text string) {
	t.Helper()
	r, ok := ParseRef(cell)
	if !ok {
		t.Fatal("not a cell: " + cell)
	}
	if err := s.Set(r.Col, r.Row, text); err != nil {
		t.Fatalf("%s %s: %v", cell, text, err)
	}
}

// plain is a value the way the original writes it to a file.
func plain(v Value) string {
	switch v.Kind {
	case Number:
		return strconv.FormatFloat(v.Num, 'g', -1, 64)
	case Logical:
		if v.Bool {
			return "1"
		}
		return "0"
	case Failed:
		return v.Err.String()
	}
	return v.Str
}

// TestFormulas compares formulas with the values that the original gave them
// on the cells of data.txt.
func TestFormulas(t *testing.T) {
	s := New(MonthFirst, noon)
	for _, d := range pairs(t, "testdata/data.txt") {
		set(t, s, d[0], d[1])
	}
	list := pairs(t, "testdata/formulas.txt")
	const col = 100
	var tested [][2]string
	for _, f := range list {
		c, err := build(f[0], nil, MonthFirst)
		if err != nil {
			t.Errorf("%s: %v", f[0], err)
			continue
		}
		s.cells[key(col+len(tested)/900, len(tested)%900)] = c
		tested = append(tested, f)
	}
	s.keys = nil
	if err := s.Recalc(); err != nil {
		t.Fatal(err)
	}
	for i, f := range tested {
		v := s.cells[key(col+i/900, i%900)].value
		got := plain(v)
		if got == f[1] {
			continue
		}
		if w, err := strconv.ParseFloat(f[1], 64); err == nil && v.Kind == Number && math.Abs(v.Num-w) <= 1e-11*math.Abs(w) {
			continue
		}
		t.Errorf("%s = %s, want %s", f[0], got, f[1])
	}
}
