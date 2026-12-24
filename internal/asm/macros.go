package asm

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func (m *Machine) runMacro(x *macro) error {
	m.Macros++
	at := m.PC
	m.PC += 4
	addr := m.base([]byte{x.addr.base<<4 | byte(x.addr.disp>>8), byte(x.addr.disp)})
	if x.addr.index != 0 {
		addr = (addr + m.R[x.addr.index]) & addressMask
	}
	length := x.length
	if x.lenReg >= 0 {
		if length = int(int32(m.R[x.lenReg])); length < 0 || length > storage {
			fault("%s: invalid length %d", x.name, length)
		}
	}
	shown := false
	switch x.name {
	case "XPRNT", "XPUT", "XPNCH":
		m.print(m.bytes(addr, length), x.name != "XPNCH")
		shown = true
	case "XREAD", "XGET":
		b := m.bytes(addr, length)
		begun := time.Now()
		in, err := m.term.Ask("?")
		if m.spent += time.Since(begun); err != nil {
			return err
		}
		if m.CC = 0; strings.HasPrefix(in, "/*") { // the end of a card deck
			m.CC = 1
			return nil
		}
		copy(b, fit(encode(in), length, true, 0x40))
	case "XDUMP":
		if x.plain {
			for _, l := range m.State()[:4] {
				m.term.Print(l)
			}
		} else {
			m.dump(addr, length)
		}
		shown = true
	case "XDECI":
		m.number(x.reg, addr, 10)
	case "XHEXI":
		m.number(x.reg, addr, 16)
	case "XDECO":
		copy(m.bytes(addr, 12), encode(fmt.Sprintf("%12d", int32(m.R[x.reg]))))
	case "XHEXO":
		copy(m.bytes(addr, 8), encode(fmt.Sprintf("%08X", m.R[x.reg])))
	case "WTO":
		list := addr
		if x.plain {
			list = at + 4
		}
		n := half(m.bytes(list, 2))
		if x.plain {
			m.PC = at + uint32(4+n+2+n%2)
		}
		text := strings.TrimRight(decode(m.bytes(list+4, max(0, n-4))), " ")
		if x.plain {
			text = "WTO: " + text
		}
		m.term.Print(text)
		shown = true
	case "SAVE":
		m.multiple(true, x.reg, x.to, m.R[13]+saved(x.reg))
	case "RETURN":
		if x.reg >= 0 {
			rc := m.R[15]
			m.multiple(false, x.reg, x.to, m.R[13]+saved(x.reg))
			if x.rc < 0 {
				m.R[15] = rc
			}
		}
		if x.rc >= 0 {
			m.R[15] = uint32(x.rc)
		}
		if m.branch(m.R[14]); m.halted {
			m.Code = int(m.R[15] & 0xFFF)
		}
	}
	if shown {
		begun := time.Now()
		err := m.term.Sleep(macroPause)
		m.spent += time.Since(begun)
		return err
	}
	return nil
}

// saved is the place of a register in a save area.
func saved(r int) uint32 {
	if r >= 14 {
		return uint32(12 + 4*(r-14))
	}
	return uint32(20 + 4*r)
}

// print writes a line. Its first character moves the paper.
func (m *Machine) print(b []byte, control bool) {
	text := strings.TrimRight(visible(b), " ")
	if !control || text == "" {
		m.term.Print(text)
		return
	}
	switch text[0] {
	case ' ', '+':
	case '0':
		m.term.Print("")
	case '-':
		m.term.Print("")
		m.term.Print("")
	case '1':
		m.term.Clear()
	default:
		m.term.Print(text)
		return
	}
	m.term.Print(text[1:])
}

const maxDump = 4096

func (m *Machine) dump(at uint32, n int) {
	b := m.bytes(at, n)
	m.term.Print(fmt.Sprintf("DUMP FROM %06X LENGTH %d", at, n))
	for i := 0; i < min(n, maxDump); i += 16 {
		row := b[i:min(n, i+16)]
		var hex strings.Builder
		for _, c := range row {
			fmt.Fprintf(&hex, "%02X ", c)
		}
		m.term.Print(fmt.Sprintf("%06X: %-48s |%s|", at+uint32(i), hex.String(), decode(row)))
	}
	if n > maxDump {
		m.term.Print(fmt.Sprintf("(DUMP TRUNCATED TO %d BYTES)", maxDump))
	}
}

// number is XDECI and XHEXI. Register 1 gets the address after the number.
func (m *Machine) number(r int, at uint32, base int) {
	next := func() byte { return toASCII[m.bytes(at, 1)[0]] }
	for next() == ' ' {
		at++
	}
	var b strings.Builder
	if c := next(); base == 10 && (c == '-' || c == '+') {
		b.WriteByte(c)
		at++
	}
	most := 10
	if base == 16 {
		most = 8
	}
	digits := 0
	for ; ; at++ {
		c := next()
		if !(c >= '0' && c <= '9' || base == 16 && (c >= 'A' && c <= 'F' || c >= 'a' && c <= 'f')) || digits > most {
			break
		}
		b.WriteByte(c)
		digits++
	}
	m.R[1] = at
	var v int64
	var err error
	if base == 16 {
		var u uint64
		u, err = strconv.ParseUint(b.String(), 16, 32)
		v = int64(u)
	} else {
		v, err = strconv.ParseInt(b.String(), 10, 32)
	}
	if err != nil {
		m.CC = 3
		return
	}
	m.R[r] = uint32(v)
	m.sign(uint32(v))
}

// visible is decode with blanks for what a printer does not have.
func visible(b []byte) string {
	out := []byte(decode(b))
	for i, c := range out {
		if c == '.' && b[i] != 0x4B {
			out[i] = ' '
		}
	}
	return string(out)
}
