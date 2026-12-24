package basic

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// step is one compiled statement, or a part of one.
type step struct {
	do   func(*vm)
	line int
}

// errAssign is a line such as FOO BAR: CHECK says more about it than RUN.
const errAssign = Error("NO ASSIGNMENT")

type compiler struct {
	prog   *Program
	code   []step
	line   int
	slots  map[string]int
	names  []string
	start  map[int]int    // the first step of each line
	labels map[string]int // the line of each label
	blocks []*block
	marks  []mark
	branch []int // the branches of single-line IFs around the statement
	lineOf []int // the line of each branch
	faults []Fault
}

// Fault is an error that was found while compiling.
type Fault struct {
	Line int
	Text string
}

// block is an open block IF or SELECT CASE.
type block struct {
	line   int
	choose bool // SELECT CASE
	tests  []func(*vm, Value) bool
	bodies []int // where the body of each test begins
	other  int   // the ELSE part, or -1
	end    int
	value  expr
}

// mark is the place of a loop statement; a skipped FOR or WHILE looks for
// the end of its loop among them.
type mark struct {
	what   byte // F, N(ext), W, E(nd of while)
	at     int
	branch []int
}

func (c *compiler) slot(name string) int {
	i, ok := c.slots[name]
	if !ok {
		i = len(c.names)
		c.slots[name] = i
		c.names = append(c.names, name)
	}
	return i
}

func (c *compiler) emit(f func(*vm)) int {
	c.code = append(c.code, step{f, c.line})
	return len(c.code) - 1
}

func newCompiler(p *Program) *compiler {
	return &compiler{prog: p, slots: map[string]int{}, start: map[int]int{}, labels: map[string]int{}}
}

func keepSlots(c, old *compiler) {
	if old != nil {
		c.slots, c.names = old.slots, old.names
	}
}

// compile translates the program. A line with an error becomes a step that
// reports it when the program gets there.
func compile(p *Program) *compiler {
	c := newCompiler(p)
	toks := make([][]token, len(p.Lines))
	errs := make([]error, len(p.Lines))
	for i, l := range p.Lines {
		toks[i], errs[i] = scan(l.Text)
		if t := toks[i]; p.Labels && len(t) > 1 && t[0].kind == tName && t[1].kind == tOp && t[1].text == ":" && !isKeyword(t[0].text) {
			if first, dup := c.labels[t[0].text]; dup {
				c.faults = append(c.faults, Fault{l.Num, fmt.Sprintf("DUPLICATE LABEL AT LINE %d (FIRST AT LINE %d): %s", l.Num, first, t[0].text)})
			} else {
				c.labels[t[0].text] = l.Num
			}
			toks[i] = t[2:]
		}
	}
	for i, l := range p.Lines {
		c.line = l.Num
		c.start[l.Num] = len(c.code)
		c.compileLine(toks[i], errs[i], true)
	}
	for _, b := range c.blocks {
		c.fault(b.line, map[bool]string{false: "IF block without END IF", true: "SELECT block without END SELECT"}[b.choose])
	}
	return c
}

func (c *compiler) fault(line int, text string) { c.faults = append(c.faults, Fault{line, text}) }

// compileLine compiles the statements of one line, or nothing but the error
// when there is one.
func (c *compiler) compileLine(toks []token, err error, note bool) (bad error) {
	code, marks, blocks := len(c.code), len(c.marks), slices.Clone(c.blocks)
	defer func() {
		if e := recover(); e != nil {
			err, ok := e.(Error)
			if !ok {
				panic(e)
			}
			c.code, c.marks, c.blocks, c.branch = c.code[:code], c.marks[:marks], blocks, nil
			text := string(err)
			if err == errAssign {
				err, text = errSyntax, "EXPECTED ="
			}
			c.emit(func(*vm) { panic(err) })
			if note {
				c.fault(c.line, text)
			}
			bad = err
		}
	}()
	if err != nil {
		panic(err)
	}
	p := &parser{c: c, toks: toks}
	p.statements(false)
	if t := p.peek(); t.kind != tEnd && t.kind != tComment {
		panic(errSyntax)
	}
	return nil
}

