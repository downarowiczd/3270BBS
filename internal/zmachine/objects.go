package zmachine

// Objects of version 3 have 32 attributes and one-byte links, the later ones
// 48 attributes and two-byte links.

func (m *Machine) object(n uint16) int {
	if n == 0 {
		m.fail("there is no object 0")
	}
	table := int(m.word(0x0A))
	if m.Version == 3 {
		return table + 62 + 9*(int(n)-1)
	}
	return table + 126 + 14*(int(n)-1)
}

const (
	parent = iota
	sibling
	child
)

func (m *Machine) link(n uint16, which int) uint16 {
	if n == 0 {
		return 0
	}
	at := m.object(n)
	if m.Version == 3 {
		return uint16(m.mem[at+4+which])
	}
	return m.word(at + 6 + 2*which)
}

func (m *Machine) setLink(n uint16, which int, v uint16) {
	at := m.object(n)
	if m.Version == 3 {
		m.setByte(at+4+which, byte(v))
		return
	}
	m.setWord(at+6+2*which, v)
}

func (m *Machine) properties(n uint16) int {
	at := m.object(n)
	if m.Version == 3 {
		return int(m.word(at + 7))
	}
	return int(m.word(at + 12))
}

func (m *Machine) objectName(n uint16) string {
	if n == 0 {
		return ""
	}
	at := m.properties(n)
	if m.mem[at] == 0 {
		return ""
	}
	s, _ := m.text(at + 1)
	return s
}

func (m *Machine) attribute(n, a uint16) (at int, bit byte) {
	if limit := uint16(48); a >= limit || m.Version == 3 && a >= 32 {
		m.fail("there is no attribute %d", a)
	}
	return m.object(n) + int(a/8), 0x80 >> (a % 8)
}

func (m *Machine) remove(n uint16) {
	p := m.link(n, parent)
	if p == 0 {
		return
	}
	next := m.link(n, sibling)
	if c := m.link(p, child); c == n {
		m.setLink(p, child, next)
	} else {
		for c != 0 && m.link(c, sibling) != n {
			c = m.link(c, sibling)
		}
		if c != 0 {
			m.setLink(c, sibling, next)
		}
	}
	m.setLink(n, parent, 0)
	m.setLink(n, sibling, 0)
}

func (m *Machine) insert(n, to uint16) {
	m.remove(n)
	m.setLink(n, sibling, m.link(to, child))
	m.setLink(n, parent, to)
	m.setLink(to, child, n)
}

// property reads the size byte at an address.
func (m *Machine) property(at int) (number, size, data int) {
	b := m.mem[at]
	if m.Version == 3 {
		return int(b & 31), int(b>>5) + 1, at + 1
	}
	if b&0x80 == 0 {
		return int(b & 63), int(b>>6) + 1, at + 1
	}
	if size = int(m.mem[at+1] & 63); size == 0 {
		size = 64
	}
	return int(b & 63), size, at + 2
}

func (m *Machine) firstProperty(n uint16) int {
	at := m.properties(n)
	return at + 1 + 2*int(m.mem[at])
}

// find returns the data of a property; 0 if the object does not have it.
func (m *Machine) find(n, p uint16) (data, size int) {
	if n == 0 {
		return 0, 0
	}
	for at := m.firstProperty(n); m.mem[at] != 0; {
		number, size, data := m.property(at)
		if number == int(p) {
			return data, size
		}
		if number < int(p) {
			break
		}
		at = data + size
	}
	return 0, 0
}

func (m *Machine) getProperty(n, p uint16) uint16 {
	switch data, size := m.find(n, p); {
	case data == 0:
		return m.word(int(m.word(0x0A)) + 2*int(p-1))
	case size == 1:
		return uint16(m.mem[data])
	default:
		return m.word(data)
	}
}

func (m *Machine) nextProperty(n, p uint16) uint16 {
	at := m.firstProperty(n)
	if p != 0 {
		data, size := m.find(n, p)
		if data == 0 {
			m.fail("object %d has no property %d", n, p)
		}
		at = data + size
	}
	if m.mem[at] == 0 {
		return 0
	}
	number, _, _ := m.property(at)
	return uint16(number)
}

func (m *Machine) propertySize(data uint16) uint16 {
	if data == 0 {
		return 0
	}
	b := m.mem[data-1]
	switch {
	case m.Version == 3:
		return uint16(b>>5) + 1
	case b&0x80 == 0:
		return uint16(b>>6) + 1
	case b&63 == 0:
		return 64
	}
	return uint16(b & 63)
}
