package outshine

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// DateOrder is how a user writes dates: month first or day first.
type DateOrder uint8

const (
	MonthFirst DateOrder = iota
	DayFirst
)

const maxSerial = 2958465 // 9999-12-31

var months = [...]string{"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December"}

// serialOf counts the days from 1900-01-01 = 1. Like Excel it believes in
// 1900-02-29, which is day 60.
func serialOf(y, m, d int) float64 {
	days := int(time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Unix()/86400) + 25569
	if days < 61 {
		days--
	}
	return float64(days)
}

// ymd is the date of a serial number.
func ymd(s float64) (y, m, d int) {
	n := int(math.Floor(s))
	switch {
	case n == 60:
		return 1900, 2, 29
	case n == 0:
		return 1900, 1, 0
	case n < 60:
		n++
	}
	t := time.Unix(int64(n-25569)*86400, 0).UTC()
	return t.Year(), int(t.Month()), t.Day()
}

func validSerial(s float64) bool { return s >= 0 && s < maxSerial+1 }

// dateSerial is DATE(): months and days beyond the end roll over.
func dateSerial(y, m, d float64) (float64, bool) {
	y, m, d = math.Trunc(y), math.Trunc(m), math.Trunc(d)
	if y < 0 || y > 9999 || math.Abs(m) > 1e6 || math.Abs(d) > 1e7 {
		return 0, false
	}
	if y < 1900 {
		y += 1900
	}
	months := int(y)*12 + int(m) - 1
	yy, mm := floorDiv(months, 12), months-floorDiv(months, 12)*12+1
	if yy < 1899 || yy > 9999 {
		return 0, false
	}
	s := serialOf(yy, mm, 1) + d - 1
	return s, validSerial(s)
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// daysIn is the length of a month; excel counts 1900 as a leap year.
func daysIn(y, m int, excel bool) int {
	if excel && y == 1900 && m == 2 {
		return 29
	}
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func isLeap(y int) bool { return y%4 == 0 && y%100 != 0 || y%400 == 0 }

// secondsOf is the time of day of a serial number in whole seconds.
func secondsOf(s float64) int {
	return int(math.Round((s-math.Floor(s))*86400)) % 86400
}

// split takes a serial number apart; the time is rounded to seconds, which
// may move it to the next day.
func split(s float64) (day float64, sec int) {
	day = math.Floor(s)
	sec = int(math.Round((s - day) * 86400))
	if sec >= 86400 {
		return day + 1, 0
	}
	return day, sec
}

func monthByName(s string) int {
	s = strings.TrimSuffix(s, ".")
	if len(s) < 3 {
		return 0
	}
	for i, m := range months {
		if strings.EqualFold(m, s) || strings.EqualFold(m[:3], s) || i == 8 && strings.EqualFold(s, "Sept") {
			return i + 1
		}
	}
	return 0
}

func atoi(s string) (int, bool) {
	if s == "" || len(s) > 4 {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}

// yearOf reads a year: 00-29 are 2000s, 30-99 1900s.
func yearOf(s string) (int, bool) {
	n, ok := atoi(s)
	if !ok || len(s) == 3 || len(s) == 1 {
		return 0, false
	}
	if len(s) == 2 {
		if n < 30 {
			return 2000 + n, true
		}
		return 1900 + n, true
	}
	return n, n >= 1900
}

// parseDate reads a date in the forms people write.
func parseDate(s string, o DateOrder) (float64, bool) {
	parts := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("/-. ,", r) })
	if len(parts) != 3 {
		return 0, false
	}
	var y, m, d int
	var ok, ok2, ok3 bool
	switch {
	case len(parts[0]) == 4 && !strings.ContainsAny(s, " ,"):
		y, ok = yearOf(parts[0])
		m, ok2 = atoi(parts[1])
		d, ok3 = atoi(parts[2])
	case monthByName(parts[0]) > 0:
		m, ok = monthByName(parts[0]), true
		d, ok2 = atoi(parts[1])
		y, ok3 = yearOf(parts[2])
	case monthByName(parts[1]) > 0:
		m, ok = monthByName(parts[1]), true
		d, ok2 = atoi(parts[0])
		y, ok3 = yearOf(parts[2])
	case strings.ContainsAny(s, " ,"):
		return 0, false
	default:
		m, ok = atoi(parts[0])
		d, ok2 = atoi(parts[1])
		if o == DayFirst {
			m, d = d, m
		}
		y, ok3 = yearOf(parts[2])
	}
	if !ok || !ok2 || !ok3 || m < 1 || m > 12 || d < 1 || d > daysIn(y, m, true) {
		return 0, false
	}
	if y == 1900 && m == 2 && d == 29 {
		return 60, true
	}
	return serialOf(y, m, d), true
}

// parseTime reads 14:30, 14:30:15 or 2:30 PM as a part of a day.
func parseTime(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	half := -1
	if n := len(s); n > 2 {
		switch strings.ToUpper(s[n-2:]) {
		case "AM":
			half, s = 0, strings.TrimSpace(s[:n-2])
		case "PM":
			half, s = 12, strings.TrimSpace(s[:n-2])
		}
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 || len(parts) < 2 {
		return 0, false
	}
	var v [3]int
	for i, p := range parts {
		n, ok := atoi(p)
		if !ok || len(p) > 2 || i > 0 && (n > 59 || len(p) != 2) {
			return 0, false
		}
		v[i] = n
	}
	if half >= 0 {
		if v[0] < 1 || v[0] > 12 {
			return 0, false
		}
		v[0] = v[0]%12 + half
	}
	if v[0] > 23 {
		return 0, false
	}
	return float64(v[0]*3600+v[1]*60+v[2]) / 86400, true
}

// parseDateTime reads a date, a time or both, and gives the format to show it.
func parseDateTime(s string, o DateOrder) (float64, Format, bool) {
	if f, ok := parseDate(s, o); ok {
		return f, Format{Kind: FmtDate}, true
	}
	if f, ok := parseTime(s); ok {
		return f, Format{Kind: FmtTime}, true
	}
	if i := strings.IndexByte(s, ':'); i > 0 {
		if j := strings.LastIndexByte(s[:i], ' '); j > 0 {
			d, ok := parseDate(strings.TrimSpace(s[:j]), o)
			t, ok2 := parseTime(s[j+1:])
			if ok && ok2 {
				return d + t, Format{Kind: FmtDateTime}, true
			}
		}
	}
	return 0, Format{}, false
}

func dateText(s float64, o DateOrder) string {
	y, m, d := ymd(s)
	if o == DayFirst {
		return fmt.Sprintf("%d/%d/%d", d, m, y)
	}
	return fmt.Sprintf("%d/%d/%d", m, d, y)
}

func isoText(s float64) string {
	y, m, d := ymd(s)
	return fmt.Sprintf("%04d-%02d-%02d", y, m, d)
}

func timeText(sec int) string {
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, sec/60%60, sec%60)
}

func itoa(n int) string { return strconv.Itoa(n) }
