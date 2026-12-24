package basic

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The colors of output.
type Color string

const (
	White     Color = "WHITE"
	Red       Color = "RED"
	Yellow    Color = "YELLOW"
	Pink      Color = "PINK"
	Green     Color = "GREEN"
	Blue      Color = "BLUE"
	Turquoise Color = "TURQUOISE"
)

// Output is a line that a program has printed.
type Output struct {
	Text   string
	Color  Color
	Effect string // BLINK or REVERSEVIDEO
}

// Host is the world around a program.
type Host interface {
	Show(Output)
	Clear()
	Ask(prompt string) (string, error)
	Sleep(time.Duration) error
	Stopped() error // asked now and then, ends the program
	Load(name string) (*Program, error)
	Read(file string) ([]byte, error)
	Write(file string, data []byte) error
	Data(source string, args []int) map[string]string
	Now() time.Time
}

// ErrBreak ends a program when the user breaks it.
var ErrBreak = errors.New("?BREAK")

var errStop = errors.New("stop")

// The limits of a program.
const (
	maxSteps  = 55_000_000
	maxTime   = 15 * time.Second
	maxDepth  = 1024
	maxNest   = 256
	maxCells  = 65535
	maxDim    = 10000
	maxMemory = 10 << 20
)

type loop struct {
	at, body    int
	slot        int
	limit, step float64
	cond        expr // of a WHILE
}

func (l *loop) done(v float64) bool {
	return l.step > 0 && v > l.limit || l.step < 0 && v < l.limit
}

type frame struct{ pc, loops int }

type array struct {
	low, rows, cols int
	cells           []Value
}

type function struct {
	body expr
	c    *compiler // whose variables the body uses
}

// scope is what belongs to one program of a chain.
type scope struct {
	c      *compiler
	pc     int
	vars   []Value
	arrays map[string]*array
	tables map[string]*table
	base   int
	loops  []loop
	frames []frame
	fns    map[string]function
	common map[string]bool
	memory int
}

type vm struct {
	scope
	host   Host
	line   string // printed, but still open
	open   bool
	color  Color
	effect string
	tab    *string
	params []Value
	files  [9]*file_
	calls  []scope
	rnd    *rand.Rand

	steps   int
	started time.Time
	paused  time.Duration
	depth   int
}

func newVM(h Host) *vm {
	m := &vm{host: h, rnd: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))}
	m.tab = &m.line
	m.reset(nil)
	return m
}

func (m *vm) reset(c *compiler) {
	m.scope = scope{c: c, arrays: map[string]*array{}, tables: map[string]*table{}, fns: map[string]function{}, common: map[string]bool{}}
	m.calls, m.params = nil, nil
	if c != nil {
		m.vars = make([]Value, len(c.names))
	}
}

// grow makes room for variables that EVAL or a direct statement has added.
func (m *vm) grow() {
	for len(m.vars) < len(m.c.names) {
		m.vars = append(m.vars, Value{})
	}
}

// charge counts memory.
func (m *vm) charge(n int) {
	if m.memory += n; n > 0 && m.memory > maxMemory {
		panic(Error("OUT OF MEMORY (MAX 10 MB)"))
	}
}

// tick counts work that a loop can repeat for ever.
func (m *vm) tick() {
	if m.steps++; m.steps > maxSteps {
		panic(limit("?LOOP IN CODE?"))
	}
	if m.steps&255 == 0 {
		m.check()
	}
}

type limit string

func (l limit) Error() string { return string(l) }

func (m *vm) check() {
	if time.Since(m.started)-m.paused > maxTime {
		panic(limit("?EXECUTION TIME LIMIT REACHED"))
	}
	if err := m.host.Stopped(); err != nil {
		panic(err)
	}
}

// run executes from the current step to the end of the program. The error is
// nil at the normal end.
func (m *vm) run(program string) (err error) {
	m.steps, m.started, m.paused, m.depth = 0, time.Now(), 0, 0
	defer func() {
		if e := recover(); e != nil {
			err = m.failed(e)
		}
		m.flush()
		m.closeAll()
	}()
	for {
		for m.pc < len(m.c.code) {
			s := &m.c.code[m.pc]
			m.pc++
			s.do(m)
			if m.steps++; m.steps&4095 == 0 {
				m.check()
			}
		}
		if len(m.calls) == 0 {
			return nil
		}
		m.chainEnd()
	}
}

