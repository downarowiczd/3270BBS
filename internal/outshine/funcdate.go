package outshine

import (
	"math"
	"slices"
	"strings"
	"time"
)

// date is a date argument: a serial number, or a text with a date.
func (e *eval) date(o operand) (float64, Err) {
	f, err := e.num(o)
	if err != noErr {
		return 0, err
	}
	if !validSerial(f) {
		return 0, ErrNum
	}
	return f, noErr
}

// ofDate makes a function of one date.
func ofDate(f func(s float64) float64) body {
	return func(e *eval, a []operand) operand {
		s, err := e.date(a[0])
		if err != noErr {
			return bad(err)
		}
		return num(f(s))
	}
}

func (e *eval) twoDates(a, b operand) (x, y float64, err Err) {
	if x, err = e.date(a); err != noErr {
		return
	}
	y, err = e.date(b)
	return math.Floor(x), math.Floor(y), err
}

// realDate is the date of a serial number in the real calendar, where 1900
// has no 29 February.
func realDate(s float64) (y, m, d int) {
	y, m, d = ymd(s)
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return t.Year(), int(t.Month()), t.Day()
}

func endOfFebruary(y, m, d int) bool { return m == 2 && d == daysIn(y, m, false) }

// days360 counts on a year of twelve months with 30 days.
func days360(a, b float64, european bool) float64 {
	y1, m1, d1 := realDate(a)
	y2, m2, d2 := realDate(b)
	if european {
		d1, d2 = min(d1, 30), min(d2, 30)
	} else {
		if endOfFebruary(y1, m1, d1) {
			d1 = 30
		}
		d1 = min(d1, 30)
		if d2 == 31 && d1 == 30 {
			d2 = 30
		}
	}
	return float64((y2-y1)*360 + (m2-m1)*30 + d2 - d1)
}