func (p *parser) atEnd() bool {
	t := p.peek()
	return t.kind == tEnd || t.kind == tComment || t.kind == tOp && t.text == ":" || t.kind == tName && t.text == "ELSE"
}

// statements compiles statements up to the end of the line or, in a branch,
// to ELSE.
func (p *parser) statements(branch bool) {
	for {
		t := p.peek()
		switch {
		case t.kind == tEnd || t.kind == tComment:
			return
		case p.op(":"):
			continue
		case branch && t.kind == tName && t.text == "ELSE":
			return
		}
		more := p.statement(branch)
		if t = p.peek(); t.kind == tEnd || t.kind == tComment || branch && p.isWord("ELSE") {
			return
		}
		if !more && !p.op(":") {
			panic(errSyntax)
		}
	}
}

// statement compiles one statement. It reports whether another one may
// follow without a colon.
func (p *parser) statement(branch bool) bool {
	c := p.c
	t := p.next()
	if t.kind != tName {
		panic(errSyntax)
	}
	if strings.HasPrefix(t.text, "MID$") && p.isOp("(") {
		fail("MID$ STATEMENT NOT SUPPORTED")
	}
	switch t.text {
	case "PRINT":
		p.print()
	case "INPUT":
		p.input()
	case "LET":
		p.assign()
	case "IF":
		p.ifThen()
		return true
	case "ELSEIF", "ELSE":
		return p.elseBlock(t.text)
	case "END":
		switch {
		case p.word("IF"):
			p.endIf()
		case p.word("SELECT"):
			p.endSelect()
		default:
			c.emit(func(m *vm) { m.pc = len(m.c.code) })
		}
	case "ENDIF":
		p.endIf()
	case "STOP":
		c.emit(func(m *vm) { panic(errStop) })
	case "GOTO":
		j := p.jump()
		c.emit(func(m *vm) { m.goTo(j) })
	case "GOSUB":
		j := p.jump()
		c.emit(func(m *vm) { m.gosub(j) })
	case "RETURN":
		c.emit((*vm).ret)
	case "ON":
		p.on()
	case "FOR":
		p.forLoop()
	case "NEXT":
		p.nextLoop()
	case "WHILE":
		p.while()
	case "WEND":
		at := c.emit((*vm).wend)
		c.marks = append(c.marks, mark{'E', at + 1, slices.Clone(c.branch)})
	case "SELECT":
		if !p.word("CASE") {
			fail("EXPECTED CASE AFTER SELECT")
		}
		b := &block{line: c.line, choose: true, other: -1, value: p.expr()}
		c.emit(func(m *vm) { m.choose(b) })
		c.blocks = append(c.blocks, b)
	case "CASE":
		p.caseOf()
		return true
	case "DIM":
		p.dim()
	case "OPTION":
		if !p.word("BASE") {
			fail("EXPECTED BASE AFTER OPTION")
		}
		n := p.next()
		if n.kind != tNumber {
			fail("EXPECTED 0 OR 1 AFTER OPTION BASE")
		}
		if n.num != 0 && n.num != 1 {
			fail("INVALID OPTION BASE (MUST BE 0 OR 1)")
		}
		c.emit(func(m *vm) {
			if len(m.arrays) > 0 {
				fail("OPTION BASE MUST PRECEDE ANY DIM")
			}
			m.base = int(n.num)
		})
	case "CLS":
		c.emit(func(m *vm) { m.flush(); m.host.Clear() })
	case "DEF":
		p.def()
	case "COMMON":
		p.common()
	case "CHAIN":
		if p.atEnd() {
			fail("EXPECTED PROGRAM NAME")
		}
		x := p.expr()
		c.emit(func(m *vm) { m.chain(x(m).text()) })
	case "OPEN":
		p.open()
	case "CLOSE":
		p.close()
	case "PUT", "GET", "DELETE", "RESET":
		p.records(t.text)
	default:
		if isKeyword(t.text) {
			fail("UNKNOWN STATEMENT: " + strings.TrimRight(t.text, "$%!#"))
		}
		p.at--
		p.assign()
	}
	return false
}

