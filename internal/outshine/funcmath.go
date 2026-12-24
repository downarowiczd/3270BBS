package outshine

import (
	"math"
	"math/rand/v2"
	"regexp"
	"strings"
)

type body = func(*eval, []operand) operand

// register adds what functions do to what the catalogue says of them.
func register(m map[string]body) {
	for n, f := range m {
		functions[n].fn = f
	}
}

// numeric makes a function of its numbers only; an argument left out is 0.
func numeric(f func(x []float64) operand) body {
	return func(e *eval, a []operand) operand {
		x := make([]float64, len(a))
		for i, o := range a {
			n, err := e.num(o)
			if err != noErr {
				return bad(err)
			}
			x[i] = n
		}
		return f(x)
	}
}

// overNums makes a function of all numbers in its arguments.
func overNums(f func(x []float64) operand) body {
	return func(e *eval, a []operand) operand {
		x, err := e.nums(a)
		if err != noErr {
			return bad(err)
		}
		return f(x)
	}
}

func scale(x float64, dec int) float64 { return x * math.Pow(10, float64(dec)) }

// roundDigits applies round to x at a number of decimals, which may be
// negative. The 15 digits that Excel keeps decide.
func roundDigits(x float64, dec int, round func(float64) float64) float64 {
	dec = max(min(dec, 308), -308)
	if dec > 0 && math.Abs(x) >= 1e15 {
		return x
	}
	var y float64
	if dec >= 0 {
		p := math.Pow(10, float64(dec))
		if y = x * p; math.IsInf(y, 0) {
			return x
		}
		return round(round15(y)) / p
	}
	p := math.Pow(10, float64(-dec))
	return round(round15(x/p)) * p
}

func roundTo(x float64, dec int) float64 { return roundDigits(x, dec, math.Round) }

func awayFromZero(x float64) float64 {
	if x < 0 {
		return math.Floor(x)
	}
	return math.Ceil(x)
}

func rounding(round func(float64) float64) body {
	return numeric(func(x []float64) operand {
		dec := 0.0
		if len(x) > 1 {
			dec = math.Trunc(x[1])
		}
		if math.Abs(dec) > 1000 {
			dec = math.Copysign(1000, dec)
		}
		return num(roundDigits(x[0], int(dec), round))
	})
}

// multiple rounds to a multiple of the second number.
func multiple(round func(float64) float64) body {
	return numeric(func(x []float64) operand {
		n, s := x[0], x[1]
		if n == 0 || s == 0 {
			if s == 0 && n != 0 {
				return nil0(round)
			}
			return num(0)
		}
		if n > 0 && s < 0 {
			return bad(ErrNum)
		}
		return num(round15(round(round15(n/s)) * s))
	})
}

// nil0 is a multiple of nothing: 0 for CEILING, an error for FLOOR.
func nil0(round func(float64) float64) operand {
	if round(0.5) == 0 {
		return bad(ErrDiv)
	}
	return num(0)
}

func gcd(a, b float64) float64 {
	for b != 0 {
		a, b = b, math.Mod(a, b)
	}
	return a
}

// wholes are the numbers of GCD and LCM.
func wholes(none float64, f func(a, b float64) float64) body {
	return overNums(func(x []float64) operand {
		r := none
		for _, n := range x {
			n = math.Trunc(n)
			if n < 0 || n >= 1<<53 {
				return bad(ErrNum)
			}
			r = f(r, n)
		}
		if r >= 1<<53 {
			return bad(ErrNum)
		}
		return num(r)
	})
}

func choose(perm bool) body {
	return numeric(func(x []float64) operand {
		n, k := math.Trunc(x[0]), math.Trunc(x[1])
		if n < 0 || k < 0 || k > n {
			return bad(ErrNum)
		}
		if !perm {
			k = math.Min(k, n-k)
		}
		r := 1.0
		for i := 1.0; i <= k && !math.IsInf(r, 0); i++ {
			if r *= n - k + i; !perm {
				r /= i
			}
		}
		return num(math.Round(r))
	})
}

