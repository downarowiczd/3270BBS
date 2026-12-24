package asm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"time"
)

// Terminal is where the macros read and write.
type Terminal interface {
	Print(text string)
	Clear()
	Ask(prompt string) (string, error)
	Sleep(time.Duration) error
	Stopped() error
}

const (
	maxSteps    = 40_000_000
	maxTime     = 40 * time.Second
	macroPause  = 100 * time.Millisecond
	addressMask = 0xFFFFFF
	saveArea    = 0xFFF00
)

// Machine is a System/360 without its channels and floating point.
type Machine struct {
	R      [16]uint32
	PC     uint32
	CC     byte
	Mask   byte
	Steps  int
	Macros int
	Code   int // the return code

	mem    []byte
	prog   *Program
	term   Terminal
	spent  time.Duration
	at     uint32 // the instruction at hand
	end    uint32
	halted bool
	budget int // instructions, 0 for the usual number
}

// trap ends a program.
type trap string

func fault(f string, a ...any) { panic(trap(fmt.Sprintf(f, a...))) }

// NewMachine has empty storage.
func NewMachine() *Machine { return &Machine{mem: make([]byte, storage)} }

func (m *Machine) load(p *Program) {
	*m = Machine{mem: m.mem, prog: p, budget: m.budget}
	clear(m.mem)
	copy(m.mem[p.Start:], p.image)
	m.end = uint32(p.Start + p.Size)
	m.PC = uint32(p.Entry)
	m.R[13] = saveArea
	m.R[15] = m.PC
}

// Run executes a program from its start.
func (m *Machine) Run(p *Program, t Terminal) (err error) {
	m.load(p)
	m.term = t
	defer func() {
		if e := recover(); e != nil {
			s, ok := e.(trap)
			if !ok {
				panic(e)
			}
			m.PC = m.at
			err = errors.New(string(s))
		}
	}()
	begun := time.Now()
	steps := maxSteps
	if m.budget > 0 {
		steps = m.budget
	}
	for !m.halted && m.PC != m.end {
		if err := m.step(); err != nil {
			m.PC = m.at
			return err
		}
		if m.Steps+m.Macros >= steps {
			fault("maximum iterations exceeded (%d)", steps)
		}
		if m.Steps&0xFFFF == 0 {
			if err := t.Stopped(); err != nil {
				return err
			}
			if time.Since(begun)-m.spent > maxTime {
				fault("maximum runtime exceeded (%v)", maxTime)
			}
		}
	}
	return nil
}

func (m *Machine) bytes(at uint32, n int) []byte {
	at &= addressMask
	if int(at)+n > len(m.mem) {
		fault("%s: address %06X is outside storage", m.name(), at)
	}
	return m.mem[at : int(at)+n : int(at)+n]
}

func (m *Machine) word(at uint32) uint32 { return binary.BigEndian.Uint32(m.bytes(at, 4)) }
func (m *Machine) half(at uint32) uint32 {
	return uint32(int32(int16(binary.BigEndian.Uint16(m.bytes(at, 2)))))
}
func (m *Machine) setWord(at uint32, v uint32) { binary.BigEndian.PutUint32(m.bytes(at, 4), v) }

// name is the operation at hand.
func (m *Machine) name() string {
	if int(m.at) >= len(m.mem) {
		return "?"
	}
	c := m.mem[m.at]
	if c == macroCode && m.prog != nil {
		if x := m.macro(m.at); x != nil {
			return x.name
		}
	}
	if o := byCode[c]; o != nil {
		return o.name
	}
	return fmt.Sprintf("%02X", c)
}

func (m *Machine) macro(at uint32) *macro {
	n := int(m.mem[at+1])<<16 | int(m.mem[at+2])<<8 | int(m.mem[at+3])
	if m.mem[at] == macroCode && n < len(m.prog.macros) {
		return &m.prog.macros[n]
	}
	return nil
}

func (m *Machine) base(f []byte) uint32 {
	d := uint32(f[0]&15)<<8 | uint32(f[1])
	if b := f[0] >> 4; b != 0 {
		d += m.R[b]
	}
	return d & addressMask
}

func (m *Machine) even(r byte, what string) {
	if r&1 != 0 {
		fault("%s: %s must be even, got %d", m.name(), what, r)
	}
}

func (m *Machine) sign(v uint32) {
	switch {
	case v == 0:
		m.CC = 0
	case int32(v) < 0:
		m.CC = 1
	default:
		m.CC = 2
	}
}

