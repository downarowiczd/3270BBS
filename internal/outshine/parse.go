package outshine

import (
	"fmt"
	"strconv"
	"strings"
)

type tokKind uint8

const (
	tokEnd tokKind = iota
	tokNum
	tokStr
	tokName // a function, TRUE or FALSE
	tokRef
	tokErr
	tokOp
	tokOpen
	tokClose
	tokComma
	tokColon
)

type token struct {
	kind tokKind
	text string // of a string its contents
	pos  int    // where it starts in the formula's text, with the =
	end  int
	num  float64
	err  Err
	call bool // a name with ( after it
}

func (t token) name() string {
	switch t.kind {
	case tokEnd:
		return "end of formula"
	case tokStr:
		return "text"
	case tokComma:
		return "comma"
	}
	return t.text
}

// syntaxError is what is wrong with a formula and where, counted from 0.
type syntaxError struct {
	msg string
	pos int
}

func (e *syntaxError) Error() string { return fmt.Sprintf("%s at position %d", e.msg, e.pos+1) }

// tokenize splits a formula; s starts with its = sign.
func tokenize(s string) ([]token, *syntaxError) {
	var out []token
	fail := func(pos int, msg string) ([]token, *syntaxError) { return nil, &syntaxError{msg, pos} }
	letter := func(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for i := 1; i < len(s); {
		c := s[i]
		t := token{pos: i, end: i + 1, text: s[i : i+1]}
		switch {
		case c == ' ' || c == '\t':
			i++
			continue
		case digit(c) || c == '.' && i+1 < len(s) && digit(s[i+1]):
			j := i
			for j < len(s) && (digit(s[j]) || s[j] == '.') {
				j++
			}
			if j < len(s) && s[j]|0x20 == 'e' {
				k := j + 1
				if k < len(s) && (s[k] == '+' || s[k] == '-') {
					k++
				}
				if k < len(s) && digit(s[k]) {
					for j = k; j < len(s) && digit(s[j]); {
						j++
					}
				}
			}
			f, err := strconv.ParseFloat(s[i:j], 64)
			if err != nil || j < len(s) && letter(s[j]) {
				return fail(i, "Bad number")
			}
			t.kind, t.num, t.end = tokNum, f, j
		case c == '"':
			var b strings.Builder
			j := i + 1
			for ; ; j++ {
				if j >= len(s) {
					return fail(i, "Unterminated string")
				}
				if s[j] == '"' {
					if j+1 >= len(s) || s[j+1] != '"' {
						break
					}
					j++
				}
				b.WriteByte(s[j])
			}
			if len([]rune(b.String())) > 255 {
				return fail(i, "Text in a formula is limited to 255 characters")
			}
			t.kind, t.text, t.end = tokStr, b.String(), j+1
		case c == '#':
			j := i + 1
			for j < len(s) && (letter(s[j]) || digit(s[j]) || s[j] == '/') {
				j++
			}
			if j < len(s) && (s[j] == '!' || s[j] == '?') {
				j++
			}
			e, ok := parseErr(s[i:j])
			if !ok {
				return fail(i, "Unknown error value")
			}
			t.kind, t.err, t.text, t.end = tokErr, e, e.String(), j
		case letter(c) || c == '$' || c == '_':
			j := i
			for j < len(s) && (letter(s[j]) || digit(s[j]) || s[j] == '$' || s[j] == '.' || s[j] == '_') {
				j++
			}
			t.text, t.end = strings.ToUpper(s[i:j]), j
			k := j
			for k < len(s) && s[k] == ' ' {
				k++
			}
			if j < len(s) && s[j] == '!' {
				return fail(i, "Sheet references are not supported")
			}
			switch {
			case k < len(s) && s[k] == '(':
				if strings.Contains(t.text, "$") {
					return fail(i, "Bad function name")
				}
				t.kind, t.call = tokName, true
			default:
				if _, ok := refShape(t.text); ok {
					t.kind = tokRef
				} else if strings.Contains(t.text, "$") {
					return fail(i, "Bad reference "+t.text)
				} else {
					t.kind = tokName
				}
			}
		case c == '\'' || c == '!':
			return fail(i, "Sheet references are not supported")
		case c == '{' || c == '}':
			return fail(i, "Array constants are not supported")
		case c == '(':
			t.kind = tokOpen
		case c == ')':
			t.kind = tokClose
		case c == ',':
			t.kind = tokComma
		case c == ':':
			t.kind = tokColon
		case strings.IndexByte("+-*/^&%=<>", c) >= 0:
			t.kind = tokOp
			if i+1 < len(s) && (c == '<' && (s[i+1] == '=' || s[i+1] == '>') || c == '>' && s[i+1] == '=') {
				t.end = i + 2
				t.text = s[i:t.end]
			}
		default:
			return fail(i, "Unexpected character")
		}
		out = append(out, t)
		i = t.end
	}
	return append(out, token{kind: tokEnd, pos: len(s), end: len(s)}), nil
}

type nodeKind uint8

const (
	nodeVal nodeKind = iota
	nodeRef
	nodeRange
	nodeNeg
	nodePlus
	nodePct
	nodeOp
	nodeCall
	nodeMissing
)

type node struct {
	kind   nodeKind
	op     string
	val    Value
	ref, b Ref
	fn     *function
	kids   []*node
}

const (
	maxDepth   = 64
	maxArgs    = 255
	maxFormula = 1024
)

type parser struct {
	toks  []token
	i     int
	depth int
}

func (p *parser) peek() token { return p.toks[p.i] }
func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tokEnd {
		p.i++
	}
	return t
}

