package bbs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/calc"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

var tsoHelp = [][2]string{
	{"BCAST", "Display the system broadcast message"}, {"CALC", "Interactive calculator (like bc). Type QUIT to exit"},
	{"CLEAR", "Clear the screen"}, {"CLS", "Clear the screen (alias for CLEAR)"}, {"CPU", "Display system load information"},
	{"GO", "GO bbs://... - follow a link; bare GO uses the PF22 buffer"}, {"HELP", "Display available commands"},
	{"IRC", "IRC [server] [port] - chat; default irc.efnet.org 6667"},
	{"ISPF", "Return to the main menu (alias for MENU)"}, {"LOGOFF", "Log off the system"}, {"LOGON", "Log on as another user: LOGON  or  LOGON <userid>"},
	{"MENU", "Return to the main menu"}, {"METAR", "Show aviation weather (METAR) for an ICAO airport code"},
	{"MOTD", "Change the message of the day (administrators only)"}, {"RESET", "Admin: RESET LOCKOUT <user>  or  RESET LOCKOUT IP <ip>"},
	{"SEND", "Send a short message to a user in command line mode"}, {"SSH", "SSH [user@]host [port] - line mode; PA2=Ctrl-C, PA3=Disconnect"},
	{"TELNET", "TELNET host [port] - line mode; PA2=Ctrl-C, PA3=Disconnect"}, {"TIME", "Display current time in multiple time zones"},
	{"UPTIME", "Show system uptime and start time"}, {"USER", "Show statistics for a specific user"},
	{"WEATHER", "Show weather for a city or ZIP code (e.g., WEATHER London)"}, {"WHO", "Show users logged into the system"},
	{"WIKI", "Display Wikipedia article for a subject"},
}

