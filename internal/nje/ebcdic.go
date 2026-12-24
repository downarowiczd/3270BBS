// Package nje implements an NJE node over TCP/IP: the TCPNJE connection
// handshake, the NJE record formats, sessions with other nodes, routes, the
// store-and-forward spool, and files in NETDATA format.
package nje

import (
	"encoding/binary"
	"strings"
	"time"

	"golang.org/x/text/encoding/charmap"
)

var toEBCDIC, toLatin [256]byte

func init() {
	for i := range 256 {
		r := charmap.CodePage037.DecodeByte(byte(i))
		if r > 0xFF {
			r = '?'
		}
		toLatin[i] = byte(r)
		toEBCDIC[byte(r)] = byte(i)
	}
	toEBCDIC['\n'] = 0x25
}

// Encode converts text to EBCDIC code page 037.
func Encode(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r > 0xFF {
			r = '?'
		}
		out = append(out, toEBCDIC[byte(r)])
	}
	return out
}

// Decode converts EBCDIC to text; control characters become blanks.
func Decode(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		c = toLatin[c]
		if c < ' ' || c >= 0x7F && c < 0xA0 {
			c = ' '
		}
		s.WriteRune(rune(c))
	}
	return s.String()
}

func name(b []byte) string { return strings.TrimSpace(Decode(b)) }

func putName(b []byte, s string) {
	for i := range b {
		b[i] = 0x40
	}
	copy(b, Encode(strings.ToUpper(s)))
}

func be16(b []byte) int        { return int(binary.BigEndian.Uint16(b)) }
func be32(b []byte) uint32     { return binary.BigEndian.Uint32(b) }
func put16(b []byte, n int)    { binary.BigEndian.PutUint16(b, uint16(n)) }
func put32(b []byte, n uint32) { binary.BigEndian.PutUint32(b, n) }

// The TOD clock counts from 1900; bit 51 is one microsecond.
const todEpoch = 2208988800

func putTOD(b []byte, t time.Time) {
	if !t.IsZero() {
		us := uint64(t.Unix()+todEpoch)*1e6 + uint64(t.Nanosecond()/1000)
		binary.BigEndian.PutUint64(b, us<<12)
	}
}

func fromTOD(b []byte) time.Time {
	v := binary.BigEndian.Uint64(b)
	if v == 0 {
		return time.Time{}
	}
	us := v >> 12
	return time.Unix(int64(us/1e6)-todEpoch, int64(us%1e6)*1000).UTC()
}

// NodeName checks a node name or user identifier and returns it in upper case.
func NodeName(s string) (string, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) == 0 || len(s) > 8 {
		return s, false
	}
	for _, c := range s {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune("@#$", c) {
			return s, false
		}
	}
	return s, true
}
