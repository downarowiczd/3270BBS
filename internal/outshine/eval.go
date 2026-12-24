package outshine

import (
	"math"
	"strings"
	"unicode/utf8"
)

// function is one worksheet function.
type function struct {
	name     string
	cat      int
	min, max int
	syntax   string
	desc     string
	args     []argHelp
	example  string
	notes    []string
	fn       func(*eval, []operand) operand
}

type argHelp struct{ name, desc string }

var categories = [...]string{"Math", "Statistics", "Finance", "Date and time", "Logic", "Text", "Lookup", "Units"}

// functions finds a function by its name.
var functions = byName()

func byName() map[string]*function {
	m := make(map[string]*function, len(catalogue))
	for i := range catalogue {
		m[catalogue[i].name] = &catalogue[i]
	}
	return m
}

// operand is an argument or a result: a value, or a range of cells.
type operand struct {
	v       Value
	rng     Range
	isRange bool
	missing bool
}

func val(v Value) operand        { return operand{v: v} }
func num(f float64) operand      { return operand{v: numValue(f)} }
func str(s string) operand       { return operand{v: textValue(s)} }
func boolean(b bool) operand     { return operand{v: boolValue(b)} }
func bad(e Err) operand          { return operand{v: errValue(e)} }
func rangeOp(r Range) operand    { return operand{rng: r, isRange: true} }
func intOp(n int) operand        { return num(float64(n)) }
func one(r Range) bool           { return r.C1 == r.C2 && r.R1 == r.R2 }
func (e *eval) order() DateOrder { return e.sh.Order }

// eval calculates one formula of a sheet.
type eval struct{ sh *Sheet }

func (e *eval) cell(col, row int) Value {
	e.sh.work++
	if c := e.sh.cells[key(col, row)]; c != nil {
		return c.value
	}
	return Value{}
}

// scalar is an operand's one value; a range of more cells has none.
func (e *eval) scalar(o operand) Value {
	if !o.isRange {
		return o.v
	}
	if one(o.rng) {
		return e.cell(o.rng.C1, o.rng.R1)
	}
	return errValue(ErrValue)
}

func (e *eval) num(o operand) (float64, Err) { return e.scalar(o).num(e.order()) }

// intArg is a number cut down to a whole one.
func (e *eval) intArg(o operand) (int, Err) {
	f, err := e.num(o)
	if err != noErr {
		return 0, err
	}
	if math.Abs(f) > 1e9 {
		return 0, ErrNum
	}
	return int(math.Trunc(f)), noErr
}

func (e *eval) text(o operand) (string, Err)  { return e.scalar(o).text() }
func (e *eval) logical(o operand) (bool, Err) { return e.scalar(o).logical() }

// given says whether argument i is there and not left out.
func given(a []operand, i int) bool { return i < len(a) && !a[i].missing }

// each visits the filled cells of a range by rows; see returns false to stop.
func (e *eval) each(r Range, see func(col, row int, v Value) bool) {
	if r.size() > 4*len(e.sh.cells) {
		for _, k := range e.sh.sorted() {
			c, w := k.cell()
			if c >= r.C1 && c <= r.C2 && w >= r.R1 && w <= r.R2 && !see(c, w, e.cell(c, w)) {
				return
			}
		}
		e.sh.work += len(e.sh.cells)
		return
	}
	for w := r.R1; w <= r.R2; w++ {
		for c := r.C1; c <= r.C2; c++ {
			e.sh.work++
			if e.sh.cells[key(c, w)] == nil {
				continue
			}
			if !see(c, w, e.cell(c, w)) {
				return
			}
		}
	}
}

// nums collects the numbers of the arguments. In ranges only number cells
// count; a value given directly is turned into a number.
func (e *eval) nums(args []operand) ([]float64, Err) {
	var out []float64
	for _, a := range args {
		if a.missing {
			continue
		}
		if !a.isRange {
			f, err := a.v.num(e.order())
			if err != noErr {
				return nil, err
			}
			out = append(out, f)
			continue
		}
		var bad Err
		e.each(a.rng, func(_, _ int, v Value) bool {
			switch v.Kind {
			case Number:
				out = append(out, v.Num)
			case Failed:
				bad = v.Err
				return false
			}
			return true
		})
		if bad != noErr {
			return nil, bad
		}
	}
	return out, noErr
}

