package bbs

import (
	"testing"
	"time"
)

func TestResponseTimes(t *testing.T) {
	var s rtSeries
	one := rtTimes{count: 1, total: time.Millisecond, worst: time.Millisecond}
	const last = 1000
	for m := int64(0); m <= last; m++ {
		s.add(m, one)
	}
	if len(s.minutes) > 61 || len(s.cells) > rtCells {
		t.Errorf("%d minutes and %d cells are kept", len(s.minutes), len(s.cells))
	}
	for span, want := range []struct{ sum, past int }{{1, 16}, {60, 60}, {last + 1, last + 1}} {
		r := s.row(span, last)
		past := 0
		for i, c := range r.past {
			if c.count == 0 {
				t.Errorf("%s: cell %d is empty", rtSpans[span], i)
			}
			past += c.count
		}
		if r.now.count != 1 || r.sum.count != want.sum || past != want.past {
			t.Errorf("%s: now %d, sum %d, past %d; want 1, %d, %d", rtSpans[span], r.now.count, r.sum.count, past, want.sum, want.past)
		}
	}
	// An hour and a half later only the time since the start is left.
	for span, want := range []int{0, 0, last + 1} {
		if r := s.row(span, last+90); r.sum.count != want || r.now.count != 0 {
			t.Errorf("%s: %d", rtSpans[span], r.sum.count)
		}
	}
}
