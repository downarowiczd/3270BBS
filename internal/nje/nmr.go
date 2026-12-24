package nje

import (
	"fmt"
	"strings"
)

// NMR is a nodal message record: a message to a user, a command to a node, or
// the answer to one.
type NMR struct {
	flag, level, kind byte
	To, ToUser        string
	From, FromUser    string
	Text              string
	Command           bool
	raw               []byte // as received, for passing it on
}

// Limits of the text of one record.
const (
	MessagePiece = 124
	MaxCommand   = 132
	nmrHead      = 30
)

const (
	nmrCommand = 0x80 // NMRFLAG
	nmrUser    = 0x20 // to a user
	typeOwn    = 0x08 // NMRTYPE: the text begins with the user who sends it
	typeNoTime = 0x04 // NMRTYPE: the text does not begin with a time stamp
)

// NewMessage builds the record for one piece of text from one user to another.
func NewMessage(from, fromUser, to, toUser, text string) *NMR {
	m := &NMR{flag: nmrUser, level: 0x77, To: to, ToUser: toUser, From: from, FromUser: fromUser, Text: text}
	if fromUser != "" {
		m.kind = typeOwn | typeNoTime
	}
	return m
}

// NewReply builds a line of the answer to a command.
func NewReply(from, to, toUser, text string) *NMR {
	m := &NMR{level: 0x37, kind: typeNoTime, To: to, ToUser: toUser, From: from, Text: text}
	if toUser != "" {
		m.flag = nmrUser
	}
	return m
}

// NewCommand builds the record for a command to another node.
func NewCommand(from, fromUser, to, text string) *NMR {
	return &NMR{flag: nmrCommand | nmrUser, level: 0x77, To: to, From: from, FromUser: fromUser, Text: text, Command: true}
}

func (m *NMR) record() record {
	if m.raw != nil {
		return record{rcb: rcbNMR, srcb: 0x80, data: m.raw}
	}
	text := Encode(m.Text)
	if m.kind&typeOwn != 0 {
		p := make([]byte, 8, 8+len(text))
		putName(p, m.FromUser)
		text = append(p, text...)
	}
	b := make([]byte, nmrHead, nmrHead+len(text))
	b[0], b[1], b[2], b[3] = m.flag, m.level, m.kind, byte(len(text))
	putName(b[4:12], m.To)
	b[12] = 1
	user := m.ToUser
	if m.Command { // the user to whom the answer goes
		user = m.FromUser
	}
	if user != "" {
		putName(b[13:21], user)
	} else if !m.Command && m.flag&nmrUser == 0 {
		clear(b[13:21])
	}
	putName(b[21:29], m.From)
	b[29] = 1
	return record{rcb: rcbNMR, srcb: 0x80, data: append(b, text...)}
}

func parseNMR(d []byte) (*NMR, error) {
	if len(d) < nmrHead {
		return nil, fmt.Errorf("NMR too short (%d)", len(d))
	}
	m := &NMR{flag: d[0], level: d[1], kind: d[2], To: name(d[4:12]), From: name(d[21:29]), raw: append([]byte(nil), d...)}
	m.Command = m.flag&nmrCommand != 0
	text := d[nmrHead:]
	if !m.Command && m.kind&typeNoTime == 0 {
		text = text[min(8, len(text)):] // the length does not count the time stamp
	}
	if n := int(d[3]); n > 0 {
		text = text[:min(n, len(text))]
	}
	user := ""
	if m.flag&nmrUser != 0 {
		user = strings.Trim(name(d[13:21]), "\x00 ")
	}
	if m.Command {
		m.FromUser = user
	} else {
		m.ToUser = user
		if m.kind&typeOwn != 0 && len(text) >= 8 {
			m.FromUser, text = name(text[:8]), text[8:]
		}
	}
	m.Text = strings.TrimRight(Decode(text), " ")
	return m, nil
}

// formatted tells whether the record is a command whose text is binary.
func (m *NMR) formatted() bool { return m.Command && m.kind&0x02 != 0 }

// Reply tells whether the record answers a command.
func (m *NMR) Reply() bool { return !m.Command && m.level>>4 == 3 }