// tso is the command line.
func (s *Session) tso() {
	s.at("tso")
	l := &lineMode{s: s, color: red}
	// Replies from the Internet arrive in the background.
	news := make(chan string, 4)
	wake := make(chan struct{}, 1)
	fetch := func(f func(context.Context) (string, error)) {
		go func() {
			ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
			defer stop()
			t, err := f(ctx)
			if err != nil {
				t = "SERVICE NOT AVAILABLE"
				log.Printf("TSO: %v", err)
			}
			news <- t
			wake <- struct{}{}
		}()
	}
	waiting := 0
	up := func(text ...string) {
		for _, t := range text {
			l.print(strings.ToUpper(t))
		}
	}
	for {
		l.lines = append(l.lines, "READY")
		p := l.panel("", "", false)
		r, tick := s.ShowFor(p, 0, wake)
		l.lines = l.lines[:len(l.lines)-1]
		if tick {
			for n := len(news); n > 0; n-- {
				up(foldText(<-news, 78)...)
				waiting--
			}
			continue
		}
		if r.Key == tn3270.KeyClear || r.Key == tn3270.PA2 {
			l.clear()
			continue
		}
		if r.Key == tn3270.F3 {
			return
		}
		c := field(r, "line")
		if c == "" {
			continue
		}
		up(c)
		verb, arg, _ := strings.Cut(c, " ")
		arg = strings.TrimSpace(arg)
		admin := s.User().Admin.On()
		switch strings.ToUpper(verb) {
		case "HELP":
			for _, h := range tsoHelp {
				up(fmt.Sprintf("%-9s %s", h[0], h[1]))
			}
		case "MENU", "ISPF":
			return
		case "CLEAR", "CLS":
			l.clear()
		case "LOGOFF":
			s.farewell(l)
			return
		case "LOGON":
			if s.srv.stopping.Load() {
				s.refuse()
				break
			}
			s.relogon = &arg
			s.logoff = true
			return
		case "BCAST":
			up("System broadcast message:")
			t, ok := readFile("3270bbs.logon.message")
			if !ok {
				t = "Welcome to " + s.srv.Cfg().BBSName
			}
			up(strings.Split(strings.TrimRight(t, "\n"), "\n")...)
		case "CALC":
			s.calculator(l)
		case "CPU":
			m := s.srv.perf.read()
			up("System load information:", fmt.Sprintf("CPU usage:      %.2f%%", m.m[cpuLoad].now), fmt.Sprintf("Memory usage:   %.2f%%", memoryUse()), fmt.Sprintf("Process count:  %d", m.processes))
		case "GO":
			if arg == "" {
				arg = s.clip()
			}
			if arg == "" {
				up("The link clipboard is empty")
				break
			}
			if t := s.follow(arg); t != "" {
				up(t)
			}
			s.at("tso")
			if s.leave {
				return
			}
		case "TIME":
			for _, z := range [][2]string{{"UTC", "UTC"}, {"New York", "America/New_York"}, {"Rome", "Europe/Rome"}} {
				loc, _ := time.LoadLocation(z[1])
				up(z[0] + ": " + time.Now().In(loc).Format("2006-01-02 15:04:05 MST"))
			}
		case "UPTIME":
			d := time.Since(s.srv.Started)
			up("System uptime information:", fmt.Sprintf("System uptime: %d days, %d hours, %d minutes, %d seconds",
				int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60, int(d.Seconds())%60), "Started: "+s.srv.Started.In(s.User().Location()).Format("2006-01-02 15:04:05 MST"))
		case "WHO":
			s.who(up)
		case "USER":
			s.userReport(arg, up)
		case "SEND":
			to, text, _ := strings.Cut(arg, " ")
			if text = strings.TrimSpace(text); text == "" {
				up("Invalid syntax. Usage: SEND username message text")
				break
			}
			u, err := s.srv.DB.UserByName(to)
			switch {
			case err != nil:
				up("User " + to + " not found")
			case s.srv.StationOf(u.ID) == nil:
				up("User " + u.Name + " is not logged on")
			default:
				s.srv.poke(u.ID, tn3270.Cut("Message from "+s.User().Name+": "+text, 78))
				up("Message sent to " + u.Name)
			}
		case "MOTD":
			switch {
			case arg == "":
				up("Current MOTD: "+tn3270.Ellipsis(s.srv.MOTD(), 64), `Usage: MOTD "new message of the day"`)
			case !admin:
				up("Error: only administrators can change the message of the day")
			case len([]rune(arg)) > 60:
				up("Error: message of the day cannot exceed 60 characters")
			default:
				s.srv.setMOTD(arg)
				log.Printf("MOTD CHANGED BY %s", s.User().Name)
				up("Message of the day updated")
			}
		case "RESET":
			f := strings.Fields(strings.ToUpper(arg))
			switch {
			case !admin:
				up("Error: only administrators can reset lockouts")
			case len(f) == 2 && f[0] == "LOCKOUT":
				if s.srv.Wall.Reset(f[1], "") {
					up("User lockout cleared for " + f[1])
				} else {
					up("No active lockout found for user " + f[1])
				}
			case len(f) == 3 && f[0] == "LOCKOUT" && f[1] == "IP":
				if s.srv.Wall.Reset("", strings.ToLower(f[2])) {
					up("IP lockout cleared for " + f[2])
				} else {
					up("No active lockout found for IP " + f[2])
				}
			default:
				up("Usage: RESET LOCKOUT <username>  or  RESET LOCKOUT IP <ip-address>")
			}
		case "TELNET", "SSH":
			up(s.remoteLogin(strings.ToUpper(verb), arg))
		case "IRC":
			up(s.irc(arg))
		case "WEATHER", "METAR", "WIKI":
			if arg == "" {
				up("Usage: " + verb + " " + map[string]string{"WEATHER": "<city or ZIP code>", "METAR": "<ICAO airport code>", "WIKI": "<subject>"}[strings.ToUpper(verb)])
				break
			}
			if waiting >= 3 {
				up("Please wait for the previous replies")
				break
			}
			waiting++
			f := map[string]func(context.Context, string) (string, error){"WEATHER": weather, "METAR": metar, "WIKI": wiki}[strings.ToUpper(verb)]
			up("Request sent, the reply follows shortly")
			fetch(func(ctx context.Context) (string, error) { return f(ctx, arg) })
		default:
			up("Command " + verb + " not found")
		}
	}
}

