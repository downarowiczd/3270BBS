// Package outshine is the BBS's spreadsheet without its screens: cells and
// formulas in Excel notation, their calculation, and .xlsx files as the store.
package outshine

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Kind says what a value is. The order is the one Excel sorts by.
type Kind uint8

const (
	Blank Kind = iota
	Number
	Text
	Logical
	Failed // an error value such as #DIV/0!
)

// Err is an error value.
type Err uint8

const (
	noErr Err = iota
	ErrNull
	ErrDiv
	ErrValue
	ErrRef
	ErrName
	ErrNum
	ErrNA
	ErrCirc
)

var errNames = [...]string{"", "#NULL!", "#DIV/0!", "#VALUE!", "#REF!", "#NAME?", "#NUM!", "#N/A", "#CIRC!"}

func (e Err) String() string {
	if int(e) < len(errNames) {
		return errNames[e]
	}
	return "#VALUE!"
}

func parseErr(s string) (Err, bool) {
	for i, n := range errNames {
		if i > 0 && strings.EqualFold(n, s) {
			return Err(i), true
		}
	}
	return noErr, false
}

// maxText is the longest text a value may have.
const maxText = 32767

// Value is what a cell holds or a formula gives.
type Value struct {
	Kind Kind
	Num  float64
	Str  string
	Bool bool
	Err  Err
}

func numValue(f float64) Value {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return errValue(ErrNum)
	}
	if f == 0 {
		f = 0 // no negative zero
	}
	return Value{Kind: Number, Num: f}
}

func textValue(s string) Value {
	if utf8.RuneCountInString(s) > maxText {
		return errValue(ErrValue)
	}
	return Value{Kind: Text, Str: s}
}

func boolValue(b bool) Value { return Value{Kind: Logical, Bool: b} }
func errValue(e Err) Value   { return Value{Kind: Failed, Err: e} }

// num turns a value into a number the way arithmetic does.
func (v Value) num(o DateOrder) (float64, Err) {
	switch v.Kind {
	case Number:
		return v.Num, noErr
	case Text:
		if f, ok := textToNumber(v.Str, o); ok {
			return f, noErr
		}
		return 0, ErrValue
	case Logical:
		if v.Bool {
			return 1, noErr
		}
		return 0, noErr
	case Failed:
		return 0, v.Err
	}
	return 0, noErr
}

func (v Value) text() (string, Err) {
	switch v.Kind {
	case Number:
		return generalString(v.Num), noErr
	case Text:
		return v.Str, noErr
	case Logical:
		if v.Bool {
			return "TRUE", noErr
		}
		return "FALSE", noErr
	case Failed:
		return "", v.Err
	}
	return "", noErr
}

func (v Value) logical() (bool, Err) {
	switch v.Kind {
	case Number:
		return v.Num != 0, noErr
	case Text:
		switch {
		case strings.EqualFold(v.Str, "TRUE"):
			return true, noErr
		case strings.EqualFold(v.Str, "FALSE"):
			return false, noErr
		}
		return false, ErrValue
	case Logical:
		return v.Bool, noErr
	case Failed:
		return false, v.Err
	}
	return false, noErr
}

// round15 rounds to the 15 digits that Excel keeps.
func round15(f float64) float64 {
	if f == 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return f
	}
	r, err := strconv.ParseFloat(strconv.FormatFloat(f, 'e', 14, 64), 64)
	if err != nil {
		return f
	}
	return r
}

// generalString is a number as text without a format: up to 15 digits, with
// an exponent only for very small and very large numbers.
func generalString(f float64) string {
	f = round15(f)
	if a := math.Abs(f); a == 0 || a >= 1e-9 && a < 1e15 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'E', -1, 64)
}

// tidyExp takes the zeros off the end of the digits before an exponent.
func tidyExp(s string) string {
	i := strings.IndexByte(s, 'E')
	if i < 0 {
		return s
	}
	m := s[:i]
	if strings.Contains(m, ".") {
		m = strings.TrimRight(strings.TrimRight(m, "0"), ".")
	}
	return m + s[i:]
}