func (m *vm) failed(e any) error {
	err, ok := e.(error)
	if !ok {
		err = Error("INTERNAL ERROR")
	}
	if errors.Is(err, errStop) {
		err = nil
	}
	var text Error
	if errors.As(err, &text) {
		where := ""
		if m.c != nil && m.pc > 0 && m.pc <= len(m.c.code) && m.c.code[m.pc-1].line > 0 {
			where = fmt.Sprintf(" IN LINE %d", m.c.code[m.pc-1].line)
			if len(m.calls) > 0 {
				where = fmt.Sprintf(" IN %s LINE %d", m.c.prog.Name, m.c.code[m.pc-1].line)
			}
		}
		err = errors.New("?" + string(text) + where)
	} else if _, run := e.(interface{ RuntimeError() }); run {
		err = errors.New("?INTERNAL ERROR")
	}
	if len(m.calls) > 0 {
		m.scope = m.calls[0]
		m.calls = nil
	}
	m.params, m.tab = nil, &m.line
	return err
}

// flush ends an open line.
func (m *vm) flush() {
	if !m.open {
		return
	}
	m.host.Show(Output{clean(m.line), m.color, m.effect})
	m.line, m.open = "", false
}

func runes(s string) int { return utf8.RuneCountInString(s) }

func (m *vm) goTo(j jump) {
	pc := m.c.find(j)
	if pc < m.pc {
		m.tick()
	}
	m.pc = pc
}

func (m *vm) gosub(j jump) {
	pc := m.c.find(j)
	m.tick()
	if len(m.frames) >= maxDepth {
		fail("OUT OF STACK")
	}
	m.frames = append(m.frames, frame{m.pc, len(m.loops)})
	m.pc = pc
}

func (m *vm) ret() {
	n := len(m.frames) - 1
	if n < 0 {
		fail("RETURN WITHOUT GOSUB")
	}
	f := m.frames[n]
	m.frames, m.loops, m.pc = m.frames[:n], m.loops[:f.loops], f.pc
}

// floor is where the loops of the current subroutine begin.
func (m *vm) floor() int {
	if n := len(m.frames); n > 0 {
		return m.frames[n-1].loops
	}
	return 0
}

func (m *vm) push(l loop) {
	for i := m.floor(); i < len(m.loops); i++ {
		if m.loops[i].at == l.at { // entered again after a GOTO out of it
			m.loops = m.loops[:i]
			break
		}
	}
	if len(m.loops) >= 2*maxNest {
		fail("TOO MANY NESTED LOOPS")
	}
	m.loops = append(m.loops, l)
}

// inner finds the innermost loop of a kind, and forgets the ones inside it.
func (m *vm) inner(while bool) *loop {
	for i := len(m.loops) - 1; i >= m.floor(); i-- {
		if (m.loops[i].cond != nil) == while {
			m.loops = m.loops[:i+1]
			return &m.loops[i]
		}
	}
	return nil
}

func (m *vm) nextStep(slot int) {
	l := m.inner(false)
	if l == nil || slot >= 0 && slot != l.slot {
		fail("NEXT WITHOUT FOR")
	}
	m.tick()
	v := &m.vars[l.slot]
	v.N = v.num() + l.step
	if l.done(v.N) {
		m.loops = m.loops[:len(m.loops)-1]
		return
	}
	m.pc = l.body
}

func (m *vm) wend() {
	l := m.inner(true)
	if l == nil {
		fail("WEND WITHOUT WHILE")
	}
	m.tick()
	if l.cond(m).isTrue() {
		m.pc = l.body
		return
	}
	m.loops = m.loops[:len(m.loops)-1]
}

