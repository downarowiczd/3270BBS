// Package calc evaluates the expressions of the TSO command CALC.
package calc

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

type parser struct {
	s     string
	i     int
	depth int
}

// Eval calculates an expression with + - * / ^ and %, parentheses, the
// constants PI and E and the common functions. A percentage after + or -
// refers to the left side: 200-10% is 180.
func Eval(s string) (float64, error) {
	p := &parser{s: strings.ToUpper(strings.ReplaceAll(s, " ", ""))}
	v, _, err := p.sum()
	if err == nil && p.i < len(p.s) {
		err = fmt.Errorf("unexpected %q", p.s[p.i:])
	}
	if err == nil && (math.IsNaN(v) || math.IsInf(v, 0)) {
		err = errors.New("result out of range")
	}
	return v, err
}

func (p *parser) accept(chars string) byte {
	if p.i < len(p.s) && strings.IndexByte(chars, p.s[p.i]) >= 0 {
		p.i++
		return p.s[p.i-1]
	}
	return 0
}

func (p *parser) sum() (float64, bool, error) {
	v, percent, err := p.product()
	for err == nil {
		op := p.accept("+-")
		if op == 0 {
			break
		}
		if percent {
			v, percent = v/100, false
		}
		r, pc, e := p.product()
		if pc {
			r = v * r / 100
		}
		if err = e; op == '+' {
			v += r
		} else {
			v -= r
		}
	}
	if percent {
		v /= 100
	}
	return v, false, err
}

// product returns true if the value is a lone percentage, still undivided.
func (p *parser) product() (float64, bool, error) {
	v, percent, err := p.unary()
	for err == nil {
		op := p.accept("*/%")
		if op == 0 {
			break
		}
		if percent {
			v, percent = v/100, false
		}
		r, pc, e := p.unary()
		if e != nil {
			return 0, false, e
		}
		if pc {
			r /= 100
		}
		if op == '*' {
			v *= r
			continue
		}
		if r == 0 {
			return 0, false, errors.New("division by zero")
		}
		if op == '/' {
			v /= r
		} else {
			v = math.Mod(v, r)
		}
	}
	return v, percent, err
}

func (p *parser) unary() (float64, bool, error) {
	switch p.accept("+-") {
	case '-':
		v, pc, err := p.unary()
		return -v, pc, err
	case '+':
		return p.unary()
	}
	v, err := p.atom()
	if err == nil && p.accept("^") != 0 {
		r, _, e := p.unary()
		v, err = math.Pow(v, r), e
	}
	// A percent sign before an operand is the remainder.
	if err == nil && p.i < len(p.s) && p.s[p.i] == '%' && (p.i+1 == len(p.s) || strings.IndexByte("+-*/)%", p.s[p.i+1]) >= 0) {
		p.i++
		return v, true, nil
	}
	return v, false, err
}

var functions = map[string]func(float64) float64{"SQRT": math.Sqrt, "SIN": math.Sin, "COS": math.Cos, "TAN": math.Tan,
	"LOG": math.Log10, "LN": math.Log, "ABS": math.Abs, "EXP": math.Exp}

func (p *parser) atom() (float64, error) {
	if p.accept("(") != 0 {
		if p.depth++; p.depth > 100 {
			return 0, errors.New("too many parentheses")
		}
		v, _, err := p.sum()
		if err == nil && p.accept(")") == 0 {
			err = errors.New("missing )")
		}
		p.depth--
		return v, err
	}
	start := p.i
	for p.i < len(p.s) && (p.s[p.i] == '.' || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
		p.i++
	}
	if p.i > start {
		if rest := p.s[p.i:]; len(rest) > 1 && rest[0] == 'E' && strings.IndexByte("+-0123456789", rest[1]) >= 0 {
			j := p.i + 2
			for j < len(p.s) && p.s[j] >= '0' && p.s[j] <= '9' {
				j++
			}
			if v, err := strconv.ParseFloat(p.s[start:j], 64); err == nil {
				p.i = j
				return v, nil
			}
		}
		v, err := strconv.ParseFloat(p.s[start:p.i], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid number %s", p.s[start:p.i])
		}
		return v, nil
	}
	for p.i < len(p.s) && unicode.IsLetter(rune(p.s[p.i])) {
		p.i++
	}
	switch name := p.s[start:p.i]; name {
	case "":
		return 0, errors.New("invalid expression")
	case "PI":
		return math.Pi, nil
	case "E":
		return math.E, nil
	default:
		f := functions[name]
		if f == nil {
			return 0, fmt.Errorf("unknown name %s", name)
		}
		v, err := p.atom()
		if err == nil && (name == "SQRT" && v < 0 || (name == "LOG" || name == "LN") && v <= 0) {
			err = errors.New("argument out of range")
		}
		if err != nil {
			return 0, err
		}
		return f(v), nil
	}
}
