package bbs

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// saverStep is the time between two pictures of the screen saver.
const saverStep = 110 * time.Millisecond

// saverNow starts the ordinary screen saver from the menu.
func (s *Session) saverNow() {
	s.do(func() {
		s.dash = nil
		s.asleep.Store(true)
		s.term.Paint(s.srv.saverPanel(s.Station))
	})
}

// floating is a text that drifts over the screen saver.
type floating struct {
	row, col   float64
	down, over float64
}

func (f *floating) move(rows, cols int) {
	drift := func(at, by *float64, limit int) {
		*at += *by
		if *at < 0 || *at > float64(limit) {
			*at = min(max(*at, 0), float64(limit))
			*by = -*by
		}
	}
	drift(&f.row, &f.down, rows)
	drift(&f.col, &f.over, cols)
}

// saverPanel is one picture of the screen saver.
func (s *Server) saverPanel(st *Station) *Panel {
	p := st.panel()
	if st.dash != nil {
		st.dash.draw(st, p)
		p.Cursor(0, 0)
		return p
	}
	if st.matrix == nil || st.matrix.rows != p.Rows {
		st.matrix = newMatrix(p.Rows, p.Cols)
		st.floats = nil
	}
	st.matrix.step()
	st.matrix.draw(p)
	u := st.User()
	if u == nil {
		return p
	}
	// The mailbox is counted once a second, not for every picture.
	if now := time.Now().Unix(); now != st.matrix.mailAt {
		st.matrix.mailAt, st.matrix.mail = now, s.DB.Unread(u.ID) > 0
	}
	mail, color := "New message: No", blue
	if st.matrix.mail {
		mail, color = "New message: Yes", pink
	}
	texts := []struct {
		c Color
		t string
	}{
		{white, "User: " + u.Name},
		{turquoise, "Time: " + st.now().Format("15:04:05")},
		{green, fmt.Sprintf("Online: %d", len(s.Online()))},
		{yellow, fmt.Sprintf("In Chat: %d", s.Chat.count())},
		{color, mail},
	}
	if len(st.floats) != len(texts) {
		st.floats = nil
		for range texts {
			speed := func() float64 { return (0.02 + 0.06*rand.Float64()) * float64(1-2*rand.IntN(2)) }
			st.floats = append(st.floats, floating{rand.Float64() * float64(p.Rows-1), rand.Float64() * float64(p.Cols-20), speed(), speed()})
		}
	}
	for i, t := range texts {
		f := &st.floats[i]
		f.move(p.Rows-1, p.Cols-3-tn3270.Width(t.t))
		p.Text(int(f.row), int(f.col)+1, t.c, " "+t.t+" ")
	}
	return p
}

