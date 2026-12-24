package asm

import (
	"fmt"
	"strings"
)

// parse takes the lines apart into label, operation and operands.
func parse(source []string) (list []Statement, errs []Message) {
	for i := 0; i < len(source); i++ {
		s := Statement{Line: i + 1, Text: source[i], Loc: -1, Addr1: -1, Addr2: -1}
		text := []rune(strings.ReplaceAll(source[i], "\t", "        "))
		if len(text) == 0 || text[0] == '*' || strings.HasPrefix(string(text), ".*") || strings.TrimSpace(string(text)) == "" {
			list = append(list, s)
			continue
		}
		more := len(text) >= 72 && text[71] != ' '
		line := string(text[:min(71, len(text))])
		at := 0
		word := func() (string, int) {
			for at < len(line) && line[at] == ' ' {
				at++
			}
			from := at
			for at < len(line) && line[at] != ' ' {
				at++
			}
			return line[from:at], from + 1
		}
		if line[0] != ' ' {
			s.label, _ = word()
			s.label = strings.ToUpper(s.label)
		}
		s.op, s.opCol = word()
		s.op = strings.ToUpper(s.op)
		for at < len(line) && line[at] == ' ' {
			at++
		}
		s.argCol = at + 1
		var open bool
		s.args, open = operands(line[at:])
		s.args = strings.TrimSpace(s.args)
		first := len(list)
		list = append(list, s)
		for more && i+1 < len(source) {
			next := []rune(strings.ReplaceAll(source[i+1], "\t", "        "))
			if len(next) == 0 || strings.TrimSpace(string(next[:min(15, len(next))])) != "" {
				break
			}
			i++
			more = len(next) >= 72 && next[71] != ' '
			list = append(list, Statement{Line: i + 1, Text: source[i], Loc: -1, Addr1: -1, Addr2: -1})
			if len(next) > 15 && (open || strings.HasSuffix(s.args, ",")) {
				s.args, open = operands(s.args + string(next[15:min(71, len(next))]))
				s.args = strings.TrimSpace(s.args)
			}
		}
		if open {
			errs = append(errs, Message{s.Line, s.argCol, "unterminated string constant"})
		}
		list[first].args = s.args
	}
	return list, errs
}

// operands ends the operand field at the first blank that is not in quotes.
// Open reports a string without its end.
func operands(s string) (args string, open bool) {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if i = quoteEnd(s, i); i >= len(s) {
				return s, true
			}
		case ' ':
			return s[:i], false
		}
	}
	return s, false
}

// statement assembles a.line.
func (a *assembler) statement() {
	s := a.line
	if s.label != "" {
		for i := range len(s.label) {
			if c := s.label[i]; !isLetter(c) && (i == 0 || !isDigit(c)) {
				a.fail(1, bad("label '%s' must start with a letter or @, #, $ and hold no other special characters", s.label))
				s.label = ""
				break
			}
		}
		if len(s.label) > 8 {
			a.warn(1, "label '%s' exceeds 8 characters", s.label)
		}
	}
	if len([]rune(s.Text)) > 80 {
		a.warn(81, "line exceeds 80 characters")
	}
	o := ops[s.op]
	switch {
	case s.op == "":
		a.fail(1, bad("label %s without an operation", s.label))
	case directives[s.op]:
		a.directive()
	case o != nil:
		a.align(2)
		s.Loc = a.loc()
		a.label(o.size())
		code, err := a.instruction(o)
		if err != nil {
			a.fail(s.argCol, err)
			code = make([]byte, o.size())
			switch o.size() { // the lengths belong to the machine
			case 4:
				code[0] = 0x47
			case 6:
				code[0] = 0xD2
			default:
				code[0] = 0x07
			}
		}
		a.lines[s.Loc] = s.Line
		if err := a.emit(code); err != nil {
			a.fail(s.opCol, err)
		}
	case macros[s.op]:
		if s.op != "YREGS" {
			a.align(2)
			s.Loc = a.loc()
		}
		if err := a.macro(); err != nil {
			a.fail(s.argCol, err)
		}
	case missing[s.op]:
		a.fail(s.opCol, bad("instruction %s is not supported", s.op))
	default:
		a.fail(s.opCol, bad("Unknown mnemonic: %s", s.op))
	}
}

