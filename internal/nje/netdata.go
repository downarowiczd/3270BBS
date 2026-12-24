package nje

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Text unit keys of NETDATA, the format of TSO TRANSMIT and CMS SENDFILE.
const (
	tuDSName   = 0x0002
	tuTerm     = 0x0028
	tuDSOrg    = 0x003C
	tuLRECL    = 0x0042
	tuRecFM    = 0x0049
	tuToNode   = 0x1001
	tuToUser   = 0x1002
	tuFromNode = 0x1011
	tuFromUser = 0x1012
	tuTime     = 0x1024
	tuUtility  = 0x1028
	tuSize     = 0x102C
	tuFiles    = 0x102F
)

// NetData is a file in NETDATA format.
type NetData struct {
	From, FromUser, To, ToUser string
	Time                       time.Time
	DSName                     string
	Utility                    string
	RecFM, LRECL, DSOrg        int
	Note                       bool // a NOTE or message, not a data set
	Records                    [][]byte
}

type unit struct {
	key  int
	vals [][]byte
}

func text(key int, s string) unit { return unit{key, [][]byte{Encode(strings.ToUpper(s))}} }

func number(key, n, size int) unit {
	b := make([]byte, size)
	for i := size - 1; i >= 0; i-- {
		b[i] = byte(n)
		n >>= 8
	}
	return unit{key, [][]byte{b}}
}

func controlRecord(id string, file int, units ...unit) []byte {
	b := Encode(id)
	if file > 0 {
		b = append(b, 0, 0, 0, byte(file))
	}
	for _, u := range units {
		b = append(b, byte(u.key>>8), byte(u.key), byte(len(u.vals)>>8), byte(len(u.vals)))
		for _, v := range u.vals {
			b = append(append(b, byte(len(v)>>8), byte(len(v))), v...)
		}
	}
	return b
}

// EncodeNetData returns the file as 80-byte records.
func EncodeNetData(d *NetData) [][]byte {
	var out []byte
	put := func(rec []byte, control bool) {
		for first := true; first || len(rec) > 0; first = false {
			n := min(len(rec), 253)
			var flag byte
			if first {
				flag |= 0x80
			}
			if n == len(rec) {
				flag |= 0x40
			}
			if control {
				flag |= 0x20
			}
			out = append(append(out, byte(n+2), flag), rec[:n]...)
			rec = rec[n:]
		}
	}
	size := 0
	for _, r := range d.Records {
		size += len(r)
	}
	put(controlRecord("INMR01", 0, number(tuLRECL, 80, 4),
		text(tuFromNode, d.From), text(tuFromUser, d.FromUser), text(tuToNode, d.To), text(tuToUser, d.ToUser),
		unit{tuTime, [][]byte{Encode(d.Time.Format("20060102150405"))}}, number(tuFiles, 1, 4)), true)
	dsn := unit{key: tuDSName}
	for q := range strings.SplitSeq(d.DSName, ".") {
		dsn.vals = append(dsn.vals, Encode(strings.ToUpper(q)))
	}
	units := []unit{text(tuUtility, "INMCOPY"), number(tuSize, size, 4), number(tuDSOrg, 0x4000, 2),
		number(tuLRECL, d.LRECL, 4), number(tuRecFM, d.RecFM, 2)}
	if d.Note {
		units = append(units, unit{key: tuTerm})
	} else {
		units = append(units, dsn)
	}
	put(controlRecord("INMR02", 1, units...), true)
	put(controlRecord("INMR03", 0, number(tuSize, size, 4), number(tuDSOrg, 0x4000, 2),
		number(tuLRECL, 80, 4), number(tuRecFM, 1, 2)), true)
	for _, r := range d.Records {
		put(r, false)
	}
	put(controlRecord("INMR06", 0), true)
	if n := len(out) % 80; n > 0 {
		out = append(out, bytes.Repeat([]byte{0x40}, 80-n)...)
	}
	var recs [][]byte
	for ; len(out) > 0; out = out[80:] {
		recs = append(recs, out[:80])
	}
	return recs
}

