package basic

import (
	"math"
	"strconv"
	"strings"
)

// Value is a number or a string.
type Value struct {
	S   string
	N   float64
	Str bool
}

func num(n float64) Value { return Value{N: n} }
func str(s string) Value {
	if len(s) > maxString {
		panic(Error("STRING TOO LONG (MAX 2048 BYTES)"))
	}
	return Value{S: s, Str: true}
}
func truth(b bool) Value {
	if b {
		return Value{N: -1}
	}
	return Value{}
}

const (
	maxString = 2048
	errType   = Error("TYPE MISMATCH")
	errRange  = Error("ILLEGAL QUANTITY ERROR")
	errZero   = Error("DIVISION BY ZERO")
)

func (v Value) num() float64 {
	if v.Str {
		panic(errType)
	}
	return v.N
}

func (v Value) isTrue() bool {
	if v.Str {
		return v.S != ""
	}
	return v.N != 0
}

// text is a value as PRINT shows it.
func (v Value) text() string {
	if v.Str {
		return v.S
	}
	return format(v.N)
}

func format(n float64) string {
	switch {
	case n == 0:
		return "0"
	case n == math.Trunc(n) && math.Abs(n) < 1e18:
		return strconv.FormatInt(int64(n), 10)
	}
	return strconv.FormatFloat(n, 'g', -1, 64)
}

// finite refuses a result that is not a number.
func finite(n float64) Value {
	if math.IsInf(n, 0) || math.IsNaN(n) {
		panic(errRange)
	}
	return Value{N: n}
}

// val reads the number at the start of a text.
func val(s string) float64 {
	s = strings.TrimSpace(s)
	i := 0
	digits := func() (n int) {
		for i < len(s) && isDigit(s[i]) {
			i++
			n++
		}
		return
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	n := digits()
	if i < len(s) && s[i] == '.' {
		i++
		n += digits()
	}
	if n == 0 {
		return 0
	}
	end := i
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() > 0 {
			end = i
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSuffix(s[:end], "."), 64)
	if err != nil {
		panic(errRange)
	}
	return f
}

func binary(op string, a, b Value) Value {
	switch op {
	case "AND":
		return truth(a.isTrue() && b.isTrue())
	case "OR":
		return truth(a.isTrue() || b.isTrue())
	case "+":
		if a.Str || b.Str {
			return str(a.text() + b.text())
		}
	case "=", "<>", "<", ">", "<=", ">=":
		return truth(compare(op, a, b))
	}
	x, y := a.num(), b.num()
	switch op {
	case "+":
		return finite(x + y)
	case "-":
		return finite(x - y)
	case "*":
		return finite(x * y)
	case "/":
		if y == 0 {
			panic(errZero)
		}
		return finite(x / y)
	case "MOD":
		n, d := toInt(x), toInt(y)
		if d == 0 {
			panic(errZero)
		}
		if d == -1 {
			return num(0)
		}
		return num(float64(n % d))
	}
	return finite(math.Pow(x, y))
}

// toInt drops the fraction, and cuts what an int64 cannot hold.
func toInt(x float64) int64 {
	switch {
	case math.IsNaN(x):
		panic(errRange)
	case x >= math.MaxInt64:
		return math.MaxInt64
	case x <= math.MinInt64:
		return math.MinInt64
	}
	return int64(x)
}

func compare(op string, a, b Value) bool {
	if a.Str != b.Str {
		panic(errType)
	}
	c := 0
	if a.Str {
		c = strings.Compare(a.S, b.S)
	} else if a.N < b.N {
		c = -1
	} else if a.N > b.N {
		c = 1
	}
	switch op {
	case "=":
		return c == 0
	case "<>":
		return c != 0
	case "<":
		return c < 0
	case ">":
		return c > 0
	case "<=":
		return c <= 0
	}
	return c >= 0
}