func yearFrac(a, b float64, basis int) float64 {
	if a > b {
		a, b = b, a
	}
	y1, m1, d1 := realDate(a)
	y2, m2, d2 := realDate(b)
	switch basis {
	case 0:
		if d2 == 31 && d1 >= 30 {
			d2 = 30
		}
		if endOfFebruary(y1, m1, d1) {
			if endOfFebruary(y2, m2, d2) {
				d2 = 30
			}
			d1 = 30
		}
		d1 = min(d1, 30)
		return float64((y2-y1)*360+(m2-m1)*30+d2-d1) / 360
	case 1:
		length := 365.0
		switch {
		case y1 == y2:
			if isLeap(y1) {
				length = 366
			}
		case y2 == y1+1 && (m2 < m1 || m2 == m1 && d2 <= d1):
			if isLeap(y1) && a <= serialOf(y1, 2, 29) || isLeap(y2) && b >= serialOf(y2, 2, 29) {
				length = 366
			}
		default:
			days := time.Date(y2+1, 1, 1, 0, 0, 0, 0, time.UTC).Unix() - time.Date(y1, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
			length = float64(days/86400) / float64(y2-y1+1)
		}
		return (b - a) / length
	case 2:
		return (b - a) / 360
	case 3:
		return (b - a) / 365
	}
	return days360(a, b, true) / 360
}

func dateDif(a, b float64, unit string) (float64, bool) {
	y1, m1, d1 := ymd(a)
	y2, m2, d2 := ymd(b)
	whole := (y2-y1)*12 + m2 - m1
	if d2 < d1 {
		whole--
	}
	switch strings.ToUpper(unit) {
	case "Y":
		return float64(whole / 12), true
	case "M":
		return float64(whole), true
	case "D":
		return b - a, true
	case "YM":
		return float64(whole % 12), true
	case "MD":
		if d2 >= d1 {
			return float64(d2 - d1), true
		}
		m, y := m2-1, y2
		if m == 0 {
			m, y = 12, y-1
		}
		return b - (serialOf(y, m, 1) + float64(d1-1)), true
	case "YD":
		_, m1, d1 = realDate(a)
		y := y2
		if m2 < m1 || m2 == m1 && d2 < d1 {
			y--
		}
		return b - serialOf(y, m1, d1), true
	}
	return 0, false
}

// weekday is 0 for Sunday, as Excel has it also before March 1900.
func weekday(s float64) int { return (int(math.Floor(s)) + 6) % 7 }

func workday(s float64) bool { w := weekday(s); return w != 0 && w != 6 }

// holidays are the days off of an argument, sorted, without weekends.
func (e *eval) holidays(a []operand, i int) ([]float64, Err) {
	if !given(a, i) {
		return nil, noErr
	}
	var out []float64
	fail := noErr
	add := func(v Value) bool {
		if v.Kind == Blank {
			return true
		}
		f, err := v.num(e.order())
		if err == noErr && !validSerial(f) {
			err = ErrNum
		}
		if err != noErr {
			fail = err
			return false
		}
		if f = math.Floor(f); workday(f) {
			out = append(out, f)
		}
		return true
	}
	if a[i].isRange {
		e.each(a[i].rng, func(_, _ int, v Value) bool { return v.Kind == Text || add(v) })
	} else {
		add(a[i].v)
	}
	slices.Sort(out)
	return slices.Compact(out), fail
}

// weekdaysBetween counts Monday to Friday from a to b, both included.
func weekdaysBetween(a, b float64) float64 {
	days := b - a + 1
	n := math.Floor(days/7) * 5
	for d := a + math.Floor(days/7)*7; d <= b; d++ {
		if workday(d) {
			n++
		}
	}
	return n
}

func networkDays(e *eval, a []operand) operand {
	x, y, err := e.twoDates(a[0], a[1])
	if err != noErr {
		return bad(err)
	}
	off, err := e.holidays(a, 2)
	if err != noErr {
		return bad(err)
	}
	sign := 1.0
	if x > y {
		x, y, sign = y, x, -1
	}
	n := weekdaysBetween(x, y)
	for _, h := range off {
		if h >= x && h <= y {
			n--
		}
	}
	return num(sign * n)
}

func addWorkdays(e *eval, a []operand) operand {
	s, err := e.date(a[0])
	if err != noErr {
		return bad(err)
	}
	f, err := e.num(a[1])
	if err != noErr {
		return bad(err)
	}
	off, err := e.holidays(a, 2)
	if err != noErr {
		return bad(err)
	}
	n := math.Trunc(f)
	if math.Abs(n) > maxSerial {
		return bad(ErrNum)
	}
	s = math.Floor(s)
	step := 1.0
	if n < 0 {
		step, n = -1, -n
	}
	for n > 0 {
		if s += step; !validSerial(s) {
			return bad(ErrNum)
		}
		if _, free := slices.BinarySearch(off, s); workday(s) && !free {
			n--
		}
	}
	return num(s)
}

func weekNum(e *eval, a []operand) operand {
	s, err := e.date(a[0])
	kind := 1
	if err == noErr && given(a, 1) {
		kind, err = e.intArg(a[1])
	}
	if err != noErr {
		return bad(err)
	}
	s = math.Floor(s)
	first := 0
	switch {
	case kind == 21 && s == 1:
		return num(1)
	case kind == 21:
		thursday := s + float64(3-(weekday(s)+6)%7)
		y, _, _ := ymd(thursday)
		return num(math.Floor((thursday-serialOf(y, 1, 1))/7) + 1)
	case kind == 1 || kind == 17:
	case kind == 2:
		first = 1
	case kind >= 11 && kind <= 16:
		first = kind - 10
	default:
		return bad(ErrNum)
	}
	y, _, _ := ymd(s)
	jan := serialOf(y, 1, 1)
	lead := (weekday(jan) - first + 7) % 7
	return num(math.Floor((s-jan+float64(lead))/7) + 1)
}

func init() {
	months := func(end bool) body {
		return func(e *eval, a []operand) operand {
			s, err := e.date(a[0])
			if err != noErr {
				return bad(err)
			}
			n, err := e.intArg(a[1])
			if err != noErr {
				return bad(err)
			}
			y, m, d := ymd(s)
			at := y*12 + m - 1 + n
			y = floorDiv(at, 12)
			m = at - y*12 + 1
			if y < 1900 || y > 9999 {
				return bad(ErrNum)
			}
			last := daysIn(y, m, true)
			if end {
				d = last
			}
			return num(serialOf(y, m, 1) + float64(max(1, min(d, last))) - 1)
		}
	}
	part := func(div, mod int) body {
		return ofDate(func(s float64) float64 { return float64(secondsOf(s) / div % mod) })
	}
	register(map[string]body{
		"DATE": numeric(func(x []float64) operand {
			s, ok := dateSerial(x[0], x[1], x[2])
			if !ok {
				return bad(ErrNum)
			}
			return num(s)
		}),
		"TIME": numeric(func(x []float64) operand {
			h, m, s := math.Trunc(x[0]), math.Trunc(x[1]), math.Trunc(x[2])
			t := h*3600 + m*60 + s
			if t < 0 || h > 32767 || m > 32767 || s > 32767 {
				return bad(ErrNum)
			}
			return num(math.Mod(t, 86400) / 86400)
		}),
		"DATEVALUE": func(e *eval, a []operand) operand {
			v := e.scalar(a[0])
			if v.Kind == Failed {
				return val(v)
			}
			if v.Kind == Text {
				if f, f2, ok := parseDateTime(strings.TrimSpace(v.Str), e.order()); ok && f2.Kind != FmtTime {
					return num(math.Floor(f))
				}
			}
			return bad(ErrValue)
		},
		"YEAR":   ofDate(func(s float64) float64 { y, _, _ := ymd(s); return float64(y) }),
		"MONTH":  ofDate(func(s float64) float64 { _, m, _ := ymd(s); return float64(m) }),
		"DAY":    ofDate(func(s float64) float64 { _, _, d := ymd(s); return float64(d) }),
		"HOUR":   part(3600, 24),
		"MINUTE": part(60, 60),
		"SECOND": part(1, 60),
		"DAYS": func(e *eval, a []operand) operand {
			x, y, err := e.twoDates(a[0], a[1])
			if err != noErr {
				return bad(err)
			}
			return num(x - y)
		},
		"DAYS360": func(e *eval, a []operand) operand {
			x, y, err := e.twoDates(a[0], a[1])
			european := false
			if err == noErr && given(a, 2) {
				european, err = e.logical(a[2])
			}
			if err != noErr {
				return bad(err)
			}
			return num(days360(x, y, european))
		},
		"YEARFRAC": func(e *eval, a []operand) operand {
			x, y, err := e.twoDates(a[0], a[1])
			basis := 0
			if err == noErr && given(a, 2) {
				basis, err = e.intArg(a[2])
			}
			switch {
			case err != noErr:
				return bad(err)
			case basis < 0 || basis > 4:
				return bad(ErrNum)
			}
			return num(yearFrac(x, y, basis))
		},
		"DATEDIF": func(e *eval, a []operand) operand {
			x, y, err := e.twoDates(a[0], a[1])
			if err != noErr {
				return bad(err)
			}
			unit, err := e.text(a[2])
			if err != noErr {
				return bad(err)
			}
			n, ok := dateDif(x, y, unit)
			if x > y || !ok {
				return bad(ErrNum)
			}
			return num(n)
		},
		"EDATE":       months(false),
		"EOMONTH":     months(true),
		"NETWORKDAYS": networkDays,
		"WORKDAY":     addWorkdays,
		"WEEKNUM":     weekNum,
		"WEEKDAY": func(e *eval, a []operand) operand {
			s, err := e.date(a[0])
			kind := 1
			if err == noErr && given(a, 1) {
				kind, err = e.intArg(a[1])
			}
			if err != noErr {
				return bad(err)
			}
			w := weekday(s)
			switch {
			case kind == 1:
				return intOp(w + 1)
			case kind == 2:
				return intOp((w+6)%7 + 1)
			case kind == 3:
				return intOp((w + 6) % 7)
			}
			return bad(ErrNum)
		},
		"NOW":   func(e *eval, _ []operand) operand { return num(e.sh.now()) },
		"TODAY": func(e *eval, _ []operand) operand { return num(math.Floor(e.sh.now())) },
	})
}