// IsNetData tells whether the records begin a file in NETDATA format.
func IsNetData(recs [][]byte) bool {
	return len(recs) > 0 && len(recs[0]) >= 8 && recs[0][1]&0xE0 == 0xE0 && bytes.Equal(recs[0][2:8], Encode("INMR01"))
}

// ParseNetData decodes a file in NETDATA format.
func ParseNetData(recs [][]byte) (*NetData, error) {
	b := bytes.Join(recs, nil)
	d := &NetData{}
	var rec []byte
	files, controls := 0, 0
	for at := 0; at < len(b); {
		n := int(b[at])
		if n < 2 || at+n > len(b) {
			return nil, fmt.Errorf("netdata: bad segment length %d at offset %d", n, at)
		}
		flag := b[at+1]
		switch {
		case flag&0x80 != 0:
			rec = nil
		case rec == nil:
			return nil, fmt.Errorf("netdata: continuation segment without a first segment at offset %d", at)
		}
		rec = append(append([]byte{}, rec...), b[at+2:at+n]...)
		at += n
		if flag&0x40 == 0 {
			continue
		}
		if flag&0x20 == 0 {
			if files < 2 { // further files are the unloaded copies of a message
				d.Records = append(d.Records, rec)
			}
			rec = nil
			continue
		}
		if controls++; controls > 64 || len(rec) < 6 || len(rec) > 1<<16 {
			return nil, errors.New("netdata: bad control record")
		}
		id := Decode(rec[:6])
		switch body := rec[6:]; id {
		case "INMR01", "INMR03", "INMR04", "INMR07":
			if id == "INMR03" {
				files++
				break
			}
			if err := d.units(id, body, 1); err != nil {
				return nil, err
			}
		case "INMR02":
			if len(body) < 4 {
				return nil, errors.New("netdata: control record too short")
			}
			if err := d.units(id, body[4:], int(body[3])); err != nil {
				return nil, err
			}
		case "INMR06":
			return d, nil
		default:
			return nil, fmt.Errorf("netdata: unknown control record %q", id)
		}
		rec = nil
	}
	return d, nil
}

func (d *NetData) units(id string, b []byte, file int) error {
	for len(b) >= 4 {
		key, n := be16(b), be16(b[2:])
		b = b[4:]
		var vals [][]byte
		for range n {
			if len(b) < 2 || be16(b) > len(b)-2 {
				return fmt.Errorf("netdata: %s: text unit %04X truncated", id, key)
			}
			vals = append(vals, b[2:2+be16(b)])
			b = b[2+be16(b):]
		}
		if len(vals) == 0 {
			d.Note = d.Note || key == tuTerm
			continue
		}
		num := 0
		for _, c := range vals[0][:min(len(vals[0]), 7)] {
			num = num<<8 | int(c)
		}
		s := strings.TrimSpace(Decode(vals[0]))
		switch {
		case key == tuFromNode:
			d.From = s
		case key == tuFromUser:
			d.FromUser = s
		case key == tuToNode:
			d.To = s
		case key == tuToUser:
			d.ToUser = s
		case key == tuTime:
			d.Time, _ = time.Parse("20060102150405", (s + "00000000000000")[:14])
		case file > 1 && id == "INMR02":
		case key == tuUtility && d.Utility == "":
			d.Utility = s
		case key == tuDSName && d.DSName == "":
			var q []string
			for _, v := range vals {
				q = append(q, strings.TrimSpace(Decode(v)))
			}
			d.DSName = strings.Join(q, ".")
		case key == tuDSOrg && d.DSOrg == 0:
			d.DSOrg = num
		case key == tuLRECL && id == "INMR02":
			d.LRECL = num
		case key == tuRecFM && id == "INMR02":
			d.RecFM = num
		}
	}
	return nil
}
