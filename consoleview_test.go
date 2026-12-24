package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

func TestConsoleViewFrame(t *testing.T) {
	var lines []string
	for i := range 50 {
		lines = append(lines, fmt.Sprintf("line %d %s", i, strings.Repeat("x", i*3)))
	}
	for _, x := range []struct {
		first       int
		top, bottom string
		has         string
	}{{-1, "line 32", "line 49", "PgDn: Scroll"}, {0, "line 0", "line 17", "[Line 1/50]"}, {10, "line 10", "line 27", "[Line 11/50]"}} {
		v := &consoleView{title: "TEST", first: x.first}
		f := strings.Split(v.frame(lines, 80, 24, 61*time.Minute), "\n")
		if len(f) != 24 {
			t.Fatalf("%d rows", len(f))
		}
		for i, l := range f {
			if tn3270.Width(l) != 80 {
				t.Errorf("row %d has %d columns: %s", i, tn3270.Width(l), l)
			}
		}
		if !strings.Contains(f[3], x.top) || !strings.Contains(f[20], x.bottom) || !strings.Contains(f[22], x.has) || !strings.Contains(f[22], "Up: 1h1m") {
			t.Errorf("first %d:\n%s", x.first, strings.Join(f, "\n"))
		}
		if up, down := strings.Contains(f[3], "▲"), strings.Contains(f[20], "▼"); up != (x.first != 0) || down != (x.first >= 0) {
			t.Errorf("first %d: marks %v %v", x.first, up, down)
		}
	}
}
