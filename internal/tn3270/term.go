package tn3270

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/racingmars/go3270"
)

const (
	iac  = 255
	dont = 254
	do   = 253
	wont = 252
	will = 251
	sb   = 250
	ayt  = 246
	se   = 240
	eor  = 239

	optBinary = 0
	optTType  = 24
	optEOR    = 25
)

// ErrTooSmall reports a terminal with fewer than 24 rows of 80 columns.
var ErrTooSmall = errors.New("terminal smaller than 24x80")

// Term is a connected 3270 display station.
type Term struct {
	Rows, Cols int
	// The whole display, for the few screens that are not laid out for one of
	// the three sizes.
	FullRows, FullCols int
	Type               string
	Codepage           string
	Graphics           bool

	// Bytes and records since the connection began.
	BytesIn, BytesOut, Sent atomic.Int64

	conn net.Conn
	enc  encoder
	recs chan []byte

	mu   sync.Mutex
	last *Panel
	err  error
}

// Accept negotiates TN3270 on a new connection and starts reading from it.
func Accept(conn net.Conn) (*Term, error) {
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	dev, err := go3270.NegotiateTelnet(conn)
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	t := &Term{conn: conn, Type: dev.TerminalType(), Graphics: dev.SupportsGE(), recs: make(chan []byte, 16)}
	rows, cols := dev.AltDimensions()
	t.enc = encoder{cp: dev.Codepage(), ge: dev.SupportsGE()}
	if t.enc.cp == nil {
		t.enc.cp = go3270.CodepageBracket()
	}
	t.Codepage = t.enc.cp.ID()
	if rows < 24 || cols < 80 {
		return t, ErrTooSmall
	}
	t.FullRows, t.FullCols = rows, cols
	// Three layouts exist; any other size uses the largest one that fits.
	switch {
	case cols != 80:
		rows = 24
	case rows >= 43:
		rows = 43
	case rows >= 32:
		rows = 32
	default:
		rows = 24
	}
	t.Rows, t.Cols = rows, 80
	if ar, ac := dev.AltDimensions(); rows != 24 && (ar != rows || ac != 80) {
		// The alternate size must match for buffer addresses to be right.
		t.Rows = 24
	}
	go t.read()
	return t, nil
}

// Model describes the display the way the menus show it, such as "2-310".
func (t *Term) Model() string {
	m := map[int]string{24: "2", 32: "3", 43: "4"}[t.Rows]
	if t.Graphics {
		return m + "-310"
	}
	return m + "-037"
}

func (t *Term) read() {
	defer close(t.recs)
	r := bufio.NewReaderSize(t.conn, 4096)
	for {
		rec, err := readRecord(r, t.conn, nil)
		if err != nil {
			t.mu.Lock()
			t.err = err
			t.mu.Unlock()
			return
		}
		t.BytesIn.Add(int64(len(rec)))
		t.recs <- rec
	}
}

// readRecord returns the data up to the next end-of-record mark. Telnet
// commands on the way are answered on w or handed to option.
func readRecord(r *bufio.Reader, w io.Writer, option func(cmd, opt byte, sub []byte)) ([]byte, error) {
	var rec []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if b != iac {
			if rec = append(rec, b); len(rec) > 1<<20 {
				return nil, errors.New("record too long")
			}
			continue
		}
		if b, err = r.ReadByte(); err != nil {
			return nil, err
		}
		switch b {
		case iac:
			rec = append(rec, iac)
		case eor:
			return rec, nil
		case ayt:
			fmt.Fprint(w, "\r\n[Yes]\r\n")
		case do, dont, will, wont:
			o, err := r.ReadByte()
			if err != nil {
				return nil, err
			}
			if option != nil {
				option(b, o, nil)
			} else if b == do && o == 6 { // timing mark
				w.Write([]byte{iac, wont, o})
			}
		case sb:
			var sub []byte
			for {
				c, err := r.ReadByte()
				if err != nil {
					return nil, err
				}
				if c == iac {
					if c, err = r.ReadByte(); err != nil {
						return nil, err
					}
					if c == se {
						break
					}
				}
				if len(sub) < 1024 {
					sub = append(sub, c)
				}
			}
			if option != nil && len(sub) > 0 {
				option(sb, sub[0], sub[1:])
			}
		}
	}
}

func writeRecord(w io.Writer, rec []byte) error {
	out := append(bytes.ReplaceAll(rec, []byte{iac}, []byte{iac, iac}), iac, eor)
	_, err := w.Write(out)
	return err
}

// Records delivers the inbound records. It is closed when the line drops.
func (t *Term) Records() <-chan []byte { return t.recs }

// Close ends the connection.
func (t *Term) Close() error { return t.conn.Close() }

