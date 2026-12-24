package basic

import (
	"slices"
	"strings"
)

// expr is a compiled expression.
type expr func(*vm) Value

// parser compiles the tokens of one line.
type parser struct {
	c    *compiler
	toks []token
	at   int
	deep int

	paren    []string // the parameter of the DEF FN that is being read
	constant bool     // the expression just read holds only literals
}

func (p *parser) peek() token { return p.toks[p.at] }

func (p *parser) next() token {
	t := p.toks[p.at]
	if t.kind != tEnd {
		p.at++
	}
	return t
}

func (p *parser) isOp(op string) bool {
	t := p.peek()
	return t.kind == tOp && t.text == op
}

func (p *parser) isWord(w ...string) bool {
	t := p.peek()
	return t.kind == tName && slices.Contains(w, t.text)
}

// op takes an operator if it is next.
func (p *parser) op(op string) bool {
	if p.isOp(op) {
		p.at++
		return true
	}
	return false
}

func (p *parser) word(w string) bool {
	if p.isWord(w) {
		p.at++
		return true
	}
	return false
}

func fail(msg string) { panic(Error(msg)) }

func (p *parser) want(op, msg string) {
	if !p.op(op) {
		fail(msg)
	}
}

var keywords = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`PRINT INPUT LET IF THEN ELSE ELSEIF END ENDIF GOTO GOSUB RETURN FOR TO STEP NEXT WHILE WEND SELECT CASE DIM REM CLS
		COMMON CHAIN OPEN CLOSE ON DEF OPTION BASE AS OUTPUT APPEND INDEXED PUT GET DELETE RESET KEY REC STOP AND OR NOT MOD COLOR`) {
		keywords[k] = true
	}
}

// isKeyword reports a word that cannot be a variable, not even with a suffix.
func isKeyword(name string) bool { return keywords[strings.TrimRight(name, "$%!#")] }

// noArgs are the functions that can be written without parentheses.
var noArgs = map[string]bool{"PI": true, "RND": true, "TIME$": true, "DATE$": true, "TIMER": true, "HOUR": true, "MINUTE": true, "SECOND": true,
	"YEAR": true, "MONTH": true, "DAY": true}

// variable checks that a name can be a variable.
func variable(t token) string {
	if t.kind != tName {
		fail("EXPECTED VARIABLE NAME")
	}
	if _, ok := functions[t.text]; ok {
		fail(t.text + " IS A BUILT-IN FUNCTION - RENAME VARIABLE")
	}
	if isKeyword(t.text) || strings.HasPrefix(t.text, "FN") {
		fail("EXPECTED VARIABLE NAME")
	}
	return t.text
}

func (p *parser) expr() expr { return p.level(0) }

// The operators from the loosest to the tightest; NOT and the unary signs
// stand between them.
var levels = [][]string{{"OR"}, {"AND"}, {"NOT"}, {"=", "<>", "<", ">", "<=", ">="}, {"+", "-"}, {"*", "/", "MOD"}}

func (p *parser) level(n int) expr {
	if p.deep++; p.deep > 500 {
		fail("EXPRESSION TOO COMPLEX")
	}
	defer func() { p.deep-- }()
	if n == len(levels) {
		return p.sign()
	}
	if levels[n][0] == "NOT" {
		if p.word("NOT") {
			x := p.level(n)
			return func(m *vm) Value { return truth(!x(m).isTrue()) }
		}
		return p.level(n + 1)
	}
	x := p.level(n + 1)
	for {
		t := p.peek()
		if t.kind != tOp && t.kind != tName || !slices.Contains(levels[n], t.text) {
			return x
		}
		p.at++
		a, was, op := x, p.constant, t.text
		y := p.level(n + 1)
		p.constant = p.constant && was
		switch op { // the common ones without a detour
		case "+":
			x = func(m *vm) Value {
				a, b := a(m), y(m)
				if !a.Str && !b.Str {
					return finite(a.N + b.N)
				}
				return binary("+", a, b)
			}
		case "-":
			x = func(m *vm) Value { a, b := a(m), y(m); return finite(a.num() - b.num()) }
		case "*":
			x = func(m *vm) Value { a, b := a(m), y(m); return finite(a.num() * b.num()) }
		default:
			x = func(m *vm) Value { a := a(m); return binary(op, a, y(m)) }
		}
		x = p.fold(x)
	}
}

// fold works a constant expression out once. One that fails is left as it is,
// so that the error comes when the line runs.
func (p *parser) fold(x expr) (out expr) {
	if !p.constant {
		return x
	}
	defer func() {
		if recover() != nil {
			out = x
		}
	}()
	v := x(nil)
	return func(*vm) Value { return v }
}

