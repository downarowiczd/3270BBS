package asm

import (
	"fmt"
	"slices"
	"strings"
)

const (
	storage     = 1 << 20 // of the machine
	maxLines    = 20000
	maxSymbols  = 20000
	maxAccuracy = 8 // passes until the addresses stand still
)

// section is a control section or a dummy section.
type section struct {
	name  string
	dummy bool
	start int
	at    int // the location counter, from the start of the section
	size  int
}

// Symbol is an entry of the symbol table.
type Symbol struct {
	Name   string
	Value  int
	Length int
	Type   string // LABEL, EQU, CSECT or DSECT
	Line   int
	Refs   []int
	sect   *section
}

// Message is an error or a warning. Line 0 stands for the whole program.
type Message struct {
	Line, Col int
	Text      string
}

func (m Message) String() string {
	if m.Line == 0 {
		return m.Text
	}
	return fmt.Sprintf("Line %d: %s", m.Line, m.Text)
}

// Statement is a source line and what was made of it.
type Statement struct {
	Line     int // from 1; 0 for a literal
	Text     string
	Loc      int // -1 without a location
	Equ      bool
	Code     []byte
	Addr1    int // -1 without an address
	Addr2    int
	Failed   bool
	op, args string
	label    string
	opCol    int
	argCol   int
}

// Program is an assembled program.
type Program struct {
	Name     string
	Source   []string
	List     []Statement
	Symbols  map[string]*Symbol
	Errors   []Message
	Warnings []Message
	Start    int
	Entry    int
	Size     int
	image    []byte // from Start
	macros   []macro
	lines    map[int]int // address to source line
}

type base struct {
	at   value
	size int
}

type pooled struct {
	c    constant
	key  string
	at   int
	line int
}

type assembler struct {
	*Program
	sect     *section
	sections []*section
	old      map[string]*Symbol // of the pass before
	bases    map[int]base
	pool     []pooled
	pools    int
	known    map[string]int // the literals of the pass before, by pool
	placed   map[string]int
	title    string
	line     *Statement
	last     bool // the pass that counts
	stop     bool
	refs     map[string][]int
}

// Assemble translates a source.
func Assemble(source string) *Program {
	a := &assembler{Program: &Program{}, old: map[string]*Symbol{}, known: map[string]int{}}
	a.Source = strings.Split(strings.ReplaceAll(strings.TrimRight(source, "\n"), "\r", ""), "\n")
	if len(a.Source) > maxLines {
		a.Errors = []Message{{0, 1, fmt.Sprintf("more than %d lines", maxLines)}}
		return a.Program
	}
	list, early := parse(a.Source)
	var seen string
	for i := 0; ; i++ {
		a.last = i == maxAccuracy
		a.pass(list)
		if a.last {
			break
		}
		var b strings.Builder
		for _, s := range a.sections {
			fmt.Fprint(&b, s.name, s.start, s.size, ";")
		}
		fmt.Fprint(&b, a.Size, len(a.Symbols), a.sum())
		switch {
		case b.String() == seen:
			i = maxAccuracy - 1
		case i == maxAccuracy-1:
			early = append(early, Message{0, 1, "the addresses depend on each other and do not settle"})
		}
		seen = b.String()
		a.old, a.known = a.Symbols, a.placed
	}
	for _, e := range early {
		if !slices.ContainsFunc(a.Errors, func(m Message) bool { return m.Line == e.Line }) {
			a.Errors = append(a.Errors, e)
		}
	}
	slices.SortStableFunc(a.Errors, func(x, y Message) int { return x.Line - y.Line })
	for name, at := range a.refs {
		if s := a.Symbols[name]; s != nil {
			s.Refs = at
		} else {
			a.Symbols[name] = &Symbol{Name: name, Refs: at}
		}
	}
	return a.Program
}

func (a *assembler) sum() (n int) {
	for _, s := range a.Symbols {
		n += s.Value*31 + s.Length
	}
	for k, v := range a.placed {
		n += v * len(k)
	}
	return n
}