func foldText(t string, width int) []string { return fold(strings.Split(t, "\n"), width) }

// farewell shows the closing lines of a session and drops the line.
func (s *Session) farewell(l *lineMode) {
	u := s.User()
	l.print("CONNECTED FOR "+hms(time.Since(s.Started))+" (HH:MM:SS)", fmt.Sprintf("TRANSACTIONS CALLED BY YOU: %06d", s.inputs.Load()),
		fmt.Sprintf("TOTAL PROCESSING COST: $%.2f", 0.01+float64(s.busy.Load())/1e6*0.05),
		strings.ToUpper(fmt.Sprintf("%s logged off TSO at %s on %s", u.Name, s.now().Format("15:04:05"), s.now().Format("January 2, 2006"))))
	p := s.panel()
	show := l.lines[max(0, len(l.lines)-p.Rows+1):]
	for i, t := range show {
		p.Text(i, 1, red, t)
	}
	s.ShowFor(p.Cursor(len(show), 0), time.Second, nil)
	s.Hangup()
}

func memoryUse() float64 {
	all, free := procFields("/proc/meminfo", "MemTotal:"), procFields("/proc/meminfo", "MemAvailable:")
	if len(all) == 0 || len(free) == 0 || all[0] == 0 {
		return 0
	}
	return 100 * (1 - free[0]/all[0])
}

func (s *Session) who(up func(...string)) {
	type entry struct {
		name string
		at   time.Time
		what string
	}
	var l []entry
	for _, st := range s.srv.Online() {
		what := ""
		if c := st.current(); c != nil {
			what = activity(c.At())
		}
		l = append(l, entry{st.User().Name, time.Unix(st.lastInput.Load(), 0), what})
	}
	for _, e := range s.srv.left(time.Hour) {
		l = append(l, entry{e.User, e.Out, "DISC"})
	}
	slices.SortFunc(l, func(a, b entry) int { return b.at.Compare(a.at) })
	up("Users active in the system:", "Username     Last activity time    Activity type", "--------     -----------------     -------------")
	for _, e := range l {
		up(fmt.Sprintf("%-11s %s    %s", e.name, e.at.In(s.User().Location()).Format("2006-01-02 15:04:05"), e.what))
	}
	up("Users by activity period:")
	from := time.Duration(0)
	for _, m := range []int{5, 30, 60} {
		to := time.Duration(m) * time.Minute
		var names []string
		for _, e := range l {
			if d := time.Since(e.at); d >= from && d < to {
				names = append(names, "  "+e.name)
			}
		}
		up(fmt.Sprintf("Users active in last %d minutes: %d", m, len(names)))
		if len(names) == 0 {
			names = []string{"  None"}
		}
		up(names...)
		from = to
	}
	up("Summary:", fmt.Sprintf("Total active users: %d", len(l)))
}

func (s *Session) userReport(name string, up func(...string)) {
	if name == "" {
		up("Usage: USER <username>")
		return
	}
	u, err := s.srv.DB.UserByName(name)
	if err != nil {
		up("User " + name + " not found")
		return
	}
	at := func(t store.Time) string {
		if t == 0 {
			return "never"
		}
		return s.local(t).Format("2006-01-02 15:04:05")
	}
	last, what, _ := s.srv.DB.LastSeen(u.ID)
	state := "Not active"
	if s.srv.StationOf(u.ID) != nil {
		state = "Currently active"
	} else if d := store.Now() - last; last != 0 && d < 3600 {
		state = fmt.Sprintf("Active %d minutes ago", d/60)
	}
	topics, posts := s.srv.DB.UserCounts(u.ID)
	up("User information for: "+u.Name, "Last login: "+at(u.LastLogin), "Last activity: "+at(last), "Activity type: "+activity(what), "Status: "+state,
		fmt.Sprintf("Posts: %d  Topics: %d", posts, topics))
}

