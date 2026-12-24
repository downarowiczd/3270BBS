package remote

// The TELNET protocol of the other computer (RFC 854).
const (
	iac, dont, do, wont, will, sb, se = 255, 254, 253, 252, 251, 250, 240

	optBinary, optEcho, optSGA, optType, optSize = 0, 1, 3, 24, 31
)

type telnet struct {
	rows  int
	state int
	verb  byte
	sub   []byte
	him   [256]bool // options that are on, of the other side and of this one
	us    [256]bool
	cr    bool
}

const (
	data = iota
	gotIAC
	gotVerb
	inSub
	inSubIAC
)

// feed separates the text from the protocol and returns what to answer.
func (t *telnet) feed(p []byte) (text, reply []byte) {
	for _, c := range p {
		switch t.state {
		case data:
			if c == iac {
				t.state = gotIAC
				continue
			}
			if t.cr && c == 0 {
				t.cr = false
				continue
			}
			t.cr = c == '\r'
			text = append(text, c)
		case gotIAC:
			t.state = data
			switch c {
			case iac:
				text = append(text, c)
			case do, dont, will, wont:
				t.verb, t.state = c, gotVerb
			case sb:
				t.sub, t.state = nil, inSub
			}
		case gotVerb:
			t.state = data
			reply = append(reply, t.negotiate(c)...)
		case inSub:
			if c == iac {
				t.state = inSubIAC
			} else if len(t.sub) < 256 {
				t.sub = append(t.sub, c)
			}
		case inSubIAC:
			t.state = inSub
			if c == se {
				t.state = data
				if len(t.sub) == 2 && t.sub[0] == optType && t.sub[1] == 1 {
					reply = append(reply, iac, sb, optType, 0, 'D', 'U', 'M', 'B', iac, se)
				}
			}
		}
	}
	return text, reply
}

func (t *telnet) negotiate(o byte) []byte {
	switch t.verb {
	case will, wont:
		on := t.verb == will && (o == optEcho || o == optSGA || o == optBinary)
		if on == t.him[o] && t.verb == wont || on && t.him[o] {
			return nil
		}
		t.him[o] = on
		if on {
			return []byte{iac, do, o}
		}
		return []byte{iac, dont, o}
	case do, dont:
		on := t.verb == do && (o == optType || o == optSize || o == optSGA || o == optBinary)
		if on == t.us[o] && t.verb == dont || on && t.us[o] {
			return nil
		}
		t.us[o] = on
		if !on {
			return []byte{iac, wont, o}
		}
		l := []byte{iac, will, o}
		if o == optSize {
			l = append(l, iac, sb, optSize, 0, cols, 0, byte(t.rows), iac, se)
		}
		return l
	}
	return nil
}