func (m *Machine) compare(less, equal bool) {
	switch {
	case equal:
		m.CC = 0
	case less:
		m.CC = 1
	default:
		m.CC = 2
	}
}

func (m *Machine) add(a, b uint32) uint32 {
	v := a + b
	if m.sign(v); int32((a^v)&(b^v)) < 0 {
		m.CC = 3
	}
	return v
}

func (m *Machine) sub(a, b uint32) uint32 {
	v := a - b
	if m.sign(v); int32((a^b)&(a^v)) < 0 {
		m.CC = 3
	}
	return v
}

func (m *Machine) addLogical(a, b, carry uint32) uint32 {
	v, c := bits.Add32(a, b, carry)
	m.CC = byte(c << 1)
	if v != 0 {
		m.CC |= 1
	}
	return v
}

func (m *Machine) logical(v uint32) uint32 {
	m.CC = 0
	if v != 0 {
		m.CC = 1
	}
	return v
}

func (m *Machine) multiply(r byte, by uint32) {
	m.even(r, "R1")
	v := int64(int32(m.R[r+1])) * int64(int32(by))
	m.R[r], m.R[r+1] = uint32(v>>32), uint32(v)
}

func (m *Machine) divide(r byte, by uint32) {
	m.even(r, "R1")
	if by == 0 {
		fault("%s: divide by zero", m.name())
	}
	n, d := int64(uint64(m.R[r])<<32|uint64(m.R[r+1])), int64(int32(by))
	if q := n / d; q != int64(int32(q)) || n == -1<<63 {
		fault("%s: the quotient does not fit a register", m.name())
	}
	m.R[r], m.R[r+1] = uint32(n%d), uint32(n/d)
}

// link is what BAL leaves in the register.
func (m *Machine) link(size uint32) uint32 {
	return size/2<<30 | uint32(m.CC)<<28 | uint32(m.Mask)<<24 | m.PC
}

// branch goes to an address from a register. Address 0 is the caller of the
// program.
func (m *Machine) branch(r uint32) {
	if m.PC = r & addressMask; m.PC == 0 {
		m.halted = true
	}
}

// The word may hold less than the instruction needs at the end of storage.
func (m *Machine) step() error {
	m.at = m.PC
	if m.PC&1 != 0 {
		fault("branch to the odd address %06X", m.PC)
	}
	code := m.bytes(m.PC, 2)
	if x := m.macroAt(m.PC); x != nil {
		return m.runMacro(x)
	}
	o := byCode[code[0]]
	if o == nil {
		fault("operation exception at %06X, X'%02X' is no instruction", m.PC, code[0])
	}
	code = m.bytes(m.PC, o.size())
	m.PC += uint32(o.size())
	m.Steps++
	m.execute(o, code)
	return nil
}

func (m *Machine) macroAt(at uint32) *macro {
	if m.mem[at] != macroCode || int(at)+4 > len(m.mem) {
		return nil
	}
	return m.macro(at)
}

func (m *Machine) execute(o *op, c []byte) {
	switch o.form {
	case fRR:
		m.executeRR(o.code, c[1]>>4, c[1]&15)
	case fRX:
		at := m.base(c[2:])
		if x := c[1] & 15; x != 0 {
			at = (at + m.R[x]) & addressMask
		}
		m.executeRX(o.code, c[1]>>4, at)
	case fRS, fRSS:
		m.executeRS(o.code, c[1]>>4, c[1]&15, m.base(c[2:]))
	case fSI, fS1:
		m.executeSI(o.code, c[1], m.base(c[2:]))
	default:
		m.executeSS(o.code, c[1], m.base(c[2:]), m.base(c[4:]))
	}
}

func (m *Machine) executeRR(code, r1, r2 byte) {
	v := m.R[r2]
	switch code {
	case 0x05, 0x0D, 0x0C: // BALR, BASR, BASSM
		link := m.PC
		if code == 0x05 {
			link = m.link(2)
		}
		if m.R[r1] = link; r2 != 0 {
			m.branch(v)
		}
	case 0x06: // BCTR
		if m.R[r1]--; r2 != 0 && m.R[r1] != 0 {
			if r1 == r2 {
				v--
			}
			m.branch(v)
		}
	case 0x07: // BCR
		if r2 != 0 && r1&(8>>m.CC) != 0 {
			m.branch(v)
		}
	case 0x0B: // BSM
		if r2 != 0 {
			m.branch(v)
		}
	case 0x0E:
		m.moveLong(r1, r2)
	case 0x0F:
		m.compareLong(r1, r2)
	case 0x10: // LPR
		if int32(v) < 0 {
			v = -v
		}
		if m.sign(v); int32(v) < 0 {
			m.CC = 3
		}
		m.R[r1] = v
	case 0x11: // LNR
		if int32(v) > 0 {
			v = -v
		}
		m.sign(v)
		m.R[r1] = v
	case 0x12:
		m.sign(v)
		m.R[r1] = v
	case 0x13:
		m.R[r1] = m.sub(0, v)
	case 0x18:
		m.R[r1] = v
	default: // the others have an RX form for a word
		m.arithmetic(code&15, r1, v)
	}
}

