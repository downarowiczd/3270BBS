package basic

import (
	"math"
	"math/rand/v2"
	"strings"
	"time"
	"unicode/utf8"
)

type builtin struct {
	min, max int
	pure     bool // the compiler may work it out
	do       func(*vm, []Value) Value
}

func (f builtin) count() string {
	switch {
	case f.min == 0 && f.max == 0:
		return "NO ARGUMENTS"
	case f.min != f.max:
		return "2 OR 3 ARGUMENTS"
	case f.min == 1:
		return "1 ARGUMENT"
	}
	return string(rune('0'+f.min)) + " ARGUMENTS"
}

func (v Value) str() string {
	if !v.Str {
		panic(errType)
	}
	return v.S
}

// count is a length or a position.
func (v Value) count() int {
	n := v.num()
	if !(n >= 0) {
		panic(errRange)
	}
	return int(min(n, 1<<30))
}

func math1(f func(float64) float64) builtin {
	return builtin{1, 1, false, func(_ *vm, a []Value) Value { return finite(f(a[0].num())) }}
}

func text1(f func(string) string) builtin {
	return builtin{1, 1, false, func(_ *vm, a []Value) Value { return str(f(a[0].str())) }}
}

func clock(f func(time.Time) float64) builtin {
	return builtin{0, 0, false, func(m *vm, _ []Value) Value { return num(f(m.host.Now())) }}
}

func cut(s string, from, n int) string {
	i := 0
	start := len(s)
	for at := range s {
		if i == from {
			start = at
		}
		if i-from == n && i >= from {
			return s[start:at]
		}
		i++
	}
	return s[start:]
}

var boxes = []rune("┌┐└┘─│╔╗╚╝═║├┤┬┴┼╬╠╣█▀▄▌▐░▒▓←→↑↓■□●○▲▼◄►╭╮╰╯·•╳╱╲∙")

var functions map[string]builtin

