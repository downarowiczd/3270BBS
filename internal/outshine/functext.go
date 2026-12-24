package outshine

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ofText makes a function of one text.
func ofText(f func(s string) operand) body {
	return func(e *eval, a []operand) operand {
		s, err := e.text(a[0])
		if err != noErr {
			return bad(err)
		}
		return f(s)
	}
}

func is(f func(v Value) bool) body {
	return func(e *eval, a []operand) operand { return boolean(f(e.scalar(a[0]))) }
}

// logic is AND and OR: all says which.
func logic(all bool) body {
	return func(e *eval, a []operand) operand {
		n, result := 0, all
		add := func(b bool) {
			n++
			if b != all {
				result = !all
			}
		}
		for _, o := range a {
			if o.missing {
				continue
			}
			if !o.isRange {
				b, err := o.v.logical()
				if err != noErr {
					return bad(err)
				}
				add(b)
				continue
			}
			fail := noErr
			e.each(o.rng, func(_, _ int, v Value) bool {
				switch v.Kind {
				case Failed:
					fail = v.Err
					return false
				case Number:
					add(v.Num != 0)
				case Logical:
					add(v.Bool)
				}
				return true
			})
			if fail != noErr {
				return bad(fail)
			}
		}
		if n == 0 {
			return bad(ErrValue)
		}
		return boolean(result)
	}
}

func concat(ranges bool) body {
	return func(e *eval, a []operand) operand {
		var b strings.Builder
		size := 0
		add := func(v Value) Err {
			s, err := v.text()
			if err != noErr {
				return err
			}
			if size += utf8.RuneCountInString(s); size > maxText {
				return ErrValue
			}
			b.WriteString(s)
			return noErr
		}
		for _, o := range a {
			fail := noErr
			if ranges && o.isRange {
				e.each(o.rng, func(_, _ int, v Value) bool {
					fail = add(v)
					return fail == noErr
				})
			} else {
				fail = add(e.scalar(o))
			}
			if fail != noErr {
				return bad(fail)
			}
		}
		return str(b.String())
	}
}

// side is LEFT and RIGHT.
func side(right bool) body {
	return func(e *eval, a []operand) operand {
		s, err := e.text(a[0])
		n := 1
		if err == noErr && given(a, 1) {
			n, err = e.intArg(a[1])
		}
		switch {
		case err != noErr:
			return bad(err)
		case n < 0:
			return bad(ErrValue)
		}
		r := []rune(s)
		n = min(n, len(r))
		if right {
			return str(string(r[len(r)-n:]))
		}
		return str(string(r[:n]))
	}
}

// find is FIND, or SEARCH with its wildcards and without case.
func find(search bool) body {
	return func(e *eval, a []operand) operand {
		what, err := e.text(a[0])
		if err != noErr {
			return bad(err)
		}
		in, err := e.text(a[1])
		if err != noErr {
			return bad(err)
		}
		from := 1
		if given(a, 2) {
			if from, err = e.intArg(a[2]); err != noErr {
				return bad(err)
			}
		}
		r := []rune(in)
		if from < 1 || from > len(r)+1 {
			return bad(ErrValue)
		}
		rest := string(r[from-1:])
		at := -1
		if search {
			if loc := wildcard("", what, "").FindStringIndex(rest); loc != nil {
				at = loc[0]
			}
		} else {
			at = strings.Index(rest, what)
		}
		if at < 0 {
			return bad(ErrValue)
		}
		return intOp(from + utf8.RuneCountInString(rest[:at]))
	}
}

func substitute(e *eval, a []operand) operand {
	var s [3]string
	for i := range s {
		t, err := e.text(a[i])
		if err != noErr {
			return bad(err)
		}
		s[i] = t
	}
	which := 0
	if given(a, 3) {
		n, err := e.intArg(a[3])
		if err != noErr {
			return bad(err)
		}
		if n < 1 {
			return bad(ErrValue)
		}
		which = n
	}
	text, from, to := s[0], s[1], s[2]
	if from == "" {
		return str(text)
	}
	if which == 0 {
		if n := strings.Count(text, from); len(text)+n*(len(to)-len(from)) > 4*maxText {
			return bad(ErrValue)
		}
		return str(strings.ReplaceAll(text, from, to))
	}
	at := 0
	for ; which > 0; which-- {
		i := strings.Index(text[at:], from)
		if i < 0 {
			return str(text)
		}
		at += i + len(from)
	}
	return str(text[:at-len(from)] + to + text[at:])
}