// parseFormula builds the tree of a formula that starts with =.
func parseFormula(s string) (*node, *syntaxError) {
	if len([]rune(s)) > maxFormula {
		return nil, &syntaxError{fmt.Sprintf("Formula longer than %d characters", maxFormula), maxFormula}
	}
	toks, err := tokenize(s)
	if err != nil {
		return nil, err
	}
	if len(toks) == 1 {
		return nil, &syntaxError{"Empty formula", 0}
	}
	p := &parser{toks: toks}
	n, err := p.expr()
	if err != nil {
		return nil, err
	}
	switch t := p.peek(); t.kind {
	case tokEnd:
		return n, nil
	case tokClose:
		return nil, &syntaxError{"Unbalanced )", t.pos}
	default:
		return nil, &syntaxError{"Unexpected " + t.name(), t.pos}
	}
}

func (p *parser) deeper(pos int) *syntaxError {
	if p.depth++; p.depth > maxDepth {
		return &syntaxError{"Formula nested too deeply", pos}
	}
	return nil
}

// levels are the operators by how loosely they bind, the loosest first.
var levels = [][]string{{"=", "<>", "<", ">", "<=", ">="}, {"&"}, {"+", "-"}, {"*", "/"}, {"^"}}

func (p *parser) expr() (*node, *syntaxError) {
	if err := p.deeper(p.peek().pos); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	return p.level(0)
}