// arithmetic does what RR 1x and RX 5x have in common.
func (m *Machine) arithmetic(code, r byte, v uint32) {
	a := m.R[r]
	switch code {
	case 0x4:
		m.R[r] = m.logical(a & v)
	case 0x5:
		m.compare(a < v, a == v)
	case 0x6:
		m.R[r] = m.logical(a | v)
	case 0x7:
		m.R[r] = m.logical(a ^ v)
	case 0x8:
		m.R[r] = v
	case 0x9:
		m.compare(int32(a) < int32(v), a == v)
	case 0xA:
		m.R[r] = m.add(a, v)
	case 0xB:
		m.R[r] = m.sub(a, v)
	case 0xC:
		m.multiply(r, v)
	case 0xD:
		m.divide(r, v)
	case 0xE:
		m.R[r] = m.addLogical(a, v, 0)
	case 0xF:
		m.R[r] = m.addLogical(a, ^v, 1)
	}
}

func (m *Machine) executeRX(code, r byte, at uint32) {
	switch code {
	case 0x40:
		binary.BigEndian.PutUint16(m.bytes(at, 2), uint16(m.R[r]))
	case 0x41:
		m.R[r] = at
	case 0x42:
		m.bytes(at, 1)[0] = byte(m.R[r])
	case 0x43:
		m.R[r] = m.R[r]&^255 | uint32(m.bytes(at, 1)[0])
	case 0x44:
		m.executeOther(r, at)
	case 0x45, 0x4D: // BAL, BAS
		if m.R[r] = m.PC; code == 0x45 {
			m.R[r] = m.link(4)
		}
		m.PC = at
	case 0x46:
		if m.R[r]--; m.R[r] != 0 {
			m.PC = at
		}
	case 0x47:
		if r&(8>>m.CC) != 0 {
			m.PC = at
		}
	case 0x48:
		m.R[r] = m.half(at)
	case 0x49, 0x4A, 0x4B:
		m.arithmetic(code&15, r, m.half(at))
	case 0x4C:
		m.R[r] *= m.half(at)
	case 0x4E:
		m.convertDecimal(r, at)
	case 0x4F:
		m.convertBinary(r, at)
	case 0x50:
		m.setWord(at, m.R[r])
	default:
		m.arithmetic(code&15, r, m.word(at))
	}
}

// executeOther is EX.
func (m *Machine) executeOther(r byte, at uint32) {
	if at&1 != 0 {
		fault("EX: odd address %06X", at)
	}
	x := m.bytes(at, 2)[0]
	switch o := byCode[x]; {
	case x == 0x44:
		fault("EX: cannot execute another EX instruction")
	case m.macroAt(at) != nil:
		fault("EX: a macro cannot be executed")
	case o == nil:
		fault("EX: no instruction at address %06X", at)
	default:
		c := append([]byte(nil), m.bytes(at, o.size())...)
		if r != 0 {
			c[1] |= byte(m.R[r])
		}
		m.execute(o, c)
	}
}

