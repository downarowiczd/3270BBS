package nje

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
)

// Reasons in a NAK control record.
const (
	nakNoLink    = 1
	nakActive    = 2
	nakCollision = 3
	nakTemporary = 4
)

var nakText = map[byte]string{
	nakNoLink: "no such link", nakActive: "link already active",
	nakCollision: "connect collision", nakTemporary: "temporary condition",
}

// nakError is a refused OPEN.
type nakError byte

func (e nakError) Error() string {
	t := nakText[byte(e)]
	if t == "" {
		t = "refused"
	}
	return fmt.Sprintf("NAK %02X %s", byte(e), t)
}

// control is the record that opens a TCPNJE connection and answers the open.
type control struct {
	Type         string // OPEN, ACK or NAK
	RHost, OHost string
	RIP, OIP     net.IP
	Reason       byte
}

const controlLen = 33

func (c *control) encode() []byte {
	b := make([]byte, controlLen)
	putName(b[0:8], c.Type)
	putName(b[8:16], c.RHost)
	copy(b[16:20], c.RIP.To4())
	putName(b[20:28], c.OHost)
	copy(b[28:32], c.OIP.To4())
	b[32] = c.Reason
	return b
}

func readControl(r io.Reader) (*control, error) {
	b := make([]byte, controlLen)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	c := &control{
		Type: name(b[0:8]), RHost: name(b[8:16]), RIP: net.IP(b[16:20]),
		OHost: name(b[20:28]), OIP: net.IP(b[28:32]), Reason: b[32],
	}
	switch c.Type {
	case "OPEN", "ACK", "NAK":
		return c, nil
	}
	return nil, fmt.Errorf("not an NJE control record: type %q", c.Type)
}

// A block is a TTB (8 bytes), records that each begin with a TTR (4 bytes),
// and a TTR of zeros.
const maxBlock = 0xFFFF

func encodeBlock(records ...[]byte) ([]byte, error) {
	b := make([]byte, 8)
	for _, r := range records {
		if len(r) == 0 || len(r) > maxBlock {
			return nil, fmt.Errorf("bad record length %d", len(r))
		}
		b = append(b, 0, 0, byte(len(r)>>8), byte(len(r)))
		b = append(b, r...)
	}
	b = append(b, 0, 0, 0, 0)
	if len(b) > maxBlock {
		return nil, fmt.Errorf("block too large (%d)", len(b))
	}
	put16(b[2:], len(b))
	return b, nil
}

func readBlock(r io.Reader) ([][]byte, error) {
	var h [8]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	n := be16(h[2:])
	if n < 8 {
		return nil, fmt.Errorf("block length %d too small", n)
	}
	b := make([]byte, n-8)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	var out [][]byte
	for len(b) >= 4 {
		n := be16(b[2:])
		if n == 0 {
			break
		}
		if n > len(b)-4 {
			return nil, errors.New("a record exceeds its block")
		}
		out = append(out, b[4:4+n])
		b = b[4+n:]
	}
	return out, nil
}

// String control bytes: X'00' ends a record, X'40' alone aborts a file,
// 1000nnnn is n blanks, 101nnnnn is n times the next byte, 11nnnnnn is n
// literal bytes.
func compress(d []byte) []byte {
	var out []byte
	lit := 0 // start of the pending literals
	flush := func(end int) {
		for lit < end {
			n := min(end-lit, 63)
			out = append(append(out, 0xC0|byte(n)), d[lit:lit+n]...)
			lit += n
		}
	}
	for i := 0; i < len(d); {
		n := 1
		for i+n < len(d) && n < 31 && d[i+n] == d[i] {
			n++
		}
		if n < 3 && !(d[i] == 0x40 && n == 2) {
			i += n
			continue
		}
		flush(i)
		if d[i] == 0x40 {
			out = append(out, 0x80|byte(n))
		} else {
			out = append(out, 0xA0|byte(n), d[i])
		}
		i += n
		lit = i
	}
	flush(len(d))
	return append(out, 0)
}

const maxRecord = 0x7FF8

// expand reads one compressed record and returns it with the rest of b.
func expand(b []byte) (rec, rest []byte, aborted bool, err error) {
	for i := 0; i < len(b); {
		c := b[i]
		i++
		n := int(c & 0x1F)
		switch {
		case c == 0:
			return rec, b[i:], false, nil
		case c == 0x40:
			return nil, b[i:], true, nil
		case c&0xE0 == 0x80:
			rec = append(rec, bytes.Repeat([]byte{0x40}, n)...)
		case c&0xE0 == 0xA0:
			if i == len(b) {
				return nil, nil, false, errors.New("a run of characters exceeds the buffer")
			}
			rec = append(rec, bytes.Repeat(b[i:i+1], n)...)
			i++
		case c&0xC0 == 0xC0:
			n = int(c & 0x3F)
			if n > len(b)-i {
				return nil, nil, false, fmt.Errorf("%d literal bytes exceed the buffer", n)
			}
			rec = append(rec, b[i:i+n]...)
			i += n
		default:
			return nil, nil, false, fmt.Errorf("undefined string control byte X'%02X'", c)
		}
		if len(rec) > maxRecord+8 {
			return nil, nil, false, errors.New("record too long")
		}
	}
	return nil, nil, false, errors.New("record without an end")
}

