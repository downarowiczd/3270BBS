package outshine

import "math"

// growth is (1+r)^n - 1, also for a very small r.
func growth(r, n float64) float64 {
	if r > -1 {
		return math.Expm1(n * math.Log1p(r))
	}
	return math.Pow(1+r, n) - 1
}

// The time value of money: pv and what is paid each of n periods at rate r
// grow to fv. kind is 1 when payments come at the start of a period.
func futureValue(r, n, pmt, pv, kind float64) float64 {
	if r == 0 {
		return -(pv + pmt*n)
	}
	return -(pv*math.Pow(1+r, n) + pmt*(1+r*kind)*growth(r, n)/r)
}

func presentValue(r, n, pmt, fv, kind float64) float64 {
	if r == 0 {
		return -(fv + pmt*n)
	}
	return -(fv + pmt*(1+r*kind)*growth(r, n)/r) / math.Pow(1+r, n)
}

func payment(r, n, pv, fv, kind float64) (float64, Err) {
	if n == 0 {
		return 0, ErrNum
	}
	if r == 0 {
		return -(pv + fv) / n, noErr
	}
	d := (1 + r*kind) * growth(r, n)
	if d == 0 {
		return 0, ErrNum
	}
	return -(pv*math.Pow(1+r, n) + fv) * r / d, noErr
}

// interest is the interest part of payment per.
func interest(r, per, n, pv, fv, kind float64) (float64, Err) {
	if per < 1 || per > n {
		return 0, ErrNum
	}
	pmt, err := payment(r, n, pv, fv, kind)
	if err != noErr || r == 0 {
		return 0, err
	}
	// What is still owed is what the payments to come are worth.
	owed := presentValue(r, n-per+1, pmt, fv, kind)
	if kind == 1 {
		if per == 1 {
			return 0, noErr
		}
		owed /= 1 + r
	}
	return -owed * r, noErr
}

// optional reads the arguments as numbers with a default for those left out.
func (e *eval) optional(a []operand, def ...float64) ([]float64, Err) {
	out := make([]float64, len(def))
	for i := range def {
		if out[i] = def[i]; i < len(a) && !a[i].missing {
			f, err := e.num(a[i])
			if err != noErr {
				return nil, err
			}
			out[i] = f
		}
	}
	return out, noErr
}

// money makes a function of numbers with defaults; the argument at kind, if
// not negative, says when payments are made: 0 is at the end, all else 1.
func money(kind int, def []float64, f func(x []float64) (float64, Err)) body {
	return func(e *eval, a []operand) operand {
		x, err := e.optional(a, def...)
		if err != noErr {
			return bad(err)
		}
		if kind >= 0 && x[kind] != 0 {
			x[kind] = 1
		}
		r, err := f(x)
		if err != noErr {
			return bad(err)
		}
		return num(r)
	}
}

// solve finds where f is nothing with Newton's method, from guess.
func solve(guess float64, f func(r float64) float64) (float64, bool) {
	r := guess
	for i := 0; i < 100; i++ {
		y := f(r)
		if math.IsNaN(y) || math.IsInf(y, 0) {
			return 0, false
		}
		h := math.Max(math.Abs(r)*1e-6, 1e-7)
		d := (f(r+h) - f(r-h)) / (2 * h)
		if d == 0 || math.IsNaN(d) || math.IsInf(d, 0) {
			return r, y == 0
		}
		next := r - y/d
		if next <= -1 {
			next = (r - 1) / 2
		}
		if math.Abs(next-r) < 1e-10 {
			return next, next > -1+1e-9
		}
		r = next
	}
	return 0, false
}

func rateFunc(e *eval, a []operand) operand {
	x, err := e.optional(a, 0, 0, 0, 0, 0, 0.1)
	if err != noErr {
		return bad(err)
	}
	n, pmt, pv, fv, kind := x[0], x[1], x[2], x[3], x[4]
	if kind != 0 {
		kind = 1
	}
	if n <= 0 || x[5] <= -1 {
		return bad(ErrNum)
	}
	r, ok := solve(x[5], func(r float64) float64 { return futureValue(r, n, pmt, pv, kind) + -fv })
	if !ok {
		return bad(ErrNum)
	}
	return num(r)
}

func bothSigns(x []float64) bool {
	up, down := false, false
	for _, v := range x {
		up, down = up || v > 0, down || v < 0
	}
	return up && down
}

