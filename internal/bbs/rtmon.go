package bbs

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// rtScreen is a line of the response time monitor: one or more screens.
type rtScreen struct {
	group, name string
	at          []string // the names the screens are recorded under
}

var rtScreens = []rtScreen{
	{"MENU", "Main Menu", []string{"main_menu"}},
	{"MENU", "Extended Menu", []string{"extended_menu"}},
	{"MENU", "Games", []string{"games"}},
	{"MENU", "Command Line", []string{"tso"}},
	{"CONF", "Conferences", []string{"conferences"}},
	{"CONF", "Topic", []string{"topics", "topic_view"}},
	{"CONF", "Subscriptions", []string{"subscriptions"}},
	{"MAIL", "Messages", []string{"mail", "purge_mail"}},
	{"MAIL", "Message", []string{"mail_view"}},
	{"MAIL", "Compose", []string{"compose"}},
	{"NOTES", "Notes", []string{"notes", "note_view", "new_note"}},
	{"EDIT", "Editor", []string{"ispf"}},
	{"MKT", "Marketplace", []string{"marketplace"}},
	{"SEARCH", "Search", []string{"search"}},
	{"SEARCH", "DSLIST", []string{"dslist"}},
	{"POLLS", "Polls", []string{"polls", "poll_view", "poll_comments"}},
	{"PASTE", "Pastebin", []string{"pastebin"}},
	{"PASTE", "Paste View", []string{"paste_view"}},
	{"USERS", "User Rolodex", []string{"rolodex", "about_user"}},
	{"USERS", "Whois", []string{"whois"}},
	{"USERS", "Online Users", []string{"online_users"}},
	{"USERS", "One-Liners", []string{"oneliners"}},
	{"PROFILE", "Profile", []string{"profile", "password_reset"}},
	{"PROFILE", "Login History", []string{"login_history"}},
	{"GAMES", "Infocom", []string{"infocom"}},
	{"GAMES", "Flappy Bird", []string{"flappy_bird"}},
	{"GAMES", "Blackjack", []string{"blackjack"}},
	{"GAMES", "Wordle", []string{"wordle"}},
	{"GAMES", "Invaders", []string{"space_invaders"}},
	{"GAMES", "Checkers", []string{"checkers"}},
	{"TSO", "BASIC", []string{"BASIC"}},
	{"TSO", "Assembler", []string{"ASSEMBLER"}},
	{"DOORS", "Doors", []string{"doors"}},
	{"SDSF", "SDSF", []string{"sdsf"}},
	{"SDSF", "Held Output", []string{"held_output"}},
	{"SDSF", "Held Log", []string{"held_view"}},
	{"SDSF", "MVS Console", []string{"console"}},
	{"SDSF", "System Logs", []string{"log"}},
	{"PERF", "DELTAMON", []string{"deltamon"}},
	{"PERF", "User CPU", []string{"usercpu"}},
	{"PERF", "DB Monitor", []string{"dbmon"}},
	{"PERF", "SMTP Monitor", []string{"smtpmon"}},
	{"PERF", "Telemetry", []string{"telemetry"}},
	{"PERF", "RT Monitor", []string{"rtmon"}},
	{"ADMIN", "Admin Tasks", []string{"admin"}},
	{"ADMIN", "Admin Users", []string{"admin_users", "admin_user"}},
	{"ADMIN", "Admin Topics", []string{"admin_topics", "admin_topic"}},
	{"ADMIN", "Admin Posts", []string{"admin_posts"}},
	{"ADMIN", "Admin Files", []string{"admin_files"}},
	{"ADMIN", "Firewall", []string{"firewall"}},
	{"ADMIN", "DB Maint", []string{"admin_database"}},
	{"ADMIN", "Spam Filter", []string{"spam_list"}},
	{"ADMIN", "Conf Admin", []string{"admin_conferences"}},
	{"MISC", "Clock", []string{"clock"}},
	{"MISC", "Other", nil},
}

// rtScreenOf finds the line of a screen by the name it is recorded under.
func rtScreenOf(at string) int {
	for i, x := range rtScreens {
		if slices.Contains(x.at, at) {
			return i
		}
	}
	return len(rtScreens) - 1
}

// rtTimes adds up transactions: from a key until the keyboard unlocks.
type rtTimes struct {
	count            int
	total, db, worst time.Duration
	classes          [6]int // by total time, see rtClasses
}