func (m *Machine) executeRS(code, r1, r3 byte, at uint32) {
	n := at & 63
	switch code {
	case 0x86, 0x87: // BXH, BXLE
		limit := int32(m.R[r3|1])
		m.R[r1] += m.R[r3]
		if (int32(m.R[r1]) > limit) == (code == 0x86) {
			m.PC = at
		}
	case 0x88:
		m.R[r1] = uint32(uint64(m.R[r1]) >> n)
	case 0x89:
		m.R[r1] = uint32(uint64(m.R[r1]) << n)
	case 0x8A:
		m.R[r1] = uint32(int64(int32(m.R[r1])) >> n)
		m.sign(m.R[r1])
	case 0x8B:
		v, over := shiftLeft(int64(int32(m.R[r1]))<<32, n)
		m.R[r1] = uint32(v >> 32)
		if m.sign(m.R[r1]); over {
			m.CC = 3
		}
	case 0x8C, 0x8D, 0x8E, 0x8F:
		m.even(r1, "R1")
		v := uint64(m.R[r1])<<32 | uint64(m.R[r1+1])
		over := false
		switch code {
		case 0x8C:
			v >>= n
		case 0x8D:
			v <<= n
		case 0x8E:
			v = uint64(int64(v) >> n)
		case 0x8F:
			var w int64
			w, over = shiftLeft(int64(v), n)
			v = uint64(w)
		}
		m.R[r1], m.R[r1+1] = uint32(v>>32), uint32(v)
		if code >= 0x8E {
			m.compare(int64(v) < 0, v == 0)
			if over {
				m.CC = 3
			}
		}
	case 0x90, 0x98: // STM, LM
		m.multiple(code == 0x90, int(r1), int(r3), at)
	case 0xBA: // CS
		if v := m.word(at); v == m.R[r1] {
			m.setWord(at, m.R[r3])
			m.CC = 0
		} else {
			m.R[r1], m.CC = v, 1
		}
	case 0xBB: // CDS
		m.even(r1, "R1")
		m.even(r3, "R3")
		if a, b := m.word(at), m.word(at+4); a == m.R[r1] && b == m.R[r1+1] {
			m.setWord(at, m.R[r3])
			m.setWord(at+4, m.R[r3+1])
			m.CC = 0
		} else {
			m.R[r1], m.R[r1+1], m.CC = a, b, 1
		}
	case 0xBD, 0xBE, 0xBF: // CLM, STCM, ICM
		if code != 0xBE {
			m.CC = 0
		}
		n, first := uint32(0), true
		for i := range 4 {
			if r3&(8>>i) == 0 {
				continue
			}
			b := &m.bytes(at+n, 1)[0]
			n++
			shift := 24 - 8*i
			have := byte(m.R[r1] >> shift)
			switch code {
			case 0xBD:
				if have != *b && m.CC == 0 {
					m.compare(have < *b, false)
				}
			case 0xBE:
				*b = have
			case 0xBF:
				m.R[r1] = m.R[r1]&^(255<<shift) | uint32(*b)<<shift
				if first && *b >= 128 {
					m.CC = 1
				} else if *b != 0 && m.CC == 0 {
					m.CC = 2
				}
			}
			first = false
		}
	}
}

// shiftLeft shifts all but the sign.
func shiftLeft(v int64, n uint32) (int64, bool) {
	over := false
	for range n {
		w := v << 1
		over = over || (w^v) < 0
		v = w&(1<<63-1) | v&(-1<<63)
	}
	return v, over
}

func (m *Machine) multiple(save bool, from, to int, at uint32) {
	for r := from; ; r = (r + 1) & 15 {
		if save {
			m.setWord(at, m.R[r])
		} else {
			m.R[r] = m.word(at)
		}
		if at += 4; r == to {
			return
		}
	}
}

func (m *Machine) executeSI(code, i byte, at uint32) {
	b := &m.bytes(at, 1)[0]
	switch code {
	case 0x91:
		switch *b & i {
		case 0:
			m.CC = 0
		case i:
			m.CC = 3
		default:
			m.CC = 1
		}
	case 0x92:
		*b = i
	case 0x93: // TS
		m.CC = *b >> 7
		*b = 255
	case 0x94:
		*b &= i
		m.logical(uint32(*b))
	case 0x95:
		m.compare(*b < i, *b == i)
	case 0x96:
		*b |= i
		m.logical(uint32(*b))
	case 0x97:
		*b ^= i
		m.logical(uint32(*b))
	}
}