// npv discounts the first flow by lead periods.
func npv(r float64, flows []float64, lead int) float64 {
	t, g := 0.0, math.Pow(1+r, float64(lead))
	for _, v := range flows {
		t += v / g
		g *= 1 + r
	}
	return t
}

func irr(e *eval, a []operand) operand {
	x, err := e.nums(a[:1])
	if err != noErr {
		return bad(err)
	}
	guess := 0.1
	if given(a, 1) {
		if guess, err = e.num(a[1]); err != noErr {
			return bad(err)
		}
	}
	if !bothSigns(x) || guess <= -1 {
		return bad(ErrNum)
	}
	r, ok := solve(guess, func(r float64) float64 { return npv(r, x, 0) })
	if !ok {
		return bad(ErrNum)
	}
	return num(r)
}

// flows are the amounts and dates of XNPV and XIRR.
func (e *eval) flows(values, dates operand) (v, d []float64, err Err) {
	if !values.isRange || !dates.isRange {
		return nil, nil, ErrValue
	}
	list := func(o operand) (out []float64, err Err) {
		w := o.rng.width()
		for i := 0; i < o.rng.size(); i++ {
			c := e.cell(o.rng.C1+i%w, o.rng.R1+i/w)
			if c.Kind == Failed {
				return nil, c.Err
			}
			if c.Kind != Number {
				return nil, ErrValue
			}
			out = append(out, c.Num)
		}
		return out, noErr
	}
	if values.rng.size() != dates.rng.size() {
		return nil, nil, ErrNum
	}
	if v, err = list(values); err != noErr {
		return
	}
	if d, err = list(dates); err != noErr {
		return
	}
	for i := range d {
		if d[i] = math.Floor(d[i]); !validSerial(d[i]) || d[i] < d[0] {
			return nil, nil, ErrNum
		}
	}
	return
}

func xnpv(r float64, v, d []float64) float64 {
	t := 0.0
	for i := range v {
		t += v[i] / math.Pow(1+r, (d[i]-d[0])/365)
	}
	return t
}

// cumulative adds the interest or principal parts of several payments.
func cumulative(principal bool) body {
	return numeric(func(x []float64) operand {
		r, n, pv, from, to, kind := x[0], x[1], math.Trunc(x[2]), math.Trunc(x[3]), math.Trunc(x[4]), x[5]
		if r <= 0 || n <= 0 || pv <= 0 || from < 1 || to < from || to > n || kind != 0 && kind != 1 {
			return bad(ErrNum)
		}
		pmt, err := payment(r, n, pv, 0, kind)
		if err != noErr {
			return bad(err)
		}
		t := 0.0
		for per := from; per <= to; per++ {
			i, err := interest(r, per, n, pv, 0, kind)
			if err != noErr {
				return bad(err)
			}
			if principal {
				i = pmt - i
			}
			t += i
		}
		return num(t)
	})
}