// Record control bytes.
const (
	rcbRequest = 0x90
	rcbPermit  = 0xA0
	rcbDeny    = 0xB0
	rcbDone    = 0xC0
	rcbReady   = 0xD0
	rcbBCB     = 0xE0
	rcbControl = 0xF0
	rcbNMR     = 0x9A
)

type record struct {
	rcb, srcb byte
	data      []byte
	aborted   bool
}

// buffer is one transmission: a block control byte, the function control
// sequence and records.
type buffer struct {
	bcb     byte
	fcs     [2]byte
	records []record
}

var (
	allStreams = [2]byte{0x8F, 0xCF}
	soh        = []byte{0x01, 0x2D}
	ack0       = []byte{0x10, 0x70}
	synNAK     = []byte{0x32, 0x3D}
	dleSTX     = []byte{0x10, 0x02}
)

func (r *record) encode() []byte {
	b := []byte{r.rcb, r.srcb}
	switch {
	case r.rcb == rcbControl:
		return append(b, r.data...)
	case r.aborted:
		return append(b, 0x40)
	}
	return append(b, compress(r.data)...)
}

func (b *buffer) encode(framed bool) []byte {
	var out []byte
	if framed {
		out = append(out, dleSTX...)
	}
	out = append(out, b.bcb, b.fcs[0], b.fcs[1])
	for i := range b.records {
		out = append(out, b.records[i].encode()...)
	}
	if len(b.records) == 1 && b.records[0].rcb == rcbControl {
		return out
	}
	return append(out, 0)
}

func decodeBuffer(b []byte) (*buffer, error) {
	b = bytes.TrimPrefix(b, dleSTX)
	if len(b) < 3 {
		return nil, fmt.Errorf("buffer too short (%d)", len(b))
	}
	out := &buffer{bcb: b[0], fcs: [2]byte{b[1], b[2]}}
	for b = b[3:]; len(b) > 0 && b[0] != 0; {
		if len(b) < 2 {
			return out, fmt.Errorf("RCB %02X without SRCB", b[0])
		}
		r := record{rcb: b[0], srcb: b[1]}
		if r.rcb == rcbControl {
			n := len(b)
			if n > 2 && int(b[2]) >= 3 && int(b[2]) <= n {
				n = int(b[2])
			}
			r.data, b = b[2:n], b[n:]
		} else if r.rcb < 0x80 {
			return out, fmt.Errorf("undefined RCB %02X", r.rcb)
		} else {
			var err error
			if r.data, b, r.aborted, err = expand(b[2:]); err != nil {
				return out, fmt.Errorf("%s: %w", streamName(r.rcb), err)
			}
		}
		out.records = append(out.records, r)
	}
	return out, nil
}

func streamName(rcb byte) string {
	n := int(rcb>>4) - 8
	switch {
	case rcb == rcbNMR:
		return "NMR"
	case n > 0 && rcb&0xF == 9:
		return fmt.Sprintf("SYSOUT%d", n)
	case n > 0 && rcb&0xF == 8:
		return fmt.Sprintf("SYSIN%d", n)
	}
	return fmt.Sprintf("RCB%02X", rcb)
}

func isStream(rcb byte) bool { return rcb >= 0x90 && (rcb&0xF == 8 || rcb&0xF == 9) }

// streamOpen tells whether the function control sequence f lets a stream send.
func streamOpen(f [2]byte, rcb byte) bool {
	if f[0]&0x80 == 0 || f[1]&0x80 == 0 {
		return true // not a function control sequence
	}
	if f[0]&0x40 != 0 { // wait a bit
		return false
	}
	bit := 0
	switch {
	case rcb == rcbNMR:
		return f[1]&0x40 != 0
	case rcb&0xF == 8:
		bit = int(rcb>>4) - 9
	case rcb&0xF == 9:
		bit = 16 - int(rcb>>4)
	default:
		return true
	}
	if bit < 4 {
		return f[0]&(8>>bit) != 0
	}
	return f[1]&(8>>(bit-4)) != 0
}

// signon is the initial (I) or response (J) signon record.
type signon struct {
	node             string
	bufSize          int
	linePW, nodePW   string
	response, signof bool
}

const (
	srcbInitial  = 0xC9
	srcbResponse = 0xD1
	srcbSignoff  = 0xC2
)

func (s *signon) record() record {
	d := make([]byte, 0x29-2)
	d[0] = 0x29
	putName(d[1:9], s.node)
	d[9] = 1
	put16(d[0x12-2:], s.bufSize)
	putName(d[0x14-2:0x1C-2], s.linePW)
	putName(d[0x1C-2:0x24-2], s.nodePW)
	r := record{rcb: rcbControl, srcb: srcbInitial, data: d}
	if s.response {
		r.srcb = srcbResponse
	}
	return r
}

func parseSignon(r record) (*signon, error) {
	if r.rcb != rcbControl || r.srcb != srcbInitial && r.srcb != srcbResponse {
		return nil, fmt.Errorf("not a signon record (%02X %02X)", r.rcb, r.srcb)
	}
	d := r.data
	if len(d) < 0x24-2 {
		return nil, fmt.Errorf("signon record too short (%d)", len(d))
	}
	return &signon{
		node: name(d[1:9]), bufSize: be16(d[0x12-2:]),
		linePW: name(d[0x14-2 : 0x1C-2]), nodePW: name(d[0x1C-2 : 0x24-2]),
		response: r.srcb == srcbResponse,
	}, nil
}
