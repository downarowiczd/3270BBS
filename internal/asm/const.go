package asm

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// constant is one operand of DC or DS, or a literal.
type constant struct {
	dup    int
	kind   byte
	size   int  // bytes of a value, the first if they differ
	fixed  bool // the length was given
	values []string
	sizes  []int
	paren  bool // the values are addresses
	text   string
}

var natural = map[byte][2]int{ // length and alignment
	'F': {4, 4}, 'H': {2, 2}, 'A': {4, 4}, 'V': {4, 4}, 'Y': {2, 2}, 'S': {2, 2}, 'D': {8, 8}, 'E': {4, 4}, 'L': {16, 8},
	'C': {0, 1}, 'X': {0, 1}, 'B': {0, 1}, 'P': {0, 1}, 'Z': {0, 1},
}

func (c constant) align() int {
	if c.fixed {
		return 1
	}
	return natural[c.kind][1]
}

// length of all values together.
func (c constant) length() int {
	if len(c.values) == 0 {
		return c.dup * c.size
	}
	n := 0
	for _, s := range c.sizes {
		n += s
	}
	return c.dup * n
}

// constant reads an operand such as 2FL3'1,2' or A(X).
func (p *scanner) constant(storage bool) (c constant, err error) {
	from := p.at
	defer func() { c.text = p.s[from:p.at] }()
	c.dup = 1
	if isDigit(p.peek()) || p.peek() == '(' {
		v, err := p.term()
		if err != nil {
			return c, err
		}
		if v.sect != nil || v.n < 0 {
			return c, bad("invalid duplication factor")
		}
		c.dup = v.n
	}
	c.kind = strings.ToUpper(string(p.peek()))[0]
	std, ok := natural[c.kind]
	if !ok {
		if p.at >= len(p.s) {
			return c, bad("constant expected")
		}
		return c, bad("unknown constant type %c", c.kind)
	}
	p.at++
	c.size = std[0]
	if p.peek() == 'L' || p.peek() == 'l' {
		p.at++
		v, err := p.term()
		if err != nil {
			return c, err
		}
		if c.fixed, c.size = true, v.n; v.sect != nil || v.n < 0 || v.n > 65535 || v.n == 0 && !storage {
			return c, bad("invalid length")
		}
		if natural[c.kind][0] > 0 && c.size > 8 && c.kind != 'L' {
			return c, bad("length %d is too long for type %c", c.size, c.kind)
		}
	}
	switch p.peek() {
	case '\'':
		text, err := p.quoted()
		if err != nil {
			return c, err
		}
		if c.kind == 'C' {
			c.values = []string{strings.ReplaceAll(text, "&&", "&")}
			break
		}
		for _, v := range strings.Split(text, ",") {
			c.values = append(c.values, strings.ReplaceAll(v, " ", ""))
		}
	case '(':
		depth := 0
		start := p.at
		for ; p.at < len(p.s); p.at++ {
			switch p.s[p.at] {
			case '(':
				depth++
			case ')':
				depth--
			case '\'':
				p.at = quoteEnd(p.s, p.at)
			}
			if depth == 0 {
				break
			}
		}
		if p.at >= len(p.s) {
			p.at = len(p.s)
			return c, bad("unterminated address constant: missing ')'")
		}
		c.values, c.paren = split(p.s[start+1:p.at]), true
		p.at++
	default:
		if !storage {
			return c, bad("DC %c has no value", c.kind)
		}
		if c.size == 0 && !c.fixed {
			c.size = 1
		}
		return c, nil
	}
	if addr := strings.IndexByte("AVYS", c.kind) >= 0; addr != c.paren {
		return c, bad("type %c needs its value in %s", c.kind, map[bool]string{true: "parentheses", false: "quotes"}[addr])
	}
	for _, v := range c.values {
		n := c.size
		if n == 0 && !c.fixed {
			n = max(1, valueSize(c.kind, v))
		}
		c.sizes = append(c.sizes, n)
	}
	c.size = c.sizes[0]
	return c, nil
}

// valueSize is the length that a value needs.
func valueSize(kind byte, v string) int {
	switch kind {
	case 'X':
		return (len(v) + 1) / 2
	case 'B':
		return (len(v) + 7) / 8
	case 'P':
		return len(strings.Map(digitsOnly, v))/2 + 1
	case 'Z':
		return len(strings.Map(digitsOnly, v))
	}
	return len([]rune(v))
}

func digitsOnly(r rune) rune {
	if r >= '0' && r <= '9' {
		return r
	}
	return -1
}