func (p *parser) assign() {
	c := p.c
	// NAME{} = $Data
	if t := p.peek(); t.kind == tName && p.at+3 < len(p.toks) && p.toks[p.at+1].text == "{" && p.toks[p.at+2].text == "}" {
		name := variable(t)
		p.at += 3
		p.want("=", "EXPECTED =")
		d := p.next()
		if d.kind != tData {
			fail("TYPE MISMATCH - EXPECTED ASSOCIATIVE DATA")
		}
		var args []expr
		if p.op("(") {
			args = p.args(")")
		}
		c.emit(func(m *vm) { m.data(name, d.text, args) })
		return
	}
	if t := p.peek(); t.kind == tName && !isKeyword(t.text) && p.toks[p.at+1].kind != tOp {
		if p.toks[p.at+1].kind == tEnd {
			panic(errSyntax)
		}
		panic(errAssign)
	}
	to := p.target()
	p.want("=", "EXPECTED =")
	x := p.expr()
	c.emit(func(m *vm) { to(m, x(m)) })
}

// jump is the destination of a GOTO: a line number or a label.
type jump struct {
	line  int
	label string
}

func (p *parser) jump() jump {
	t := p.next()
	switch {
	case t.kind == tNumber && t.num == float64(int(t.num)):
		return jump{line: int(t.num)}
	case t.kind == tName && !isKeyword(t.text):
		return jump{label: t.text}
	}
	p.at--
	fail("EXPECTED LINE NUMBER OR LABEL")
	return jump{}
}

// find returns the step a jump goes to.
func (c *compiler) find(j jump) int {
	line := j.line
	if j.label != "" {
		if len(c.labels) == 0 {
			fail("NO LABELS DEFINED IN PROGRAM")
		}
		var ok bool
		if line, ok = c.labels[j.label]; !ok {
			fail("UNDEFINED LABEL " + j.label)
		}
	}
	pc, ok := c.start[line]
	if !ok {
		fail("UNDEFINED LINE " + strconv.Itoa(line))
	}
	return pc
}

func (p *parser) on() {
	if p.isWord("ERROR") {
		p.at = len(p.toks) - 1
		p.c.emit(func(*vm) { fail("ILLEGAL FUNCTION CALL") })
		return
	}
	x := p.expr()
	sub := p.isWord("GOSUB")
	if !sub && !p.isWord("GOTO") {
		fail("EXPECTED GOTO OR GOSUB AFTER ON expression")
	}
	p.at++
	list := []jump{p.jump()}
	for p.op(",") {
		list = append(list, p.jump())
		if (list[0].label == "") != (list[len(list)-1].label == "") {
			fail("CANNOT MIX LINE NUMBERS AND LABELS IN ON...GOTO/GOSUB")
		}
	}
	p.c.emit(func(m *vm) {
		switch n := toInt(x(m).num()); {
		case n < 0:
			fail("ILLEGAL FUNCTION CALL")
		case n == 0 || n > int64(len(list)):
		case sub:
			m.gosub(list[n-1])
		default:
			m.goTo(list[n-1])
		}
	})
}

func (p *parser) ifThen() {
	c := p.c
	cond := p.expr()
	if !p.isWord("GOTO") && !p.word("THEN") {
		fail("EXPECTED THEN")
	}
	if t := p.peek(); t.kind == tEnd || t.kind == tComment {
		b := &block{line: c.line, other: -1, end: -1}
		c.emit(func(m *vm) { m.choose(b) })
		b.test(cond, len(c.code))
		c.blocks = append(c.blocks, b)
		return
	}
	otherwise, end := 0, 0
	c.emit(func(m *vm) {
		if !cond(m).isTrue() {
			m.pc = otherwise
		}
	})
	p.branch()
	otherwise = len(c.code)
	if p.word("ELSE") {
		c.emit(func(m *vm) { m.pc = end })
		otherwise = len(c.code)
		p.branch()
		end = len(c.code)
	}
}