// choose jumps to the body of the first test that holds.
func (m *vm) choose(b *block) {
	var v Value
	if b.value != nil {
		v = b.value(m)
	}
	for i, t := range b.tests {
		if t(m, v) {
			m.pc = b.bodies[i]
			return
		}
	}
	switch {
	case b.other >= 0:
		m.pc = b.other
	case b.end > 0:
		m.pc = b.end
	case !b.choose:
		fail("IF WITHOUT END IF")
	case len(b.tests) > 0:
		fail("SELECT WITHOUT END SELECT")
	}
}

// skip leaves a block when a body runs into the next part.
func (m *vm) skip(b *block) {
	if b.end <= 0 {
		fail(map[bool]string{true: "SELECT WITHOUT END SELECT", false: "IF WITHOUT END IF"}[b.choose])
	}
	m.pc = b.end
}

func (m *vm) dim(name string, a []expr) {
	size := [2]int64{0, -1}
	for i, x := range a {
		n := toInt(x(m).num())
		if n < int64(m.base) || n > maxDim {
			fail("INVALID ARRAY DIMENSIONS")
		}
		size[i] = n
	}
	d := &array{low: m.base, rows: int(size[0]) - m.base + 1, cols: 1}
	if len(a) == 2 {
		d.cols = int(size[1]) - m.base + 1
	}
	if d.rows*d.cols > maxCells {
		fail("ARRAY TOO LARGE (MAX 65535 ELEMENTS)")
	}
	if old := m.arrays[name]; old != nil {
		m.charge(-old.size())
	}
	m.charge(56 * d.rows * d.cols)
	d.cells = make([]Value, d.rows*d.cols)
	if strings.HasSuffix(name, "$") {
		for i := range d.cells {
			d.cells[i].Str = true
		}
	}
	if len(a) == 1 {
		d.cols = 0
	}
	m.arrays[name] = d
}

func (a *array) size() int {
	n := 56 * len(a.cells)
	for _, c := range a.cells {
		n += len(c.S)
	}
	return n
}

func (m *vm) cell(name string, at []expr) *Value {
	a := m.arrays[name]
	if a == nil {
		fail("ARRAY NOT DIMENSIONED: " + name)
	}
	if len(at) == 0 || len(at) != 1 && a.cols == 0 || len(at) != 2 && a.cols > 0 {
		fail("SUBSCRIPT OUT OF RANGE")
	}
	i := toInt(at[0](m).num()) - int64(a.low)
	if i < 0 || i >= int64(a.rows) {
		fail("SUBSCRIPT OUT OF RANGE")
	}
	if a.cols > 0 {
		j := toInt(at[1](m).num()) - int64(a.low)
		if j < 0 || j >= int64(a.cols) {
			fail("SUBSCRIPT OUT OF RANGE")
		}
		i = i*int64(a.cols) + j
	}
	return &a.cells[i]
}

// table is an associative array.
type table struct {
	text    bool // a missing key reads as ""
	record  bool // filled from a file or the BBS: all values are text
	anyCase bool // keys ignore case
	m       map[string]Value
}

func (t *table) key(k string) string {
	if !t.anyCase {
		return k
	}
	return strings.ToLower(k)
}

func (t *table) size() (n int) {
	for k, v := range t.m {
		n += 110 + len(k) + len(v.S)
	}
	return n
}

func (t *table) set(m *vm, k string, v Value) {
	k = t.key(k)
	if t.record && !v.Str {
		v = str(v.text())
	}
	old, ok := t.m[k]
	n := len(v.S) - len(old.S)
	if !ok {
		n += 110 + len(k)
	}
	m.charge(n)
	t.m[k] = v
}

func (m *vm) table(name string, create bool) *table {
	t := m.tables[name]
	if t == nil && create {
		t = &table{text: strings.HasSuffix(name, "$"), m: map[string]Value{}}
		m.tables[name] = t
	}
	return t
}

func (m *vm) lookup(name, k string) Value {
	t := m.table(name, false)
	if t == nil {
		return Value{Str: strings.HasSuffix(name, "$")}
	}
	v, ok := t.m[t.key(k)]
	if !ok {
		v.Str = t.text || t.record
	}
	return v
}