func textToNumber(s string, o DateOrder) (float64, bool) {
	s = strings.TrimSpace(s)
	if f, _, ok := parseNumber(s); ok {
		return f, true
	}
	if f, _, ok := parseDateTime(s, o); ok {
		return f, true
	}
	return 0, false
}

// maxDecimals is the most decimals a format shows.
const maxDecimals = 10

// parseNumber reads a typed number: 12.5, 50%, 1,200 or $1,200.50. It also
// gives the format that shows it the way it was typed.
func parseNumber(s string) (float64, Format, bool) {
	var f Format
	bad := func() (float64, Format, bool) { return 0, Format{}, false }
	neg, money, pct := false, false, false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg, s = s[0] == '-', s[1:]
	}
	if strings.HasPrefix(s, "$") {
		money, s = true, s[1:]
	}
	if strings.HasSuffix(s, "%") {
		pct, s = true, strings.TrimSpace(s[:len(s)-1])
	}
	if s == "" || money && pct {
		return bad()
	}
	digits := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			digits = true
		case c == '.' || c == ',':
		case c == '-' || c == '+':
			if i > 0 && s[i-1] != 'e' && s[i-1] != 'E' {
				return bad()
			}
		case (c == 'e' || c == 'E') && digits:
		default:
			return bad()
		}
	}
	if !digits {
		return bad()
	}
	commas := strings.Contains(s, ",")
	if commas {
		whole, _, _ := strings.Cut(s, ".")
		groups := strings.Split(strings.TrimLeft(whole, "+-"), ",")
		for i, g := range groups {
			if i > 0 && len(g) != 3 || i == 0 && (len(g) == 0 || len(g) > 3) || strings.ContainsAny(g, "eE") {
				return bad()
			}
		}
		if strings.Contains(s[len(whole):], ",") {
			return bad()
		}
		s = strings.ReplaceAll(s, ",", "")
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return bad()
	}
	if neg {
		n = -n
	}
	dec := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		for dec = 0; i+1+dec < len(s) && s[i+1+dec] >= '0' && s[i+1+dec] <= '9'; {
			dec++
		}
		dec = min(dec, maxDecimals)
	}
	switch {
	case pct:
		n /= 100
		f = Format{Kind: FmtPct, Dec: uint8(dec)}
	case money:
		if dec > 0 {
			dec = 2
		}
		f = Format{Kind: FmtCur, Dec: uint8(dec)}
	case commas:
		f = Format{Kind: FmtComma, Dec: uint8(dec)}
	}
	if n == 0 {
		n = 0
	}
	return n, f, true
}

// compare orders two values as the operators = < > do: numbers before text
// before logicals, text without case.
func compare(a, b Value) int {
	if a.Kind == Blank && b.Kind == Blank {
		return 0
	}
	if a.Kind == Blank {
		a = blankLike(b)
	}
	if b.Kind == Blank {
		b = blankLike(a)
	}
	if a.Kind != b.Kind {
		if a.Kind < b.Kind {
			return -1
		}
		return 1
	}
	switch a.Kind {
	case Number:
		x, y := round15(a.Num), round15(b.Num)
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
	case Text:
		return foldCompare(a.Str, b.Str)
	case Logical:
		switch {
		case a.Bool == b.Bool:
		case b.Bool:
			return -1
		default:
			return 1
		}
	}
	return 0
}

// blankLike is what an empty cell counts as next to v.
func blankLike(v Value) Value {
	switch v.Kind {
	case Text:
		return Value{Kind: Text}
	case Logical:
		return Value{Kind: Logical}
	}
	return Value{Kind: Number}
}

func foldCompare(a, b string) int {
	return strings.Compare(strings.ToUpper(a), strings.ToUpper(b))
}