func (m *Machine) executeSS(code, l byte, at1, at2 uint32) {
	if code >= 0xF0 {
		m.decimal(code, int(l>>4)+1, int(l&15)+1, at1, at2)
		return
	}
	n := int(l) + 1
	a := m.bytes(at1, n)
	switch code {
	case 0xDC:
		for i := range a {
			a[i] = m.bytes(at2+uint32(a[i]), 1)[0]
		}
		return
	case 0xDD: // TRT
		m.CC = 0
		for i := range a {
			if f := m.bytes(at2+uint32(a[i]), 1)[0]; f != 0 {
				m.R[1] = m.R[1]&^addressMask | at1 + uint32(i)
				m.R[2] = m.R[2]&^255 | uint32(f)
				if m.CC = 1; i == n-1 {
					m.CC = 2
				}
				return
			}
		}
		return
	case 0xDE, 0xDF:
		m.edit(a, at1, at2, code == 0xDF)
		return
	case 0xE8: // MVCIN
		b := m.bytes(at2-uint32(n)+1, n)
		for i := range a {
			a[i] = b[n-1-i]
		}
		return
	}
	b := m.bytes(at2, n)
	any := byte(0)
	for i := range a { // from left to right, the fields may overlap
		switch code {
		case 0xD1:
			a[i] = a[i]&0xF0 | b[i]&0x0F
		case 0xD2:
			a[i] = b[i]
		case 0xD3:
			a[i] = a[i]&0x0F | b[i]&0xF0
		case 0xD4:
			a[i] &= b[i]
		case 0xD5:
			if a[i] != b[i] {
				m.compare(a[i] < b[i], false)
				return
			}
		case 0xD6:
			a[i] |= b[i]
		case 0xD7:
			a[i] ^= b[i]
		}
		any |= a[i]
	}
	switch code {
	case 0xD5:
		m.CC = 0
	case 0xD4, 0xD6, 0xD7:
		m.logical(uint32(any))
	}
}

func (m *Machine) moveLong(r1, r2 byte) {
	m.even(r1, "R1")
	m.even(r2, "R2")
	to, from := m.R[r1]&addressMask, m.R[r2]&addressMask
	l1, l2 := m.R[r1+1]&addressMask, m.R[r2+1]&addressMask
	pad := byte(m.R[r2+1] >> 24)
	m.compare(l1 < l2, l1 == l2)
	n := min(l1, l2)
	if n > 0 && to > from && to < from+n {
		m.CC = 3 // the fields overlap, nothing is moved
		return
	}
	copy(m.bytes(to, int(n)), m.bytes(from, int(n)))
	rest := m.bytes(to+n, int(l1-n))
	for i := range rest {
		rest[i] = pad
	}
	m.R[r1], m.R[r1+1] = (to+l1)&addressMask, m.R[r1+1]&^addressMask
	m.R[r2], m.R[r2+1] = (from+n)&addressMask, m.R[r2+1]-n
}

func (m *Machine) compareLong(r1, r2 byte) {
	m.even(r1, "R1")
	m.even(r2, "R2")
	pad := byte(m.R[r2+1] >> 24)
	m.CC = 0
	next := func(r byte) (byte, bool) {
		if m.R[r+1]&addressMask == 0 {
			return pad, false
		}
		return m.bytes(m.R[r], 1)[0], true
	}
	for {
		a, more1 := next(r1)
		b, more2 := next(r2)
		if !more1 && !more2 {
			break
		}
		if a != b {
			m.compare(a < b, false)
			break
		}
		if more1 {
			m.R[r1], m.R[r1+1] = (m.R[r1]+1)&addressMask, m.R[r1+1]-1
		}
		if more2 {
			m.R[r2], m.R[r2+1] = (m.R[r2]+1)&addressMask, m.R[r2+1]-1
		}
	}
}

// State describes the machine for the user, as REGS and an interrupt do.
func (m *Machine) State() []string {
	var out []string
	for i, n := range []string{"0-3", "4-7", "8-B", "C-F"} {
		r := m.R[i*4:]
		out = append(out, fmt.Sprintf("GPR %s:  %08X %08X %08X %08X", n, r[0], r[1], r[2], r[3]))
	}
	out = append(out, "FPR 0,2,4,6: 0.0000E+00 0.0000E+00 0.0000E+00 0.0000E+00",
		fmt.Sprintf("PSW: %08X %08X  24M.......  CC=%d MASK=%X ADDR=%06X", 0, m.PSW(), m.CC, m.Mask, m.PC))
	if m.prog == nil {
		return out
	}
	line := m.prog.Line(int(m.PC))
	if line == 0 {
		return out
	}
	size := 4
	if o := byCode[m.mem[m.PC]]; o != nil {
		size = o.size()
	}
	src := []rune(m.prog.Source[line-1])
	if len(src) > 70 {
		src = append(src[:67], '.', '.', '.')
	}
	m.at = m.PC
	return append(out, fmt.Sprintf("AT: %s LEN=%d LINE=%d", m.name(), size, line), "SRC: "+string(src))
}

// PSW is the second word of the program status.
func (m *Machine) PSW() uint32 { return uint32(m.CC)<<28 | uint32(m.Mask)<<24 | m.PC }
