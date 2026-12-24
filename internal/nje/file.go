package nje

import (
	"errors"
	"fmt"
	"time"
)

// File is a file on its way from a user of one node to a user of another.
type File struct {
	ID               int
	From, FromUser   string
	To, ToUser       string
	Job              string
	JobID            int
	Programmer       string
	DSName           string
	Proc, Step, DD   string
	Form, Writer     string
	Class, RecFM, CC byte // CC: 0 none, 1 machine, 2 ASA, 3 page mode
	LRECL            int
	Punch            bool
	Hops             int
	Entered          time.Time
	Records          [][]byte // EBCDIC or binary

	jobHeader, setHeader, trailer []byte // as received, when the file is passed on
}

// Bytes is the total length of the records.
func (f *File) Bytes() int {
	n := 0
	for _, r := range f.Records {
		n += len(r)
	}
	return n
}

const (
	generalLen = 0xD4 // job header, general section
	datasetLen = 0x70 // dataset header, general section
	trailerLen = 0x30
	recfmFixed = 0x80
	recfmVar   = 0x40
	ccASA      = 0x04
	ccMachine  = 0x02
)

func section(size int, kind, mod byte) []byte {
	s := make([]byte, size)
	put16(s, size)
	s[2], s[3] = kind, mod
	return s
}

func blank(s []byte, at ...int) {
	for _, a := range at {
		putName(s[a:a+8], "")
	}
}

func headerOf(sections ...[]byte) []byte {
	h := make([]byte, 4)
	for _, s := range sections {
		h = append(h, s...)
	}
	put16(h, len(h))
	return h
}

func (f *File) encodeJobHeader() []byte {
	if f.jobHeader != nil {
		h := append([]byte(nil), f.jobHeader...)
		put16(h[4+0x0E:], f.Hops)
		return h
	}
	g := section(generalLen, 0, 0)
	put16(g[4:], f.JobID)
	g[6], g[7] = 0xC1, 0xC1
	g[0x0B] = 1
	put16(g[0x0E:], f.Hops)
	blank(g, 0x10, 0x80, 0xAC, 0xB4, 0xBC)
	putName(g[0x18:0x20], f.Job)
	putName(g[0x20:0x28], f.FromUser)
	putTOD(g[0x38:], f.Entered)
	putName(g[0x40:0x48], f.From)
	putName(g[0x48:0x50], f.FromUser)
	putName(g[0x50:0x58], f.To)
	putName(g[0x58:0x60], "")
	putName(g[0x60:0x68], f.To)
	putName(g[0x68:0x70], f.ToUser)
	putName(g[0x70:0x78], f.To)
	putName(g[0x78:0x80], f.ToUser)
	putName(g[0x98:0xAC], f.Programmer)
	put32(g[0xC4:], uint32(len(f.Records)))
	put32(g[0xC8:], uint32(f.JobID))
	putName(g[0xCC:0xD4], f.From)
	return headerOf(g)
}

func (f *File) encodeSetHeader() []byte {
	if f.setHeader != nil {
		return f.setHeader
	}
	g := section(datasetLen, 0, 0)
	putName(g[0x04:0x0C], f.To)
	putName(g[0x0C:0x14], f.ToUser)
	putName(g[0x14:0x1C], f.Proc)
	putName(g[0x1C:0x24], f.Step)
	putName(g[0x24:0x2C], f.DD)
	put16(g[0x2C:], 1)
	g[0x2F] = 0xC1
	if f.Class != 0 {
		g[0x2F] = f.Class
	}
	put32(g[0x30:], uint32(len(f.Records)))
	g[0x35] = f.RecFM
	put16(g[0x36:], f.LRECL)
	g[0x38] = 1
	putName(g[0x3C:0x44], f.Form)
	blank(g, 0x44, 0x4C)
	putName(g[0x54:0x5C], f.Writer)
	putName(g[0x5C:0x64], f.DSName)
	g[0x64] = 0xA0 // print, no hold
	if f.Punch {
		g[0x64] = 0x60
	}
	putName(g[0x68:0x70], "LINE")
	return headerOf(g)
}

func (f *File) encodeTrailer() []byte {
	if f.trailer != nil {
		return f.trailer
	}
	g := section(trailerLen, 0, 0)
	putTOD(g[0x08:], f.Entered)
	putTOD(g[0x10:], f.Entered)
	put32(g[0x18:], uint32(len(f.Records)))
	return headerOf(g)
}

// general returns the general section of a header, at least size bytes long.
func general(h []byte, what string, size int) ([]byte, error) {
	if len(h) < 8 {
		return nil, fmt.Errorf("%s too short (%d)", what, len(h))
	}
	for b := h[4:min(len(h), max(be16(h), 4))]; len(b) >= 4; {
		n := be16(b)
		if n < 4 || n > len(b) {
			return nil, fmt.Errorf("%s: bad section length %d", what, n)
		}
		if b[2] == 0 && b[3] == 0 {
			g := make([]byte, max(n, size))
			copy(g, b[:n])
			return g, nil
		}
		b = b[n:]
	}
	return nil, errors.New(what + " without a general section")
}

