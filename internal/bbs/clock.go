package bbs

import (
	"math/rand/v2"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// The digits of the wall clock, nine rows of eight columns.
var digits = [10][9]string{
	{" 000000", "00    00", "00    00", "00    00", "00    00", "00    00", "00    00", "00    00", " 000000"},
	{"   11", "  111", " 1111", "   11", "   11", "   11", "   11", "   11", " 111111"},
	{" 222222", "22    22", "      22", "      22", "     22", "    22", "   22", "  22", "22222222"},
	{" 333333", "33    33", "      33", "      33", "   3333", "      33", "      33", "33    33", " 333333"},
	{"     44", "    444", "   4444", "  44 44", " 44  44", "44   44", "44444444", "     44", "     44"},
	{" 5555555", " 55", " 55", " 555555", "      55", "      55", "      55", "55    55", " 555555"},
	{" 666666", "66    66", "66", "66", "6666666", "66    66", "66    66", "66    66", " 666666"},
	{"77777777", "      77", "     77", "    77", "   77", "   77", "   77", "   77", "   77"},
	{" 888888", "88    88", "88    88", "88    88", " 888888", "88    88", "88    88", "88    88", " 888888"},
	{" 999999", "99    99", "99    99", "99    99", " 9999999", "      99", "      99", "99    99", " 999999"},
}

var ibm = []string{
	"IIIIIIIIIII  BBBBBBBBBBBB      MMMMMMMM      MMMMMMMM",
	"IIIIIIIIIII  BBBBBBBBBBBBBBB   MMMMMMMMM    MMMMMMMMM",
	"   IIIII        BBBB   BBBBB     MMMMMMMM  MMMMMMMM",
	"   IIIII        BBBBBBBBBBB      MMMM  MMM MMM MMMM",
	"   IIIII        BBBBBBBBBBB      MMMM  MMMMMMM MMMM",
	"   IIIII        BBBB   BBBBB     MMMM   MMMMM  MMMM",
	"IIIIIIIIIII  BBBBBBBBBBBBBBB   MMMMMM    MMM   MMMMMM",
	"IIIIIIIIIII  BBBBBBBBBBBB      MMMMMM     M    MMMMMM",
}

var clockZones = []string{"", "UTC", "America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles", "Europe/London", "Europe/Rome", "Asia/Tokyo", "Australia/Sydney"}

// clockScreen is the wall clock.
func (s *Session) clockScreen() {
	s.at("clock")
	face, zone := "clock", 0
	var m *matrix
	step := 0
	s.saver = true
	defer func() { s.saver = false }()
	for {
		p := s.panel()
		loc, label := s.User().Location(), s.User().TimeZone()+" (Your timezone)"
		if z := clockZones[zone]; z != "" {
			loc, _ = time.LoadLocation(z)
			label = z
		}
		now := time.Now().In(loc)
		every := time.Until(now.Truncate(time.Second).Add(time.Second))
		switch face {
		case "matrix":
			if m == nil {
				m = newMatrix(p.Rows, p.Cols)
			}
			m.step()
			m.draw(p)
			every = 400 * time.Millisecond
		case "eye":
			drawEye(p, step)
			every = 800 * time.Millisecond
		default:
			p.Text(0, 26, turquoise, "Timezone: "+label)
			row := 14
			if face == "ibm" {
				row = 13
				for i, l := range ibm {
					p.Text(4+i, 14, blue, l)
				}
				every = time.Minute
			} else {
				t := now.Format("150405")
				cols := []int{8, 17, 28, 37, 48, 57}
				for i, c := range t {
					for r, l := range digits[c-'0'] {
						p.Text(3+r, cols[i], red, l)
					}
				}
				for _, r := range []int{2, 3, 6, 7} {
					p.Text(3+r, 26, white, ":").Text(3+r, 46, white, ":")
				}
			}
			at := func(z string) string { l, _ := time.LoadLocation(z); return time.Now().In(l).Format("15:04") }
			p.Text(row, 28, green, "NY: "+at("America/New_York")+"  London: "+at("Europe/London"))
			p.Text(row+1, 28, green, "Rome: "+at("Europe/Rome")+"  Tokyo: "+at("Asia/Tokyo"))
			p.Center(row+3, turquoise, now.Format("Monday, January 2, 2006"))
			p.Text(-2, 1, blue, "F2=Eye  F3=Return  F10=Matrix  F11=CycleTimezone  F12=IBM")
			p.Cursor(p.Rows-2, 1)
		}
		step++
		r, tick := s.ShowFor(p, every, nil)
		if tick {
			continue
		}
		if face == "matrix" || face == "eye" {
			face = "clock" // any key ends the pictures
			continue
		}
		switch r.Key {
		case tn3270.F2:
			face = "eye"
		case tn3270.F3:
			return
		case tn3270.F10:
			face, m = "matrix", nil
		case tn3270.F11:
			zone = (zone + 1) % len(clockZones)
		case tn3270.F12:
			if face == "ibm" {
				face = "clock"
			} else {
				face = "ibm"
			}
		}
	}
}

// matrix is the falling green text, on the clock and as a screen saver.
type matrix struct {
	rows, cols int
	drops      []drop
}

type drop struct {
	col, head, length int
	text              []rune
}

const matrixChars = `abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!#$%&()*+,-./:;=?@{}|~`

func newMatrix(rows, cols int) *matrix {
	m := &matrix{rows: rows, cols: cols}
	for range cols / 5 {
		d := m.fresh()
		d.head = rand.IntN(rows + d.length)
		m.drops = append(m.drops, d)
	}
	return m
}

func (m *matrix) fresh() drop {
	d := drop{col: 1 + rand.IntN(m.cols/2-1)*2, length: 6 + rand.IntN(m.rows*2/3)}
	for range m.rows {
		d.text = append(d.text, rune(matrixChars[rand.IntN(len(matrixChars))]))
	}
	return d
}

func (m *matrix) step() {
	for i := range m.drops {
		if m.drops[i].head++; m.drops[i].head-m.drops[i].length > m.rows {
			m.drops[i] = m.fresh()
		}
	}
}

func (m *matrix) draw(p *Panel) {
	for _, d := range m.drops {
		for r := max(0, d.head-d.length); r <= min(d.head, m.rows-1); r++ {
			c := green
			if r == d.head {
				c = white
			}
			p.Text(r, d.col, c, string(d.text[r]))
		}
	}
	p.Cursor(0, 0)
}

// drawEye is an eye that looks around and blinks.
func drawEye(p *Panel, step int) {
	closed := step%9 == 8
	look := []int{0, 0, -6, -6, 0, 6, 6, 0, 0}[step%9]
	mid, center := p.Rows/2, p.Cols/2
	for r := -7; r <= 7; r++ {
		half := 34 - r*r*34/56
		if half < 3 {
			continue
		}
		if closed && r != 0 {
			continue
		}
		p.Text(mid+r, center-half, white, "(").Text(mid+r, center+half, white, ")")
		if closed {
			p.Text(mid, center-half+1, white, strings.Repeat("_", 2*half-1))
			continue
		}
		if r >= -5 && r <= 5 {
			w := []int{12, 12, 11, 9, 7, 4}[max(r, -r)]
			p.Text(mid+r, center+look-w, turquoise, strings.Repeat("#", 2*w))
			if r >= -2 && r <= 2 {
				w = 5 - max(r, -r)
				p.Text(mid+r, center+look-w, blue, strings.Repeat("@", 2*w))
			}
		}
	}
	p.Cursor(0, 0)
}

// saverPanel is one picture of the screen saver.
func (s *Server) saverPanel(st *Station) *Panel {
	p := st.panel()
	if st.matrix == nil || st.matrix.rows != p.Rows {
		st.matrix = newMatrix(p.Rows, p.Cols)
	}
	st.matrix.step()
	st.matrix.draw(p)
	t := " " + s.Cfg().BBSName + "  " + st.now().Format("15:04") + "  Press a key to continue "
	row := 1 + int(time.Now().Unix()/60)%(p.Rows-2)
	p.Text(row, (p.Cols-len(t))/2, turquoise, t)
	return p
}

// saverNow starts the screen saver from the menu.
func (s *Session) saverNow() {
	s.do(func() {
		s.asleep.Store(true)
		s.term.Paint(s.srv.saverPanel(s.Station))
	})
}
