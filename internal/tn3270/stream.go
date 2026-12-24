package tn3270

import (
	"bytes"
	"slices"

	"github.com/racingmars/go3270"
)

// Commands, orders and attribute types of the 3270 data stream.
const (
	cmdWrite         = 0xf1
	cmdReadBuffer    = 0xf2
	cmdEraseWrite    = 0xf5
	cmdEraseWriteAlt = 0x7e

	orderSBA = 0x11
	orderIC  = 0x13
	orderSF  = 0x1d
	orderSA  = 0x28
	orderSFE = 0x29
	orderGE  = 0x08

	typeField     = 0xc0
	typeHighlight = 0x41
	typeColor     = 0x42

	attrProtectedSkip = 0xf0 // protected, autoskip
	attrInput         = 0xc1 // unprotected, modified data tag set
	attrInputHidden   = 0x4d // unprotected, non-display, modified data tag set
)

// addrCodes maps six bits to the EBCDIC graphic that carries them.
var addrCodes = func() (t [64]byte) {
	for i := range t {
		switch b := byte(i); {
		case b == 0:
			t[i] = 0x40
		case b == 0x21:
			t[i] = 0x61
		case b == 0x30:
			t[i] = 0xf0
		case b&0x0f >= 1 && b&0x0f <= 9 || b == 0x10 || b == 0x20:
			t[i] = b | 0xc0
		default:
			t[i] = b | 0x40
		}
	}
	t[0x10], t[0x20] = 0x50, 0x60
	return t
}()

func encodeAddr(a int) []byte {
	if a >= 1<<12 {
		return []byte{byte(a >> 8 & 0x3f), byte(a)}
	}
	return []byte{addrCodes[a>>6&0x3f], addrCodes[a&0x3f]}
}

func decodeAddr(hi, lo byte) int {
	if hi&0xc0 == 0 {
		return int(hi)<<8 | int(lo)
	}
	return int(hi&0x3f)<<6 | int(lo&0x3f)
}

// asciiBox replaces line graphics on terminals without code page 310.
var asciiBox = map[rune]rune{
	'─': '-', '│': '|', '┌': '+', '┐': '+', '└': '+', '┘': '+', '├': '+',
	'┤': '+', '┬': '+', '┴': '+', '┼': '+', '█': '#', '■': '#', '▌': '#',
	'▐': '#', '▀': '#', '▄': '#', '•': '*', '○': 'o', '═': '=', '║': '|',
	'↑': '^', '↓': 'v', '→': '>', '←': '<', '◆': '*',
}

type encoder struct {
	cp go3270.Codepage
	ge bool
}

func (e encoder) rune(b *bytes.Buffer, r rune) {
	if r == 0 {
		b.WriteByte(0x00)
		return
	}
	if !e.ge {
		if a, ok := asciiBox[r]; ok {
			r = a
		}
	}
	out := e.cp.Encode(string(r))
	switch {
	case len(out) == 1 && out[0] >= 0x40 && out[0] != 0xff:
		b.WriteByte(out[0])
	case len(out) == 2 && out[0] == orderGE && e.ge:
		b.Write(out)
	default:
		b.WriteByte(0x6f) // question mark
	}
}

func (e encoder) setAttr(b *bytes.Buffer, a Attr) {
	b.Write([]byte{orderSA, typeHighlight, byte(a.HL), orderSA, typeColor, byte(a.Color)})
}

func (p *Panel) attr(c Cell) Attr {
	if c.Color == go3270.DefaultColor {
		c.Attr.Color = Green
	}
	return c.Attr
}

// layout maps buffer addresses to the fields that begin there and to the
// protected attributes that end them, and marks the positions fields occupy.
func (p *Panel) layout() (start map[int]*Input, end map[int]bool, inside map[int]bool) {
	size := p.Rows * p.Cols
	start, end, inside = map[int]*Input{}, map[int]bool{}, map[int]bool{}
	for _, in := range p.Inputs {
		a := in.Row*p.Cols + in.Col
		start[(a-1+size)%size] = in
		for i := 0; i < in.Len; i++ {
			inside[a+i] = true
		}
	}
	for _, in := range p.Inputs {
		if a := (in.Row*p.Cols + in.Col + in.Len) % size; start[a] == nil && !inside[a] {
			end[a] = true
		}
	}
	return start, end, inside
}

