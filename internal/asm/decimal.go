package asm

import (
	"encoding/binary"
	"math/big"
)

var ten = big.NewInt(10)

// packed reads a packed number.
func (m *Machine) packed(at uint32, n int) *big.Int {
	b := m.bytes(at, n)
	v := new(big.Int)
	digit := func(d byte) {
		if d > 9 {
			fault("%s: data exception, no packed number at %06X", m.name(), at)
		}
		v.Add(v.Mul(v, ten), big.NewInt(int64(d)))
	}
	for i, c := range b {
		if digit(c >> 4); i < n-1 {
			digit(c & 15)
		}
	}
	switch s := b[n-1] & 15; {
	case s < 10:
		fault("%s: data exception, no packed number at %06X", m.name(), at)
	case s == 0xB || s == 0xD:
		v.Neg(v)
	}
	return v
}

// pack stores a number. It reports whether digits were lost.
func (m *Machine) pack(at uint32, n int, v *big.Int) bool {
	b := m.bytes(at, n)
	minus := v.Sign() < 0
	rest, d := new(big.Int).Abs(v), new(big.Int)
	digit := func() byte {
		rest.QuoRem(rest, ten, d)
		return byte(d.Int64())
	}
	sign := byte(0xC)
	if minus {
		sign = 0xD
	}
	for i := n - 1; i >= 0; i-- {
		if i == n-1 {
			b[i] = digit()<<4 | sign
			continue
		}
		low := digit()
		b[i] = digit()<<4 | low
	}
	return rest.Sign() != 0
}

func (m *Machine) signDecimal(v *big.Int, over bool) {
	if m.compare(v.Sign() < 0, v.Sign() == 0); over {
		m.CC = 3
	}
}

func (m *Machine) convertDecimal(r byte, at uint32) { m.pack(at, 8, big.NewInt(int64(int32(m.R[r])))) }

func (m *Machine) convertBinary(r byte, at uint32) {
	v := m.packed(at, 8)
	if !v.IsInt64() || v.Int64() != int64(int32(v.Int64())) {
		fault("CVB: %v does not fit a register", v)
	}
	m.R[r] = uint32(v.Int64())
}

func (m *Machine) decimal(code byte, l1, l2 int, at1, at2 uint32) {
	switch code {
	case 0xF0: // SRP
		v := m.packed(at1, l1)
		round := int64(l2 - 1)
		n := int(at2 & 63)
		over := false
		if n < 32 {
			v.Mul(v, new(big.Int).Exp(ten, big.NewInt(int64(n)), nil))
		} else {
			minus := v.Sign() < 0
			v.Abs(v)
			v.Quo(v, new(big.Int).Exp(ten, big.NewInt(int64(63-n)), nil))
			v.Add(v, big.NewInt(round))
			if v.Quo(v, ten); minus {
				v.Neg(v)
			}
		}
		over = m.pack(at1, l1, v)
		m.signDecimal(v, over)
	case 0xF1: // MVO
		a, b := m.bytes(at1, l1), m.bytes(at2, l2)
		digit := func(i int) byte { // from the right
			if k := l2 - 1 - i/2; k >= 0 {
				return b[k] >> (4 * (i % 2)) & 15
			}
			return 0
		}
		a[l1-1] = a[l1-1]&15 | digit(0)<<4
		for i := 1; i < l1; i++ {
			a[l1-1-i] = digit(2*i-1) | digit(2*i)<<4
		}
	case 0xF2: // PACK
		a, b := m.bytes(at1, l1), append([]byte(nil), m.bytes(at2, l2)...)
		a[l1-1] = b[l2-1]>>4 | b[l2-1]<<4
		digit := func(i int) byte {
			if k := l2 - 1 - i; k >= 0 {
				return b[k] & 15
			}
			return 0
		}
		for i := 1; i < l1; i++ {
			a[l1-1-i] = digit(2*i-1) | digit(2*i)<<4
		}
	case 0xF3: // UNPK
		a, b := m.bytes(at1, l1), append([]byte(nil), m.bytes(at2, l2)...)
		a[l1-1] = b[l2-1]>>4 | b[l2-1]<<4
		for i := 1; i < l1; i++ {
			d := byte(0)
			if k := l2 - 1 - (i+1)/2; k >= 0 {
				d = b[k] >> (4 * ((i + 1) % 2)) & 15
			}
			a[l1-1-i] = 0xF0 | d
		}
	case 0xF8: // ZAP
		v := m.packed(at2, l2)
		m.signDecimal(v, m.pack(at1, l1, v))
	case 0xF9: // CP
		c := m.packed(at1, l1).Cmp(m.packed(at2, l2))
		m.compare(c < 0, c == 0)
	case 0xFA, 0xFB: // AP, SP
		a, b := m.packed(at1, l1), m.packed(at2, l2)
		if code == 0xFA {
			a.Add(a, b)
		} else {
			a.Sub(a, b)
		}
		m.signDecimal(a, m.pack(at1, l1, a))
	case 0xFC, 0xFD: // MP, DP
		if l2 > 8 || l2 >= l1 {
			fault("%s: specification exception, the second operand is too long", m.name())
		}
		a, b := m.packed(at1, l1), m.packed(at2, l2)
		if code == 0xFC {
			if m.pack(at1, l1, a.Mul(a, b)) {
				fault("MP: data exception, the first operand is too short")
			}
			return
		}
		if b.Sign() == 0 {
			fault("DP: divide by zero")
		}
		q, r := new(big.Int).QuoRem(a, b, new(big.Int))
		old := append([]byte(nil), m.bytes(at1, l1)...)
		if m.pack(at1, l1-l2, q) {
			copy(m.bytes(at1, l1), old)
			fault("DP: the quotient does not fit")
		}
		m.pack(at1+uint32(l1-l2), l2, r)
	}
}

// edit is ED and EDMK.
func (m *Machine) edit(a []byte, at, from uint32, mark bool) {
	fill := a[0]
	on, some, low := false, false, false
	var b byte
	for i, c := range a {
		switch c {
		case 0x20, 0x21:
			var d byte
			plus := false
			if low {
				d, low = b&15, false
			} else {
				b = m.bytes(from, 1)[0]
				from++
				d = b >> 4
				if s := b & 15; s > 9 {
					plus = s != 0xB && s != 0xD
				} else {
					low = true
				}
			}
			if d > 9 {
				fault("%s: data exception, no packed number at %06X", m.name(), from-1)
			}
			switch {
			case d != 0 || on:
				if a[i] = 0xF0 | d; mark && !on {
					m.R[1] = m.R[1]&^addressMask | at + uint32(i)
				}
				on, some = true, some || d != 0
			default:
				a[i] = fill
			}
			on = (on || c == 0x21) && !plus
		case 0x22:
			a[i], on, some = fill, false, false
		default:
			if !on && i > 0 {
				a[i] = fill
			}
		}
	}
	switch {
	case !some:
		m.CC = 0
	case on:
		m.CC = 1
	default:
		m.CC = 2
	}
}

func half(b []byte) int { return int(binary.BigEndian.Uint16(b)) }