func init() {
	register(map[string]body{
		"FV": money(4, []float64{0, 0, 0, 0, 0}, func(x []float64) (float64, Err) {
			return futureValue(x[0], x[1], x[2], x[3], x[4]), noErr
		}),
		"PV": money(4, []float64{0, 0, 0, 0, 0}, func(x []float64) (float64, Err) {
			return presentValue(x[0], x[1], x[2], x[3], x[4]), noErr
		}),
		"PMT": money(4, []float64{0, 0, 0, 0, 0}, func(x []float64) (float64, Err) {
			return payment(x[0], x[1], x[2], x[3], x[4])
		}),
		"IPMT": money(5, []float64{0, 0, 0, 0, 0, 0}, func(x []float64) (float64, Err) {
			return interest(x[0], x[1], x[2], x[3], x[4], x[5])
		}),
		"PPMT": money(5, []float64{0, 0, 0, 0, 0, 0}, func(x []float64) (float64, Err) {
			i, err := interest(x[0], x[1], x[2], x[3], x[4], x[5])
			if err != noErr {
				return 0, err
			}
			p, err := payment(x[0], x[2], x[3], x[4], x[5])
			return p - i, err
		}),
		"NPER": money(4, []float64{0, 0, 0, 0, 0}, func(x []float64) (float64, Err) {
			r, pmt, pv, fv := x[0], x[1], x[2], x[3]
			if r == 0 {
				if pmt == 0 {
					return 0, ErrNum
				}
				return -(pv + fv) / pmt, noErr
			}
			p := pmt * (1 + r*x[4])
			q := (p - fv*r) / (pv*r + p)
			if q <= 0 || r <= -1 {
				return 0, ErrNum
			}
			return math.Log(q) / math.Log(1+r), noErr
		}),
		"RATE":     rateFunc,
		"IRR":      irr,
		"CUMIPMT":  cumulative(false),
		"CUMPRINC": cumulative(true),
		"NPV": func(e *eval, a []operand) operand {
			r, err := e.num(a[0])
			if err != noErr {
				return bad(err)
			}
			x, err := e.nums(a[1:])
			switch {
			case err != noErr:
				return bad(err)
			case r == -1:
				return bad(ErrDiv)
			}
			return num(npv(r, x, 1))
		},
		"XNPV": func(e *eval, a []operand) operand {
			r, err := e.num(a[0])
			if err != noErr {
				return bad(err)
			}
			v, d, err := e.flows(a[1], a[2])
			switch {
			case err != noErr:
				return bad(err)
			case r <= -1:
				return bad(ErrNum)
			}
			return num(xnpv(r, v, d))
		},
		"XIRR": func(e *eval, a []operand) operand {
			v, d, err := e.flows(a[0], a[1])
			if err != noErr {
				return bad(err)
			}
			guess := 0.1
			if given(a, 2) {
				if guess, err = e.num(a[2]); err != noErr {
					return bad(err)
				}
			}
			if !bothSigns(v) || guess <= -1 {
				return bad(ErrNum)
			}
			r, ok := solve(guess, func(r float64) float64 { return xnpv(r, v, d) })
			if !ok {
				return bad(ErrNum)
			}
			return num(r)
		},
		"EFFECT": numeric(func(x []float64) operand {
			n := math.Trunc(x[1])
			if x[0] <= 0 || n < 1 {
				return bad(ErrNum)
			}
			return num(math.Pow(1+x[0]/n, n) - 1)
		}),
		"NOMINAL": numeric(func(x []float64) operand {
			n := math.Trunc(x[1])
			if x[0] <= 0 || n < 1 {
				return bad(ErrNum)
			}
			return num((math.Pow(1+x[0], 1/n) - 1) * n)
		}),
		"SLN": numeric(func(x []float64) operand {
			if x[2] == 0 {
				return bad(ErrDiv)
			}
			return num((x[0] - x[1]) / x[2])
		}),
		"SYD": numeric(func(x []float64) operand {
			life, per := x[2], x[3]
			if life <= 0 || per < 1 || per > life {
				return bad(ErrNum)
			}
			return num((x[0] - x[1]) * (life - per + 1) * 2 / (life * (life + 1)))
		}),
		"DB": func(e *eval, a []operand) operand {
			x, err := e.optional(a, 0, 0, 0, 0, 12)
			if err != noErr {
				return bad(err)
			}
			cost, salvage, life, per, month := x[0], x[1], math.Trunc(x[2]), math.Trunc(x[3]), math.Trunc(x[4])
			last := life
			if month < 12 {
				last++
			}
			if cost < 0 || salvage < 0 || life <= 0 || per < 1 || per > last || month < 1 || month > 12 {
				return bad(ErrNum)
			}
			if cost == 0 {
				return num(0)
			}
			r := roundTo(1-math.Pow(salvage/cost, 1/life), 3)
			d := cost * r * month / 12
			gone := d
			for i := 2.0; i <= per; i++ {
				if i == life+1 {
					d = (cost - gone) * r * (12 - month) / 12
				} else {
					d = (cost - gone) * r
				}
				gone += d
			}
			return num(d)
		},
		"DDB": func(e *eval, a []operand) operand {
			x, err := e.optional(a, 0, 0, 0, 0, 2)
			if err != noErr {
				return bad(err)
			}
			cost, salvage, life, per, f := x[0], x[1], x[2], x[3], x[4]
			if cost < 0 || salvage < 0 || life <= 0 || per < 1 || per > life || f <= 0 {
				return bad(ErrNum)
			}
			r := math.Min(f/life, 1)
			before := cost * math.Pow(1-r, per-1)
			after := cost * math.Pow(1-r, per)
			return num(math.Max(0, before-math.Max(after, salvage)))
		},
	})
}