var rtClasses = [5]time.Duration{100 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second}

func (t *rtTimes) add(o rtTimes) {
	t.count += o.count
	t.total += o.total
	t.db += o.db
	t.worst = max(t.worst, o.worst)
	for i := range t.classes {
		t.classes[i] += o.classes[i]
	}
}

func (t *rtTimes) average() time.Duration { return t.total / time.Duration(max(1, t.count)) }

type rtMinute struct {
	at int64 // minutes since the BBS was started
	rtTimes
}

// rtSeries is the history of a screen, a user or the system.
type rtSeries struct {
	ipl     rtTimes
	minutes []rtMinute // of the last hour, only those with transactions
	width   int64      // minutes in each of the cells
	cells   []rtCell   // the time since the start, at most rtCells of them
}

type rtCell struct {
	count int
	total time.Duration
}

const rtCells = 32

func (s *rtSeries) add(minute int64, x rtTimes) {
	s.ipl.add(x)
	for len(s.minutes) > 0 && s.minutes[0].at < minute-60 {
		s.minutes = s.minutes[1:]
	}
	if n := len(s.minutes); n > 0 && s.minutes[n-1].at == minute {
		s.minutes[n-1].add(x)
	} else {
		s.minutes = append(s.minutes, rtMinute{minute, x})
	}
	s.width = max(s.width, 1)
	for minute/s.width >= rtCells {
		// Twice the time in each cell makes room for the same time again.
		s.width *= 2
		half := s.cells[:0]
		for i := 0; i < len(s.cells); i += 2 {
			c := s.cells[i]
			if i+1 < len(s.cells) {
				c.count += s.cells[i+1].count
				c.total += s.cells[i+1].total
			}
			half = append(half, c)
		}
		s.cells = half
	}
	i := int(minute / s.width)
	for len(s.cells) <= i {
		s.cells = append(s.cells, rtCell{})
	}
	s.cells[i].count += x.count
	s.cells[i].total += x.total
}

// The spans of time that the monitor can show.
const (
	rtMinuteNow = iota
	rtHour
	rtIPL
)

var rtSpans = [3]string{"1 MIN", "60 MIN", "IPL"}

// rtRow is a series over one of the spans.
type rtRow struct {
	group, name string
	sum, now    rtTimes
	past        [16]rtCell // the oldest first, without the current minute
}

func (r *rtRow) empty() bool {
	return r.sum.count == 0 && !slices.ContainsFunc(r.past[:], func(c rtCell) bool { return c.count > 0 })
}

func (s *rtSeries) row(span int, minute int64) (r rtRow) {
	put := func(i int64, count int, total time.Duration) {
		if i >= 0 && i < 16 {
			r.past[i].count += count
			r.past[i].total += total
		}
	}
	for _, m := range s.minutes {
		age := minute - m.at
		if age == 0 {
			r.now = m.rtTimes
		}
		if age == 0 || span == rtHour && age < 60 {
			r.sum.add(m.rtTimes)
		}
		if age > 0 && span == rtMinuteNow {
			put(16-age, m.count, m.total)
		} else if age > 0 && age <= 60 && span == rtHour {
			put(15-(age-1)*16/60, m.count, m.total)
		}
	}
	if span == rtIPL {
		r.sum = s.ipl
		for i, c := range s.cells {
			if c.count > 0 {
				middle := int64(i)*s.width + s.width/2
				put(min(15, middle*16/max(1, minute+1)), c.count, c.total)
			}
		}
	}
	return r
}

type rtUser struct {
	name, screen string
	all          rtSeries
	screens      map[int]*rtSeries
}

const rtUsers = 10000

// screenTimes measures how long the screens take to answer. It is kept in
// storage only.
type screenTimes struct {
	mu      sync.Mutex
	start   time.Time
	all     rtSeries
	screens map[int]*rtSeries
	users   map[string]*rtUser
}

func newScreenTimes() *screenTimes {
	return &screenTimes{start: time.Now(), screens: map[int]*rtSeries{}, users: map[string]*rtUser{}}
}

func (t *screenTimes) minute() int64 { return int64(time.Since(t.start) / time.Minute) }

// rtLeftOut are the screens that wait for other users, not for the system.
var rtLeftOut = []string{"chat", "dm", "direct_messages"}

