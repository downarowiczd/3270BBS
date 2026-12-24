package outshine

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// FormatKind is how a cell shows a number.
type FormatKind uint8

const (
	FmtGeneral FormatKind = iota
	FmtFixed
	FmtComma
	FmtPct
	FmtCur
	FmtDate
	FmtISO
	FmtTime
	FmtDateTime
)

var formatNames = map[string]FormatKind{"GENERAL": FmtGeneral, "FIXED": FmtFixed, "COMMA": FmtComma,
	"PCT": FmtPct, "CUR": FmtCur, "DATE": FmtDate, "ISO": FmtISO, "TIME": FmtTime, "DATETIME": FmtDateTime}

// Color is a cell's own colour, with 0 for none.
type Color uint8

// ColorNames are the names of the colours, by Color.
var ColorNames = [...]string{"DEFAULT", "BLUE", "RED", "PINK", "GREEN", "TURQUOISE", "YELLOW", "WHITE"}

var colorRGB = [...]int{0, 0x0000FF, 0xFF0000, 0xFF00FF, 0x00FF00, 0x00FFFF, 0xFFFF00, 0xFFFFFF}

// ParseColor reads a colour's name.
func ParseColor(s string) (Color, bool) {
	for i, n := range ColorNames {
		if strings.EqualFold(n, s) {
			return Color(i), true
		}
	}
	return 0, false
}

// Format is how a cell is shown.
type Format struct {
	Kind  FormatKind
	Dec   uint8
	Color Color
}

func (f Format) hasDecimals() bool { return f.Kind >= FmtFixed && f.Kind <= FmtCur }

func (f Format) String() string {
	for n, k := range formatNames {
		if k == f.Kind {
			if f.hasDecimals() {
				return fmt.Sprintf("%s %d", n, f.Dec)
			}
			return n
		}
	}
	return "GENERAL"
}

// ParseFormat reads the words after /FORMAT.
func ParseFormat(words []string) (Format, error) {
	if len(words) == 0 {
		return Format{}, fmt.Errorf("/FORMAT needs a format: GENERAL FIXED n COMMA n PCT n CUR n DATE ISO TIME")
	}
	k, ok := formatNames[strings.ToUpper(words[0])]
	if !ok {
		return Format{}, fmt.Errorf("Unknown format %s", strings.ToUpper(words[0]))
	}
	f := Format{Kind: k}
	if f.hasDecimals() {
		f.Dec = 2
		if len(words) > 1 {
			n, err := strconv.Atoi(words[1])
			if err != nil || n < 0 || n > maxDecimals {
				return Format{}, fmt.Errorf("Decimals must be 0 to %d", maxDecimals)
			}
			f.Dec, words = uint8(n), words[1:]
		}
	}
	if len(words) > 1 {
		return Format{}, fmt.Errorf("Too many words after the format")
	}
	return f, nil
}

// number shows a number in a format, whatever its width. ok is false when
// the format can't show it.
func (f Format) number(n float64, o DateOrder) (string, bool) {
	switch f.Kind {
	case FmtFixed:
		return fixed(n, int(f.Dec)), true
	case FmtComma:
		return group(fixed(n, int(f.Dec))), true
	case FmtPct:
		return fixed(n*100, int(f.Dec)) + "%", true
	case FmtCur:
		s := group(fixed(n, int(f.Dec)))
		if strings.HasPrefix(s, "-") {
			return "-$" + s[1:], true
		}
		return "$" + s, true
	case FmtDate, FmtISO, FmtDateTime, FmtTime:
		if !validSerial(n) {
			return "", false
		}
		switch f.Kind {
		case FmtDate:
			return dateText(n, o), true
		case FmtISO:
			return isoText(n), true
		case FmtTime:
			return timeText(secondsOf(n)), true
		}
		day, sec := split(n)
		return fmt.Sprintf("%s %d:%02d", dateText(day, o), sec/3600, sec/60%60), true
	}
	return generalString(n), true
}

// fixed rounds the way Excel does, half away from zero.
func fixed(n float64, dec int) string {
	s := strconv.FormatFloat(roundTo(n, dec), 'f', dec, 64)
	if strings.Trim(s, "-0.") == "" {
		s = strings.TrimPrefix(s, "-")
	}
	return s
}

func group(s string) string {
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, rest := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		whole, rest = s[:i], s[i:]
	}
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return sign + b.String() + rest
}

// generalFit shows a number in at most w columns, with fewer digits if it
// has to; ok is false when even the shortest form is too long.
func generalFit(n float64, w int) (string, bool) {
	s := generalString(n)
	if len(s) <= w {
		return s, true
	}
	if a := math.Abs(n); a >= 1e-4 && a < 1e15 {
		for d := 14; d >= 0; d-- {
			if s = strconv.FormatFloat(n, 'f', d, 64); len(s) <= w {
				if d > 0 {
					s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
				}
				return s, true
			}
		}
	}
	for d := 14; d >= 0; d-- {
		if s = strconv.FormatFloat(n, 'E', d, 64); len(s) <= w {
			return s, true
		}
	}
	return strings.Repeat("#", w), false
}

// Align is where a cell's text stands.
type Align uint8

const (
	Left Align = iota
	Right
	Center
)

// Show gives a value as a cell of w columns shows it, not yet padded.
func Show(v Value, f Format, o DateOrder, w int) (string, Align) {
	switch v.Kind {
	case Number:
		if f.Kind == FmtGeneral {
			s, _ := generalFit(v.Num, w)
			return s, Right
		}
		s, ok := f.number(v.Num, o)
		if !ok || len(s) > w {
			return strings.Repeat("#", w), Right
		}
		return s, Right
	case Text:
		return v.Str, Left
	case Blank:
		return "", Left
	}
	s := v.Err.String()
	if v.Kind == Logical {
		s, _ = v.text()
	}
	if len(s) > w {
		s = strings.Repeat("#", w)
	}
	return s, Center
}

// Full gives a value in its format without a limit on the width.
func Full(v Value, f Format, o DateOrder) string {
	switch v.Kind {
	case Number:
		if s, ok := f.number(v.Num, o); ok {
			return s
		}
		return "#"
	case Failed:
		return v.Err.String()
	}
	s, _ := v.text()
	return s
}
