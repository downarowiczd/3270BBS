package outshine

import (
	"math"
	"slices"
)

func mean(x []float64) float64 { return sum(x) / float64(len(x)) }

// variance divides the squares by n, or by n-1 for a sample.
func variance(x []float64, sample bool) operand {
	n := float64(len(x))
	if sample {
		n--
	}
	if n <= 0 {
		return bad(ErrDiv)
	}
	m, t := mean(x), 0.0
	for _, v := range x {
		t += (v - m) * (v - m)
	}
	return num(t / n)
}

func spread(sample, root bool) body {
	return overNums(func(x []float64) operand {
		o := variance(x, sample)
		if root && o.v.Kind == Number {
			return num(math.Sqrt(o.v.Num))
		}
		return o
	})
}

// percentile is the k-th percentile with both ends included.
func percentile(x []float64, k float64) operand {
	if len(x) == 0 || k < 0 || k > 1 {
		return bad(ErrNum)
	}
	slices.Sort(x)
	at := k * float64(len(x)-1)
	i := int(math.Floor(at))
	if i+1 >= len(x) {
		return num(x[len(x)-1])
	}
	return num(x[i] + (at-float64(i))*(x[i+1]-x[i]))
}

// kth makes a function of a list and one number.
func kth(f func(x []float64, k float64) operand) body {
	return func(e *eval, a []operand) operand {
		x, err := e.nums(a[:1])
		if err != noErr {
			return bad(err)
		}
		k, err := e.num(a[1])
		if err != noErr {
			return bad(err)
		}
		return f(x, k)
	}
}

func nth(largest bool) body {
	return kth(func(x []float64, k float64) operand {
		n := int(math.Ceil(k))
		if len(x) == 0 || n < 1 || n > len(x) {
			return bad(ErrNum)
		}
		slices.Sort(x)
		if largest {
			return num(x[len(x)-n])
		}
		return num(x[n-1])
	})
}

// pairs are the cells of two ranges where both hold numbers.
func (e *eval) pairs(a, b operand) (x, y []float64, err Err) {
	if !a.isRange || !b.isRange {
		return nil, nil, ErrValue
	}
	if a.rng.size() != b.rng.size() {
		return nil, nil, ErrNA
	}
	w := a.rng.width()
	for i := 0; i < a.rng.size(); i++ {
		u := e.cell(a.rng.C1+i%w, a.rng.R1+i/w)
		v := e.cell(b.rng.C1+i%b.rng.width(), b.rng.R1+i/b.rng.width())
		switch {
		case u.Kind == Failed:
			return nil, nil, u.Err
		case v.Kind == Failed:
			return nil, nil, v.Err
		case u.Kind == Number && v.Kind == Number:
			x, y = append(x, u.Num), append(y, v.Num)
		}
	}
	return x, y, noErr
}

// line is the least-squares line through points; r is their correlation.
func line(xs, ys []float64) (slope, intercept, r float64, ok bool) {
	if len(xs) == 0 {
		return 0, 0, 0, false
	}
	mx, my := mean(xs), mean(ys)
	var sxx, syy, sxy float64
	for i := range xs {
		dx, dy := xs[i]-mx, ys[i]-my
		sxx, syy, sxy = sxx+dx*dx, syy+dy*dy, sxy+dx*dy
	}
	if sxx == 0 {
		return 0, 0, 0, false
	}
	slope = sxy / sxx
	return slope, my - slope*mx, sxy / math.Sqrt(sxx*syy), true
}

func regression(pick func(slope, intercept float64) float64) body {
	return func(e *eval, a []operand) operand {
		ys, xs, err := e.pairs(a[0], a[1])
		if err != noErr {
			return bad(err)
		}
		s, i, _, ok := line(xs, ys)
		if !ok {
			return bad(ErrDiv)
		}
		return num(pick(s, i))
	}
}

func forecast(e *eval, a []operand) operand {
	x, err := e.num(a[0])
	if err != noErr {
		return bad(err)
	}
	ys, xs, err := e.pairs(a[1], a[2])
	if err != noErr {
		return bad(err)
	}
	s, i, _, ok := line(xs, ys)
	if !ok {
		return bad(ErrDiv)
	}
	return num(i + s*x)
}

func mode(x []float64) operand {
	count := map[float64]int{}
	for _, v := range x {
		count[v]++
	}
	best, n := 0.0, 1
	for _, v := range x {
		if count[v] > n {
			best, n = v, count[v]
		}
	}
	if n < 2 {
		return bad(ErrNA)
	}
	return num(best)
}