func (p *parser) sign() expr {
	if p.op("-") {
		x := p.sign()
		return p.fold(func(m *vm) Value { return num(-x(m).num()) })
	}
	if p.op("+") {
		x := p.sign()
		return p.fold(func(m *vm) Value { return num(x(m).num()) })
	}
	x := p.primary()
	if !p.op("^") {
		return x
	}
	was := p.constant
	y := p.sign() // to the right, and 2^-3 is allowed
	p.constant = p.constant && was
	return p.fold(func(m *vm) Value { a := x(m); return binary("^", a, y(m)) })
}

// startsValue reports whether an expression can begin here.
func (p *parser) startsValue() bool {
	t := p.peek()
	switch t.kind {
	case tNumber, tString, tData:
		return true
	case tName:
		return t.text == "NOT" || !isKeyword(t.text)
	}
	return t.kind == tOp && (t.text == "(" || t.text == "-" || t.text == "+")
}

func (p *parser) primary() expr {
	t := p.next()
	p.constant = t.kind == tNumber || t.kind == tString
	switch t.kind {
	case tNumber:
		v := num(t.num)
		return func(*vm) Value { return v }
	case tString:
		v := Value{S: t.text, Str: true}
		return func(*vm) Value { return v }
	case tOp:
		if t.text == "(" {
			x := p.level(0)
			p.want(")", "MISSING )")
			return x
		}
	case tName:
		return p.named(t)
	}
	panic(errSyntax)
}

func (p *parser) args(end string) []expr {
	var out []expr
	constant := true
	for !p.isOp(end) {
		if len(out) > 0 && !p.op(",") {
			break
		}
		out = append(out, p.level(0))
		constant = constant && p.constant
	}
	p.want(end, "MISSING "+end)
	p.constant = constant
	return out
}

func (p *parser) named(t token) expr {
	name := t.text
	if i := slices.Index(p.paren, name); i >= 0 && !p.isOp("(") && !p.isOp("{") {
		return func(m *vm) Value { return m.params[len(m.params)-1] }
	}
	if strings.HasPrefix(name, "FN") && len(name) > 2 {
		p.want("(", "EXPECTED ( AFTER "+name)
		a := p.args(")")
		p.constant = false
		return func(m *vm) Value { return m.call(name, a) }
	}
	if name == "EVAL" && p.isOp("(") {
		p.at++
		a := p.args(")")
		p.constant = false
		if len(a) != 1 {
			fail("EVAL REQUIRES STRING ARGUMENT")
		}
		return func(m *vm) Value { return m.eval(a[0](m)) }
	}
	if f, ok := functions[name]; ok {
		var a []expr
		if !p.op("(") {
			if !noArgs[name] {
				fail("EXPECTED ( AFTER " + name)
			}
			if name == "RND" {
				one := num(1)
				a = []expr{func(*vm) Value { return one }}
			}
			p.constant = false
		} else {
			a = p.args(")")
		}
		if len(a) < f.min || len(a) > f.max {
			fail(name + " REQUIRES " + f.count())
		}
		p.constant = p.constant && f.pure
		if len(a) == 1 {
			x := a[0]
			return p.fold(func(m *vm) Value { v := [1]Value{x(m)}; return f.do(m, v[:]) })
		}
		return p.fold(func(m *vm) Value {
			v := make([]Value, len(a))
			for i, x := range a {
				v[i] = x(m)
			}
			return f.do(m, v)
		})
	}
	if isKeyword(name) {
		panic(errSyntax)
	}
	p.constant = false
	switch {
	case p.op("("):
		a := p.args(")")
		return func(m *vm) Value { return *m.cell(name, a) }
	case p.op("{"):
		k := p.key()
		return func(m *vm) Value { return m.lookup(name, k(m).text()) }
	}
	i := p.c.slot(name)
	return func(m *vm) Value { return m.vars[i] }
}

func (p *parser) key() expr {
	if p.isOp("}") {
		fail("EXPECTED KEY IN {}")
	}
	k := p.level(0)
	p.want("}", "MISSING }")
	return k
}

// target is a place that takes a value: a variable or an element.
type target func(*vm, Value)

func (p *parser) target() target {
	name := variable(p.next())
	switch {
	case p.op("("):
		a := p.args(")")
		return func(m *vm, v Value) {
			c := m.cell(name, a)
			v = coerce(name, v)
			m.charge(len(v.S) - len(c.S))
			*c = v
		}
	case p.op("{"):
		k := p.key()
		return func(m *vm, v Value) { m.table(name, true).set(m, k(m).text(), coerce(name, v)) }
	}
	return p.simple(name)
}

func (p *parser) simple(name string) target {
	i := p.c.slot(name)
	whole := strings.HasSuffix(name, "%")
	return func(m *vm, v Value) {
		if whole {
			v = coerce(name, v)
		}
		c := &m.vars[i]
		if v.Str || c.Str {
			m.charge(len(v.S) - len(c.S))
		}
		*c = v
	}
}

// coerce drops the fraction of a value for a name that ends in %.
func coerce(name string, v Value) Value {
	if !v.Str && strings.HasSuffix(name, "%") {
		v.N = float64(toInt(v.N))
	}
	return v
}