// add enters a transaction of a user: the whole time and the part of it that
// the database took.
func (t *screenTimes) add(at, user string, d, db time.Duration) {
	if slices.Contains(rtLeftOut, at) {
		return
	}
	x := rtTimes{count: 1, total: d, db: db, worst: d}
	class := 0
	for class < len(rtClasses) && d >= rtClasses[class] {
		class++
	}
	x.classes[class] = 1
	i := rtScreenOf(at)
	t.mu.Lock()
	defer t.mu.Unlock()
	minute := t.minute()
	enter := func(m map[int]*rtSeries) {
		if m[i] == nil {
			m[i] = &rtSeries{}
		}
		m[i].add(minute, x)
	}
	t.all.add(minute, x)
	enter(t.screens)
	u := t.users[user]
	if u == nil {
		if len(t.users) >= rtUsers {
			return
		}
		u = &rtUser{name: user, screens: map[int]*rtSeries{}}
		t.users[user] = u
	}
	u.screen = rtScreens[i].name
	u.all.add(minute, x)
	enter(u.screens)
}

// byScreen lists the system and the screens in use.
func (t *screenTimes) byScreen(span int) []rtRow {
	t.mu.Lock()
	defer t.mu.Unlock()
	minute := t.minute()
	r := t.all.row(span, minute)
	r.group, r.name = "*ALL", "All screens"
	out := []rtRow{r}
	for i, x := range rtScreens {
		if s := t.screens[i]; s != nil {
			if r := s.row(span, minute); !r.empty() {
				r.group, r.name = x.group, x.name
				out = append(out, r)
			}
		}
	}
	return out
}

// byUser lists the users, or those of one screen if it is not negative.
func (t *screenTimes) byUser(span, screen int) []rtRow {
	t.mu.Lock()
	defer t.mu.Unlock()
	minute := t.minute()
	var out []rtRow
	for _, u := range t.users {
		s := &u.all
		if screen >= 0 {
			if s = u.screens[screen]; s == nil {
				continue
			}
		}
		if r := s.row(span, minute); !r.empty() {
			r.group, r.name = u.name, u.screen
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b rtRow) int {
		return cmp.Or(cmp.Compare(b.sum.average(), a.sum.average()), cmp.Compare(a.group, b.group))
	})
	return out
}

var rtHelp = []string{
	"Response time: from Enter, a PF/PA key or Clear until the keyboard unlocks.",
	"Times in ms.  Total = the whole wait inside the BBS; DB = the part in",
	"database calls, of other users too; Host = Total - DB.  No network time.",
	"Past History: 16 cells, oldest left, over the Interval: 1 MIN = one",
	"minute each, 60 MIN = 3-4 minutes each, IPL = uptime/16 each.  Colour =",
	"average Total: green <500, yellow <1000, pink <2000, red >=2000 ms;",
	"'.' = none.  Cur Stat = the current minute, never part of the graph.",
	"Count, Host, DB, Total, Max and view B cover the Interval: 1 MIN (this",
	"minute), 60 MIN (this and the 59 before) or IPL (since start).  F5 cycles",
	"it, or type 1 MIN / 60 MIN / IPL in the field and press Enter.",
	"Not measured: public chat and Direct Messages.",
	"In storage only; IPL totals of logged-off users kept (first 10000 users).",
	"Type A-D (or any mark) in a _ field + Enter to change view.  F11 on a",
	"screen row of A or B lists its users; F3 returns.  F7/F8 scroll.",
	"F9/F10 = refresh slower/faster.  Auto Update: ON or OFF + Enter.",
}

func rtColor(d time.Duration) Color {
	switch {
	case d < 500*time.Millisecond:
		return green
	case d < time.Second:
		return yellow
	case d < 2*time.Second:
		return pink
	}
	return red
}

func millis(d time.Duration) string {
	switch {
	case d == 0:
		return "0"
	case d < time.Millisecond:
		return "<1"
	}
	return fmt.Sprint(d.Round(time.Millisecond).Milliseconds())
}

func portion(part, all float64) string {
	switch p := 100 * part / max(all, 1e-9); {
	case part == 0:
		return "0%"
	case p < 1:
		return "<1%"
	default:
		return fmt.Sprintf("%.0f%%", p)
	}
}

// headline is a row of = signs with a text in the middle.
func headline(p *Panel, row int, text string) {
	n := (78 - len(text) - 2) / 2
	p.Text(row, 1, blue, strings.Repeat("=", n)+" "+text+" "+strings.Repeat("=", 76-n-len(text)))
}

