package zmachine

import (
	"strconv"
	"strings"
	"time"
)

func (m *Machine) operands(types uint16, n int) []uint16 {
	var out []uint16
	for i := n - 1; i >= 0; i-- {
		switch types >> (2 * i) & 3 {
		case 0:
			out = append(out, m.fetchWord())
		case 1:
			out = append(out, uint16(m.fetch()))
		case 2:
			out = append(out, m.load16(m.fetch()))
		default:
			return out
		}
	}
	return out
}

func (m *Machine) step() {
	at := m.pc
	c := m.fetch()
	switch {
	case c == 0xBE && m.Version >= 5:
		x := m.fetch()
		m.extended(x, m.operands(uint16(m.fetch()), 4))
	case c < 0x80: // two operands, a constant or a variable each
		types := uint16(1<<2 | 1)
		if c&0x40 != 0 {
			types += 1 << 2
		}
		if c&0x20 != 0 {
			types++
		}
		m.two(at, c&31, m.operands(types, 2))
	case c < 0xB0:
		m.one(at, c&15, m.operands(uint16(c>>4&3), 1)[0])
	case c < 0xC0:
		m.none(at, c&15)
	case c < 0xE0:
		m.two(at, c&31, m.operands(uint16(m.fetch()), 4))
	case c == 0xEC || c == 0xFA: // up to eight operands
		types := m.fetchWord()
		m.many(at, c&31, m.operands(types, 8))
	default:
		m.many(at, c&31, m.operands(uint16(m.fetch()), 4))
	}
}

func truth(b bool) uint16 {
	if b {
		return 1
	}
	return 0
}

func (m *Machine) unknown(at int) { m.fail("no instruction %02X at %05X", m.mem[at], at) }

func (m *Machine) divide(a, b uint16) (q, r uint16) {
	if b == 0 {
		m.fail("division by zero at %05X", m.pc)
	}
	x, y := int(int16(a)), int(int16(b))
	return uint16(x / y), uint16(x % y)
}

func (m *Machine) two(at int, c byte, a []uint16) {
	if len(a) < 2 && c != 1 {
		m.unknown(at)
	}
	switch c {
	case 1: // je
		yes := false
		for _, v := range a[1:] {
			yes = yes || v == a[0]
		}
		m.branch(yes)
	case 2:
		m.branch(int16(a[0]) < int16(a[1]))
	case 3:
		m.branch(int16(a[0]) > int16(a[1]))
	case 4, 5: // dec_chk, inc_chk
		v := m.peek(byte(a[0]))
		if c == 4 {
			v--
			m.poke(byte(a[0]), v)
			m.branch(int16(v) < int16(a[1]))
			return
		}
		v++
		m.poke(byte(a[0]), v)
		m.branch(int16(v) > int16(a[1]))
	case 6:
		m.branch(m.link(a[0], parent) == a[1])
	case 7:
		m.branch(a[0]&a[1] == a[1])
	case 8:
		m.answer(a[0] | a[1])
	case 9:
		m.answer(a[0] & a[1])
	case 10:
		if a[0] == 0 {
			m.branch(false)
			return
		}
		x, bit := m.attribute(a[0], a[1])
		m.branch(m.mem[x]&bit != 0)
	case 11, 12:
		if a[0] == 0 {
			return
		}
		x, bit := m.attribute(a[0], a[1])
		if c == 11 {
			m.setByte(x, m.mem[x]|bit)
		} else {
			m.setByte(x, m.mem[x]&^bit)
		}
	case 13:
		m.poke(byte(a[0]), a[1])
	case 14:
		m.insert(a[0], a[1])
	case 15:
		m.answer(m.word(int(a[0] + 2*a[1])))
	case 16:
		m.answer(uint16(m.mem[a[0]+a[1]]))
	case 17:
		m.answer(m.getProperty(a[0], a[1]))
	case 18:
		data, _ := m.find(a[0], a[1])
		m.answer(uint16(data))
	case 19:
		m.answer(m.nextProperty(a[0], a[1]))
	case 20:
		m.answer(a[0] + a[1])
	case 21:
		m.answer(a[0] - a[1])
	case 22:
		m.answer(a[0] * a[1])
	case 23:
		q, _ := m.divide(a[0], a[1])
		m.answer(q)
	case 24:
		_, r := m.divide(a[0], a[1])
		m.answer(r)
	case 25:
		m.call(a, int(m.fetch()), false)
	case 26:
		m.call(a, -1, false)
	case 27: // the terminal keeps its colours
	case 28: // throw
		if n := int(a[1]); n > 0 && n <= len(m.frames) {
			m.frames = m.frames[:n]
			m.back(a[0])
			return
		}
		m.fail("throw to a routine that has ended")
	default:
		m.unknown(at)
	}
}