// smallDigits are the digits of the dashboard's box, each in eight columns.
var smallDigits = [10][4]string{
	{"  ___", ` / _ \`, "( (_) )", ` \___/`},
	{"  __", " /  )", "  )(", " (__)"},
	{" ___", `(__ \`, " / _/", "(____)"},
	{" ____", `( __ \`, " (__ (", "(____/"},
	{"  __", " /. |", "(_  _)", "  (_)"},
	{" ___", "| __)", `|__ \`, "(___/"},
	{"  _", " / )", `/ _ \`, `\___/`},
	{" ____", "(__  )", "  / /", " (_/"},
	{" ____", `/ _  \`, ") _  (", `\____/`},
	{" ___", `/ _ \`, `\__  )`, "(___/"},
}

// gauge is a figure of the dashboard with a bar of 18 places.
type gauge struct {
	label, format string
	top           float64
	value         float64
	last          int // the length of the bar a second ago
	trend         string
}

// set takes a new value. The trend shows a change of at least three places
// within a second.
func (g *gauge) set(v float64) {
	g.value = v
	n := int(min(max(v/g.top, 0), 1)*18 + 0.5)
	if n == 0 && v > 0 {
		n = 1
	}
	switch {
	case g.trend == "":
		g.trend = "-"
	case n-g.last > 2:
		g.trend = ">"
	case n-g.last < -2:
		g.trend = "<"
	default:
		g.trend = "-"
	}
	g.last = n
}

// dashboard is the screen saver of an administrator.
type dashboard struct {
	start  time.Time
	fresh  time.Time
	gauges []gauge
	hour   int
	day    int
	unread int
	text   []rune
	colors []Color
}

func (d *dashboard) refresh(st *Station) {
	s := st.srv
	if d.gauges == nil {
		d.start = time.Now()
		d.gauges = []gauge{
			{label: "CPU %", format: "%5.1f", top: 100},
			{label: "MEM MB", format: "%5.1f", top: 100},
			{label: "Users", format: "%5.0f", top: 50},
			{label: "InChat", format: "%5.0f", top: 20},
			{label: "DB ms", format: "%5.2f", top: 10},
		}
	}
	r := s.perf.read()
	for i, v := range []float64{r.m[cpuLoad].now, r.m[memory].now, float64(len(s.Online())), float64(s.Chat.count()), r.db.ms} {
		d.gauges[i].set(v)
	}
	now := time.Now()
	d.hour = s.DB.LogonsSince(0, store.Time(now.Add(-time.Hour).Unix()))
	d.day = s.DB.LogonsSince(0, store.Time(now.Add(-24*time.Hour).Unix()))
	if u := st.User(); u != nil {
		d.unread = s.DB.Unread(u.ID)
	}
	d.text = nil
	if st.Prefs().Ticker {
		d.text, d.colors = st.tickerText()
	}
}

func (d *dashboard) draw(st *Station, p *Panel) {
	if time.Since(d.fresh) >= time.Second {
		d.fresh = time.Now()
		d.refresh(st)
	}
	const wide, high = 44, 15
	// The box goes to another corner every 35 seconds, the digits stay on its
	// free side.
	corner := int(time.Since(d.start)/(35*time.Second)) % 4
	row, col, big, tape := 2, 4, 4+wide+3, 0
	if corner == 1 || corner == 2 {
		col, big = p.Cols-wide-1, 4
	}
	if corner == 1 || corner == 3 {
		row, tape = p.Rows-high-2, -1
	}
	line := strings.Repeat("─", wide-2)
	p.Text(row, col, blue, "┌"+line+"┐")
	for r := 1; r < high-1; r++ {
		p.Text(row+r, col, blue, "│").Text(row+r, col+wide-1, blue, "│")
	}
	p.Text(row+2, col, blue, "│"+line+"│").Text(row+8, col, blue, "│"+line+"│")
	p.Text(row+high-1, col, blue, "└"+line+"┘")
	p.Text(row+1, col+2, turquoise, "ADMIN DASHBOARD").Text(row+1, col+wide-7, white, st.now().Format("15:04"))
	for i, g := range d.gauges {
		r := row + 3 + i
		p.Text(r, col+2, turquoise, g.label).Text(r, col+9, white, fmt.Sprintf(g.format, g.value))
		// The bar grows hotter in four parts.
		for n := range max(g.last, 1) {
			c := red
			switch {
			case n < 5:
				c = green
			case n < 10:
				c = yellow
			case n < 14:
				c = pink
			}
			p.Text(r, col+15+n, c, g.trend, tn3270.Reverse)
		}
	}
	p.Text(row+9, col+2, turquoise, "LOGONS:").Text(row+9, col+10, green, "1H").Text(row+9, col+30, green, "24H")
	small := func(at, n, most int, c Color) {
		for i, x := range strconv.Itoa(min(n, most)) {
			for r, l := range smallDigits[x-'0'] {
				p.Text(row+10+r, at+8*i, c, l)
			}
		}
	}
	small(col+4, d.hour, 99, green)
	small(col+20, d.day, 999, yellow)

	large := func(at, n int, c Color) {
		if at+9 > p.Rows {
			return
		}
		for i, x := range strconv.Itoa(min(n, 999)) {
			for r, l := range digits[x-'0'] {
				p.Text(at+r, big+9*i, c, l)
			}
		}
	}
	large(3, int(d.gauges[3].value), blue)
	large(12, int(d.gauges[2].value), green)
	if p.Rows > 24 {
		large(21, d.unread, yellow)
	}
	st.drawTicker(p, tape, d.text, d.colors)
}