func (r *rtRow) draw(p *Panel, row int) {
	p.Text(row, 1, green, tn3270.Cut(r.group, 8)).Text(row, 10, green, tn3270.Cut(r.name, 13))
	for i, c := range r.past {
		if c.count > 0 {
			p.Text(row, 24+i, rtColor(c.total/time.Duration(c.count)), " ", reverse)
		} else {
			p.Text(row, 24+i, blue, ".")
		}
	}
	if r.now.count > 0 {
		p.Text(row, 41, rtColor(r.now.average()), "    ", reverse)
	} else {
		p.Text(row, 41, blue, ".")
	}
	if r.sum.count > 0 {
		n := time.Duration(r.sum.count)
		p.Text(row, 45, turquoise, fmt.Sprintf("%6d %6s %6s %6s %6s", r.sum.count, millis((r.sum.total-r.sum.db)/n), millis(r.sum.db/n), millis(r.sum.total/n), millis(r.sum.worst)))
	}
}

func (r *rtRow) classes(p *Panel, row int) {
	t := fmt.Sprintf("%-13s %5d", tn3270.Cut(r.name, 13), r.sum.count)
	for _, n := range r.sum.classes {
		t += fmt.Sprintf("%7s", portion(float64(n), float64(r.sum.count)))
	}
	p.Text(row, 1, green, t+fmt.Sprintf("%7s%6s", millis(r.sum.worst), portion(float64(r.sum.db), float64(r.sum.total))))
}

var rtPaces = []int{1, 2, 3, 5, 10, 20, 30, 60}