func (m *vm) dimTable(name string) {
	if t := m.tables[name]; t != nil {
		m.charge(-t.size())
		delete(m.tables, name)
	}
	m.table(name, true)
}

// fill replaces an associative array with a record.
func (m *vm) fill(name string, rec map[string]string, anyCase bool) {
	m.dimTable(name)
	t := m.tables[name]
	t.record, t.anyCase = true, anyCase
	for k, v := range rec {
		t.set(m, k, str(strings.ToValidUTF8(v[:min(len(v), maxString)], "")))
	}
}

var sources = map[string][2]int{"CHATMESSAGE": {0, 1}, "MAIL": {0, 1}, "USERINFO": {0, 0}, "TERMINFO": {0, 0}, "TOPIC": {0, 1}, "POST": {1, 2}}

func (m *vm) data(name, source string, args []expr) {
	n, ok := sources[source]
	if !ok {
		fail("UNKNOWN TSU VARIABLE: " + source)
	}
	if len(args) < n[0] || len(args) > n[1] {
		panic(errSyntax)
	}
	at := make([]int, n[1])
	for i, x := range args {
		v := toInt(x(m).num())
		if i == n[1]-1 && v < 0 { // -1 is the second most recent, too
			v = -max(v, math.MinInt32)
		}
		at[i] = int(min(v, math.MaxInt32))
	}
	m.fill(name, m.host.Data(source, at), true)
}

// call runs a function made with DEF FN.
func (m *vm) call(name string, args []expr) Value {
	f, ok := m.fns[name]
	if !ok {
		fail("UNDEFINED FUNCTION: " + name)
	}
	if len(args) != 1 {
		fail(name + " REQUIRES 1 ARGUMENT")
	}
	v := args[0](m)
	return m.deeper(func() Value {
		m.params = append(m.params, v)
		defer func() { m.params = m.params[:len(m.params)-1] }()
		if f.c != m.c { // defined by the program that chained to this one
			return m.foreign(f)
		}
		return f.body(m)
	})
}

func (m *vm) deeper(f func() Value) Value {
	m.tick()
	if m.depth++; m.depth > maxDepth {
		fail("RECURSION TOO DEEP")
	}
	defer func() { m.depth-- }()
	return f()
}

// foreign runs a function whose body was compiled in another program: the
// variables are found by name.
func (m *vm) foreign(f function) Value {
	c, vars := m.c, m.vars
	back := make([]int, len(f.c.names))
	mine := make([]Value, len(f.c.names))
	for i, n := range f.c.names {
		back[i] = -1
		if at, ok := c.slots[n]; ok && at < len(vars) {
			back[i], mine[i] = at, vars[at]
		}
	}
	m.vars = mine
	defer func() { m.c, m.vars = c, vars }()
	return f.body(m)
}

func (m *vm) eval(v Value) Value {
	if !v.Str {
		fail("EVAL REQUIRES STRING ARGUMENT")
	}
	if badChar(v.S) > 0 {
		panic(errSyntax)
	}
	toks, err := scan(v.S)
	if err != nil {
		panic(err)
	}
	if toks[0].kind == tEnd {
		fail("EMPTY EXPRESSION")
	}
	p := &parser{c: m.c, toks: toks}
	x := p.expr()
	if p.peek().kind != tEnd {
		panic(errSyntax)
	}
	m.grow()
	return m.deeper(func() Value { return x(m) })
}

func (m *vm) sleep(sec float64) {
	if !(sec >= 0.1 && sec <= 255) {
		fail("SLEEP VALUE OUT OF RANGE (0.1-255)")
	}
	m.flushShown()
	at := time.Now()
	if err := m.host.Sleep(time.Duration(sec * float64(time.Second))); err != nil {
		panic(err)
	}
	m.paused += time.Since(at)
	// A program that rests may run longer.
	m.steps -= m.steps * 15 / 100
	m.paused += (time.Since(m.started) - m.paused) * 15 / 100
}

func (m *vm) flushShown() {
	if m.open && m.line != "" {
		if h, ok := m.host.(interface{ Partial(Output) }); ok {
			h.Partial(Output{clean(m.line), m.color, m.effect})
		}
	}
}

