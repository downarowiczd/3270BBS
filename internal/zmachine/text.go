package zmachine

import (
	"slices"
	"strings"
)

// char is the character of a ZSCII code.
func (m *Machine) char(z uint16) string {
	switch {
	case z == 13:
		return "\n"
	case z == 9:
		return "   "
	case z == 11:
		return "  "
	case z >= 32 && z < 127:
		return string(rune(z))
	case z >= 155 && int(z-155) < len(m.special):
		return string(m.special[z-155])
	}
	return ""
}

// code is the ZSCII code of a character.
func (m *Machine) code(r rune) byte {
	if r >= 32 && r < 127 {
		return byte(r)
	}
	if r == '\n' {
		return 13
	}
	if i := slices.Index(m.special, r); i >= 0 {
		return byte(155 + i)
	}
	return '?'
}

// text decodes the string at an address, and returns where it ends.
func (m *Machine) text(at int) (string, int) {
	var b strings.Builder
	end := m.decode(&b, at, false)
	return b.String(), end
}

func (m *Machine) decode(b *strings.Builder, at int, inner bool) int {
	shift, abbr, long := 0, 0, 0
	var code uint16
	for {
		w := m.word(at)
		at += 2
		for i := 10; i >= 0; i -= 5 {
			z := int(w >> i & 31)
			switch {
			case long > 0:
				code = code<<5 | uint16(z)
				if long--; long == 0 {
					b.WriteString(m.char(code))
				}
			case abbr > 0:
				n := 32*(abbr-1) + z
				abbr = 0
				if !inner {
					m.decode(b, 2*int(m.word(int(m.word(0x18))+2*n)), true)
				}
			case z == 0:
				b.WriteByte(' ')
				shift = 0
			case z < 4:
				abbr = z
				shift = 0
			case z < 6:
				shift = z - 3
			case shift == 2 && z == 6:
				long, code, shift = 2, 0, 0
			default:
				if c := []rune(m.alpha[shift]); shift == 2 && z == 7 {
					b.WriteByte('\n')
				} else {
					b.WriteString(m.char(uint16(m.code(c[z-6]))))
				}
				shift = 0
			}
		}
		if w&0x8000 != 0 {
			return at
		}
	}
}

// encode makes a dictionary word.
func (m *Machine) encode(word []byte) []byte {
	size := 6
	if m.Version >= 4 {
		size = 9
	}
	var z []byte
	for _, c := range word {
		r := []rune(m.char(uint16(c)))
		found := false
		for a := range m.alpha {
			i := -1
			if len(r) == 1 {
				i = slices.Index([]rune(m.alpha[a]), r[0])
			}
			if i < 0 || a == 2 && i < 2 {
				continue
			}
			if a > 0 {
				z = append(z, byte(a+3))
			}
			z = append(z, byte(i+6))
			found = true
			break
		}
		if !found {
			z = append(z, 5, 6, c>>5, c&31)
		}
	}
	for len(z) < size {
		z = append(z, 5)
	}
	out := make([]byte, 0, 6)
	for i := 0; i < size; i += 3 {
		w := uint16(z[i])<<10 | uint16(z[i+1])<<5 | uint16(z[i+2])
		if i+3 == size {
			w |= 0x8000
		}
		out = append(out, byte(w>>8), byte(w))
	}
	return out
}

// lookup finds a word in a dictionary; 0 if it is not there.
func (m *Machine) lookup(dict int, word []byte) int {
	key := m.encode(word)
	at := dict + 1 + int(m.mem[dict])
	size, n := int(m.mem[at]), int(int16(m.word(at+1)))
	at += 3
	entry := func(i int) []byte { return m.mem[at+i*size : at+i*size+len(key)] }
	if n < 0 { // not in order
		for i := range -n {
			if slices.Equal(entry(i), key) {
				return at + i*size
			}
		}
		return 0
	}
	lo, hi := 0, n
	for lo < hi {
		mid := (lo + hi) / 2
		switch slices.Compare(entry(mid), key) {
		case 0:
			return at + mid*size
		case -1:
			lo = mid + 1
		default:
			hi = mid
		}
	}
	return 0
}

// tokenise takes the text buffer apart into words.
func (m *Machine) tokenise(text, parse, dict int, keep bool) {
	if dict == 0 {
		dict = int(m.word(8))
	}
	first := text + 1
	var line []byte
	if m.Version >= 5 {
		first++
		line = m.mem[first : first+int(m.mem[text+1])]
	} else {
		end := first
		for m.mem[end] != 0 {
			end++
		}
		line = m.mem[first:end]
	}
	line = append([]byte(nil), line...)
	split := m.mem[dict+1 : dict+1+int(m.mem[dict])]
	n, limit := 0, int(m.mem[parse])
	add := func(from, to int) {
		if from == to || n == limit {
			return
		}
		at := parse + 2 + 4*n
		n++
		word := m.lookup(dict, line[from:to])
		if word != 0 || !keep {
			m.setWord(at, uint16(word))
		}
		m.setByte(at+2, byte(to-from))
		m.setByte(at+3, byte(first-text+from))
	}
	from := 0
	for i, c := range line {
		switch {
		case c == ' ':
			add(from, i)
			from = i + 1
		case slices.Contains(split, c):
			add(from, i)
			add(i, i+1)
			from = i + 1
		}
	}
	add(from, len(line))
	m.setByte(parse+1, byte(n))
}

// print sends text to the selected streams.
func (m *Machine) print(s string) {
	if n := len(m.tables); n > 0 {
		at := m.tables[n-1]
		size := int(m.word(at))
		for _, r := range s {
			m.setByte(at+2+size, m.code(r))
			size++
		}
		m.setWord(at, uint16(size))
		return
	}
	if m.mute || s == "" {
		return
	}
	style := m.style
	if m.mem[0x11]&2 != 0 {
		style |= Fixed
	}
	m.screen.Print(s, style)
}