// branch compiles what follows THEN or ELSE.
func (p *parser) branch() {
	c := p.c
	c.lineOf = append(c.lineOf, c.line)
	c.branch = append(slices.Clone(c.branch), len(c.lineOf)-1)
	defer func() { c.branch = c.branch[:len(c.branch)-1] }()
	if p.peek().kind == tNumber {
		j := p.jump()
		c.emit(func(m *vm) { m.goTo(j) })
		if !p.atEnd() {
			panic(errSyntax)
		}
	}
	p.statements(true)
}

func (b *block) test(cond expr, body int) {
	b.tests = append(b.tests, func(m *vm, _ Value) bool { return cond(m).isTrue() })
	b.bodies = append(b.bodies, body)
}

func (c *compiler) top(choose bool) *block {
	if n := len(c.blocks); n > 0 && c.blocks[n-1].choose == choose {
		return c.blocks[n-1]
	}
	return nil
}

func (p *parser) elseBlock(word string) bool {
	c := p.c
	b := c.top(false)
	if b == nil {
		p.at = len(p.toks) - 1
		c.emit(func(*vm) { fail(word + " WITHOUT IF") })
		return false
	}
	c.emit(func(m *vm) { m.skip(b) })
	if word == "ELSEIF" {
		cond := p.expr()
		if !p.word("THEN") {
			fail("EXPECTED THEN")
		}
		b.test(cond, len(c.code))
	} else {
		b.other = len(c.code)
	}
	if t := p.peek(); t.kind != tEnd && t.kind != tComment {
		panic(errSyntax)
	}
	return false
}

func (p *parser) endIf() {
	c := p.c
	b := c.top(false)
	if b == nil {
		c.emit(func(*vm) { fail("END IF WITHOUT IF") })
		return
	}
	b.end = len(c.code)
	c.blocks = c.blocks[:len(c.blocks)-1]
}

func (p *parser) endSelect() {
	c := p.c
	b := c.top(true)
	if b == nil {
		c.emit(func(*vm) { fail("END SELECT WITHOUT SELECT") })
		return
	}
	b.end = len(c.code)
	c.blocks = c.blocks[:len(c.blocks)-1]
}

func (p *parser) caseOf() {
	c := p.c
	b := c.top(true)
	if b == nil {
		what := map[bool]string{true: "CASE ELSE", false: "CASE"}[p.isWord("ELSE")]
		p.at = len(p.toks) - 1
		c.emit(func(*vm) { fail(what + " WITHOUT SELECT") })
		return
	}
	c.emit(func(m *vm) { m.skip(b) })
	if p.word("ELSE") {
		b.other = len(c.code)
		return
	}
	var tests []func(*vm, Value) bool
	for {
		if p.word("IS") {
			t := p.next()
			if t.kind != tOp || !slices.Contains(levels[3], t.text) {
				fail("EXPECTED COMPARISON AFTER IS")
			}
			x := p.level(4)
			tests = append(tests, func(m *vm, v Value) bool { return compare(t.text, v, x(m)) })
		} else {
			x := p.expr()
			if p.word("TO") {
				y := p.expr()
				tests = append(tests, func(m *vm, v Value) bool { return compare(">=", v, x(m)) && compare("<=", v, y(m)) })
			} else {
				tests = append(tests, func(m *vm, v Value) bool {
					w := x(m)
					return w.Str == v.Str && compare("=", v, w)
				})
			}
		}
		if !p.op(",") {
			break
		}
	}
	b.tests = append(b.tests, func(m *vm, v Value) bool {
		return slices.ContainsFunc(tests, func(t func(*vm, Value) bool) bool { return t(m, v) })
	})
	b.bodies = append(b.bodies, len(c.code))
}