func (m *Machine) one(at int, c byte, a uint16) {
	switch c {
	case 0:
		m.branch(a == 0)
	case 1, 2:
		v := m.link(a, map[byte]int{1: sibling, 2: child}[c])
		m.answer(v)
		m.branch(v != 0)
	case 3:
		m.answer(m.link(a, parent))
	case 4:
		m.answer(m.propertySize(a))
	case 5:
		m.poke(byte(a), m.peek(byte(a))+1)
	case 6:
		m.poke(byte(a), m.peek(byte(a))-1)
	case 7:
		s, _ := m.text(int(a))
		m.print(s)
	case 8:
		m.call([]uint16{a}, int(m.fetch()), false)
	case 9:
		m.remove(a)
	case 10:
		m.print(m.objectName(a))
	case 11:
		m.back(a)
	case 12:
		m.pc += int(int16(a)) - 2
	case 13:
		s, _ := m.text(m.unpack(a, true))
		m.print(s)
	case 14:
		m.answer(m.peek(byte(a)))
	case 15:
		if m.Version < 5 {
			m.answer(^a)
		} else {
			m.call([]uint16{a}, -1, false)
		}
	}
}

func (m *Machine) none(at int, c byte) {
	switch c {
	case 0, 1:
		m.back(uint16(1 - c))
	case 2, 3:
		s, end := m.text(m.pc)
		m.pc = end
		if m.print(s); c == 3 {
			m.print("\n")
			m.back(1)
		}
	case 4:
	case 5, 6:
		if m.Version >= 5 {
			m.unknown(at)
		}
		if c == 6 {
			if data := m.screen.Restore(); data == nil || !m.load(data) {
				m.outcome(0)
			} else {
				m.screen.Split(0)
			}
			return
		}
		m.outcome(truth(m.screen.Save(m.position())))
	case 7:
		m.restart()
		m.screen.Erase(-1)
	case 8:
		m.back(m.pop())
	case 9:
		if m.Version < 5 {
			m.pop()
		} else {
			m.answer(uint16(len(m.frames)))
		}
	case 10:
		m.halted = true
	case 11:
		m.print("\n")
	case 12:
		m.showStatus()
	case 13: // verify
		size := int(m.word(0x1A)) * map[byte]int{3: 2, 4: 4, 5: 4, 7: 8, 8: 8}[m.Version]
		var sum uint16
		for _, b := range m.story[0x40:max(0x40, min(size, len(m.story)))] {
			sum += uint16(b)
		}
		m.branch(sum == m.Sum)
	case 15:
		m.branch(true)
	default:
		m.unknown(at)
	}
}

// outcome gives the result of SAVE and RESTORE.
func (m *Machine) outcome(v uint16) {
	if m.Version == 3 {
		m.branch(v != 0)
	} else {
		m.answer(v)
	}
}

func (m *Machine) showStatus() {
	if m.Version == 3 {
		m.screen.Status(m.status())
	}
}