// Count is the number of defined symbols.
func (p *Program) Count() (n int) {
	for _, s := range p.Symbols {
		if s.Type != "" {
			n++
		}
	}
	return n
}

func (a *assembler) fail(col int, err error) {
	a.line.Failed = true
	if a.last {
		a.Errors = append(a.Errors, Message{a.line.Line, col, err.Error()})
	}
}

func (a *assembler) warn(col int, f string, args ...any) {
	if a.last {
		a.Warnings = append(a.Warnings, Message{a.line.Line, col, fmt.Sprintf(f, args...)})
	}
}

// loc is the address of the statement at hand.
func (a *assembler) loc() int {
	if a.sect == nil {
		a.section("", false)
	}
	return a.sect.start + a.sect.at
}

func (a *assembler) section(name string, dummy bool) *section {
	for _, s := range a.sections {
		if s.name == name && s.dummy == dummy {
			a.sect = s
			return s
		}
	}
	s := &section{name: name, dummy: dummy}
	if !dummy {
		s.start = a.Start
		// The sections lie one behind the other, as long as they were last time.
		for _, x := range a.sections {
			if !x.dummy {
				s.start = (x.start + a.sizeOf(x) + 7) &^ 7
			}
		}
	}
	a.sections = append(a.sections, s)
	a.sect = s
	return s
}

func (a *assembler) sizeOf(s *section) int {
	if o := a.old["\x00"+s.name]; o != nil {
		return max(o.Value, s.size)
	}
	return s.size
}

func (a *assembler) advance(n int) error {
	a.loc()
	if a.sect.at += n; a.sect.start+a.sect.at > storage-4096 {
		a.sect.at -= n
		a.stop = true
		return bad("program exceeds available storage")
	}
	a.sect.size = max(a.sect.size, a.sect.at)
	return nil
}

func (a *assembler) align(n int) {
	if at := a.loc(); at%n != 0 {
		a.advance(n - at%n)
	}
}

// symbol looks up a name.
func (a *assembler) symbol(name string) (value, error) {
	if name == "" {
		return value{}, bad("symbol expected")
	}
	if l := a.refs[name]; a.last && a.line.Line > 0 && !slices.Contains(l, a.line.Line) {
		a.refs[name] = append(l, a.line.Line)
	}
	s := a.Symbols[name]
	if s == nil {
		s = a.old[name]
	}
	if s == nil {
		// The registers have their names even without YREGS.
		if n := register(name); n >= 0 {
			delete(a.refs, name)
			return value{n: n, size: 1}, nil
		}
		if !a.last {
			return value{size: 1}, nil
		}
		return value{size: 1}, bad("undefined symbol %s", name)
	}
	v := value{s.Value, nil, s.Length}
	if s.sect != nil {
		// The section may have moved since.
		for _, x := range a.sections {
			if x.name == s.sect.name && x.dummy == s.sect.dummy {
				v.sect = x
			}
		}
		if v.sect == nil {
			v.sect = s.sect
		}
	}
	return v, nil
}

func register(name string) int {
	for i := range 16 {
		if name == fmt.Sprint("R", i) {
			return i
		}
	}
	return -1
}

func (a *assembler) define(name string, v value, kind string) {
	if name == "" {
		return
	}
	if s := a.Symbols[name]; s != nil {
		if kind != "CSECT" && kind != "DSECT" || s.Type != kind {
			a.fail(1, bad("symbol %s is already defined in line %d", name, s.Line))
		}
		return
	}
	if len(a.Symbols) >= maxSymbols {
		a.fail(1, bad("too many symbols"))
		return
	}
	a.Symbols[name] = &Symbol{Name: name, Value: v.n, Length: v.size, Type: kind, Line: a.line.Line, sect: v.sect}
}

func (a *assembler) label(size int) {
	if a.line.label != "" {
		a.define(a.line.label, value{a.loc(), a.sect, size}, "LABEL")
	}
}