func (s *Session) calculator(l *lineMode) {
	l.print("BC CALCULATOR - TYPE EXPRESSIONS, QUIT TO EXIT", "SUPPORTS: + - * / ^ % SQRT SIN COS TAN LOG LN ABS EXP PI E",
		"PERCENT: 28+1.5%=28.42  200-10%=180  200*15%=30", strings.Repeat("-", 60))
	for {
		n := len(l.lines)
		t, key := l.read("CALC>")
		if key == tn3270.KeyClear {
			l.clear()
			continue
		}
		l.lines = l.lines[:min(n, len(l.lines))]
		t = strings.ToUpper(strings.TrimSpace(t))
		if key == tn3270.F3 {
			t = "QUIT"
		}
		if t == "" {
			continue
		}
		l.print(t)
		if t == "QUIT" || t == "EXIT" || t == "Q" {
			l.print("LEAVING CALCULATOR")
			return
		}
		v, err := calc.Eval(t)
		if err != nil {
			l.print("ERROR: " + strings.ToUpper(err.Error()))
			continue
		}
		l.print(strconv.FormatFloat(v, 'g', 10, 64))
	}
}

// get reads a page of one of the services on the Internet.
func get(ctx context.Context, u string) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "3270BBS")
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, 1<<20))
	if err == nil && a.StatusCode == http.StatusNotFound {
		return nil, errNothing
	}
	if err == nil && a.StatusCode != 200 {
		err = fmt.Errorf("%s: %s", r.URL.Host, a.Status)
	}
	return b, err
}

var errNothing = errors.New("nothing found")

func weather(ctx context.Context, place string) (string, error) {
	b, err := get(ctx, "https://wttr.in/"+url.PathEscape(place)+"?format="+url.QueryEscape("%l: %C, %t, feels like %f\nWind: %w  Humidity: %h  Pressure: %P"))
	if err == errNothing {
		return "No weather found for " + place, nil
	}
	return ascii(string(b)), err
}

func metar(ctx context.Context, code string) (string, error) {
	b, err := get(ctx, "https://aviationweather.gov/api/data/metar?format=raw&ids="+url.QueryEscape(strings.ToUpper(code)))
	if t := strings.TrimSpace(string(b)); err == nil && t != "" {
		return t, nil
	}
	if err == errNothing || err == nil {
		return "No METAR found for " + code, nil
	}
	return "", err
}

func wiki(ctx context.Context, subject string) (string, error) {
	b, err := get(ctx, "https://en.wikipedia.org/w/api.php?action=query&list=search&format=json&srlimit=1&srsearch="+url.QueryEscape(subject))
	if err != nil {
		return "", err
	}
	var found struct {
		Query struct{ Search []struct{ Title string } }
	}
	if err := json.Unmarshal(b, &found); err != nil {
		return "", err
	}
	if len(found.Query.Search) == 0 {
		return "No article found for " + subject, nil
	}
	if b, err = get(ctx, "https://en.wikipedia.org/api/rest_v1/page/summary/"+url.PathEscape(found.Query.Search[0].Title)); err != nil {
		return "", err
	}
	var page struct{ Title, Extract string }
	err = json.Unmarshal(b, &page)
	return ascii(page.Title + "\n" + page.Extract), err
}

// ascii replaces what a 3270 cannot show.
func ascii(t string) string {
	t = strings.NewReplacer("\u2018", "'", "\u2019", "'", "\u201c", `"`, "\u201d", `"`, "\u2013", "-", "\u2014", "-", "\u2026", "...", "\u00b0", " DEG ",
		"\u2190", "W ", "\u2191", "N ", "\u2192", "E ", "\u2193", "S ", "\u2196", "NW ", "\u2197", "NE ", "\u2198", "SE ", "\u2199", "SW ", "\u20ac", "EUR").Replace(t)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r >= ' ' && r < 127 || r >= 160 && r < 256 {
			return r
		}
		return '?'
	}, t)
}