func (p *parser) forLoop() {
	c := p.c
	name := variable(p.next())
	i := c.slot(name)
	set := p.simple(name)
	p.want("=", "EXPECTED =")
	from := p.expr()
	if !p.word("TO") {
		fail("EXPECTED TO")
	}
	to := p.expr()
	step := expr(func(*vm) Value { return Value{N: 1} })
	if p.word("STEP") {
		step = p.expr()
	}
	at := len(c.code)
	branch := slices.Clone(c.branch)
	c.emit(func(m *vm) {
		first, l := from(m), loop{at: at, slot: i, limit: to(m).num(), step: step(m).num(), body: at + 1}
		if l.step == 0 {
			fail("STEP CANNOT BE ZERO")
		}
		set(m, num(first.num()))
		if l.done(m.vars[i].N) {
			m.pc = c.after('F', at, branch)
			return
		}
		m.push(l)
	})
	c.marks = append(c.marks, mark{'F', at, branch})
}

// after finds the step behind the end of a loop that is not entered.
func (c *compiler) after(what byte, at int, branch []int) int {
	end, msg := byte('N'), "FOR WITHOUT NEXT"
	if what == 'W' {
		end, msg = 'E', "WHILE WITHOUT WEND"
	}
	prefix := func(m mark) bool {
		return len(m.branch) <= len(branch) && slices.Equal(m.branch, branch[:len(m.branch)])
	}
	for _, all := range []bool{false, true} {
		depth := 0
		for _, m := range c.marks {
			if m.at <= at || m.what != what && m.what != end || !all && !prefix(m) {
				continue
			}
			if all && len(branch) > 0 && len(m.branch) >= len(branch) && !slices.Equal(m.branch[:len(branch)], branch) && c.sibling(m.branch, branch) {
				continue
			}
			if m.what == what {
				depth++
			} else if depth == 0 {
				return m.at
			} else {
				depth--
			}
		}
	}
	fail(msg)
	return 0
}

// sibling reports two branches of the same IF. The ELSE branch has the next
// free number after everything in the THEN branch, on the same line.
func (c *compiler) sibling(a, b []int) bool {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return c.lineOf[a[i]] == c.lineOf[b[i]]
		}
	}
	return false
}

func (p *parser) nextLoop() {
	c := p.c
	for {
		name := ""
		if !p.atEnd() {
			name = variable(p.next())
		}
		i := -1
		if name != "" {
			i = c.slot(name)
		}
		at := c.emit(func(m *vm) { m.nextStep(i) })
		c.marks = append(c.marks, mark{'N', at + 1, slices.Clone(c.branch)})
		if name == "" || !p.op(",") {
			return
		}
		if p.atEnd() {
			panic(errSyntax)
		}
	}
}

func (p *parser) while() {
	c := p.c
	cond := p.expr()
	at := len(c.code)
	branch := slices.Clone(c.branch)
	c.emit(func(m *vm) {
		if !cond(m).isTrue() {
			m.pc = c.after('W', at, branch)
			return
		}
		m.push(loop{at: at, cond: cond, body: at + 1})
	})
	c.marks = append(c.marks, mark{'W', at, branch})
}

func (p *parser) dim() {
	c := p.c
	for {
		t := p.next()
		if t.kind == tEnd {
			fail("EXPECTED ARRAY NAME")
		}
		name := variable(t)
		switch {
		case p.op("{"):
			p.want("}", "EXPECTED } FOR ASSOCIATIVE ARRAY")
			c.emit(func(m *vm) { m.dimTable(name) })
		case p.op("("):
			if p.isOp(")") {
				fail("EXPECTED DIMENSION SIZE")
			}
			a := p.args(")")
			if len(a) > 2 {
				fail("INVALID ARRAY DIMENSIONS")
			}
			c.emit(func(m *vm) { m.dim(name, a) })
		default:
			fail("EXPECTED ( OR {")
		}
		if !p.op(",") {
			return
		}
	}
}

func (p *parser) def() {
	c := p.c
	t := p.next()
	switch {
	case t.kind != tName:
		fail("EXPECTED FN AFTER DEF")
	case !strings.HasPrefix(t.text, "FN"):
		fail("FUNCTION NAME MUST START WITH FN")
	case len(t.text) < 3 || !isLetter(t.text[2]):
		fail("EXPECTED FUNCTION NAME AFTER FN")
	}
	p.want("(", "EXPECTED ( AFTER FUNCTION NAME")
	if p.peek().kind != tName {
		fail("EXPECTED PARAMETER NAME")
	}
	param := variable(p.next())
	p.want(")", "EXPECTED ) AFTER PARAMETER")
	p.want("=", "EXPECTED = AFTER FUNCTION DEFINITION")
	was := p.paren
	p.paren = []string{param}
	x := p.expr()
	p.paren = was
	c.emit(func(m *vm) { m.fns[t.text] = function{x, c} })
}