func (a *assembler) directive() {
	s := a.line
	fail := func(err error) {
		if err != nil {
			a.fail(s.argCol, err)
		}
	}
	switch s.op {
	case "START":
		if len(a.sections) > 0 {
			fail(bad("START must come first"))
			return
		}
		if s.args != "" {
			n, err := a.number(s.args)
			if err == nil && (n < 0 || n > storage/2) {
				err = bad("invalid start address %s", s.args)
			}
			if fail(err); err != nil {
				n = 0
			}
			a.Start = (n + 7) &^ 7
		}
		fallthrough
	case "CSECT", "DSECT":
		c := a.section(s.label, s.op == "DSECT")
		s.Loc = a.loc()
		kind := "CSECT"
		if c.dummy {
			kind = "DSECT"
		} else if a.Name == "" {
			a.Name = s.label
		}
		if s.label != "" {
			a.define(s.label, value{c.start, c, 0}, kind)
		}
	case "END":
		a.flush()
		if e, _, _ := strings.Cut(s.args, ","); e != "" {
			p := scanner{a: a, s: e}
			v, err := p.expr()
			if fail(err); err == nil && v.sect != nil {
				a.Entry = v.n
			}
		}
	case "LTORG":
		a.align(8)
		s.Loc = a.loc()
		a.label(1)
		a.flush()
	case "ORG":
		if a.loc(); s.args == "" {
			a.sect.at = a.sect.size
			return
		}
		p := scanner{a: a, s: s.args}
		v, err := p.expr()
		if err == nil && (v.sect != a.sect || v.n < a.sect.start) {
			if err = bad("ORG must stay in its section"); !a.last {
				return
			}
		}
		if fail(err); err == nil {
			a.sect.at = v.n - a.sect.start
			fail(a.advance(0))
			s.Loc = a.loc()
			a.label(1)
		}
	case "EQU":
		if s.label == "" {
			fail(bad("EQU requires a label"))
			return
		}
		l := split(s.args)
		p := scanner{a: a, s: l[0]}
		v, err := p.expr()
		if err == nil && p.at < len(l[0]) {
			err = bad("unexpected %q in operand %s", l[0][p.at:], l[0])
		}
		if err == nil && len(l) > 1 && l[1] != "" {
			v.size, err = a.number(l[1])
		}
		fail(err)
		a.define(s.label, v, "EQU")
		s.Equ, s.Loc = true, v.n
	case "USING":
		l := split(s.args)
		if len(l) < 2 {
			fail(bad("USING needs an address and a register"))
			return
		}
		p := scanner{a: a, s: l[0]}
		v, err := p.expr()
		if fail(err); err != nil {
			return
		}
		for i, r := range l[1:] {
			n, err := a.register(r)
			if fail(err); err != nil {
				return
			}
			a.bases[n] = base{value{v.n + i*4096, v.sect, 0}, 4096}
		}
	case "DROP":
		if s.args == "" {
			clear(a.bases)
			return
		}
		for _, r := range split(s.args) {
			n, err := a.register(r)
			if fail(err); err == nil {
				delete(a.bases, n)
			}
		}
	case "CNOP":
		l := split(s.args)
		b, err := a.number(l[0])
		w := 0
		if err == nil && len(l) == 2 {
			w, err = a.number(l[1])
		}
		if err != nil || w != 4 && w != 8 || b < 0 || b >= w || b%2 != 0 {
			fail(bad("invalid CNOP"))
			return
		}
		a.align(2)
		s.Loc = a.loc()
		a.label(1)
		for a.loc()%w != b {
			fail(a.emit([]byte{0x07, 0}))
		}
	case "DC", "DS":
		a.data()
	case "COPY":
		fail(bad("COPY is not supported"))
	case "EXTRN":
		fail(bad("EXTRN is not supported, there is no other module"))
	}
}