func init() {
	functions = map[string]builtin{
		"ABS": math1(math.Abs), "INT": math1(math.Floor), "SIN": math1(math.Sin), "COS": math1(math.Cos), "TAN": math1(math.Tan),
		"ATAN": math1(math.Atan), "ASIN": math1(math.Asin), "ACOS": math1(math.Acos), "SQR": math1(math.Sqrt), "SQRT": math1(math.Sqrt),
		"LOG": math1(math.Log), "EXP": math1(math.Exp),
		"RADIANS": math1(func(x float64) float64 { return x * math.Pi / 180 }), "DEGREES": math1(func(x float64) float64 { return x * 180 / math.Pi }),
		"SGN": math1(func(x float64) float64 {
			if x > 0 {
				return 1
			} else if x < 0 {
				return -1
			}
			return 0
		}),
		"PI": {0, 0, false, func(*vm, []Value) Value { return num(math.Pi) }},
		"RND": {1, 1, false, func(m *vm, a []Value) Value {
			switch x := a[0].num(); {
			case x >= 2:
				return num(1 + math.Floor(m.rnd.Float64()*math.Floor(x)))
			case x < 0:
				m.rnd = rand.New(rand.NewPCG(math.Float64bits(x), 3270))
			case x > 0 && x < 1:
				panic(errRange)
			}
			return num(m.rnd.Float64())
		}},
		"LEN":   {1, 1, true, func(_ *vm, a []Value) Value { return num(float64(runes(a[0].str()))) }},
		"LEFT$": {2, 2, false, func(_ *vm, a []Value) Value { s := a[0].str(); return str(cut(s, 0, a[1].count())) }},
		"RIGHT$": {2, 2, false, func(_ *vm, a []Value) Value {
			s := a[0].str()
			return str(cut(s, max(0, runes(s)-a[1].count()), 1<<30))
		}},
		"UCASE$": text1(strings.ToUpper),
		"LCASE$": text1(strings.ToLower),
		"TRIM$":  text1(strings.TrimSpace),
		"LTRIM$": text1(func(s string) string { return strings.TrimLeft(s, " \t\r\n") }),
		"RTRIM$": text1(func(s string) string { return strings.TrimRight(s, " \t\r\n") }),
		"MID$": {2, 3, false, func(_ *vm, a []Value) Value {
			s, from, n := a[0].str(), a[1].count(), 1<<30
			if len(a) == 3 {
				n = a[2].count()
			}
			return str(cut(s, max(from-1, 0), n))
		}},
		"CHR$": {1, 1, true, func(_ *vm, a []Value) Value {
			n := a[0].num()
			if !(n >= 0 && n <= utf8.MaxRune) || !utf8.ValidRune(rune(n)) {
				panic(errRange)
			}
			return str(string(rune(n)))
		}},
		"ASC": {1, 1, true, func(_ *vm, a []Value) Value {
			s := a[0].str()
			if s == "" {
				panic(errRange)
			}
			r, _ := utf8.DecodeRuneInString(s)
			return num(float64(r))
		}},
		"STR$": {1, 1, true, func(_ *vm, a []Value) Value {
			s := format(a[0].num())
			if s[0] != '-' {
				s = " " + s
			}
			return str(s)
		}},
		"VAL":    {1, 1, true, func(_ *vm, a []Value) Value { return num(val(a[0].str())) }},
		"SPACE$": {1, 1, false, func(_ *vm, a []Value) Value { return str(strings.Repeat(" ", min(a[0].count(), 255))) }},
		"STRING$": {2, 2, false, func(_ *vm, a []Value) Value {
			c := a[1].S
			if !a[1].Str {
				c = functions["CHR$"].do(nil, a[1:]).S
			}
			if c == "" {
				panic(errRange)
			}
			_, n := utf8.DecodeRuneInString(c)
			return str(strings.Repeat(c[:n], min(a[0].count(), 255)))
		}},
		"INSTR": {2, 2, false, func(_ *vm, a []Value) Value {
			s, find := a[0].str(), a[1].str()
			i := strings.Index(s, find)
			if i < 0 {
				return num(0)
			}
			return num(float64(runes(s[:i]) + 1))
		}},
		"REPLACE$": {3, 3, false, func(_ *vm, a []Value) Value {
			s, old, now := a[0].str(), a[1].str(), a[2].str()
			if old == "" {
				return a[0]
			}
			if len(s)+strings.Count(s, old)*(len(now)-len(old)) > maxString {
				fail("STRING TOO LONG (MAX 2048 BYTES)")
			}
			return str(strings.ReplaceAll(s, old, now))
		}},
		"BOXCHAR$": {1, 1, false, func(_ *vm, a []Value) Value {
			n := toInt(a[0].num())
			if n < 1 || n > 6 {
				fail("BOXCHAR$ INDEX MUST BE 1-6")
			}
			return str(string(boxes[n-1]))
		}},
		"CP310$": {1, 1, false, func(_ *vm, a []Value) Value {
			n := toInt(a[0].num())
			if n < 1 || n > int64(len(boxes)) {
				fail("CP310$ INDEX " + format(float64(n)) + " NOT DEFINED (USE 1-50)")
			}
			return str(string(boxes[n-1]))
		}},
		"TIME$": {0, 0, false, func(m *vm, _ []Value) Value { return str(m.host.Now().Format("15:04:05")) }},
		"DATE$": {0, 0, false, func(m *vm, _ []Value) Value { return str(m.host.Now().Format("2006-01-02")) }},
		"TIMER": clock(func(t time.Time) float64 {
			return float64(t.Hour()*3600+t.Minute()*60+t.Second()) + float64(t.Nanosecond()/1e6)/1000
		}),
		"HOUR":   clock(func(t time.Time) float64 { return float64(t.Hour()) }),
		"MINUTE": clock(func(t time.Time) float64 { return float64(t.Minute()) }),
		"SECOND": clock(func(t time.Time) float64 { return float64(t.Second()) }),
		"YEAR":   clock(func(t time.Time) float64 { return float64(t.Year()) }),
		"MONTH":  clock(func(t time.Time) float64 { return float64(t.Month()) }),
		"DAY":    clock(func(t time.Time) float64 { return float64(t.Day()) }),
		"SLEEP":  {1, 1, false, func(m *vm, a []Value) Value { m.sleep(a[0].num()); return num(0) }},
		"TAB": {1, 1, false, func(m *vm, a []Value) Value {
			n := min(a[0].count(), 255)
			return str(strings.Repeat(" ", max(0, n-1-runes(*m.tab))))
		}},
		"EOF":     {1, 1, false, func(m *vm, a []Value) Value { return flag(m.file(a[0]).atEnd()) }},
		"FOUND":   {1, 1, false, func(m *vm, a []Value) Value { return flag(m.indexed(a[0]).found) }},
		"DELETED": {1, 1, false, func(m *vm, a []Value) Value { return flag(m.indexed(a[0]).gone) }},
	}
}

func flag(b bool) Value {
	if b {
		return num(1)
	}
	return num(0)
}