func (p *parser) common() {
	var names []string
	for {
		t := p.next()
		if t.kind != tName {
			fail("EXPECTED VARIABLE NAME AFTER COMMON")
		}
		names = append(names, variable(t))
		if p.op("(") {
			p.want(")", "EXPECTED )")
		} else if p.op("{") {
			p.want("}", "EXPECTED }")
		}
		if !p.op(",") {
			break
		}
	}
	p.c.emit(func(m *vm) {
		for _, n := range names {
			m.common[n] = true
		}
	})
}

var colors = map[string]Color{"WHITE": White, "RED": Red, "YELLOW": Yellow, "PINK": Pink, "GREEN": Green, "BLUE": Blue, "TURQUOISE": Turquoise}

func (p *parser) print() {
	c := p.c
	file := expr(nil)
	if p.op("#") {
		file = p.level(4)
		if !p.atEnd() {
			p.want(",", "EXPECTED COMMA AFTER FILE NUMBER")
		}
	}
	type item struct {
		x     expr
		comma bool
	}
	var items []item
	open := false
	color, effect := Turquoise, ""
	for !p.atEnd() {
		switch {
		case p.op(";"):
			open = true
		case p.op(","):
			open = true
			items = append(items, item{comma: true})
		case p.isWord("COLOR") && file == nil:
			p.at++
			name := p.next()
			var ok bool
			if color, ok = colors[name.text]; name.kind != tName || !ok {
				fail("EXPECTED COLOR NAME AFTER COLOR")
			}
			if p.isWord("BLINK", "REVERSEVIDEO") {
				effect = p.next().text
			}
			if !p.atEnd() {
				panic(errSyntax)
			}
			open = false
		default:
			if !p.startsValue() {
				panic(errSyntax)
			}
			open = false
			items = append(items, item{x: p.expr()})
		}
	}
	c.emit(func(m *vm) {
		out := &m.line
		var f *file_
		if file != nil {
			f = m.writable(file(m))
			out = &f.pending
		}
		// Nothing is printed when an item fails.
		line := *out
		m.tab = &line
		for _, i := range items {
			if i.comma {
				line += strings.Repeat(" ", 14-runes(line)%14)
			} else {
				line += i.x(m).text()
			}
			if f == nil && len(line) > maxString {
				line = strings.ToValidUTF8(line[:maxString], "")
			}
		}
		m.tab = &m.line
		*out = line
		if f == nil {
			m.color, m.effect, m.open = color, effect, true
			if !open {
				m.flush()
			}
		} else if !open {
			f.newline(m)
		}
	})
}

func (p *parser) input() {
	c := p.c
	if p.op("#") {
		file := p.level(4)
		p.want(",", "EXPECTED COMMA AFTER FILE NUMBER")
		list := p.targets()
		c.emit(func(m *vm) {
			n := file(m)
			for _, t := range list {
				t.set(m, t.read(m.readLine(n)))
			}
		})
		return
	}
	prompt := "? "
	if t := p.peek(); t.kind == tString {
		p.at++
		if prompt = t.text; !p.op(",") && !p.op(";") {
			fail("EXPECTED , OR ; AFTER PROMPT")
		}
	}
	list := p.targets()
	c.emit(func(m *vm) { m.ask(prompt, list) })
}

type inputTarget struct {
	set target
	str bool
}

func (p *parser) targets() []inputTarget {
	var out []inputTarget
	for {
		text := strings.HasSuffix(p.peek().text, "$")
		out = append(out, inputTarget{p.target(), text})
		if !p.op(",") {
			return out
		}
	}
}

// read converts a line from a file.
func (t inputTarget) read(s string) Value {
	if t.str {
		return str(s)
	}
	return num(val(s))
}
