package outshine

import (
	"strings"
	"testing"
)

// raw joins what is typed in a range, row by row.
func raw(s *Sheet, area string) string {
	r, _ := ParseRange(area)
	var rows []string
	for y := r.R1; y <= r.R2; y++ {
		var row []string
		for x := r.C1; x <= r.C2; x++ {
			t := ""
			if c := s.Cell(x, y); c != nil {
				t = c.Raw
			}
			row = append(row, t)
		}
		rows = append(rows, strings.Join(row, ","))
	}
	return strings.Join(rows, "/")
}

func shown(s *Sheet, cell string) string {
	r, _ := ParseRef(cell)
	c := s.Cell(r.Col, r.Row)
	if c == nil {
		return ""
	}
	return Full(c.value, c.Format, s.Order)
}

func area(t *testing.T, text string) Range {
	t.Helper()
	r, ok := ParseRange(text)
	if !ok {
		t.Fatal("not a range: " + text)
	}
	return r
}

func sheet(t *testing.T, cells ...string) *Sheet {
	t.Helper()
	s := New(MonthFirst, noon)
	for i := 0; i < len(cells); i += 2 {
		set(t, s, cells[i], cells[i+1])
	}
	return s
}

func want(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func TestEntries(t *testing.T) {
	for in, out := range map[string]string{
		"12.5": "12.5", "$5.5": "$5.50", "-$5": "-$5", "($5)": "($5)", "12.345%": "12.345%", "1,234.5": "1,234.5",
		"1e3%": "1000%", "  12": "12", "' lead": " lead", "9/11/26": "9/11/2026", "=1/0": "#DIV/0!", "true": "TRUE", "'=1+1": "=1+1",
	} {
		want(t, in, shown(sheet(t, "A1", in), "A1"), out)
	}
	s := New(DayFirst, noon)
	set(t, s, "A1", "9/11/26")
	set(t, s, "A2", "=MONTH(A1)")
	want(t, "day first", shown(s, "A1")+" "+shown(s, "A2"), "9/11/2026 11")
	for _, bad := range []string{"=SUM(A1", "=1+", "=FOO(1)", "=LEFT()"} {
		if err := s.Set(0, 5, bad); err == nil {
			t.Errorf("%s is accepted", bad)
		}
	}
}

func TestCopyMoveClear(t *testing.T) {
	s := sheet(t, "A1", "5", "A2", "3", "B1", "=A1*$A$2")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for to, want := range map[string]string{"C1:D9": "C1:C2", "C1:D8": "C1:D8", "C5": "C5:C6"} {
		if got := PasteArea(area(t, "A1:A2"), area(t, to)); got != area(t, want) {
			t.Errorf("A1:A2 to %s: %s, want %s", to, got, want)
		}
	}
	must(s.Copy(area(t, "B1"), area(t, "B2:B3")))
	want(t, "copy", raw(s, "A1:B3"), "5,=A1*$A$2/3,=A2*$A$2/,=A3*$A$2")
	want(t, "copied value", shown(s, "B2"), "9")
	must(s.Move(area(t, "B1"), 3, 3))
	want(t, "move", raw(s, "B1:D4"), ",,/=A2*$A$2,,/=A3*$A$2,,/,,=A1*$A$2")
	if s.Move(area(t, "A1:A2"), 0, Rows-1) == nil {
		t.Error("a move below the last row is accepted")
	}
	must(s.Clear(area(t, "A1:B9")))
	want(t, "clear", raw(s, "A1:D4"), ",,,/,,,/,,,/,,,=A1*$A$2")
	want(t, "of nothing", shown(s, "D4"), "0")
}

func TestSort(t *testing.T) {
	s := sheet(t, "A1", "b", "B1", "2", "A2", "a", "B2", "10", "A3", "c", "B3", "x", "B4", "1")
	if err := s.Sort(area(t, "A1:B4"), 1, false); err != nil {
		t.Fatal(err)
	}
	want(t, "ascending", raw(s, "A1:B4"), ",1/b,2/a,10/c,x")
	if err := s.Sort(area(t, "A1:B4"), 1, true); err != nil {
		t.Fatal(err)
	}
	want(t, "descending", raw(s, "A1:B4"), "c,x/a,10/b,2/,1")
}

func TestCircular(t *testing.T) {
	s := sheet(t, "A1", "=B1+1", "B1", "=A1", "C1", "=5", "D1", "=A1")
	want(t, "circle", shown(s, "A1")+shown(s, "B1"), "#CIRC!#CIRC!")
	want(t, "outside", shown(s, "C1"), "5")
	if len(s.Circular) < 2 {
		t.Error("the circle is not reported")
	}
	set(t, s, "B1", "1")
	want(t, "broken", shown(s, "A1")+shown(s, "D1"), "22")
	if len(s.Circular) != 0 {
		t.Error("the circle is still reported")
	}
}

func TestShow(t *testing.T) {
	for _, x := range []struct {
		in    string
		width int
		out   string
	}{
		{"1234567.891", 9, "1234567.9"}, {"0.000123456789", 9, "0.0001235"}, {"$1,234.50", 5, "#####"}, {"12.5", 9, "12.5"},
	} {
		s := sheet(t, "A1", x.in)
		c := s.Cell(0, 0)
		got, _ := Show(c.value, c.Format, MonthFirst, x.width)
		want(t, x.in, strings.TrimSpace(got), x.out)
	}
}

func TestHelpPages(t *testing.T) {
	n := 0
	for _, c := range Categories() {
		for _, f := range Functions(c) {
			n++
			h, ok := Help(f)
			if !ok || h.Desc == "" || h.Example == "" {
				t.Errorf("%s has no help", f)
			}
			if r := ExampleResult(h.Example); strings.HasPrefix(r, "#") && f != "ISERROR" {
				t.Errorf("%s gives %s", h.Example, r)
			}
		}
	}
	if n != 137 {
		t.Errorf("%d functions", n)
	}
	want(t, "example", ExampleResult("=EDATE(DATE(2026,1,31),1)"), "46081")
	want(t, "function", FunctionAt("=SUM(A1,LEFT(B1,2))", 12), "LEFT")
}

func TestStore(t *testing.T) {
	st, me := Store{t.TempDir()}, Owner{"testusr", 7}
	a := Sample(MonthFirst, noon)
	a.Modified = true
	a.SetWidth(1, 1, 33)
	if err := st.Save(me, "budget", a); err != nil {
		t.Fatal(err)
	}
	b := New(MonthFirst, noon)
	if note, err := st.Load(me, "BUDGET", b); err != nil || note != "" {
		t.Fatal(note, err)
	}
	if len(a.cells) != len(b.cells) || b.Width(1) != 33 {
		t.Errorf("%d cells, want %d; width %d", len(b.cells), len(a.cells), b.Width(1))
	}
	for k, x := range a.cells {
		y := b.cells[k]
		if y == nil || x.Format == (Format{}) && x.Raw != y.Raw || x.Format != y.Format || plain(x.value) != plain(y.value) {
			t.Fatalf("%s: %+v read back as %+v", k, x, y)
		}
	}
	if other := (Owner{"testusr", 8}); st.Exists(other, "BUDGET") {
		if _, err := st.Load(other, "BUDGET", New(MonthFirst, noon)); err == nil {
			t.Error("the sheet of a former user of the name can be read")
		}
	}
	if err := st.Rename(me, "BUDGET", "PLAN"); err != nil {
		t.Fatal(err)
	}
	if l, err := st.List(me); err != nil || len(l) != 1 || l[0].Name != "PLAN" {
		t.Errorf("%v %v", l, err)
	}
	for _, bad := range []string{"../x", "a.b", "", "ABCDEFGHIJKLMNOPQ"} {
		if st.Save(me, bad, a) == nil {
			t.Errorf("the name %q is accepted", bad)
		}
	}
	if n, err := st.DeleteAll(me); n != 1 || err != nil {
		t.Error(n, err)
	}
}

// TestDamagedFiles reads files that end early or are none at all.
func TestDamagedFiles(t *testing.T) {
	b, err := Sample(MonthFirst, noon).Bytes(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range [][]byte{nil, []byte("PK"), b[:len(b)/2], []byte("not a workbook")} {
		if _, err := New(MonthFirst, noon).Read(x); err == nil {
			t.Errorf("%d bytes are read", len(x))
		}
	}
}