func (e *eval) run(n *node) operand {
	switch n.kind {
	case nodeRef:
		return rangeOp(rangeOf(n.ref, n.ref))
	case nodeRange:
		return rangeOp(rangeOf(n.ref, n.b))
	case nodeMissing:
		return operand{missing: true}
	case nodePlus:
		f, err := e.num(e.run(n.kids[0]))
		if err != noErr {
			return bad(err)
		}
		return num(f)
	case nodeNeg, nodePct:
		f, err := e.num(e.run(n.kids[0]))
		if err != noErr {
			return bad(err)
		}
		if n.kind == nodePct {
			return num(f / 100)
		}
		return num(-f)
	case nodeOp:
		return e.binary(n.op, e.scalar(e.run(n.kids[0])), e.scalar(e.run(n.kids[1])))
	case nodeCall:
		args := make([]operand, len(n.kids))
		for i, k := range n.kids {
			args[i] = e.run(k)
		}
		return n.fn.fn(e, args)
	}
	return val(n.val)
}

// result is what a formula's cell shows.
func (e *eval) result(n *node) Value {
	v := e.scalar(e.run(n))
	if v.Kind == Blank {
		return Value{Kind: Number}
	}
	return v
}

func (e *eval) binary(op string, a, b Value) operand {
	if a.Kind == Failed {
		return val(a)
	}
	if b.Kind == Failed {
		return val(b)
	}
	switch op {
	case "&":
		s, _ := a.text()
		t, _ := b.text()
		if utf8.RuneCountInString(s)+utf8.RuneCountInString(t) > maxText {
			return bad(ErrValue)
		}
		return str(s + t)
	case "=":
		return boolean(compare(a, b) == 0)
	case "<>":
		return boolean(compare(a, b) != 0)
	case "<":
		return boolean(compare(a, b) < 0)
	case ">":
		return boolean(compare(a, b) > 0)
	case "<=":
		return boolean(compare(a, b) <= 0)
	case ">=":
		return boolean(compare(a, b) >= 0)
	}
	x, err := a.num(e.order())
	if err != noErr {
		return bad(err)
	}
	y, err := b.num(e.order())
	if err != noErr {
		return bad(err)
	}
	switch op {
	case "+", "-":
		if op == "-" {
			y = -y
		}
		return num(x + y)
	case "*":
		return num(x * y)
	case "/":
		if y == 0 {
			return bad(ErrDiv)
		}
		return num(x / y)
	}
	return power(x, y)
}

func power(x, y float64) operand {
	switch {
	case x == 0 && y == 0:
		return bad(ErrNum)
	case x == 0 && y < 0:
		return bad(ErrDiv)
	}
	return num(math.Pow(x, y))
}

// criteria is the condition of SUMIF and its relatives.
type criteria struct {
	op   string
	v    Value
	like func(string) bool // a pattern with wildcards
}

func (e *eval) criteria(o operand) criteria {
	v := e.scalar(o)
	if v.Kind == Blank {
		return criteria{op: "=", v: Value{Kind: Text}}
	}
	if v.Kind != Text {
		return criteria{op: "=", v: v}
	}
	c, s := criteria{op: "="}, v.Str
	for _, op := range []string{"<=", ">=", "<>", "<", ">", "="} {
		if strings.HasPrefix(s, op) {
			c.op, s = op, s[len(op):]
			break
		}
	}
	if f, ok := textToNumber(s, e.order()); ok {
		c.v = numValue(f)
		return c
	}
	if strings.EqualFold(s, "TRUE") || strings.EqualFold(s, "FALSE") {
		c.v = boolValue(strings.EqualFold(s, "TRUE"))
		return c
	}
	c.v = Value{Kind: Text, Str: s}
	if (c.op == "=" || c.op == "<>") && strings.ContainsAny(s, "*?~") {
		re := wildcard("^", s, "$")
		c.like = re.MatchString
	}
	return c
}

func (c criteria) match(v Value) bool {
	if v.Kind == Failed {
		return false
	}
	switch c.op {
	case "=", "<>":
		same := false
		switch {
		case c.like != nil:
			same = v.Kind == Text && c.like(v.Str)
		case c.v.Kind == Text && c.v.Str == "":
			same = v.Kind == Blank || v.Kind == Text && v.Str == ""
		case v.Kind == c.v.Kind:
			same = compare(v, c.v) == 0
		case v.Kind == Text && c.v.Kind == Number:
			f, _, ok := parseNumber(strings.TrimSpace(v.Str))
			same = ok && f == c.v.Num
		}
		return same == (c.op == "=")
	}
	if v.Kind != c.v.Kind || v.Kind == Blank {
		return false
	}
	d := compare(v, c.v)
	switch c.op {
	case "<":
		return d < 0
	case ">":
		return d > 0
	case "<=":
		return d <= 0
	}
	return d >= 0
}