// responseTimes shows how long the BBS takes to answer.
func (s *Session) responseTimes() {
	s.at("rtmon")
	times := s.srv.screens
	view, from, screen := "A", "A", -1 // screen: the one whose users are listed
	span, pace, auto, top, msg, help := rtHour, 2, true, 0, "", false
	for {
		p := s.panel()
		p.Text(0, 1, blue, "Auto Update:").Text(0, 23, white, "RESPONSE TIME ANALYSIS FOR 3270BBS").Text(0, 71, blue, s.now().Format("15:04:05"))
		on, refresh := "ON", fmt.Sprintf("%ds", rtPaces[pace])
		if !auto {
			on, refresh = "OFF", "paused"
		}
		input(p, "auto", 0, 14, 3, on, turquoise)
		p.Text(1, 1, blue, "Refresh:").Text(1, 14, turquoise, refresh).Text(1, 22, blue, "Interval:").Text(1, 39, turquoise, "Key:")
		input(p, "span", 1, 32, 6, rtSpans[span], turquoise)
		for i, k := range []string{" <500 ", " <1000 ", " <2000 ", " >=2000 "} {
			p.Text(1, []int{45, 52, 60, 68}[i], []Color{green, yellow, pink, red}[i], k, reverse)
		}
		p.Text(1, 77, blue, ".")
		for i, o := range []string{"Summary by screen", "Response time distribution", "Users with poor response time", "All users being monitored"} {
			key := string(rune('A' + i))
			row, col := 2+i%2, 1+i/2*40
			c, mark := green, "   "
			if key == view && screen < 0 {
				c, mark = white, "(*)"
			}
			input(p, "view"+key, row, col, 1, "", turquoise)
			p.Text(row, col+2, c, key+" "+mark+" "+o)
		}

		var l []rtRow
		note, head := "", ""
		switch {
		case screen >= 0:
			l = times.byUser(span, screen)
			x := rtScreens[screen]
			note = fmt.Sprintf("Users of %s (%s).  F3 = back to %s.", x.name, x.group, from)
			head = fmt.Sprintf("USERS OF SCREEN %s (%d)", strings.ToUpper(x.name), len(l))
		case view == "A":
			l, note, head = times.byScreen(span), "Cursor on a screen + F11 = its users.", "SUMMARY BY SCREEN"
		case view == "B":
			l = slices.DeleteFunc(times.byScreen(span), func(r rtRow) bool { return r.sum.count == 0 })
			note, head = "Share of transactions per Total time class.", "RESPONSE TIME DISTRIBUTION"
		case view == "C":
			l = slices.DeleteFunc(times.byUser(span, -1), func(r rtRow) bool { return r.sum.average() < 2*time.Second })
			note, head = "Users averaging 2000ms or more (Interval).", fmt.Sprintf("USERS WITH POOR RESPONSE TIME (%d)", len(l))
		default:
			l = times.byUser(span, -1)
			note, head = "Users with a transaction "+[]string{"in the last minutes.", "in the last hour.", "since the IPL."}[span], fmt.Sprintf("ALL USERS BEING MONITORED (%d)", len(l))
		}
		size := p.Rows - 10
		top = min(max(top, 0), max(0, len(l)-size))
		if help {
			p.Text(4, 1, turquoise, "Press any key to close the help.")
			headline(p, 5, "HELP")
			for i, t := range rtHelp {
				p.Text(6+i, 3, white, t)
			}
		} else {
			p.Text(4, 1, turquoise, note)
			if len(l) > size {
				p.Right(4, turquoise, fmt.Sprintf("Rows %d-%d of %d", top+1, min(len(l), top+size), len(l)))
			}
			headline(p, 5, head)
			if view == "B" && screen < 0 {
				p.Text(6, 1, blue, "Screen        Trans "+[]string{"--Current min: share by Total time, ms---", "--Last 60 min: share by Total time, ms---", "---Since IPL: share by Total time, ms----"}[span]+"    Max    DB")
				p.Text(7, 1, blue, "              Count   <100   <500  <1000  <2000  <5000 >=5000     ms share")
			} else {
				first, up := "Group    Description", int64(time.Since(times.start)/time.Minute)
				if screen >= 0 || view > "B" {
					first = "User     Screen     "
				}
				ago := fmt.Sprintf("%dm", up)
				if up >= 60 {
					ago = fmt.Sprintf("%dh%dm", up/60, up%60)
				}
				p.Text(6, 1, blue, first+"   --Past History-- Cur  "+[]string{"---------Current min, ms---------", "---------Last 60 min, ms---------", "----------Since IPL, ms----------"}[span])
				p.Text(7, 24, blue, []string{"16m <-------- 1m", "60m <-------- 1m", ago + " <" + strings.Repeat("-", max(1, 10-len(ago))) + " now"}[span]+" Stat Count   Host     DB  Total    Max")
			}
			for i := top; i < min(len(l), top+size); i++ {
				if view == "B" && screen < 0 {
					l[i].classes(p, 8+i-top)
				} else {
					l[i].draw(p, 8+i-top)
				}
			}
			if len(l) == 0 {
				p.Text(8, 3, yellow, map[bool]string{true: "No user is averaging 2000ms or more in the Interval.", false: "No transactions in the Interval."}[view == "C" && screen < 0])
			}
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F1=Help F3=Return F5=Interval F7=Up F8=Down F9=Slower F10=Faster F11=Users")
		p.CursorTo("viewA")
		every := time.Duration(0)
		if auto && !help {
			every = time.Duration(rtPaces[pace]) * time.Second
		}
		r, tick := s.ShowFor(p, every, nil)
		if tick {
			continue
		}
		msg = ""
		if help {
			help = false
			continue
		}
		switch r.Key {
		case tn3270.F1:
			help = true
		case tn3270.F3:
			if screen < 0 {
				return
			}
			screen, top = -1, 0
		case tn3270.F5:
			span = (span + 1) % len(rtSpans)
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			top += size
		case tn3270.F9:
			pace = min(pace+1, len(rtPaces)-1)
		case tn3270.F10:
			pace = max(pace-1, 0)
		case tn3270.F11:
			i := r.Row - 8 + top
			if r.Row < 8 || i >= len(l) || view > "B" || screen >= 0 || l[i].group == "*ALL" {
				msg = "Put the cursor on a screen row of view A or B for F11."
				break
			}
			from, top = view, 0
			screen = slices.IndexFunc(rtScreens, func(x rtScreen) bool { return x.name == l[i].name })
		case tn3270.KeyEnter:
			switch v := strings.ToUpper(field(r, "auto")); v {
			case "ON", "OFF":
				auto = v == "ON"
			default:
				msg = "Auto Update: ON or OFF."
			}
			if i := slices.Index(rtSpans[:], strings.ToUpper(strings.Join(strings.Fields(r.Values["span"]), " "))); i >= 0 {
				span = i
			} else {
				msg = "Interval: 1 MIN, 60 MIN or IPL."
			}
			for _, key := range []string{"A", "B", "C", "D"} {
				if v := strings.ToUpper(field(r, "view"+key)); v != "" {
					view, screen, top = key, -1, 0
					if v >= "A" && v <= "D" {
						view = v
					}
					break
				}
			}
		}
	}
}
