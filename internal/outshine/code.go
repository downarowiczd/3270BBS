package outshine

import (
	"math"
	"strings"
)

// sections splits a format code at its semicolons, leaving quoted ones.
func sections(code string) []string {
	var out []string
	from, quoted := 0, false
	for i := 0; i < len(code); i++ {
		switch {
		case code[i] == '"':
			quoted = !quoted
		case code[i] == '\\' && !quoted:
			i++
		case code[i] == ';' && !quoted:
			out = append(out, code[from:i])
			from = i + 1
		}
	}
	return append(out, code[from:])
}

// piece is a part of a format code: a literal text or one code character.
type piece struct {
	lit  bool
	text string
}

func pieces(code string) []piece {
	var out []piece
	r := []rune(code)
	for i := 0; i < len(r); i++ {
		switch r[i] {
		case '"':
			j := i + 1
			for j < len(r) && r[j] != '"' {
				j++
			}
			out = append(out, piece{true, string(r[i+1 : j])})
			i = j
		case '\\':
			if i++; i < len(r) {
				out = append(out, piece{true, string(r[i])})
			}
		case '_':
			i++
			out = append(out, piece{true, " "})
		case '*':
			i++
		case '[':
			j := i
			for j < len(r) && r[j] != ']' {
				j++
			}
			i = j
		default:
			out = append(out, piece{false, string(r[i])})
		}
	}
	return out
}

func isDateCode(ps []piece) bool {
	for _, p := range ps {
		if !p.lit && strings.ContainsAny(p.text, "yYmMdDhHsS") {
			return true
		}
	}
	return false
}

// formatCode shows a value the way TEXT does.
func formatCode(v Value, code string, o DateOrder) (string, Err) {
	if v.Kind == Text {
		if f, ok := textToNumber(v.Str, o); ok {
			v = numValue(f)
		} else {
			return v.Str, noErr
		}
	}
	if v.Kind == Logical {
		return v.text0(), noErr
	}
	n := v.Num
	if strings.EqualFold(code, "General") {
		return generalString(n), noErr
	}
	secs := sections(code)
	sec, minus := secs[0], n < 0
	switch {
	case n < 0 && len(secs) > 1:
		sec, minus, n = secs[1], false, -n
	case n == 0 && len(secs) > 2:
		sec = secs[2]
	}
	if strings.TrimSpace(sec) == "" {
		return generalString(n), noErr
	}
	ps := pieces(sec)
	if isDateCode(ps) {
		if !validSerial(n) || minus {
			return "", ErrNum
		}
		return dateCode(n, ps), noErr
	}
	return numberCode(math.Abs(n), minus, ps), noErr
}

func (v Value) text0() string { s, _ := v.text(); return s }