func positive(f func(float64) float64) body {
	return numeric(func(x []float64) operand {
		if x[0] <= 0 {
			return bad(ErrNum)
		}
		return num(f(x[0]))
	})
}

func sum(x []float64) float64 {
	t := 0.0
	for _, n := range x {
		t += n
	}
	return t
}

func init() {
	plain := func(f func(float64) float64) body {
		return numeric(func(x []float64) operand { return num(f(x[0])) })
	}
	register(map[string]body{
		"ABS":       plain(math.Abs),
		"INT":       plain(func(x float64) float64 { return math.Floor(round15(x)) }),
		"EXP":       plain(math.Exp),
		"SIGN":      plain(func(x float64) float64 { return float64(compare(numValue(x), numValue(0))) }),
		"LN":        positive(math.Log),
		"LOG10":     positive(math.Log10),
		"PI":        numeric(func([]float64) operand { return num(math.Pi) }),
		"ROUND":     rounding(math.Round),
		"ROUNDUP":   rounding(awayFromZero),
		"ROUNDDOWN": rounding(math.Trunc),
		"TRUNC":     rounding(math.Trunc),
		"CEILING":   multiple(math.Ceil),
		"FLOOR":     multiple(math.Floor),
		"GCD":       wholes(0, gcd),
		"LCM": wholes(1, func(a, b float64) float64 {
			if a == 0 || b == 0 {
				return 0
			}
			return a / gcd(a, b) * b
		}),
		"COMBIN": choose(false),
		"PERMUT": choose(true),
		"SQRT": numeric(func(x []float64) operand {
			if x[0] < 0 {
				return bad(ErrNum)
			}
			return num(math.Sqrt(x[0]))
		}),
		"FACT": numeric(func(x []float64) operand {
			n := math.Trunc(x[0])
			if n < 0 || n > 170 {
				return bad(ErrNum)
			}
			r := 1.0
			for ; n > 1; n-- {
				r *= n
			}
			return num(r)
		}),
		"LOG": func(e *eval, a []operand) operand {
			x, err := e.num(a[0])
			b := 10.0
			if err == noErr && len(a) > 1 {
				b, err = e.num(a[1])
			}
			switch {
			case err != noErr:
				return bad(err)
			case x <= 0 || b <= 0:
				return bad(ErrNum)
			case b == 1:
				return bad(ErrDiv)
			case b == 10:
				return num(math.Log10(x))
			case b == 2:
				return num(math.Log2(x))
			}
			return num(math.Log(x) / math.Log(b))
		},
		"MOD": numeric(func(x []float64) operand {
			if x[1] == 0 {
				return bad(ErrDiv)
			}
			return num(round15(x[0] - x[1]*math.Floor(x[0]/x[1])))
		}),
		"MROUND": numeric(func(x []float64) operand {
			switch {
			case x[0] == 0 || x[1] == 0:
				return num(0)
			case (x[0] < 0) != (x[1] < 0):
				return bad(ErrNum)
			}
			return num(round15(math.Round(round15(x[0]/x[1])) * x[1]))
		}),
		"POWER": numeric(func(x []float64) operand { return power(x[0], x[1]) }),
		"PRODUCT": overNums(func(x []float64) operand {
			if len(x) == 0 {
				return num(0)
			}
			r := 1.0
			for _, n := range x {
				r *= n
			}
			return num(r)
		}),
		"SUM":  overNums(func(x []float64) operand { return num(sum(x)) }),
		"RAND": numeric(func([]float64) operand { return num(rand.Float64()) }),
		"RANDBETWEEN": numeric(func(x []float64) operand {
			lo, hi := math.Ceil(x[0]), math.Floor(x[1])
			if lo > hi {
				return bad(ErrNum)
			}
			return num(lo + math.Floor(rand.Float64()*(hi-lo+1)))
		}),
		"SUMPRODUCT": sumProduct,
		"SUMIF":      oneCondition(aggSum),
		"AVERAGEIF":  oneCondition(aggAverage),
		"COUNTIF":    oneCondition(aggCount),
		"SUMIFS":     conditions(aggSum),
		"COUNTIFS":   conditions(aggCount),
	})
}