func (e encoder) inputText(b *bytes.Buffer, in *Input) {
	n := 0
	cur := Attr{}
	for _, r := range in.Value {
		if n == in.Len {
			break
		}
		at := Attr{}
		if n < len(in.Attrs) {
			at = in.Attrs[n]
		}
		if at != cur {
			if cur = at; at == (Attr{}) {
				b.Write([]byte{orderSA, 0, 0})
			} else {
				e.setAttr(b, at)
			}
		}
		if m := in.Mark; m != nil && m.From < m.To {
			if n == m.From {
				e.setAttr(b, Attr{in.Attr.Color, m.HL})
			}
			if n == m.To {
				b.Write([]byte{orderSA, 0, 0})
			}
		}
		if r != 0 && r < ' ' {
			r = ' '
		}
		e.rune(b, r)
		n++
	}
	if m := in.Mark; m != nil && m.From < n && m.To >= n {
		b.Write([]byte{orderSA, 0, 0})
	}
	if cur != (Attr{}) {
		b.Write([]byte{orderSA, 0, 0})
	}
	for ; n < in.Len; n++ {
		b.WriteByte(0)
	}
}

// full encodes the panel as an erase/write.
func (e encoder) full(p *Panel) []byte {
	var b bytes.Buffer
	cmd := byte(cmdEraseWrite)
	if p.Rows*p.Cols != 24*80 {
		cmd = cmdEraseWriteAlt
	}
	wcc := byte(0xc3)
	if p.Alarm {
		wcc = 0xc7
	}
	if p.Busy {
		wcc &^= 2 // do not restore the keyboard
	}
	b.Write([]byte{cmd, wcc})
	start, end, _ := p.layout()
	cur := Attr{}
	sba := func(a int) {
		b.WriteByte(orderSBA)
		b.Write(encodeAddr(a))
	}
	pos := -1
	size := p.Rows * p.Cols
	for a := 0; a < size; a++ {
		if in := start[a]; in != nil {
			if pos != a {
				sba(a)
			}
			if cur != (Attr{}) {
				b.Write([]byte{orderSA, 0, 0})
				cur = Attr{}
			}
			fa := byte(attrInput)
			if in.Hidden {
				fa = attrInputHidden
			}
			color := in.Attr.Color
			if color == 0 {
				color = Green
			}
			b.Write([]byte{orderSFE, 3, typeField, fa, typeHighlight, byte(in.Attr.HL), typeColor, byte(color)})
			if a+in.Len < size {
				e.inputText(&b, in)
				a += in.Len
			}
			pos = a + 1
			continue
		}
		if end[a] || a == 0 {
			if pos != a {
				sba(a)
			}
			b.Write([]byte{orderSF, attrProtectedSkip})
			pos = a + 1
			continue
		}
		c := p.Cells[a]
		if c.R == 0 || c.R == ' ' && c.HL == 0 {
			continue
		}
		if pos != a {
			sba(a)
		}
		if at := p.attr(c); at != cur {
			e.setAttr(&b, at)
			cur = at
		}
		e.rune(&b, c.R)
		pos = a + 1
	}
	sba(min(p.CRow*p.Cols+p.CCol, size-1))
	b.WriteByte(orderIC)
	return b.Bytes()
}

func sameLayout(a, b *Panel) bool {
	if a == nil || a.Rows != b.Rows || a.Cols != b.Cols || len(a.Inputs) != len(b.Inputs) {
		return false
	}
	for i, x := range a.Inputs {
		y := b.Inputs[i]
		if x.Row != y.Row || x.Col != y.Col || x.Len != y.Len || x.Attr != y.Attr || x.Hidden != y.Hidden ||
			(x.Mark == nil) != (y.Mark == nil) || x.Mark != nil && *x.Mark != *y.Mark || !slices.Equal(x.Attrs, y.Attrs) {
			return false
		}
	}
	return true
}