func (m *Machine) many(at int, c byte, a []uint16) {
	need := [32]int{1, 3, 3, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 1, 1, 1, 1, 1, 1, 0, 0, 3, 1, 1, 1, 2, 4, 3, 2, 1}
	if len(a) < need[c] {
		m.unknown(at)
	}
	arg := func(i int, or uint16) uint16 {
		if i < len(a) {
			return a[i]
		}
		return or
	}
	switch c {
	case 0, 12:
		m.call(a, int(m.fetch()), false)
	case 1:
		m.setWord(int(a[0]+2*a[1]), a[2])
	case 2:
		m.setByte(int(a[0]+a[1]), byte(a[2]))
	case 3:
		data, size := m.find(a[0], a[1])
		switch {
		case data == 0:
			m.fail("object %d has no property %d", a[0], a[1])
		case size == 1:
			m.setByte(data, byte(a[2]))
		default:
			m.setWord(data, a[2])
		}
	case 4:
		m.read(int(a[0]), int(arg(1, 0)), arg(2, 0), arg(3, 0))
	case 5:
		m.print(m.char(a[0]))
	case 6:
		m.print(strconv.Itoa(int(int16(a[0]))))
	case 7:
		m.random(int(int16(a[0])))
	case 8:
		m.push(a[0])
	case 9:
		v := m.pop()
		m.poke(byte(a[0]), v)
	case 10:
		m.screen.Split(int(a[0]))
	case 11:
		m.window = int(a[0])
		m.screen.Window(m.window)
	case 13:
		if n := int(int16(a[0])); n < 0 {
			m.window = 0
			m.screen.Erase(n)
		} else {
			m.screen.Erase(n)
		}
	case 14:
		if a[0] == 1 {
			m.screen.EraseLine()
		}
	case 15:
		if m.window == 1 {
			m.screen.SetCursor(int(a[0]), int(arg(1, 1)))
		}
	case 16:
		row, col := m.screen.Cursor()
		m.setWord(int(a[0]), uint16(row))
		m.setWord(int(a[0])+2, uint16(col))
	case 17:
		if a[0] == 0 {
			m.style = 0
		} else {
			m.style |= Style(a[0]) & 15
		}
	case 18, 20, 21: // buffering, input streams and sounds
	case 19:
		m.stream(int(int16(a[0])), int(arg(1, 0)))
	case 22:
		m.readKey(arg(1, 0), arg(2, 0))
	case 23:
		m.scanTable(a[0], int(a[1]), int(a[2]), arg(3, 0x82))
	case 24:
		m.answer(^a[0])
	case 25, 26:
		m.call(a, -1, false)
	case 27:
		m.tokenise(int(a[0]), int(a[1]), int(arg(2, 0)), arg(3, 0) != 0)
	case 28:
		from := int(a[0] + a[2])
		for i, b := range m.encode(m.mem[from : from+int(a[1])]) {
			m.setByte(int(a[3])+i, b)
		}
	case 29:
		m.copyTable(int(a[0]), int(a[1]), int(int16(a[2])))
	case 30:
		m.printTable(int(a[0]), int(a[1]), int(arg(2, 1)), int(arg(3, 0)))
	case 31:
		m.branch(int(a[0]) <= m.top().args)
	}
}

func (m *Machine) extended(c byte, a []uint16) {
	switch c {
	case 0: // save, or save a table
		if len(a) > 0 {
			m.answer(0)
			return
		}
		m.answer(truth(m.screen.Save(m.position())))
	case 1:
		if len(a) > 0 {
			m.answer(0)
			return
		}
		if data := m.screen.Restore(); data == nil || !m.load(data) {
			m.answer(0)
		}
	case 2, 3:
		n := int(int16(a[1]))
		switch v := a[0]; {
		case n >= 0:
			m.answer(v << n)
		case c == 2:
			m.answer(v >> -n)
		default:
			m.answer(uint16(int16(v) >> -n))
		}
	case 4: // only the normal and the fixed font
		m.answer(truth(len(a) > 0 && (a[0] == 1 || a[0] == 4 || a[0] == 0)))
	case 9:
		m.keepUndo()
		m.answer(1)
	case 10:
		n := len(m.undo) - 1
		if n < 0 {
			m.answer(0)
			return
		}
		u := m.undo[n]
		m.undo = m.undo[:n]
		m.revert(u)
		m.answer(2)
	case 11:
		if len(a) > 0 && a[0] >= 32 {
			m.print(string(rune(a[0])))
		}
	case 12:
		m.answer(3)
	default:
		if c < 16 || c > 29 {
			m.fail("no extended instruction %02X at %05X", c, m.pc)
		}
	}
}