func proper(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		if in {
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(unicode.ToUpper(r))
		}
		in = unicode.IsLetter(r)
	}
	return b.String()
}

func init() {
	register(map[string]body{
		"AND": logic(true),
		"OR":  logic(false),
		"NOT": func(e *eval, a []operand) operand {
			b, err := e.logical(a[0])
			if err != noErr {
				return bad(err)
			}
			return boolean(!b)
		},
		"IF": func(e *eval, a []operand) operand {
			b, err := e.logical(a[0])
			switch {
			case err != noErr:
				return bad(err)
			case b:
				return a[1]
			case len(a) < 3:
				return boolean(false)
			}
			return a[2]
		},
		"IFERROR": func(e *eval, a []operand) operand {
			if v := e.scalar(a[0]); v.Kind == Failed {
				return a[1]
			}
			return a[0]
		},
		"ISBLANK":     is(func(v Value) bool { return v.Kind == Blank }),
		"ISERROR":     is(func(v Value) bool { return v.Kind == Failed }),
		"ISNUMBER":    is(func(v Value) bool { return v.Kind == Number }),
		"ISTEXT":      is(func(v Value) bool { return v.Kind == Text }),
		"CONCAT":      concat(true),
		"CONCATENATE": concat(false),
		"LEFT":        side(false),
		"RIGHT":       side(true),
		"FIND":        find(false),
		"SEARCH":      find(true),
		"SUBSTITUTE":  substitute,
		"LEN":         ofText(func(s string) operand { return intOp(utf8.RuneCountInString(s)) }),
		"LOWER":       ofText(func(s string) operand { return str(strings.ToLower(s)) }),
		"UPPER":       ofText(func(s string) operand { return str(strings.ToUpper(s)) }),
		"PROPER":      ofText(func(s string) operand { return str(proper(s)) }),
		"TRIM": ofText(func(s string) operand {
			return str(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' }), " "))
		}),
		"CHAR": numeric(func(x []float64) operand {
			n := math.Trunc(x[0])
			if n < 32 || n > 255 || n > 126 && n < 160 {
				return bad(ErrValue)
			}
			return str(string(rune(n)))
		}),
		"CODE": ofText(func(s string) operand {
			if s == "" {
				return bad(ErrValue)
			}
			r, _ := utf8.DecodeRuneInString(s)
			if r > 255 {
				r = '?'
			}
			return intOp(int(r))
		}),
		"EXACT": func(e *eval, a []operand) operand {
			s, err := e.text(a[0])
			if err != noErr {
				return bad(err)
			}
			t, err := e.text(a[1])
			if err != noErr {
				return bad(err)
			}
			return boolean(s == t)
		},
		"MID": func(e *eval, a []operand) operand {
			s, err := e.text(a[0])
			if err != noErr {
				return bad(err)
			}
			from, err := e.intArg(a[1])
			if err != noErr {
				return bad(err)
			}
			n, err := e.intArg(a[2])
			if err != noErr {
				return bad(err)
			}
			if from < 1 || n < 0 {
				return bad(ErrValue)
			}
			r := []rune(s)
			from = min(from-1, len(r))
			return str(string(r[from:min(from+n, len(r))]))
		},
		"REPT": func(e *eval, a []operand) operand {
			s, err := e.text(a[0])
			if err != noErr {
				return bad(err)
			}
			n, err := e.intArg(a[1])
			if err != noErr {
				return bad(err)
			}
			if n < 0 || s != "" && n > maxText/utf8.RuneCountInString(s) {
				return bad(ErrValue)
			}
			if s == "" {
				return str("")
			}
			return str(strings.Repeat(s, n))
		},
		"TEXT": func(e *eval, a []operand) operand {
			v := e.scalar(a[0])
			if v.Kind == Failed {
				return val(v)
			}
			code, err := e.text(a[1])
			if err != noErr {
				return bad(err)
			}
			s, err := formatCode(v, code, e.order())
			if err != noErr {
				return bad(err)
			}
			return str(s)
		},
		"VALUE": func(e *eval, a []operand) operand {
			v := e.scalar(a[0])
			if v.Kind == Logical {
				return bad(ErrValue)
			}
			f, err := v.num(e.order())
			if err != noErr {
				return bad(err)
			}
			return num(f)
		},
		"CHOOSE": func(e *eval, a []operand) operand {
			n, err := e.intArg(a[0])
			if err != noErr {
				return bad(err)
			}
			if n < 1 || n >= len(a) {
				return bad(ErrValue)
			}
			return a[n]
		},
		"INDEX":   index,
		"MATCH":   match,
		"VLOOKUP": lookup(false),
		"HLOOKUP": lookup(true),
		"CONVERT": convertFunc,
	})
}

func index(e *eval, a []operand) operand {
	r := a[0].rng
	row, err := e.intArg(a[1])
	col := 0
	if err == noErr && given(a, 2) {
		col, err = e.intArg(a[2])
	}
	if err != noErr {
		return bad(err)
	}
	if len(a) < 3 {
		if r.height() == 1 {
			row, col = 1, row
		} else if r.width() == 1 {
			col = 1
		}
	}
	if row < 0 || col < 0 {
		return bad(ErrValue)
	}
	if row > r.height() || col > r.width() {
		return bad(ErrRef)
	}
	if !a[0].isRange {
		return a[0]
	}
	if row > 0 {
		r.R1 += row - 1
		r.R2 = r.R1
	}
	if col > 0 {
		r.C1 += col - 1
		r.C2 = r.C1
	}
	return rangeOp(r)
}

// position finds v among n values: kind 0 looks for the same value, 1 for the
// last one that is not greater, -1 for the last that is not smaller.
func position(v Value, n int, kind int, at func(i int) Value) (int, bool) {
	if kind == 0 {
		same := func(x Value) bool { return x.Kind == v.Kind && compare(x, v) == 0 }
		if v.Kind == Text && strings.ContainsAny(v.Str, "*?~") {
			re := wildcard("^", v.Str, "$")
			same = func(x Value) bool { return x.Kind == Text && re.MatchString(x.Str) }
		}
		for i := 0; i < n; i++ {
			if same(at(i)) {
				return i, true
			}
		}
		return 0, false
	}
	found := -1
	for i := 0; i < n; i++ {
		x := at(i)
		if x.Kind != v.Kind {
			continue
		}
		if d := compare(x, v); kind > 0 && d > 0 || kind < 0 && d < 0 {
			break
		}
		found = i
	}
	return found, found >= 0
}

func (e *eval) wanted(o operand) (Value, Err) {
	v := e.scalar(o)
	switch v.Kind {
	case Failed:
		return v, v.Err
	case Blank:
		return v, ErrNA
	}
	return v, noErr
}

func match(e *eval, a []operand) operand {
	v, err := e.wanted(a[0])
	if err != noErr {
		return bad(err)
	}
	r := a[1].rng
	if r.width() > 1 && r.height() > 1 {
		return bad(ErrNA)
	}
	kind := 1
	if given(a, 2) {
		f, err := e.num(a[2])
		if err != noErr {
			return bad(err)
		}
		kind = int(compare(numValue(f), numValue(0)))
	}
	i, ok := position(v, r.size(), kind, func(i int) Value {
		if !a[1].isRange {
			return a[1].v
		}
		if r.width() > 1 {
			return e.cell(r.C1+i, r.R1)
		}
		return e.cell(r.C1, r.R1+i)
	})
	if !ok {
		return bad(ErrNA)
	}
	return intOp(i + 1)
}

// lookup is VLOOKUP, or HLOOKUP with rows and columns exchanged.
func lookup(across bool) body {
	return func(e *eval, a []operand) operand {
		v, err := e.wanted(a[0])
		if err != noErr {
			return bad(err)
		}
		if !a[1].isRange {
			return bad(ErrValue)
		}
		r := a[1].rng
		n, err := e.intArg(a[2])
		if err != noErr {
			return bad(err)
		}
		kind := 1
		if given(a, 3) {
			near, err := e.logical(a[3])
			if err != noErr {
				return bad(err)
			}
			if !near {
				kind = 0
			}
		}
		deep, long := r.width(), r.height()
		if across {
			deep, long = long, deep
		}
		if n < 1 {
			return bad(ErrValue)
		}
		if n > deep {
			return bad(ErrRef)
		}
		cell := func(i, j int) (int, int) {
			if across {
				return r.C1 + i, r.R1 + j
			}
			return r.C1 + j, r.R1 + i
		}
		i, ok := position(v, long, kind, func(i int) Value { return e.cell(cell(i, 0)) })
		if !ok {
			return bad(ErrNA)
		}
		c, w := cell(i, n-1)
		return rangeOp(Range{c, w, c, w})
	}
}