// update encodes the protected cells in which p differs from prev. The input
// fields and the cursor are left as the user has them, unless inputs is set.
func (e encoder) update(prev, p *Panel, inputs bool) []byte {
	var b bytes.Buffer
	wcc := byte(0xc2)
	if p.Alarm {
		wcc = 0xc6
	}
	if p.Busy {
		wcc &^= 2 // do not restore the keyboard
	}
	b.Write([]byte{cmdWrite, wcc})
	start, end, inside := p.layout()
	cur := Attr{}
	pos := -1
	for a := 1; a < p.Rows*p.Cols; a++ {
		if start[a] != nil || end[a] || inside[a] {
			continue
		}
		c, o := p.Cells[a], prev.Cells[a]
		if c.R == 0 {
			c = Cell{R: ' '}
		}
		if o.R == 0 {
			o = Cell{R: ' '}
		}
		if c == o || c.R == ' ' && o.R == ' ' && c.HL == o.HL {
			continue
		}
		if pos != a {
			b.WriteByte(orderSBA)
			b.Write(encodeAddr(a))
		}
		if at := p.attr(c); at != cur {
			e.setAttr(&b, at)
			cur = at
		}
		e.rune(&b, c.R)
		pos = a + 1
	}
	if inputs {
		b.Write([]byte{orderSA, 0, 0})
		for _, in := range p.Inputs {
			b.WriteByte(orderSBA)
			b.Write(encodeAddr(in.Row*p.Cols + in.Col))
			e.inputText(&b, in)
		}
		b.WriteByte(orderSBA)
		b.Write(encodeAddr(p.CRow*p.Cols + p.CCol))
		b.WriteByte(orderIC)
	}
	return b.Bytes()
}

// Response is what the terminal sent with an attention key.
type Response struct {
	Key    AID
	Row    int
	Col    int
	Values map[string]string
}

func (e encoder) decode(p *Panel, rec []byte) (Response, bool) {
	r := Response{Values: map[string]string{}}
	for _, in := range p.Inputs {
		r.Values[in.Name] = ""
	}
	if len(rec) == 0 {
		return r, false
	}
	r.Key = AID(rec[0])
	if len(rec) < 3 {
		// CLEAR and the PA keys send no fields: keep what was displayed.
		for _, in := range p.Inputs {
			r.Values[in.Name] = in.Value
		}
		r.Row, r.Col = p.CRow, p.CCol
		return r, true
	}
	addr := decodeAddr(rec[1], rec[2])
	r.Row, r.Col = addr/p.Cols, addr%p.Cols
	byAddr := map[int]*Input{}
	for _, in := range p.Inputs {
		byAddr[in.Row*p.Cols+in.Col] = in
	}
	var in *Input
	var data []byte
	flush := func() {
		if in != nil {
			r.Values[in.Name] = e.text(data)
		}
		in, data = nil, nil
	}
	for i := 3; i < len(rec); i++ {
		if rec[i] == orderSBA && i+2 < len(rec) {
			flush()
			in = byAddr[decodeAddr(rec[i+1], rec[i+2])]
			i += 2
			continue
		}
		data = append(data, rec[i])
	}
	flush()
	return r, true
}

// decodeBuffer reads a whole buffer image. Empty positions become blanks, so
// typed text keeps its column.
func (e encoder) decodeBuffer(p *Panel, rec []byte, r *Response) bool {
	if len(rec) < 3 {
		return false
	}
	size := p.Rows * p.Cols
	cell := make([]rune, 0, size)
	put := func(c rune) { cell = append(cell, c) }
	for i := 3; i < len(rec) && len(cell) < size; i++ {
		switch b := rec[i]; {
		case b == orderSF && i+1 < len(rec):
			i++
			put(' ')
		case b == orderSFE && i+1 < len(rec):
			i += 1 + 2*int(rec[i+1])
			put(' ')
		case b == orderSA && i+2 < len(rec):
			i += 2
		case b == orderGE && i+1 < len(rec):
			i++
			put([]rune(e.cp.Decode([]byte{orderGE, rec[i]}) + " ")[0])
		case b < 0x40:
			put(' ')
		default:
			put([]rune(e.cp.Decode([]byte{b}) + " ")[0])
		}
	}
	if len(cell) < size {
		return false
	}
	for _, in := range p.Inputs {
		a := in.Row*p.Cols + in.Col
		if a+in.Len <= size {
			r.Values[in.Name] = string(bytes.TrimRight([]byte(string(cell[a:a+in.Len])), " "))
		}
	}
	return true
}

func (e encoder) text(b []byte) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c != 0 {
			out = append(out, c)
		}
	}
	return e.cp.Decode(out)
}