func (m *Machine) random(n int) {
	switch {
	case n > 0:
		m.answer(uint16(1 + m.rand.IntN(n)))
		return
	case n < 0:
		m.Seed(uint64(-n))
	default:
		m.Seed(uint64(time.Now().UnixNano()))
	}
	m.answer(0)
}

// Seed makes the story predictable.
func (m *Machine) Seed(n uint64) { m.rand = newRand(n) }

func (m *Machine) stream(n, table int) {
	switch n {
	case 1:
		m.mute = false
	case -1:
		m.mute = true
	case 2:
		m.setByte(0x11, m.mem[0x11]|1)
	case -2:
		m.setByte(0x11, m.mem[0x11]&^1)
	case 3:
		if len(m.tables) == 16 {
			m.fail("too many output tables")
		}
		m.setWord(table, 0)
		m.tables = append(m.tables, table)
	case -3:
		if n := len(m.tables); n > 0 {
			m.tables = m.tables[:n-1]
		}
	}
}

func (m *Machine) scanTable(x uint16, at, n int, form uint16) {
	size := int(form & 127)
	for ; n > 0 && size > 0; n-- {
		v := uint16(m.mem[at])
		if form&0x80 != 0 {
			v = m.word(at)
		}
		if v == x {
			m.answer(uint16(at))
			m.branch(true)
			return
		}
		at += size
	}
	m.answer(0)
	m.branch(false)
}

func (m *Machine) copyTable(from, to, n int) {
	switch {
	case to == 0:
		for i := range max(n, -n) {
			m.setByte(from+i, 0)
		}
	case n < 0 || from > to:
		for i := range max(n, -n) {
			m.setByte(to+i, m.mem[from+i])
		}
	default:
		for i := n - 1; i >= 0; i-- {
			m.setByte(to+i, m.mem[from+i])
		}
	}
}

func (m *Machine) printTable(at, width, height, skip int) {
	row, col := m.screen.Cursor()
	for i := range height {
		if i > 0 {
			if m.window == 1 {
				row++
				m.screen.SetCursor(row, col)
			} else {
				m.print("\n")
			}
		}
		var b strings.Builder
		for _, c := range m.mem[at : at+width] {
			b.WriteString(m.char(uint16(c)))
		}
		m.print(b.String())
		at += width + skip
	}
}

// read is a line of input. After limit tenths of a second the routine is
// called, which may end the input.
func (m *Machine) read(text, parse int, limit, routine uint16) {
	m.showStatus()
	size := int(m.mem[text])
	at := text + 1
	before := ""
	if m.Version >= 5 {
		at++
		for _, c := range m.mem[at : at+min(size, int(m.mem[text+1]))] {
			before += m.char(uint16(c))
		}
	} else {
		size--
	}
	if size < 1 {
		m.fail("no room for input")
	}
	if m.Version < 4 {
		limit = 0
	}
	line, end := "", byte(13)
	for have := before; ; {
		m.steps = 0
		var out bool
		var err error
		line, out, err = m.screen.ReadLine(have, size, time.Duration(limit)*time.Second/10)
		if err != nil {
			panic(stop{err})
		}
		if !out {
			break
		}
		have = line
		if m.interrupt(routine) {
			end = 0
			break
		}
		if m.halted {
			return
		}
	}
	n := 0
	for _, r := range strings.ToLower(line) {
		if n == size {
			break
		}
		m.setByte(at+n, m.code(r))
		n++
	}
	if m.Version >= 5 {
		m.setByte(text+1, byte(n))
	} else {
		m.setByte(at+n, 0)
	}
	if parse != 0 {
		m.tokenise(text, parse, 0, false)
	}
	if m.Version >= 5 {
		m.answer(uint16(end))
	}
}

func (m *Machine) readKey(limit, routine uint16) {
	for {
		m.steps = 0
		key, out, err := m.screen.ReadKey(time.Duration(limit) * time.Second / 10)
		switch {
		case err != nil:
			panic(stop{err})
		case !out:
			m.answer(uint16(key))
			return
		case m.interrupt(routine):
			m.answer(0)
			return
		case m.halted:
			return
		}
	}
}