func (f *File) readJobHeader(h []byte) error {
	g, err := general(h, "job header", generalLen)
	if err != nil {
		return err
	}
	f.jobHeader = h
	f.JobID = int(be32(g[0xC8:]))
	if f.JobID == 0 {
		f.JobID = be16(g[4:])
	}
	f.Job, f.Hops = name(g[0x18:0x20]), be16(g[0x0E:])
	f.Entered = fromTOD(g[0x38:])
	f.From, f.FromUser = name(g[0x40:0x48]), name(g[0x48:0x50])
	f.To, f.ToUser = name(g[0x60:0x68]), name(g[0x68:0x70])
	f.Programmer = name(g[0x98:0xAC])
	return nil
}

func (f *File) readSetHeader(h []byte) error {
	g, err := general(h, "dataset header", 0x78)
	if err != nil {
		return err
	}
	f.setHeader = h
	if n := name(g[0x04:0x0C]); n != "" {
		f.To, f.ToUser = n, name(g[0x0C:0x14])
	}
	f.Proc, f.Step, f.DD = name(g[0x14:0x1C]), name(g[0x1C:0x24]), name(g[0x24:0x2C])
	f.Class, f.RecFM, f.LRECL = g[0x2F], g[0x35], be16(g[0x36:])
	f.Form, f.Writer, f.DSName = name(g[0x3C:0x44]), name(g[0x54:0x5C]), name(g[0x5C:0x64])
	f.Punch = g[0x64]&0x40 != 0 && g[0x64]&0x80 == 0
	return nil
}

// A header travels in segments of up to 256 bytes: length, flags, and a
// sequence number whose high bit says that more segments follow.
const segment = 252

func headerRecords(rcb, srcb byte, h []byte) []record {
	var out []record
	h = h[4:]
	for seq := 0; ; seq++ {
		n := min(len(h), segment)
		d := make([]byte, 4, 4+n)
		put16(d, n+4)
		d[3] = byte(seq & 0x7F)
		if n < len(h) {
			d[3] |= 0x80
		}
		out = append(out, record{rcb: rcb, srcb: srcb, data: append(d, h[:n]...)})
		if h = h[n:]; len(h) == 0 {
			return out
		}
	}
}

type assembler struct {
	buf  []byte
	next byte
}

// add takes one segment and returns the header with its last segment. The
// first four bytes of a header are also those of its first segment.
func (a *assembler) add(d []byte) ([]byte, error) {
	if len(d) < 4 {
		return nil, fmt.Errorf("header segment too short (%d)", len(d))
	}
	if d[3]&0x7F != a.next {
		err := fmt.Errorf("header segment %d out of order", d[3]&0x7F)
		*a = assembler{}
		return nil, err
	}
	if a.next == 0 {
		a.buf = append([]byte(nil), d[:4]...)
	}
	a.buf = append(a.buf, d[4:]...)
	if len(a.buf) > 1<<16 {
		*a = assembler{}
		return nil, errors.New("header too long")
	}
	if d[3]&0x80 != 0 {
		a.next++
		return nil, nil
	}
	h := a.buf
	put16(h, len(h))
	h[2], h[3] = 0, 0
	*a = assembler{}
	return h, nil
}

const (
	srcbJobHeader = 0xC0
	srcbSetHeader = 0xE0
	srcbTrailer   = 0xD0
	srcbCancel    = 0x40
)

// dataRecords frames one data record. A record of more than 255 bytes, or one
// that does not fit a buffer, is spanned.
func (f *File) dataRecords(rcb byte, d []byte, limit int) []record {
	srcb := 0x80 | f.CC<<4
	if len(d) > maxRecord {
		d = d[:maxRecord]
	}
	if len(d) <= 255 {
		r := record{rcb: rcb, srcb: srcb, data: append([]byte{byte(len(d))}, d...)}
		if len(r.encode())+6 <= limit {
			return []record{r}
		}
	}
	room := min(255, (limit-16)*63/65)
	var out []record
	for total, first := len(d), true; first || len(d) > 0; first = false {
		n := min(len(d), room)
		h, span := []byte{byte(n)}, byte(1)
		if first {
			h, span = append(h, byte(total>>8), byte(total)), 2
		} else if n == len(d) {
			span = 3
		}
		out = append(out, record{rcb: rcb, srcb: srcb | span<<2, data: append(h, d[:n]...)})
		d = d[n:]
	}
	if len(out) == 1 { // a first segment needs a last one
		out = append(out, record{rcb: rcb, srcb: srcb | 3<<2, data: []byte{0}})
	}
	return out
}