func rank(e *eval, a []operand) operand {
	x, err := e.num(a[0])
	if err != noErr {
		return bad(err)
	}
	if !a[1].isRange {
		return bad(ErrValue)
	}
	list, err := e.nums(a[1:2])
	if err != noErr {
		return bad(err)
	}
	up := false
	if given(a, 2) {
		o, err := e.num(a[2])
		if err != noErr {
			return bad(err)
		}
		up = o != 0
	}
	n, found := 1, false
	for _, v := range list {
		switch {
		case v == x:
			found = true
		case up && v < x || !up && v > x:
			n++
		}
	}
	if !found {
		return bad(ErrNA)
	}
	return intOp(n)
}

func averageA(e *eval, a []operand) operand {
	total, n := 0.0, 0
	for _, o := range a {
		if o.missing {
			continue
		}
		if !o.isRange {
			f, err := o.v.num(e.order())
			if err != noErr {
				return bad(err)
			}
			total, n = total+f, n+1
			continue
		}
		var fail Err
		e.each(o.rng, func(_, _ int, v Value) bool {
			switch v.Kind {
			case Blank:
				return true
			case Failed:
				fail = v.Err
				return false
			case Number:
				total += v.Num
			case Logical:
				if v.Bool {
					total++
				}
			}
			n++
			return true
		})
		if fail != noErr {
			return bad(fail)
		}
	}
	if n == 0 {
		return bad(ErrDiv)
	}
	return num(total / float64(n))
}

func count(all bool) body {
	return func(e *eval, a []operand) operand {
		n := 0
		for _, o := range a {
			if o.missing {
				continue
			}
			if !o.isRange {
				if all {
					n++
				} else if _, err := o.v.num(e.order()); err == noErr {
					n++
				}
				continue
			}
			e.each(o.rng, func(_, _ int, v Value) bool {
				if v.Kind == Number || all && v.Kind != Blank {
					n++
				}
				return true
			})
		}
		return intOp(n)
	}
}

func init() {
	average := overNums(func(x []float64) operand {
		if len(x) == 0 {
			return bad(ErrDiv)
		}
		return num(mean(x))
	})
	quart := kth(func(x []float64, k float64) operand {
		k = math.Trunc(k)
		if k < 0 || k > 4 {
			return bad(ErrNum)
		}
		return percentile(x, k/4)
	})
	extreme := func(pick func([]float64) float64) body {
		return overNums(func(x []float64) operand {
			if len(x) == 0 {
				return num(0)
			}
			return num(pick(x))
		})
	}
	register(map[string]body{
		"AVERAGE":  average,
		"AVERAGEA": averageA,
		"COUNT":    count(false),
		"COUNTA":   count(true),
		"COUNTBLANK": func(e *eval, a []operand) operand {
			if !a[0].isRange {
				return bad(ErrValue)
			}
			n := a[0].rng.size()
			e.each(a[0].rng, func(_, _ int, v Value) bool {
				if v.Kind != Blank && (v.Kind != Text || v.Str != "") {
					n--
				}
				return true
			})
			return intOp(n)
		},
		"CORREL": func(e *eval, a []operand) operand {
			x, y, err := e.pairs(a[0], a[1])
			if err != noErr {
				return bad(err)
			}
			_, _, r, ok := line(x, y)
			if !ok || math.IsNaN(r) || math.IsInf(r, 0) {
				return bad(ErrDiv)
			}
			return num(r)
		},
		"FORECAST":        forecast,
		"FORECAST.LINEAR": forecast,
		"GEOMEAN": overNums(func(x []float64) operand {
			t := 0.0
			for _, v := range x {
				if v <= 0 {
					return bad(ErrNum)
				}
				t += math.Log(v)
			}
			if len(x) == 0 {
				return bad(ErrNum)
			}
			return num(math.Exp(t / float64(len(x))))
		}),
		"SLOPE":     regression(func(s, _ float64) float64 { return s }),
		"INTERCEPT": regression(func(_, i float64) float64 { return i }),
		"LARGE":     nth(true),
		"SMALL":     nth(false),
		"MAX":       extreme(slices.Max[[]float64]),
		"MIN":       extreme(slices.Min[[]float64]),
		"MEDIAN": overNums(func(x []float64) operand {
			if len(x) == 0 {
				return bad(ErrNum)
			}
			return percentile(x, 0.5)
		}),
		"MODE":           overNums(mode),
		"MODE.SNGL":      overNums(mode),
		"PERCENTILE":     kth(percentile),
		"PERCENTILE.INC": kth(percentile),
		"QUARTILE":       quart,
		"QUARTILE.INC":   quart,
		"RANK":           rank,
		"RANK.EQ":        rank,
		"STDEV":          spread(true, true),
		"STDEV.S":        spread(true, true),
		"STDEV.P":        spread(false, true),
		"VAR":            spread(true, false),
		"VAR.S":          spread(true, false),
		"VAR.P":          spread(false, false),
	})
}