// literal reads "=" and a constant, and puts it into the pool.
func (p *scanner) literal() (constant, error) {
	p.at++
	c, err := p.constant(false)
	if err != nil {
		return c, err
	}
	if c.dup == 0 || c.length() > 256 {
		return c, bad("invalid literal =%s", c.text)
	}
	return c, nil
}

// bytes encodes a constant whose first byte is at p.a.loc().
func (a *assembler) bytes(c constant) ([]byte, error) {
	if n := c.length(); n > storage {
		return nil, bad("DC duplication factor %d exceeds available storage (%d bytes)", c.dup, storage)
	}
	if len(c.values) == 0 {
		return make([]byte, c.length()), nil
	}
	var one []byte
	for i, v := range c.values {
		b, err := a.encode(c.kind, v, c.sizes[i])
		if err != nil {
			return nil, err
		}
		one = append(one, b...)
	}
	out := make([]byte, 0, c.dup*len(one))
	for range c.dup {
		out = append(out, one...)
	}
	return out, nil
}

// fit makes b size bytes long. Numbers keep their right end.
func fit(b []byte, size int, left bool, pad byte) []byte {
	for len(b) < size {
		if left {
			b = append(b, pad)
		} else {
			b = append([]byte{pad}, b...)
		}
	}
	if left {
		return b[:size]
	}
	return b[len(b)-size:]
}

func (a *assembler) encode(kind byte, v string, size int) ([]byte, error) {
	wrong := bad("invalid value %c'%s'", kind, v)
	switch kind {
	case 'C':
		return fit(encode(v), size, true, 0x40), nil
	case 'X':
		if len(v)%2 == 1 {
			v = "0" + v
		}
		b, err := hex.DecodeString(v)
		if err != nil {
			return nil, wrong
		}
		return fit(b, size, false, 0), nil
	case 'B':
		n := new(big.Int)
		if _, ok := n.SetString(v, 2); !ok {
			return nil, wrong
		}
		return fit(n.FillBytes(make([]byte, (len(v)+7)/8)), size, false, 0), nil
	case 'P', 'Z':
		minus := strings.HasPrefix(v, "-")
		digits := strings.Replace(strings.TrimLeft(v, "+-"), ".", "", 1)
		if digits == "" || strings.Map(digitsOnly, digits) != digits {
			return nil, wrong
		}
		if kind == 'Z' {
			b := make([]byte, len(digits))
			for i := range digits {
				b[i] = digits[i] - '0' | 0xF0
			}
			b = fit(b, size, false, 0xF0)
			sign := byte(0xC0)
			if minus {
				sign = 0xD0
			}
			b[len(b)-1] = b[len(b)-1]&15 | sign
			return b, nil
		}
		sign := "C"
		if minus {
			sign = "D"
		}
		if digits += sign; len(digits)%2 == 1 {
			digits = "0" + digits
		}
		b, _ := hex.DecodeString(digits)
		return fit(b, size, false, 0), nil
	case 'F', 'H':
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || math.Abs(f) > 1<<62 {
				return nil, wrong
			}
			n = int64(math.Round(f))
		}
		if bits := size*8 - 1; bits < 63 && (n >= 1<<(bits+1) || n < -1<<bits) {
			return nil, bad("%s does not fit %c constant", v, kind)
		}
		return fit(binary.BigEndian.AppendUint64(nil, uint64(n)), size, false, 0), nil
	case 'E', 'D', 'L':
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, wrong
		}
		return fit(hexFloat(f), size, true, 0), nil
	}
	p := scanner{a: a, s: v}
	w, err := p.expr()
	if err == nil && p.at < len(v) {
		if kind != 'S' {
			return nil, bad("unexpected %q in %c(%s)", v[p.at:], kind, v)
		}
	}
	if err != nil {
		return nil, err
	}
	if kind == 'S' {
		ad, err := a.address(v, subBase)
		if err != nil {
			return nil, err
		}
		return []byte{ad.base<<4 | byte(ad.disp>>8), byte(ad.disp)}, nil
	}
	return fit(binary.BigEndian.AppendUint64(nil, uint64(int64(w.n))), size, false, 0), nil
}

// hexFloat is a long number in the floating point of the 360.
func hexFloat(f float64) []byte {
	b := make([]byte, 8)
	if f == 0 {
		return b
	}
	sign := byte(0)
	if f < 0 {
		sign, f = 0x80, -f
	}
	e := 64
	for f >= 1 {
		f, e = f/16, e+1
	}
	for f < 1.0/16 {
		f, e = f*16, e-1
	}
	binary.BigEndian.PutUint64(b, uint64(math.Round(f*(1<<56))))
	b[0] = sign | byte(e&127)
	return b
}