// emit writes code at the location counter.
func (a *assembler) emit(b []byte) error {
	at := a.loc() - a.Start
	if err := a.advance(len(b)); err != nil {
		return err
	}
	if !a.sect.dummy && a.last && at >= 0 {
		if n := at + len(b); n > len(a.image) {
			a.image = append(a.image, make([]byte, n-len(a.image))...)
		}
		copy(a.image[at:], b)
	}
	a.line.Code = append(a.line.Code, b...)
	return nil
}

func (a *assembler) pass(list []Statement) {
	a.Symbols = map[string]*Symbol{}
	a.sections, a.sect = nil, nil
	a.bases = map[int]base{}
	a.pool, a.pools, a.placed = nil, 0, map[string]int{}
	a.List, a.Errors, a.Warnings, a.macros = nil, nil, nil, nil
	a.refs, a.lines = map[string][]int{}, map[int]int{}
	a.Name, a.Start, a.Entry, a.stop = "", 0, -1, false
	ended := false
	for _, s := range list {
		a.List = append(a.List, s)
		a.line = &a.List[len(a.List)-1]
		if s.op == "" || ended || a.stop {
			continue
		}
		at := len(a.List) - 1
		a.statement()
		a.line = &a.List[at]
		ended = s.op == "END"
	}
	if !ended {
		if len(a.List) == 0 {
			a.List = append(a.List, Statement{Loc: -1, Addr1: -1, Addr2: -1})
		}
		a.line = &a.List[len(a.List)-1]
		a.flush()
	}
	a.Size = 0
	for _, s := range a.sections {
		if !s.dummy {
			a.Size = max(a.Size, s.start+s.size-a.Start)
		}
		a.Symbols["\x00"+s.name] = &Symbol{Value: s.size}
	}
	if a.last {
		for n := range a.Symbols {
			if n[0] == 0 {
				delete(a.Symbols, n)
			}
		}
		if n := a.Size - len(a.image); n > 0 {
			a.image = append(a.image, make([]byte, n)...)
		}
	}
	if a.Entry < 0 {
		a.Entry = a.Start
	}
}

// flush writes the literals that wait for LTORG.
func (a *assembler) flush() {
	if len(a.pool) == 0 {
		a.pools++
		return
	}
	a.align(8)
	order := func(p pooled) int {
		n := p.c.length()
		for _, k := range []int{8, 4, 2} {
			if n%k == 0 {
				return -k
			}
		}
		return 0
	}
	slices.SortStableFunc(a.pool, func(x, y pooled) int { return order(x) - order(y) })
	if a.sect.dummy {
		for _, s := range a.sections {
			if !s.dummy {
				a.sect = s
				break
			}
		}
		a.align(8)
	}
	owner := a.line
	for _, p := range a.pool {
		a.List = append(a.List, Statement{Text: "=" + p.c.text, Loc: a.loc(), Addr1: -1, Addr2: -1})
		a.line = &a.List[len(a.List)-1]
		a.placed[fmt.Sprint(a.pools, p.key)] = a.loc()
		b, err := a.bytes(p.c)
		if err == nil {
			err = a.emit(b)
		}
		if err != nil {
			a.line = &Statement{Line: p.line}
			a.fail(1, err)
		}
	}
	a.line = owner
	a.pool = nil
	a.pools++
}

// literal returns the address of a literal.
func (a *assembler) literal(c constant) value {
	key := c.text
	if strings.Contains(key, "*") && c.paren {
		key += fmt.Sprint("@", a.line.Line)
	}
	if !slices.ContainsFunc(a.pool, func(p pooled) bool { return p.key == key }) {
		a.pool = append(a.pool, pooled{c: c, key: key, line: a.line.Line})
	}
	a.loc()
	return value{a.known[fmt.Sprint(a.pools, key)], a.sect, c.length()}
}

// Line finds the source line of an address.
func (p *Program) Line(at int) int { return p.lines[at] }