func dateCode(n float64, ps []piece) string {
	type run struct {
		c    byte // 0 for a literal
		text string
	}
	var runs []run
	half, seconds := false, false
	for i := 0; i < len(ps); i++ {
		if ps[i].lit {
			runs = append(runs, run{0, ps[i].text})
			continue
		}
		word := func(w string) bool {
			if i+len(w) > len(ps) {
				return false
			}
			for k := range w {
				if ps[i+k].lit || !strings.EqualFold(ps[i+k].text, w[k:k+1]) {
					return false
				}
			}
			return true
		}
		switch {
		case word("AM/PM"):
			runs, half = append(runs, run{'A', "AM/PM"}), true
			i += 4
			continue
		case word("A/P"):
			runs, half = append(runs, run{'A', "A/P"}), true
			i += 2
			continue
		}
		c := strings.ToLower(ps[i].text)
		if !strings.Contains("ymdhs", c) {
			runs = append(runs, run{0, ps[i].text})
			continue
		}
		j := i
		for j < len(ps) && !ps[j].lit && strings.EqualFold(ps[j].text, c) {
			j++
		}
		seconds = seconds || c == "s"
		runs = append(runs, run{c[0], strings.Repeat(c, j-i)})
		i = j - 1
	}
	// An m next to hours or seconds means minutes.
	near := func(i, step int) byte {
		for i += step; i >= 0 && i < len(runs); i += step {
			if runs[i].c != 0 && runs[i].c != 'A' {
				return runs[i].c
			}
		}
		return 0
	}
	for i := range runs {
		if runs[i].c == 'm' && len(runs[i].text) <= 2 && (near(i, -1) == 'h' || near(i, 1) == 's') {
			runs[i].c = 'M'
		}
	}
	day := math.Floor(n)
	total := (n - day) * 86400
	sec := int(math.Round(total))
	if !seconds {
		sec = int(math.Floor(total + 1e-4))
	}
	if sec >= 86400 {
		day, sec = day+1, 0
	}
	y, m, d := ymd(day)
	h := sec / 3600
	var b strings.Builder
	two := func(n, digits int) {
		if digits > 1 && n < 10 {
			b.WriteByte('0')
		}
		b.WriteString(itoa(n))
	}
	names := [...]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
	for _, r := range runs {
		k := len(r.text)
		switch r.c {
		case 0:
			b.WriteString(r.text)
		case 'A':
			s := [2]string{"AM", "PM"}
			if r.text == "A/P" {
				s = [2]string{"A", "P"}
			}
			b.WriteString(s[h/12])
		case 'y':
			if k <= 2 {
				two(y%100, 2)
			} else {
				b.WriteString(itoa(y))
			}
		case 'm':
			switch {
			case k <= 2:
				two(m, k)
			case k == 3:
				b.WriteString(months[m-1][:3])
			case k == 5:
				b.WriteString(months[m-1][:1])
			default:
				b.WriteString(months[m-1])
			}
		case 'd':
			switch {
			case k <= 2:
				two(d, k)
			case k == 3:
				b.WriteString(names[weekday(day)][:3])
			default:
				b.WriteString(names[weekday(day)])
			}
		case 'h':
			v := h
			if half {
				if v = h % 12; v == 0 {
					v = 12
				}
			}
			two(v, k)
		case 'M':
			two(sec/60%60, k)
		case 's':
			two(sec%60, k)
		}
	}
	return b.String()
}

// numberCode shows a number of 0 or more. The first run of digit places in a
// code is where the number goes; all other characters stand for themselves.
func numberCode(n float64, minus bool, ps []piece) string {
	digit := func(i int) bool { return i < len(ps) && !ps[i].lit && strings.Contains("0#?", ps[i].text) }
	is := func(i int, s string) bool { return i < len(ps) && !ps[i].lit && strings.EqualFold(ps[i].text, s) }
	from := 0
	for from < len(ps) && !digit(from) && !(is(from, ".") && digit(from+1)) {
		from++
	}
	if from == len(ps) {
		return literal(ps)
	}
	places, zeros, group3 := 0, 0, false
	to := from
	for ; digit(to) || is(to, ","); to++ {
		switch {
		case is(to, ","):
			group3 = true
		case is(to, "#") && zeros == 0:
			places++
		default:
			places++
			zeros++
		}
	}
	dec, decZeros := 0, 0
	if is(to, ".") {
		for to++; digit(to); to++ {
			if dec++; !is(to, "#") {
				decZeros = dec
			}
		}
	}
	for i := range ps {
		if is(i, "%") {
			n *= 100
		}
	}
	exp := ""
	if is(to, "E") && (is(to+1, "+") || is(to+1, "-")) && digit(to+2) {
		plus := is(to+1, "+")
		power, want := 0, 0
		for to += 2; digit(to); to++ {
			want++
		}
		if n != 0 {
			places = max(places, 1)
			power = int(math.Floor(math.Log10(n))) - places + 1
			if n = n / math.Pow(10, float64(power)); roundTo(n, dec) >= math.Pow(10, float64(places)) {
				n, power = n/10, power+1
			}
		}
		exp = "E"
		if power < 0 {
			exp += "-"
		} else if plus {
			exp += "+"
		}
		e := itoa(max(power, -power))
		exp += strings.Repeat("0", max(0, want-len(e))) + e
	}
	whole, frac, _ := strings.Cut(fixed(n, dec), ".")
	for len(frac) > decZeros && frac[len(frac)-1] == '0' {
		frac = frac[:len(frac)-1]
	}
	if whole == "0" {
		whole = ""
	}
	whole = strings.Repeat("0", max(0, zeros-len(whole))) + whole
	if group3 {
		whole = group(whole)
	}
	s := whole
	if frac != "" {
		s += "." + frac
	}
	if minus && strings.Trim(s, "0.,") != "" {
		s = "-" + literal(ps[:from]) + s
	} else {
		s = literal(ps[:from]) + s
	}
	return s + exp + literal(ps[to:])
}

func literal(ps []piece) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.text)
	}
	return b.String()
}