func (a *assembler) data() {
	s := a.line
	if s.args == "" {
		a.label(1)
		a.fail(s.opCol, bad("%s requires operand", s.op))
		return
	}
	p := scanner{a: a, s: s.args}
	for first := true; first || p.take(','); first = false {
		c, err := p.constant(s.op == "DS")
		if err == nil {
			a.align(c.align())
		}
		if first {
			s.Loc = a.loc()
			if a.label(max(1, c.size)); s.op == "DS" && c.size == 0 && c.dup > 0 {
				a.Symbols[s.label].size(0)
			}
		}
		if err == nil {
			if s.op == "DS" {
				if c.length() > storage {
					err = bad("DC storage (%d x %d bytes) exceeds available storage", c.dup, c.size)
				} else {
					err = a.advance(c.length())
				}
			} else {
				var b []byte
				if b, err = a.bytes(c); err == nil {
					err = a.emit(b)
				}
			}
		}
		if err != nil {
			a.fail(s.argCol, err)
			return
		}
	}
	if p.at < len(p.s) {
		a.fail(s.argCol+p.at, bad("unexpected %q in operand", p.s[p.at:]))
	}
}

func (s *Symbol) size(n int) {
	if s != nil {
		s.Length = n
	}
}

// register reads a register or a mask.
func (a *assembler) register(s string) (int, error) {
	n, err := a.number(s)
	if err == nil && (n < 0 || n > 15) {
		err = bad("register or mask %s out of range 0-15", s)
	}
	return n, err
}

// address is an operand in storage.
type address struct {
	disp   int
	base   byte
	index  byte
	length int // -1 if it was not given
	std    int // the length that the operand has by itself
	at     int // the address, for the listing
}

// The meaning of the numbers in parentheses after the displacement.
type subfields int

const (
	subBase   subfields = iota // D(B)
	subIndex                   // D(X,B)
	subLength                  // D(L,B)
)

func (a *assembler) address(s string, form subfields) (ad address, err error) {
	p := scanner{a: a, s: s}
	v, err := p.expr()
	if err != nil {
		return ad, err
	}
	ad.length, ad.std = -1, max(1, v.size)
	explicit := false
	if p.take('(') {
		rest := s[p.at:]
		end := strings.LastIndexByte(rest, ')')
		if end < 0 || end != len(rest)-1 {
			return ad, bad("')' expected in %s", s)
		}
		l := split(rest[:end])
		if len(l) > 2 || len(l) == 2 && form == subBase {
			return ad, bad("too many subfields in %s", s)
		}
		if form == subBase {
			l = []string{"", l[0]}
		}
		if l[0] != "" {
			var n int
			if form == subLength {
				if n, err = a.number(l[0]); err == nil && (n < 0 || n > 256) {
					err = bad("invalid length %s", l[0])
				}
				ad.length = n
			} else {
				n, err = a.register(l[0])
				ad.index = byte(n)
			}
			if err != nil {
				return ad, err
			}
		}
		if len(l) == 2 {
			n, err := a.register(l[1])
			if err != nil {
				return ad, err
			}
			ad.base, explicit = byte(n), true
		}
	} else if p.at < len(s) {
		return ad, bad("unexpected %q in operand %s", s[p.at:], s)
	}
	ad.at = v.n
	if v.sect == nil {
		if ad.disp = v.n; ad.disp < 0 || ad.disp > 4095 {
			return ad, bad("displacement %d is outside 0-4095", v.n)
		}
		return ad, nil
	}
	if explicit {
		return ad, bad("%s has a base register already", s)
	}
	best := -1
	for r := range 16 {
		b, ok := a.bases[r]
		if !ok || b.at.sect == nil || b.at.sect != v.sect && (b.at.sect.dummy || v.sect.dummy) {
			continue
		}
		if d := v.n - b.at.n; d >= 0 && d < 4096 && (best < 0 || d <= ad.disp) {
			best, ad.disp = r, d
		}
	}
	if best < 0 {
		if !a.last {
			return ad, nil
		}
		name, _, _ := strings.Cut(s, "(")
		return ad, bad("symbol %s at address %06X is not addressable (no USING covers it)", name, v.n)
	}
	ad.base = byte(best)
	return ad, nil
}

func (ad address) field() [2]byte { return [2]byte{ad.base<<4 | byte(ad.disp>>8), byte(ad.disp)} }