func sumProduct(e *eval, a []operand) operand {
	w, h := 1, 1
	if a[0].isRange {
		w, h = a[0].rng.width(), a[0].rng.height()
	}
	for _, o := range a {
		ow, oh := 1, 1
		if o.isRange {
			ow, oh = o.rng.width(), o.rng.height()
		}
		if ow != w || oh != h {
			return bad(ErrValue)
		}
	}
	total := 0.0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := 1.0
			for _, o := range a {
				v := o.v
				if o.isRange {
					v = e.cell(o.rng.C1+x, o.rng.R1+y)
				}
				switch v.Kind {
				case Failed:
					return val(v)
				case Number:
					p *= v.Num
				default:
					p = 0
				}
			}
			total += p
		}
	}
	return num(total)
}

type agg uint8

const (
	aggSum agg = iota
	aggAverage
	aggCount
)

// condAgg adds, averages or counts the cells of take whose neighbours in the
// tested ranges meet their conditions.
func (e *eval) condAgg(what agg, take Range, tests []Range, conds []criteria) operand {
	total, n := 0.0, 0
	first := tests[0]
	for _, c := range conds {
		if c.v.Kind == Failed {
			return val(c.v)
		}
	}
	for y := 0; y < first.height(); y++ {
		for x := 0; x < first.width(); x++ {
			ok := true
			for i, t := range tests {
				if ok = conds[i].match(e.cell(t.C1+x, t.R1+y)); !ok {
					break
				}
			}
			if !ok {
				continue
			}
			if what == aggCount {
				n++
				continue
			}
			if take.C1+x >= Cols || take.R1+y >= Rows {
				continue
			}
			switch v := e.cell(take.C1+x, take.R1+y); v.Kind {
			case Failed:
				return val(v)
			case Number:
				total += v.Num
				n++
			}
		}
	}
	switch what {
	case aggCount:
		return intOp(n)
	case aggAverage:
		if n == 0 {
			return bad(ErrDiv)
		}
		return num(total / float64(n))
	}
	return num(total)
}

func oneCondition(what agg) body {
	return func(e *eval, a []operand) operand {
		if !a[0].isRange {
			return bad(ErrValue)
		}
		take := a[0].rng
		if given(a, 2) {
			if !a[2].isRange {
				return bad(ErrValue)
			}
			take = a[2].rng
		}
		return e.condAgg(what, take, []Range{a[0].rng}, []criteria{e.criteria(a[1])})
	}
}

func conditions(what agg) body {
	return func(e *eval, a []operand) operand {
		var take Range
		if what != aggCount {
			if !a[0].isRange {
				return bad(ErrValue)
			}
			take, a = a[0].rng, a[1:]
		}
		if len(a)%2 != 0 {
			return bad(ErrValue)
		}
		var tests []Range
		var conds []criteria
		for i := 0; i < len(a); i += 2 {
			if !a[i].isRange {
				return bad(ErrValue)
			}
			r := a[i].rng
			if what == aggCount && i == 0 {
				take = r
			}
			if r.width() != take.width() || r.height() != take.height() {
				return bad(ErrValue)
			}
			tests, conds = append(tests, r), append(conds, e.criteria(a[i+1]))
		}
		return e.condAgg(what, take, tests, conds)
	}
}

// wildcard turns a pattern with ? * and ~ into a regular expression that
// doesn't care about case.
func wildcard(before, s, after string) *regexp.Regexp {
	var b strings.Builder
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		switch {
		case r[i] == '?':
			b.WriteByte('.')
		case r[i] == '*':
			b.WriteString(".*")
		case r[i] == '~' && i+1 < len(r) && strings.ContainsRune("*?~", r[i+1]):
			i++
			b.WriteString(regexp.QuoteMeta(string(r[i])))
		default:
			b.WriteString(regexp.QuoteMeta(string(r[i])))
		}
	}
	return regexp.MustCompile("(?is)" + before + b.String() + after)
}
