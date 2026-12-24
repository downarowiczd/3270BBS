package asm

import (
	"fmt"
	"strconv"
	"strings"
)

// value is a number, or an address in a section.
type value struct {
	n    int
	sect *section // nil for a plain number
	size int      // the length attribute
}

// asmError is found in the source.
type asmError string

func (e asmError) Error() string { return string(e) }

func bad(f string, a ...any) error { return asmError(fmt.Sprintf(f, a...)) }

// scanner reads an operand.
type scanner struct {
	a  *assembler
	s  string
	at int
}

func (p *scanner) peek() byte {
	if p.at < len(p.s) {
		return p.s[p.at]
	}
	return 0
}

func (p *scanner) take(c byte) bool {
	if p.peek() == c {
		p.at++
		return true
	}
	return false
}

func isLetter(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '@' || c == '#' || c == '$' || c == '_'
}
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (p *scanner) name() string {
	from := p.at
	for p.at < len(p.s) && (isLetter(p.s[p.at]) || p.at > from && isDigit(p.s[p.at])) {
		p.at++
	}
	return p.s[from:p.at]
}

// quoted reads a string in quotes; a quote in it is doubled.
func (p *scanner) quoted() (string, error) {
	if !p.take('\'') {
		return "", bad("quote expected")
	}
	var b strings.Builder
	for p.at < len(p.s) {
		c := p.s[p.at]
		p.at++
		if c == '\'' && !p.take('\'') {
			return b.String(), nil
		}
		b.WriteByte(c)
	}
	return "", bad("unterminated string constant")
}

// expr reads a sum.
func (p *scanner) expr() (value, error) {
	v, err := p.product()
	for err == nil && (p.peek() == '+' || p.peek() == '-') {
		minus := p.peek() == '-'
		p.at++
		var w value
		if w, err = p.product(); err != nil {
			break
		}
		if !minus {
			if v.sect != nil && w.sect != nil {
				return v, bad("two addresses cannot be added")
			}
			if v.sect == nil {
				v.sect = w.sect
			}
			v.n += w.n
			continue
		}
		switch {
		case w.sect == nil:
		case v.sect == w.sect || v.sect != nil && !v.sect.dummy && !w.sect.dummy:
			v.sect = nil
		default:
			return v, bad("an address cannot be subtracted here")
		}
		v.n -= w.n
	}
	return v, err
}

func (p *scanner) product() (value, error) {
	v, err := p.term()
	for err == nil && (p.peek() == '*' || p.peek() == '/') {
		divide := p.peek() == '/'
		p.at++
		var w value
		if w, err = p.term(); err != nil {
			break
		}
		if v.sect != nil || w.sect != nil {
			return v, bad("an address cannot be multiplied")
		}
		n := int64(v.n)
		switch {
		case !divide:
			n *= int64(w.n)
		case w.n == 0:
			n = 0
		default:
			n /= int64(w.n)
		}
		if n > 1<<40 || n < -1<<40 {
			return v, bad("number too large")
		}
		v.n = int(n)
	}
	return v, err
}

func (p *scanner) term() (value, error) {
	c := p.peek()
	switch {
	case c == '-' || c == '+':
		p.at++
		v, err := p.term()
		if err == nil && c == '-' {
			if v.sect != nil {
				err = bad("an address cannot be negative")
			}
			v.n = -v.n
		}
		return v, err
	case c == '(':
		p.at++
		v, err := p.expr()
		if err == nil && !p.take(')') {
			err = bad("')' expected")
		}
		return v, err
	case c == '=':
		c, err := p.literal()
		if err != nil {
			return value{}, err
		}
		return p.a.literal(c), nil
	case c == '*':
		p.at++
		return value{p.a.loc(), p.a.sect, 1}, nil
	case isDigit(c):
		from := p.at
		for isDigit(p.peek()) {
			p.at++
		}
		n, err := strconv.ParseInt(p.s[from:p.at], 10, 64)
		if err != nil || n > 1<<32-1 {
			return value{}, bad("number too large: %s", p.s[from:p.at])
		}
		return value{n: int(n), size: 1}, nil
	case !isLetter(c):
		if c == 0 {
			return value{}, bad("operand missing")
		}
		return value{}, bad("unexpected %q in operand", string(c))
	}
	name := p.name()
	up := strings.ToUpper(name)
	if p.peek() != '\'' {
		return p.a.symbol(up)
	}
	if up == "L" {
		p.at++
		if p.take('*') {
			return value{n: 1, size: 1}, nil
		}
		if p.peek() == '=' {
			c, err := p.literal()
			return value{n: c.size, size: 1}, err
		}
		v, err := p.a.symbol(strings.ToUpper(p.name()))
		return value{n: v.size, size: 1}, err
	}
	text, err := p.quoted()
	if err != nil {
		return value{}, err
	}
	n := uint64(0)
	switch up {
	case "X":
		n, err = strconv.ParseUint(text, 16, 32)
	case "B":
		n, err = strconv.ParseUint(text, 2, 32)
	case "C":
		b := encode(text)
		if len(b) == 0 || len(b) > 4 {
			return value{}, bad("invalid character constant C'%s'", text)
		}
		for _, c := range b {
			n = n<<8 | uint64(c)
		}
	default:
		return value{}, bad("invalid constant %s'%s'", name, text)
	}
	if err != nil {
		return value{}, bad("invalid constant %s'%s'", name, text)
	}
	return value{n: int(n), size: 1}, nil
}

// number reads a whole operand that is not an address.
func (a *assembler) number(s string) (int, error) {
	p := scanner{a: a, s: s}
	v, err := p.expr()
	if err == nil && p.at < len(s) {
		err = bad("unexpected %q in operand %s", s[p.at:], s)
	}
	if err == nil && v.sect != nil {
		err = bad("%s must not be an address", s)
	}
	return v.n, err
}

// split separates operands at the commas.
func split(s string) []string {
	var out []string
	depth, from := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '\'':
			i = quoteEnd(s, i)
		case ',':
			if depth <= 0 {
				out = append(out, s[from:i])
				from = i + 1
			}
		}
	}
	return append(out, s[from:])
}

// quoteEnd returns the index of the last character that belongs to the quote
// at i: the quote itself when it is that of a length attribute.
func quoteEnd(s string, i int) int {
	if i > 0 && (s[i-1] == 'L' || s[i-1] == 'l') && (i == 1 || !isLetter(s[i-2]) && !isDigit(s[i-2])) &&
		i+1 < len(s) && (isLetter(s[i+1]) || s[i+1] == '*' || s[i+1] == '=') {
		return i
	}
	for j := i + 1; j < len(s); j++ {
		if s[j] == '\'' {
			if j+1 < len(s) && s[j+1] == '\'' {
				j++
				continue
			}
			return j
		}
	}
	return len(s)
}