func (a *assembler) instruction(o *op) ([]byte, error) {
	s := a.line
	args := split(s.args)
	want := map[format]int{fRR: 2, fRX: 2, fRS: 3, fRSS: 2, fSI: 2, fS1: 1, fSS1: 2, fSS2: 2, fSRP: 3, fBR: 1, fBC: 1}[o.form]
	if s.args == "" {
		if args = nil; o.name == "NOPR" {
			args = []string{"0"}
		}
	}
	if len(args) != want {
		return nil, bad("%s needs %d operand%s", o.name, want, plural(want))
	}
	var code []byte
	reg := func(i int) (byte, error) {
		n, err := a.register(args[i])
		return byte(n), err
	}
	put := func(ad address, first bool) {
		f := ad.field()
		code = append(code, f[0], f[1])
		if first {
			s.Addr1 = ad.at
		} else {
			s.Addr2 = ad.at
		}
	}
	length := func(ad address, limit int) (byte, error) {
		n := ad.length
		if n < 0 {
			n = ad.std
		}
		if n > limit {
			return 0, bad("length %d of %s exceeds %d", n, o.name, limit)
		}
		return byte(max(0, n-1)), nil
	}
	switch o.form {
	case fRR, fBR:
		r1, i := o.mask, 0
		if o.form == fRR {
			var err error
			if r1, err = reg(0); err != nil {
				return nil, err
			}
			i = 1
		}
		r2, err := reg(i)
		return []byte{o.code, r1<<4 | r2}, err
	case fRX, fBC:
		r1, i := o.mask, 0
		if o.form == fRX {
			var err error
			if r1, err = reg(0); err != nil {
				return nil, err
			}
			i = 1
		}
		ad, err := a.address(args[i], subIndex)
		code = []byte{o.code, r1<<4 | ad.index}
		put(ad, false)
		return code, err
	case fRS, fRSS:
		r1, err := reg(0)
		r3 := byte(0)
		if err == nil && o.form == fRS {
			r3, err = reg(1)
		}
		if err != nil {
			return nil, err
		}
		ad, err := a.address(args[want-1], subBase)
		code = []byte{o.code, r1<<4 | r3}
		put(ad, false)
		return code, err
	case fSI, fS1:
		ad, err := a.address(args[0], subBase)
		if err != nil {
			return nil, err
		}
		n := 0
		if o.form == fSI {
			if n, err = a.number(args[1]); err == nil && (n < -128 || n > 255) {
				err = bad("immediate value %s does not fit a byte", args[1])
			}
		}
		code = []byte{o.code, byte(n)}
		put(ad, true)
		return code, err
	}
	d1, err := a.address(args[0], subLength)
	if err != nil {
		return nil, err
	}
	form := subBase
	if o.form == fSS2 {
		form = subLength
	}
	d2, err := a.address(args[1], form)
	if err != nil {
		return nil, err
	}
	var l byte
	if o.form == fSS1 {
		if l, err = length(d1, 256); err != nil {
			return nil, err
		}
	} else {
		l1, err := length(d1, 16)
		if err != nil {
			return nil, err
		}
		var l2 byte
		if o.form == fSS2 {
			l2, err = length(d2, 16)
		} else if l2, err = reg(2); l2 > 9 && err == nil {
			err = bad("rounding digit %s is outside 0-9", args[2])
		}
		if err != nil {
			return nil, err
		}
		l = l1<<4 | l2
	}
	code = []byte{o.code, l}
	put(d1, true)
	put(d2, false)
	return code, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// macro is an ASSIST or a linkage macro. The machine meets it as an
// instruction X'E0' with its number.
type macro struct {
	name   string
	reg    int     // XDECI and the others; the first of SAVE and RETURN
	to     int     // the last register
	addr   address // the storage
	length int
	lenReg int // a register with the length, or -1
	rc     int // of RETURN; -1 leaves register 15
	plain  bool
}

const macroCode = 0xE0

func (a *assembler) macro() error {
	s := a.line
	args := split(s.args)
	if s.args == "" {
		args = nil
	}
	if s.op == "YREGS" {
		for i := range 16 {
			name := fmt.Sprint("R", i)
			if o := a.Symbols[name]; o != nil && o.Type == "EQU" && o.Value == i {
				continue // defined by hand as well
			}
			a.define(name, value{n: i, size: 1}, "EQU")
		}
		return nil
	}
	m := macro{name: s.op, reg: -1, to: -1, lenReg: -1, rc: -1}
	var err error
	var text []byte
	switch s.op {
	case "XREAD", "XGET", "XPRNT", "XPUT", "XPNCH", "XDUMP":
		if m.length = map[string]int{"XPRNT": 133, "XPUT": 133, "XDUMP": 64}[s.op]; m.length == 0 {
			m.length = 80
		}
		if len(args) == 0 && s.op == "XDUMP" {
			m.plain = true
			break
		}
		if len(args) < 1 || len(args) > 2 {
			err = bad("%s needs an address and a length", s.op)
			break
		}
		if m.addr, err = a.address(args[0], subIndex); err != nil || len(args) == 1 || args[1] == "" {
			break
		}
		if l := args[1]; l[0] == '(' && l[len(l)-1] == ')' {
			if n, e := a.register(l[1 : len(l)-1]); e == nil {
				m.lenReg = n
				break
			}
		}
		if m.length, err = a.number(args[1]); err == nil && (m.length < 0 || m.length > 65535) {
			err = bad("invalid length %s", args[1])
		}
	case "XDECI", "XDECO", "XHEXI", "XHEXO":
		if len(args) != 2 {
			err = bad("%s needs a register and an address", s.op)
			break
		}
		if m.reg, err = a.register(args[0]); err == nil {
			m.addr, err = a.address(args[1], subIndex)
		}
	case "WTO":
		up := strings.ToUpper(s.args)
		switch {
		case s.args == "":
			err = bad("WTO needs a text or MF=(E,address)")
		case strings.HasPrefix(up, "MF=(E,"):
			l := split(s.args[4 : len(s.args)-1])
			if len(l) != 2 || !strings.HasSuffix(up, ")") {
				err = bad("WTO needs MF=(E,address)")
				break
			}
			if r := l[1]; r[:min(1, len(r))] == "(" {
				var n int
				if n, err = a.register(strings.Trim(r, "()")); err == nil {
					m.addr = address{base: byte(n)}
				}
				break
			}
			m.addr, err = a.address(l[1], subIndex)
		default:
			p := scanner{a: a, s: args[0]}
			if args[0] != "" && args[0][0] == '(' {
				p.s = strings.Trim(args[0], "()")
			}
			var t string
			if t, err = p.quoted(); err != nil {
				break
			}
			m.plain = true
			t = strings.ReplaceAll(t, "&&", "&")
			b := encode(t)
			if len(b) > 125 {
				b = b[:125]
			}
			text = append([]byte{0, byte(len(b) + 4), 0, 0}, b...)
			text = append(text, 0, 0) // the call of the supervisor
			if len(text)%2 == 1 {
				text = append(text, 0)
			}
		}
	case "SAVE", "RETURN":
		if len(args) == 0 && s.op == "RETURN" {
			break
		}
		if len(args) == 0 || args[0] == "" && s.op == "SAVE" {
			err = bad("SAVE needs registers")
			break
		}
		if args[0] != "" {
			l := split(strings.Trim(args[0], "()"))
			if m.reg, err = a.register(l[0]); err != nil {
				err = bad("%s: register range %s is outside 0-15", s.op, args[0])
				break
			}
			if m.to = m.reg; len(l) > 1 {
				if m.to, err = a.register(l[1]); err != nil {
					err = bad("%s: register range %s is outside 0-15", s.op, args[0])
					break
				}
			}
		}
		for _, x := range args[1:] {
			if rc, ok := strings.CutPrefix(strings.ToUpper(x), "RC="); ok && s.op == "RETURN" && !strings.HasPrefix(rc, "(") {
				m.rc, err = a.number(rc)
			}
		}
	case "XLIMD":
	}
	a.lines[s.Loc] = s.Line
	size := 4 + len(text)
	if s.op == "RETURN" {
		size = 6
	}
	a.label(size)
	n := len(a.macros)
	a.macros = append(a.macros, m)
	code := append([]byte{macroCode, byte(n >> 16), byte(n >> 8), byte(n)}, text...)
	if s.op == "RETURN" {
		code = append(code, 0, 0)
	}
	if e := a.emit(code); err == nil {
		err = e
	}
	return err
}