// RemoteAddr is the address of the terminal.
func (t *Term) RemoteAddr() net.Addr { return t.conn.RemoteAddr() }

// Send writes one outbound record.
func (t *Term) Send(rec []byte) error {
	t.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	defer t.conn.SetWriteDeadline(time.Time{})
	t.BytesOut.Add(int64(len(rec)))
	t.Sent.Add(1)
	return writeRecord(t.conn, rec)
}

// Paint erases the screen and writes the panel.
func (t *Term) Paint(p *Panel) error {
	t.last = p.Clone()
	return t.Send(t.enc.full(p))
}

// Update changes the protected part of the screen and leaves the fields and
// the cursor alone. With inputs set, the fields are written as well. It falls
// back to Paint when the fields are not those now on the screen.
func (t *Term) Update(p *Panel, inputs bool) error {
	if !sameLayout(t.last, p) {
		return t.Paint(p)
	}
	rec := t.enc.update(t.last, p, inputs)
	t.last = p.Clone()
	if len(rec) == 2 {
		return nil
	}
	return t.Send(rec)
}

// Forget makes the next Update write the whole screen.
func (t *Term) Forget() { t.last = nil }

// Decode interprets an inbound record against the panel on the screen. When
// the panel asks for it, the screen buffer is read back first.
func (t *Term) Decode(p *Panel, rec []byte) (Response, bool) {
	r, ok := t.enc.decode(p, rec)
	if !ok || !p.Buffer || len(rec) < 3 {
		return r, ok
	}
	if t.RequestBuffer() != nil {
		return r, ok
	}
	timeout := time.After(3 * time.Second)
	for {
		select {
		case b, open := <-t.recs:
			if !open {
				return r, ok
			}
			if len(b) >= t.Rows*t.Cols/2 && t.enc.decodeBuffer(p, b, &r) {
				return r, ok
			}
		case <-timeout:
			p.Buffer = false
			return r, ok
		}
	}
}

// RequestBuffer asks the terminal for the contents of its screen. The answer
// arrives as a record that IsBuffer recognizes.
func (t *Term) RequestBuffer() error { return t.Send([]byte{cmdReadBuffer}) }

// DecodeBuffer interprets the answer to RequestBuffer.
func (t *Term) DecodeBuffer(p *Panel, rec []byte) (Response, bool) {
	r := Response{Key: KeyNone, Values: map[string]string{}}
	if len(rec) < 1000 || AID(rec[0]) != KeyNone {
		return r, false
	}
	return r, t.enc.decodeBuffer(p, rec, &r)
}

// Interject writes a panel between two records of the host that Proxy has
// connected. It may be called while another goroutine uses the terminal.
func (t *Term) Interject(p *Panel) error { return t.Send(t.enc.full(p)) }

// Host is a TN3270 host, seen from the terminal's end of the line.
type Host struct {
	conn net.Conn
	r    *bufio.Reader
	kind string
}

// NewHost starts a terminal of the given type on a connection to a host.
func NewHost(conn net.Conn, terminal string) *Host {
	return &Host{conn: conn, r: bufio.NewReader(conn), kind: terminal}
}

// Read returns the next record and answers the telnet options on the way.
func (h *Host) Read() ([]byte, error) { return readRecord(h.r, h.conn, h.option) }

// Write sends a record of the terminal.
func (h *Host) Write(rec []byte) error { return writeRecord(h.conn, rec) }

func (h *Host) option(cmd, opt byte, sub []byte) {
	known := opt == optBinary || opt == optTType || opt == optEOR
	switch {
	case cmd == do && known:
		h.conn.Write([]byte{iac, will, opt})
	case cmd == do:
		h.conn.Write([]byte{iac, wont, opt})
	case cmd == will && known:
		h.conn.Write([]byte{iac, do, opt})
	case cmd == will:
		h.conn.Write([]byte{iac, dont, opt})
	case cmd == sb && opt == optTType && len(sub) > 0 && sub[0] == 1:
		h.conn.Write(append(append([]byte{iac, sb, optTType, 0}, h.kind...), iac, se))
	}
}

// Proxy connects the terminal to another TN3270 host until that host closes
// the connection or the user presses PA3. onInput is called for each inbound
// record.
func (t *Term) Proxy(addr string, onInput func()) error {
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	host := NewHost(conn, t.Type)
	defer t.Forget()
	done := make(chan error, 1)
	go func() {
		for {
			rec, err := host.Read()
			if err == nil && len(rec) > 0 {
				err = t.Send(rec)
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	for {
		select {
		case rec, ok := <-t.recs:
			if !ok {
				return io.EOF
			}
			if onInput != nil {
				onInput()
			}
			if len(rec) > 0 && AID(rec[0]) == PA3 {
				return nil
			}
			if err := host.Write(rec); err != nil {
				return err
			}
		case err := <-done:
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}
