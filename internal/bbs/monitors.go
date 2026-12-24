package bbs

import (
	"cmp"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// scale colors a position from 0 to 1 in the four steps used everywhere.
func scaleColor(v float64) Color {
	switch {
	case v <= .25:
		return green
	case v <= .5:
		return yellow
	case v <= .75:
		return pink
	}
	return red
}

// bar draws v, from 0 to 1, as a bar of up to width columns.
func bar(p *Panel, row, col, width int, v float64) {
	n := max(1, min(width, int(math.Round(v*float64(width)))))
	for i := range n {
		p.Text(row, col+i, scaleColor(float64(i)/float64(width)), "-", reverse)
	}
}

// meter is the horizontal display of the total processor use.
func meter(p *Panel, row int, cpu float64) {
	p.Text(row, 22, turquoise, "0 . . 20 . . 40 . . 60 . . 80 . . 100")
	p.Text(row+1, 22, red, strings.Repeat(" ", max(1, int(math.Round(cpu/100*37)))), reverse)
}

// monitor is the frame of the displays that refresh themselves.
type monitor struct {
	name string // under which the screen is recorded
	head string
	auto bool
	stop bool // the display has the field Auto Update
	secs float64
	keys string
	draw func(p *Panel, r reading)
	key  func(r Response, base *Panel) bool // true ends the display
}

func (s *Session) monitor(m *monitor) {
	s.at(m.name)
	m.secs, m.auto = s.refresh().Seconds(), true
	for {
		p := s.panel()
		r := s.srv.perf.read()
		if m.stop {
			p.Text(0, 1, blue, "Auto Update:")
			v := "ON"
			if !m.auto {
				v = "OFF"
			}
			input(p, "auto", 0, 14, 3, v, turquoise)
		}
		p.Text(0, 32, blue, m.head).Text(0, 65, blue, s.now().Format("15:04:05"))
		p.Text(1, 1, blue, "Refresh:").Text(1, 14, turquoise, fmt.Sprintf("%.3gs", m.secs)).Text(1, 22, turquoise, "All CPUs%").
			Text(1, 56, blue, "Uptime:").Text(1, 65, turquoise, hms(time.Since(s.srv.Started)))
		meter(p, 2, r.m[cpuLoad].now)
		m.draw(p, r)
		keys(p, blue, m.keys)
		if m.stop {
			p.CursorTo("auto")
		} else {
			p.Cursor(p.Rows-1, 0)
		}
		var every time.Duration
		if m.auto {
			every = time.Duration(m.secs * float64(time.Second))
		}
		a, tick := s.ShowFor(p, every, nil)
		if tick {
			continue
		}
		if v, ok := a.Values["auto"]; ok {
			m.auto = !strings.Contains(strings.ToUpper(v), "F") && strings.TrimSpace(v) != ""
		}
		switch a.Key {
		case tn3270.F3:
			return
		case tn3270.F9:
			m.secs = min(5, m.secs+1)
		case tn3270.F10:
			m.secs = max(1, m.secs-1)
		default:
			if m.key != nil && m.key(a, p) {
				return
			}
			s.at(m.name)
		}
		if s.leave {
			return
		}
	}
}

func (s *Session) deltamon() {
	avg, mono := false, false
	m := &monitor{name: "deltamon", head: "System Performance", stop: true, keys: "F3=Return  F9=Slower  F10=Faster  F11=DBmon  F12=UserCPU  F13=RTmon"}
	if s.Rows() > 32 {
		m.keys = "F3=Return F4=Mono/Color F5=Average F9=Slower F10=Faster F11=DBmon F12=UserCPU"
	}
	m.draw = func(p *Panel, r reading) {
		p.Text(4, 1, blue, "Metric        Current   Range (IPL)  Rel   Actual/Range         Status")
		for i, x := range r.m {
			row, c, state := 5+i, green, "Normal"
			switch {
			case !x.seen:
				state = "No Data"
			case x.now >= limits[i][1]:
				state, c = "Critical", red
			case x.now >= limits[i][0]:
				state, c = "Warning", yellow
			}
			f, g := "%.1f", "%.1f-%.1f"
			if x.high >= 100 && i != cpuLoad && i != tasks && i != connections {
				g = "%.0f-%.0f"
			}
			if i == heapObjects {
				f = "%.0f"
			}
			span := fmt.Sprintf(g, x.low, x.high)
			if x.low == x.high {
				span = fmt.Sprintf(f, x.low)
			}
			p.Text(row, 1, green, metricNames[i]).Text(row, 14, c, fmt.Sprintf("%6s", fmt.Sprintf(f, x.now))).
				Text(row, 23, turquoise, span).Text(row, 37, green, fmt.Sprintf("%3.0f%%", 100*x.rel()))
			bar(p, row, 42, 18, x.rel())
			p.Text(row, 65, c, state)
		}
		on := len(s.srv.Online())
		s.srv.mu.Lock()
		peak, all := s.srv.peak, len(s.srv.stations)
		s.srv.mu.Unlock()
		p.Text(15, 1, turquoise, s.srv.DB.Engine()+":").Text(15, 13, green, "dbTx/h="+short(s.srv.perHour()))
		p.Text(16, 1, turquoise, "TCP/IP:").Text(16, 13, white, fmt.Sprintf("Sessions=%d", all)).Text(16, 26, white, fmt.Sprintf("Online=%d", on)).
			Text(16, 36, white, fmt.Sprintf("MaxOnline=%d", peak))
		p.Text(17, 1, turquoise, "System:").Text(17, 13, white, fmt.Sprintf("Processes=%d", r.processes))
		if p.Rows > 32 {
			equalizer(p, 20, r, avg, mono)
		}
	}
	m.key = func(a Response, _ *Panel) bool {
		switch a.Key {
		case tn3270.F4:
			mono = !mono
		case tn3270.F5:
			avg = !avg
		case tn3270.F11:
			s.dbmon()
		case tn3270.F12:
			s.userCPU()
		case tn3270.F13:
			s.responseTimes()
		}
		return false
	}
	s.monitor(m)
}

// equalizer shows the metrics as upright bars on a large screen.
func equalizer(p *Panel, row int, r reading, avg, mono bool) {
	const height = 16
	what := "Current reading"
	if avg {
		what = "Two-minute average"
	}
	p.Text(row-1, 1, white, what+" within the range since IPL")
	for i, x := range r.m {
		if avg {
			x.now = r.avg[i]
		}
		n := int(math.Round(x.rel() * height))
		for k := range height {
			y, c := row+height-1-k, scaleColor(float64(k)/height)
			if mono {
				c = green
			}
			if k < max(n, 1) {
				p.Text(y, 2+i*8, c, "     ", reverse)
			}
		}
		p.Text(row+height, 1+i*8, turquoise, tn3270.Cut(strings.ReplaceAll(metricNames[i], "Page", ""), 7))
	}
}

// userCPU shows who uses the processor.
func (s *Session) userCPU() {
	s.monitor(&monitor{name: "deltamon", head: "User Performance", keys: "F3=Return  F9=Slower  F10=Faster  F12=SMTP  Enter=Refresh",
		draw: func(p *Panel, r reading) {
			p.Text(5, 1, turquoise, "System: CPU%")
			p.Text(5, 14, green, fmt.Sprintf("%5.1f", r.m[cpuLoad].now)).Text(5, 21, white, "TCB").Text(5, 25, green, fmt.Sprintf("%4.0f", r.m[tasks].now)).
				Text(5, 31, white, "RAM MB").Text(5, 38, green, fmt.Sprintf("%5.1f", r.m[memory].now)).Text(5, 45, white, "IRQ/s").
				Text(5, 51, green, fmt.Sprintf("%7.0f", r.m[interrupts].now)).Text(5, 60, turquoise, fmt.Sprintf("Users: %d", len(r.users)))
			p.Text(7, 1, blue, "User      CPU%  Range     Rel CPU/Range           Status   Activity")
			on := s.srv.Online()
			slices.SortStableFunc(on, func(a, b *Station) int { return cmp.Compare(r.users[b.User().Name].now, r.users[a.User().Name].now) })
			for i, st := range on {
				row := 8 + i
				if row > p.Rows-3 {
					break
				}
				n := st.User().Name
				x := r.users[n]
				state, c := "Normal", green
				if x.now > 75 {
					state, c = "Critical", red
				} else if x.now > 40 {
					state, c = "Warning", yellow
				}
				where := ""
				if cur := st.current(); cur != nil {
					where = strings.ToUpper(tn3270.Cut(screenName(cur.At()), 18))
				}
				p.Text(row, 1, green, n).Text(row, 10, c, fmt.Sprintf("%4.1f", x.now)).Text(row, 17, turquoise, fmt.Sprintf("%.1f-%.1f", x.low, x.high)).
					Text(row, 26, green, fmt.Sprintf("%3.0f%%", x.now))
				bar(p, row, 31, 18, x.now/100)
				p.Text(row, 51, c, state).Text(row, 60, white, where)
			}
		},
		key: func(a Response, _ *Panel) bool {
			if a.Key == tn3270.F12 {
				if !s.User().Admin.On() {
					return true
				}
				s.smtpMonitor()
			}
			return false
		}})
}

// dbmon shows the database transactions.
func (s *Session) dbmon() {
	s.monitor(&monitor{name: "dbmon", head: "DB Transaction Monitor", stop: true, keys: "F3=Return  F4=History  F9=Slower  F10=Faster",
		draw: func(p *Panel, r reading) {
			p.Text(3, 1, green, fmt.Sprintf("CPU:%6.1f%%", r.m[cpuLoad].now))
			for i, c := range []struct {
				name string
				v    float64
				full float64
				f    string
			}{{"TxRead/m", r.db.reads, 7000, "%.0f"}, {"TxWrit/m", r.db.writes, 500, "%.0f"}, {"TotTx/min", r.db.total(), 8000, "%.0f"}, {"DB ms", r.db.ms, 5, "%.1f"}} {
				col := 3 + i*14
				p.Text(4, col, white, tn3270.Fit("  "+c.name, 12), reverse)
				// The top line of the scale is row 5, the bottom one row 19.
				n := int(math.Round(math.Min(c.v/c.full, 1) * 14))
				for k := range 15 {
					row := 19 - k
					if k <= n {
						p.Text(row, col, scaleColor(float64(k)/15), "            ", reverse)
						continue
					}
					if (row-5)%3 == 0 {
						p.Text(row, col, blue, fmt.Sprintf("%8s", fmt.Sprintf(c.f, c.full*float64(19-row+1)/15)))
					}
				}
				p.Text(20, col-1, blue, "  "+c.name)
				f := "%8.0f"
				if i == 3 {
					f = "%09.3f"
				}
				p.Text(21, col, white, fmt.Sprintf(f, c.v))
			}
			st := &s.srv.DB.Stats
			n := st.Reads.Load() + st.Writes.Load()
			line := func(row int, label string, lc Color, v string, c Color) {
				p.Text(row, 60, lc, label).Text(row, 70, c, v)
			}
			p.Text(4, 60, green, fmt.Sprintf("Online: %d", len(s.srv.Online())))
			line(5, "Database:", blue, s.srv.DB.Engine(), green)
			line(7, "Reads:", blue, short(float64(st.Reads.Load())), white)
			line(8, "Writes:", blue, short(float64(st.Writes.Load())), white)
			line(10, "Avg ms:", blue, fmt.Sprintf("%.2f", float64(st.Micros.Load())/1000/float64(max(n, 1))), turquoise)
			line(11, "dbTx/h:", blue, short(s.srv.perHour()), green)
			line(13, "Read/m:", blue, fmt.Sprintf("%.1f", r.db.reads), white)
			line(14, "Writ/m:", blue, fmt.Sprintf("%.1f", r.db.writes), white)
			line(15, "Total/m:", blue, fmt.Sprintf("%.1f", r.db.total()), green)
			p.Text(17, 60, yellow, "Max Seen:")
			line(18, "TxRead/m:", yellow, short(r.dbMax.reads), white)
			line(19, "TxWrit/m:", yellow, short(r.dbMax.writes), white)
			line(20, "TotTx/m:", yellow, short(r.dbMax.total()), white)
			line(21, "DB msec:", yellow, fmt.Sprintf("%.2f", r.dbMax.ms), white)
		},
		key: func(a Response, base *Panel) bool {
			if a.Key == tn3270.F4 {
				s.dbHistory(base)
			}
			return false
		}})
}

// dbHistory is the window with one line for each minute of the last hour.
func (s *Session) dbHistory(base *Panel) {
	names := []string{"DB Latency (ms)", "TxRead/min", "TxWrit/min", "TotTx/min"}
	metric := 0
	for {
		h := s.srv.perf.read().hist
		slices.Reverse(h)
		value := func(m minute) float64 { return []float64{m.ms, m.reads, m.writes, m.total()}[metric] }
		most, sum := 0.0, 0.0
		for _, m := range h {
			most = max(most, value(m))
			sum += value(m)
		}
		f := "%.0f"
		if metric == 0 {
			f = "%.2f"
		}
		p := base.Clone()
		p.Freeze()
		p.Box(1, 0, p.Rows-2, 79, green)
		p.Text(2, 3, white, "Showing: "+names[metric]).Text(2, 51, white, "F5=Cycle Metric")
		p.Text(3, 11, pink, "Avg.").Text(3, 17, white, "Value")
		for i := range 5 {
			p.Text(3, 28+i*12, turquoise, fmt.Sprintf(f, most*float64(i)/4))
		}
		p.Box(4, 26, p.Rows-7, 51, turquoise)
		for i, m := range h {
			row := 5 + i
			if row > p.Rows-5 {
				break
			}
			avg := sum / float64(len(h))
			p.Text(row, 2, turquoise, s.now().Add(-time.Duration(i)*time.Minute).Format("15:04")).Text(row, 10, pink, fmt.Sprintf("%5s", fmt.Sprintf(f, avg))).
				Text(row, 17, white, fmt.Sprintf("%7s", fmt.Sprintf(f, value(m))))
			bar(p, row, 29, 47, value(m)/max(most, 1e-9))
		}
		p.Text(p.Rows-3, 3, blue, "F3=Return  F5=Cycle Metric")
		p.Cursor(p.Rows-3, 3)
		r, tick := s.ShowFor(p, 10*time.Second, nil)
		switch {
		case tick:
		case r.Key == tn3270.F5:
			metric = (metric + 1) % len(names)
		case r.Key == tn3270.F3, r.Key == tn3270.F4, r.Key == tn3270.KeyEnter:
			return
		}
	}
}

// responseTimes shows how long the BBS takes to answer.
func (s *Session) responseTimes() {
	s.at("rtmon")
	view, only, top, msg := "A", "", 0, ""
	for {
		p := s.panel()
		p.Text(0, 22, white, "RESPONSE TIME ANALYSIS FOR 3270BBS").Text(0, 71, blue, s.now().Format("15:04:05"))
		p.Text(1, 1, blue, "Interval: 60 MIN").Text(1, 22, blue, "Key:")
		for i, k := range []string{"<500", "<1000", "<2000", ">=2000"} {
			p.Text(1, 28+i*9, []Color{green, yellow, pink, red}[i], k, reverse)
		}
		for i, o := range []string{"Summary by screen", "Response time distribution", "Summary by user"} {
			key := string(rune('A' + i))
			star, c := "   ", green
			if key == view {
				star, c = "(*)", white
			}
			p.Text(2, 1+i*27, c, key+" "+star+" "+o)
		}
		l := s.srv.screens.summarize(view == "C", only)
		size := p.Rows - 9
		if view == "B" {
			size -= 1
		}
		top = min(max(top, 0), max(0, len(l)-size))
		p.Text(4, 1, turquoise, "Cursor on a line + F11 = its users or screens.").Text(4, 63, turquoise, fmt.Sprintf("Rows %d-%d of %d", min(top+1, len(l)), min(len(l), top+size), len(l)))
		head := map[string]string{"A": " SUMMARY BY SCREEN ", "B": " DISTRIBUTION ", "C": " SUMMARY BY USER "}[view]
		if only != "" {
			head += "OF " + strings.ToUpper(only) + " "
		}
		n := (78 - len(head)) / 2
		p.Text(5, 1, blue, strings.Repeat("=", n)+head+strings.Repeat("=", 78-n-len(head)))
		if view == "B" {
			p.Text(6, 1, blue, "Description              Count  Average response, the bar is 2 seconds long")
		} else {
			p.Text(6, 1, blue, "Description              60m < Past History < 1m    Count    Avg ms    Max ms")
		}
		for i := top; i < min(len(l), top+size); i++ {
			row, x := 7+i-top, l[i]
			avg := x.all.total / time.Duration(x.all.count)
			p.Text(row, 1, green, tn3270.Cut(x.name, 23))
			if view == "B" {
				p.Text(row, 25, turquoise, fmt.Sprintf("%6d", x.all.count))
				bar(p, row, 33, 45, avg.Seconds()/2)
				continue
			}
			for k, m := range x.parts {
				c, ch := blue, "."
				if m.count > 0 {
					c, ch = scaleColor((m.total/time.Duration(m.count)).Seconds()/2+1e-3), " "
					p.Text(row, 26+2*k, c, ch, reverse)
					continue
				}
				p.Text(row, 26+2*k, c, ch)
			}
			p.Text(row, 52, turquoise, fmt.Sprintf("%6d  %8.1f  %8.1f", x.all.count, float64(avg.Microseconds())/1000, float64(x.all.worst.Microseconds())/1000))
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F3=Return F5=Refresh F7=Up F8=Down F11=Details   Type A, B or C ===>")
		input(p, "view", p.Rows-1, 72, 1, "", red)
		p.CursorTo("view")
		r, tick := s.ShowFor(p, 10*time.Second, nil)
		if tick {
			continue
		}
		msg = ""
		switch r.Key {
		case tn3270.F3:
			if only == "" {
				return
			}
			only, top = "", 0
			view = map[string]string{"A": "C", "C": "A", "B": "A"}[view]
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			top += size
		case tn3270.F11:
			i := r.Row - 7 + top
			if r.Row < 7 || i >= len(l) || view == "B" || only != "" {
				msg = "Place the cursor on a line of a summary"
				break
			}
			only, top = l[i].name, 0
			view = map[string]string{"A": "C", "C": "A"}[view]
		case tn3270.KeyEnter:
			if v := strings.ToUpper(field(r, "view")); v == "A" || v == "B" || v == "C" {
				view, only, top = v, "", 0
			}
		}
	}
}

// telemetry is the page with all figures of the system.
func (s *Session) telemetry() {
	s.at("telemetry")
	secs := s.refresh()
	for {
		p := s.panel()
		r, db := s.srv.perf.read(), s.srv.DB
		c := db.TableCounts()
		now := store.Now()
		users, topics := max(c["users"], 1), max(c["topics"], 1)
		on, gone := s.srv.Online(), s.srv.left(24*time.Hour)
		hour := func(l []loginEntry, f func(loginEntry) time.Time) (n int) {
			for _, e := range l {
				if t := f(e); !t.IsZero() && time.Since(t) < time.Hour {
					n++
				}
			}
			return
		}
		logins := s.srv.logins.list()
		var stay time.Duration
		for _, e := range logins {
			stay += e.length() / time.Duration(len(logins))
		}
		up := time.Since(s.srv.Started)
		mail, wall := s.srv.Service("SMTPD"), func(n string) int64 { return s.srv.Service(n).Good.Load() }
		days := max(up.Hours()/24, 1)
		s.srv.mu.Lock()
		peak, sockets := s.srv.peak, len(s.srv.stations)
		s.srv.mu.Unlock()
		rows := []struct {
			row  int
			text string
		}{
			{0, fmt.Sprintf("%-9s TX/H  :  %-7s TCB  :  %-5d Sockets: %d", "System", short(s.srv.perHour()), runtime.NumGoroutine(), sockets)},
			{1, fmt.Sprintf("%-9s TCB   :  %-7d MEM  :  %-5s Uptime : %dD %02dH%02dM", "", runtime.NumGoroutine(), fmt.Sprintf("%.0fMB", r.m[memory].now), int(up.Hours())/24, int(up.Hours())%24, int(up.Minutes())%60)},
			{3, fmt.Sprintf("%-9s Online  : %-16d Online last 24 : %3d", "Users", len(on), len(on)+len(gone))},
			{4, fmt.Sprintf("%-9s Arriving: %-16d Avg Stay       : %3s", "", hour(logins, func(e loginEntry) time.Time { return e.In }), ago(stay))},
			{5, fmt.Sprintf("%-9s Leaving : %-16d Avg Logons/mon : %3d", "", hour(logins, func(e loginEntry) time.Time { return e.Out }), db.LogonsSince(0, now-30*86400)/users)},
			{6, fmt.Sprintf("%-9s Avg chat: %-16d Avg Posts      : %3d", "", c["chat"]/users, c["posts"]/users)},
			{7, fmt.Sprintf("%-9s Avg Mail: %-16d Avg Notes      : %3d", "", c["messages"]/users, c["notes"]/users)},
			{8, fmt.Sprintf("%-9s Max Onl : %-16d New users/month: %3d", "", peak, db.CountSince("users", "registered_at", now-30*86400))},
			{9, fmt.Sprintf("%-9s Posts : %-8d Messages: %-9d Avg Posts per topic: %3d", "Content", c["posts"], c["messages"], c["posts"]/topics)},
			{10, fmt.Sprintf("%-9s Topics: %-8d Notes   : %-9d Avg Views per topic: %3d", "", c["topics"], c["notes"], db.Views()/topics)},
			{11, fmt.Sprintf("%-9s Likes : %-8d PUBLIC  : %-9d Avg Likes per topic: %3d", "", c["likes"], db.PublicNotes(), c["likes"]/topics)},
			{13, fmt.Sprintf("%-10s FTPD  : %-7d SMTPD rec: %-8d FINGER  : %d", "Subsystems", wall("FTPD"), mail.Good.Load(), wall("FINGERD"))},
			{14, fmt.Sprintf("%-10s SSHD  : %-7d SMTPD rej: %-8d TN3270TS: %-2d TN3270TS/d %.0f", "", wall("SSHD"), mail.Bad.Load(), wall("TN3270TS"), float64(wall("TN3270TS"))/days)},
			{15, fmt.Sprintf("%-47s TN3270  : %-2d TN3270/d   %.0f", "", wall("TN3270D"), float64(wall("TN3270D"))/days)},
			{17, fmt.Sprintf("%-9s CPU%%  : %-7.0f Page In/s : %-7.0f HeapObjs : %-7.0f PROCS: %d", "Perf", r.m[cpuLoad].now, r.m[pageIns].now, r.m[heapObjects].now, r.processes)},
			{18, fmt.Sprintf("%-9s IRQ/S : %-7.0f Page Out/s: %-7.0f Processes: %d", "", r.m[interrupts].now, r.m[pageOuts].now, r.processes)},
			{19, fmt.Sprintf("%-9s GC ms : %-7.3f Threads   : %.0f", "", r.m[gcPause].now, r.m[threads].now)},
			{20, fmt.Sprintf("%-9s DB ms : %-7.2f TXRead/m  : %-7.0f TXRead/s : %.1f", "DB "+tn3270.Cut(db.Engine(), 6), r.db.ms, r.db.reads, r.db.reads/60)},
			{21, fmt.Sprintf("%-9s %-15s TXWrite/m : %-7.0f TXWrite/s: %.1f", "", "", r.db.writes, r.db.writes/60)},
			{22, fmt.Sprintf("%-9s %-15s TotTx/m   : %-7.0f ToTX/s   : %.1f", "", "", r.db.total(), r.db.total()/60)},
		}
		for _, l := range rows {
			// Labels are blue-green, figures white.
			p.Text(l.row, 1, white, l.text)
		}
		p.Text(0, 66, blue, "Telemetry").Text(1, 66, white, fmt.Sprintf("Update: %ds", int(secs.Seconds())))
		p.Text(2, 1, white, strings.Repeat("-", 78)).Text(12, 1, white, strings.Repeat("*", 78)).Text(16, 1, white, strings.Repeat("*", 78))
		keys(p, blue, "F3=Return F9=Slower F10=Faster")
		p.Cursor(0, 0)
		a, tick := s.ShowFor(p, secs, nil)
		if tick {
			continue
		}
		switch a.Key {
		case tn3270.F3:
			return
		case tn3270.F9:
			secs = min(secs+time.Second, 30*time.Second)
		case tn3270.F10:
			secs = max(secs-time.Second, time.Second)
		}
	}
}