func (p *parser) level(l int) (*node, *syntaxError) {
	if l == len(levels) {
		return p.percent()
	}
	left, err := p.level(l + 1)
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind != tokOp || !contains(levels[l], t.text) {
			return left, nil
		}
		p.next()
		right, err := p.level(l + 1)
		if err != nil {
			return nil, err
		}
		left = &node{kind: nodeOp, op: t.text, kids: []*node{left, right}}
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func (p *parser) percent() (*node, *syntaxError) {
	n, err := p.unary()
	if err != nil {
		return nil, err
	}
	for t := p.peek(); t.kind == tokOp && t.text == "%"; t = p.peek() {
		p.next()
		n = &node{kind: nodePct, kids: []*node{n}}
	}
	return n, nil
}

func (p *parser) unary() (*node, *syntaxError) {
	t := p.peek()
	if t.kind != tokOp || t.text != "-" && t.text != "+" {
		return p.primary()
	}
	if err := p.deeper(t.pos); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	p.next()
	n, err := p.unary()
	if err != nil {
		return nil, err
	}
	if t.text == "+" {
		return &node{kind: nodePlus, kids: []*node{n}}, nil
	}
	return &node{kind: nodeNeg, kids: []*node{n}}, nil
}

func (p *parser) ref(t token) (Ref, *syntaxError) {
	r, _ := refShape(t.text)
	if !r.inside() {
		return r, &syntaxError{"Reference " + t.text + " outside A1:IV999", t.pos}
	}
	return r, nil
}

func (p *parser) primary() (*node, *syntaxError) {
	t := p.next()
	switch t.kind {
	case tokNum:
		return &node{val: numValue(t.num)}, nil
	case tokStr:
		return &node{val: textValue(t.text)}, nil
	case tokErr:
		return &node{val: errValue(t.err)}, nil
	case tokRef:
		a, err := p.ref(t)
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokColon {
			return &node{kind: nodeRef, ref: a}, nil
		}
		p.next()
		u := p.next()
		if u.kind != tokRef {
			return nil, &syntaxError{"Range needs a cell after ':'", u.pos}
		}
		b, err := p.ref(u)
		if err != nil {
			return nil, err
		}
		return &node{kind: nodeRange, ref: a, b: b}, nil
	case tokName:
		if t.call {
			return p.call(t)
		}
		switch {
		case t.text == "TRUE" || t.text == "FALSE":
			return &node{val: boolValue(t.text == "TRUE")}, nil
		case functions[t.text] != nil:
			return nil, &syntaxError{t.text + " needs (", t.end}
		}
		return nil, &syntaxError{"Unknown name " + t.text, t.pos}
	case tokOpen:
		n, err := p.expr()
		if err != nil {
			return nil, err
		}
		if u := p.next(); u.kind != tokClose {
			return nil, &syntaxError{"Unbalanced ( - missing )", t.pos}
		}
		return n, nil
	case tokClose:
		return nil, &syntaxError{"Unbalanced ) or missing value", t.pos}
	case tokColon:
		return nil, &syntaxError{"':' needs a cell before it", t.pos}
	case tokEnd:
		return nil, &syntaxError{"Formula ends too early", t.pos}
	}
	return nil, &syntaxError{"Unexpected " + t.name(), t.pos}
}

func (p *parser) call(t token) (*node, *syntaxError) {
	open := p.next()
	if err := p.deeper(t.pos); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	if t.text == "TRUE" || t.text == "FALSE" {
		if u := p.next(); u.kind != tokClose {
			return nil, &syntaxError{"Expected , or ) but found " + u.name(), u.pos}
		}
		return &node{val: boolValue(t.text == "TRUE")}, nil
	}
	fn := functions[t.text]
	if fn == nil {
		return nil, &syntaxError{"Unknown function " + t.text, t.pos}
	}
	n := &node{kind: nodeCall, fn: fn}
	if p.peek().kind == tokClose {
		p.next()
	} else {
		for done := false; !done; {
			if k := p.peek().kind; k == tokComma || k == tokClose {
				n.kids = append(n.kids, &node{kind: nodeMissing})
			} else {
				a, err := p.expr()
				if err != nil {
					return nil, err
				}
				n.kids = append(n.kids, a)
			}
			if len(n.kids) > maxArgs {
				return nil, &syntaxError{"Too many arguments", t.pos}
			}
			switch u := p.next(); u.kind {
			case tokComma:
			case tokClose:
				done = true
			case tokEnd:
				return nil, &syntaxError{"Unbalanced ( - missing ) for " + t.text, open.pos}
			default:
				return nil, &syntaxError{"Expected , or ) but found " + u.name(), u.pos}
			}
		}
	}
	if c := len(n.kids); c < fn.min || fn.max >= 0 && c > fn.max {
		return nil, &syntaxError{argCount(fn, c), t.pos}
	}
	return n, nil
}

func argCount(f *function, n int) string {
	want := strconv.Itoa(f.min)
	switch {
	case f.max < 0:
		want = fmt.Sprintf("at least %d", f.min)
	case f.max == 0:
		want = "no"
	case f.max != f.min:
		want = fmt.Sprintf("%d to %d", f.min, f.max)
	}
	return fmt.Sprintf("%s takes %s argument(s), not %d", f.name, want, n)
}

// refs calls see for every cell and range that a formula names.
func (n *node) refs(see func(Range)) {
	switch n.kind {
	case nodeRef:
		see(rangeOf(n.ref, n.ref))
	case nodeRange:
		see(rangeOf(n.ref, n.b))
	}
	for _, k := range n.kids {
		k.refs(see)
	}
}

// rewrite gives a formula with every token passed through f.
func rewrite(s string, f func(t token) string) string {
	toks, err := tokenize(s)
	if err != nil {
		return s
	}
	var b strings.Builder
	at := 0
	for _, t := range toks {
		b.WriteString(s[at:t.pos])
		if t.kind != tokEnd {
			b.WriteString(f(t))
		}
		at = t.end
	}
	b.WriteString(s[at:])
	return b.String()
}

// normalize writes the names of a formula in capitals.
func normalize(s string) string {
	return rewrite(s, func(t token) string {
		switch t.kind {
		case tokName, tokRef, tokErr:
			return t.text
		}
		return s[t.pos:t.end]
	})
}

// shiftFormula moves the relative references of a formula, as copying does.
// One that leaves the grid becomes #REF!.
func shiftFormula(s string, dc, dr int) string {
	if dc == 0 && dr == 0 {
		return s
	}
	move := func(r Ref) (Ref, bool) {
		if !r.absCol {
			r.Col += dc
		}
		if !r.absRow {
			r.Row += dr
		}
		return r, r.inside()
	}
	toks, err := tokenize(s)
	if err != nil {
		return s
	}
	var b strings.Builder
	at := 0
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind != tokRef {
			continue
		}
		b.WriteString(s[at:t.pos])
		at = t.end
		r, _ := refShape(t.text)
		x, ok := move(r)
		text := x.String()
		if i+2 < len(toks) && toks[i+1].kind == tokColon && toks[i+2].kind == tokRef {
			u := toks[i+2]
			r, _ = refShape(u.text)
			y, ok2 := move(r)
			text, ok, at = text+":"+y.String(), ok && ok2, u.end
			i += 2
		}
		if !ok {
			text = "#REF!"
		}
		b.WriteString(text)
	}
	b.WriteString(s[at:])
	return b.String()
}