// ask reads values from the keyboard.
func (m *vm) ask(prompt string, list []inputTarget) {
	m.flush()
	for {
		at := time.Now()
		text, err := m.host.Ask(clean(prompt))
		m.paused += time.Since(at)
		if err != nil {
			panic(err)
		}
		part := []string{strings.TrimSpace(text)}
		if len(list) > 1 {
			part = strings.SplitN(text, ",", len(list))
		}
		ok := len(part) == len(list)
		vals := make([]Value, len(part))
		for i := range part {
			if part[i] = strings.TrimSpace(part[i]); ok && !list[i].str {
				n, err := strconv.ParseFloat(part[i], 64)
				if ok = err == nil && !math.IsInf(n, 0) && !math.IsNaN(n); part[i] == "" {
					ok = true
				}
				vals[i] = num(n)
			} else {
				vals[i] = str(part[i])
			}
		}
		if !ok {
			m.host.Show(Output{"?REDO FROM START", Turquoise, ""})
			continue
		}
		for i, t := range list {
			t.set(m, vals[i])
		}
		return
	}
}

// clean removes what a terminal could take as a command.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r < 32 || r >= 127 && r < 160 || r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
}

// chain runs another program, and comes back at its end.
func (m *vm) chain(name string) {
	if strings.TrimSpace(name) == "" {
		fail("PROGRAM NAME REQUIRED")
	}
	if len(m.calls) >= maxNest {
		fail(fmt.Sprintf("CHAIN NESTED TOO DEEPLY (MAX %d)", maxNest))
	}
	m.check()
	p, err := m.host.Load(name)
	if err == ErrFile {
		fail("PROGRAM NOT FOUND: " + name)
	} else if err != nil {
		panic(Error(err.Error()))
	}
	c := compile(p)
	if e := c.broken(p); e != "" {
		fail(e)
	}
	size := 0
	for _, l := range p.Lines {
		size += 64 + 8*len(l.Text)
	}
	old := m.scope
	m.calls = append(m.calls, old)
	m.scope = scope{c: c, pc: c.entry(), vars: make([]Value, len(c.names)), arrays: map[string]*array{}, tables: map[string]*table{},
		fns: maps.Clone(old.fns), common: maps.Clone(old.common), memory: old.memory}
	m.charge(size)
	share(&m.scope, &old, old.common)
}

// share copies the COMMON variables and arrays.
func share(to, from *scope, names map[string]bool) {
	for n := range names {
		if i, ok := from.c.slots[n]; ok && i < len(from.vars) {
			at := to.c.slot(n)
			for len(to.vars) <= at {
				to.vars = append(to.vars, Value{})
			}
			to.vars[at] = from.vars[i]
		}
		if a := from.arrays[n]; a != nil {
			to.arrays[n] = a
		}
		if t := from.tables[n]; t != nil {
			to.tables[n] = t
		}
	}
}

func (m *vm) chainEnd() {
	done := m.scope
	n := len(m.calls) - 1
	m.scope, m.calls = m.calls[n], m.calls[:n]
	share(&m.scope, &done, m.common)
}

// entry is where a program begins.
func (c *compiler) entry() int {
	if c.prog.Labels {
		return c.start[c.labels["START"]]
	}
	return 0
}

// broken names what keeps a program from starting.
func (c *compiler) broken(p *Program) string {
	if !p.Labels {
		return ""
	}
	for _, f := range c.faults {
		if strings.HasPrefix(f.Text, "DUPLICATE LABEL") {
			return f.Text
		}
	}
	if _, ok := c.labels["START"]; !ok {
		return "MISSING START: LABEL"
	}
	return ""
}

// Var is a variable and its value.
type Var struct{ Name, Value string }

func (m *vm) list() []Var {
	var out []Var
	if m.c == nil {
		return nil
	}
	for i, n := range m.c.names {
		if i < len(m.vars) && (m.vars[i].Str || m.vars[i].N != 0) {
			out = append(out, Var{n, m.vars[i].text()})
		}
	}
	slices.SortFunc(out, func(a, b Var) int { return strings.Compare(a.Name, b.Name) })
	return out
}
