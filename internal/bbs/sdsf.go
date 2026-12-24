package bbs

import (
	"cmp"
	"fmt"
	"log"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const pending = "REIPL/shutdown already pending"

// ago writes an elapsed time like 44 sec, 5m:44s or 2h:05m.
func ago(d time.Duration) string {
	n := int(d.Seconds())
	switch {
	case n < 60:
		return fmt.Sprintf("%d sec", n)
	case n < 3600:
		return fmt.Sprintf("%dm:%02ds", n/60, n%60)
	case n < 86400:
		return fmt.Sprintf("%dh:%02dm", n/3600, n/60%60)
	}
	return fmt.Sprintf("%dd:%02dh", n/86400, n/3600%24)
}

// hms writes an elapsed time as hours, minutes and seconds.
func hms(d time.Duration) string {
	n := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", n/3600, n/60%60, n%60)
}

func (st *Station) refresh() time.Duration {
	return time.Duration(min(max(st.Prefs().Refresh, 1), 5)) * time.Second
}

// lastAct is the time since the last key.
func (st *Station) lastAct() time.Duration {
	return time.Since(time.Unix(st.lastInput.Load(), 0))
}

// jobRow is a line of the activity display.
type jobRow struct {
	name string
	st   *Station
	ssh  *shell
	gone *loginEntry
	svc  *Service
}

func (s *Server) jobs() []jobRow {
	var out []jobRow
	on := s.Online()
	slices.SortStableFunc(on, func(a, b *Station) int { return cmp.Compare(b.lastInput.Load(), a.lastInput.Load()) })
	for _, st := range on {
		out = append(out, jobRow{name: st.User().Name, st: st})
	}
	for _, h := range s.Shells() {
		out = append(out, jobRow{name: h.user.Name, ssh: h})
	}
	for _, e := range s.left(time.Hour) {
		out = append(out, jobRow{name: e.User, gone: &e})
	}
	for _, v := range s.services {
		out = append(out, jobRow{name: v.Name, svc: v})
	}
	for _, n := range []string{"*MASTER*", "PCAUTH", "GRS", "CONSOLE", "CATALOG", "SMF", "JES2"} {
		out = append(out, jobRow{name: n})
	}
	return out
}

func (s *Server) counts(name string) (posts, topics int, logons int64) {
	u, err := s.DB.UserByName(name)
	if err != nil {
		return
	}
	topics, posts = s.DB.UserCounts(u.ID)
	p, _ := s.DB.Prefs(u.ID)
	return posts, topics, p.LoginCount
}

// draw writes the line of a job.
func (j jobRow) draw(p *Panel, row int, r reading, srv *Server, loc *time.Location) {
	put := func(cols []int, colors []Color, f ...string) {
		for i, t := range f {
			p.Text(row, cols[i], colors[i], t)
		}
	}
	at := []int{12, 24, 30, 42, 53, 57, 61, 64, 69}
	switch {
	case j.st != nil:
		posts, topics, n := srv.counts(j.name)
		w := []Color{white, white, white, white, white, white, white, white, white}
		slots := 0
		for _, x := range j.st.Sessions() {
			if x != nil {
				slots++
			}
		}
		where := ""
		if c := j.st.current(); c != nil {
			where = activity(c.At())
		}
		p.Text(row, 3, white, j.name)
		put(at, w, where, fmt.Sprintf("%5.1f", r.users[j.name].now), "-"+ago(j.st.lastAct()), j.st.Started.In(loc).Format("15:04:05"),
			fmt.Sprintf("%3d", posts), fmt.Sprintf("%3d", topics), fmt.Sprintf("%2d", slots), fmt.Sprintf("%4d", n), j.st.term.Model())
	case j.ssh != nil:
		posts, topics, n := srv.counts(j.name)
		w := []Color{white, white, white, white, white, white, white, white}
		p.Text(row, 3, white, j.name+"@")
		put(at, w, "SSH", "  0.0", "-"+ago(time.Since(time.Unix(j.ssh.last.Load(), 0))), j.ssh.started.In(loc).Format("15:04:05"),
			fmt.Sprintf("%3d", posts), fmt.Sprintf("%3d", topics), " 1", fmt.Sprintf("%4d", n))
	case j.gone != nil:
		posts, topics, n := srv.counts(j.name)
		b := []Color{blue, blue, blue, blue, blue, blue, blue, blue}
		p.Text(row, 3, blue, j.name)
		put(at, b, "DISC", "  0.0", "-"+ago(time.Since(j.gone.Out)), j.gone.In.In(loc).Format("15:04:05"),
			fmt.Sprintf("%3d", posts), fmt.Sprintf("%3d", topics), " 1", fmt.Sprintf("%4d", n))
	case j.svc != nil:
		v := j.svc
		last, state, sc := "", "STARTED", turquoise
		if t := v.Last.Load(); t > 0 && time.Since(time.Unix(t, 0)) < 24*time.Hour {
			last = "-" + ago(time.Since(time.Unix(t, 0)))
		}
		if !v.Running() {
			state, sc = "STOPPED", red
			if v.Name == "HTTPD" && srv.pastes.serving() {
				state, sc = "PB-ONLY", yellow
			}
		}
		c := []Color{turquoise, white, turquoise, sc, turquoise, turquoise, turquoise}
		p.Text(row, 3, turquoise, v.Name)
		third := v.Third.Load()
		if v.Name == "TN3270D" || v.Name == "TN3270TS" {
			third = v.Conns.Load()
		}
		good, bad := v.Good.Load(), v.Bad.Load()
		if v.Name == "NJE" {
			good, bad, third = srv.njeCounts()
		}
		put(at, c, v.Kind, "  0.0", last, state, fmt.Sprintf("%3d", good), fmt.Sprintf("%3d", bad), fmt.Sprintf("%2d", third))
	default:
		kind := map[string]string{"CATALOG": "IEFPROC", "SMF": "IEFPROC", "*MASTER*": ""}
		k, ok := kind[j.name]
		if !ok {
			k = j.name
		}
		p.Text(row, 3, turquoise, j.name)
		put(at, []Color{turquoise, white, turquoise, turquoise}, k, "  0.1", "-1 sec", "STARTED")
	}
}

// text is the line in a report, with the times in UTC.
func (j jobRow) text(srv *Server, r reading) string {
	p := tn3270.NewPanel(1, 80)
	j.draw(p, 0, r, srv, time.UTC)
	return p.RowText(0)
}

func (s *Session) sdsf() {
	s.at("sdsf")
	admin := s.User().Admin.On()
	auto, help, msg, top, cmd := false, false, "", 0, ""
	for {
		jobs := s.srv.jobs()
		p := s.panel()
		size := p.Rows - 6
		if p.Rows > 24 {
			size -= 3
		}
		top = min(max(top, 0), max(0, len(jobs)-size))
		s.sdsfHead(p, cmd)
		p.Text(2, 1, turquoise, "S USER     ACTIVITY     CPU% LAST ACT    LOGON-ST   P-S  TO SC  LOG  TERM")
		r := s.srv.perf.read()
		var rows []jobRow
		for i := 0; i < size && top+i < len(jobs); i++ {
			j := jobs[top+i]
			j.draw(p, 3+i, r, s.srv, s.User().Location())
			if admin && (j.st != nil || j.ssh != nil || j.gone != nil || j.svc != nil && j.svc.Ports != nil) {
				p.Field("s"+strconv.Itoa(i), 3+i, 1, 1, "", turquoise)
			}
			rows = append(rows, j)
		}
		if p.Rows > 24 {
			meter(p, p.Rows-5, r.m[cpuLoad].now)
		}
		message(p, "")
		p.Text(-2, 1, red, tn3270.Cut(msg, 78))
		if admin {
			keys(p, blue, "F1=Help F2=Logins F3=Ret F4=Online F6=Auto F8=Log F10=DMON F11=TLMTR F12=FW")
		} else {
			keys(p, blue, "F1=Help    F2=Held   F3=Return    F6=Auto-Refresh")
		}
		if help {
			s.sdsfHelp(p, admin)
		}
		p.CursorTo("cmd")
		var every time.Duration
		if auto && !help {
			every = s.refresh()
		}
		a, tick := s.ShowFor(p, every, nil)
		if tick {
			continue
		}
		msg, cmd = "", ""
		if help {
			help = false
			continue
		}
		switch a.Key {
		case tn3270.F1:
			help = true
		case tn3270.F2:
			if admin {
				s.loginHistory()
			} else {
				s.held("")
			}
		case tn3270.F3:
			return
		case tn3270.F4:
			if admin {
				s.onlineUsers()
			}
		case tn3270.F6:
			auto = !auto
			msg = "Auto-refresh off"
			if auto {
				msg = fmt.Sprintf("Auto-refresh on, every %d seconds", int(s.refresh().Seconds()))
			}
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			switch {
			case admin && field(a, "cmd") == "" && len(jobs) <= size:
				s.logScreen()
			case admin && top+size >= len(jobs):
				s.logScreen()
			default:
				top += size
			}
		case tn3270.F10:
			if admin {
				s.deltamon()
			}
		case tn3270.F11:
			if admin {
				s.telemetry()
			}
		case tn3270.F12:
			if admin {
				s.firewallScreen()
			}
		case tn3270.KeyEnter:
			marked := -1
			n := 0
			for i := range rows {
				if field(a, "s"+strconv.Itoa(i)) != "" {
					if n++; marked < 0 {
						marked = i
					}
				}
			}
			if marked < 0 {
				var leave bool
				if msg, leave = s.operator(field(a, "cmd")); leave {
					return
				}
				break
			}
			cmd = field(a, "cmd")
			if n > 1 {
				msg = fmt.Sprintf("%d rows marked; showing %s, marks cleared", n, rows[marked].name)
			}
			if j := rows[marked]; j.svc != nil {
				msg = s.changePort(p, j.svc)
			} else {
				s.userInfo(p, j.name)
			}
		}
		s.at("sdsf")
		if s.leave {
			return
		}
	}
}

func (s *Session) sdsfHead(p *Panel, cmd string) {
	r := s.srv.perf.read()
	s.srv.mu.Lock()
	peak := s.srv.peak
	s.srv.mu.Unlock()
	p.Text(0, 1, white, "ACTIVITY").Text(0, 13, green, fmt.Sprintf("TCB %d  MEM %.1fMB  CPU %.2f%%  TX/H %s  MAX %3d",
		runtime.NumGoroutine(), r.m[memory].now, r.m[cpuLoad].now, short(s.srv.perHour()), peak))
	p.Text(1, 1, white, "COMMAND ===>")
	p.Field("cmd", 1, 14, 20, cmd, red)
	p.Text(1, 52, blue, hms(time.Since(s.srv.Started))).Text(1, 62, blue, "since IPL")
}

func (s *Session) sdsfHelp(p *Panel, admin bool) {
	l := []string{"|TSYSTEM HELP - Press any key to close", "", "HEADER: TCB=Threads MEM=Memory CPU=% TXH=Trans/Hr MAX=PeakUsers", "",
		"|YUSER: P-S=Posts TO=Topics SC=Sessions LOG=Number of logons", "", "|YSERVERS    P-S       | TO          | SC",
		"|T  FTPD:    Logins OK | Logins Fail | File Transfers", "|T  SSHD:    Logins OK | Logins Fail | -",
		"|T  TN3270:  Connects  | Conn Fail   | Active Sessions", "|B  FINGERD: Queries   | Errors      | -", "|B  SMTPD:   Received  | Sent        | Queued", "|B  NJE:     Msgs In   | Msgs Out    | Files", ""}
	if admin {
		l = append(l, "|WS    = mark a user with any character + Enter: user details", "|WS    = mark a server row + Enter: change its port (runtime)")
	}
	popup(p, 2, 3, 76, green, l...)
}

// replies are the answers to the S and P commands.
var replies = map[string][2]string{"FTPD": {}, "TN3270D": {}, "TN3270TS": {"TN3270TS server starting", "TN3270TS server stopped"},
	"HTTPD": {"HTTPD server started", "HTTPD server paused"}, "PROX3270": {"PROX3270 server started", "PROX3270 server paused"},
	"SSHD": {"SSH server started", "SSH server paused"}, "FINGERD": {"Finger server started", "Finger server paused"},
	"SMTPD":   {"SMTP server starting - see LOG for the result", "SMTP server paused"},
	"NJE":     {"NJE node started", "NJE node stopped"},
	"WEB3270": {"WEB3270 terminal client started", "WEB3270 terminal client paused"}}

// operator runs a command of the SDSF command line.
func (s *Session) operator(c string) (msg string, leave bool) {
	up := strings.ToUpper(strings.Join(strings.Fields(c), " "))
	verb, arg, _ := strings.Cut(up, " ")
	admin := s.User().Admin.On()
	switch verb {
	case "":
		return "", false
	case "H", "HE", "HEL", "HELD":
		if arg != "" && !admin {
			return "Admins only", false
		}
		s.held(arg)
		return "", false
	}
	if !admin {
		if strings.HasPrefix(up, "S ") || strings.HasPrefix(up, "P ") || strings.HasPrefix(up, "C U=") || strings.HasPrefix(up, "CANCEL U=") ||
			strings.HasPrefix(up, "$") || up == "LOG" || up == "FIREWALL" || up == "SMTPMON" {
			return "Admins only", false
		}
		return "", false
	}
	switch {
	case verb == "S" || verb == "P":
		return s.startStop(arg, verb == "S"), false
	case strings.HasPrefix(arg, "U=") && (verb == "C" || verb == "CANCEL"):
		return s.cancelUser(arg[2:]), false
	case up == "LOG":
		s.logScreen()
	case up == "FIREWALL":
		s.firewallScreen()
	case up == "SMTPMON":
		s.smtpMonitor()
	case up == "$PJES2,TERM":
		if !s.srv.Shutdown(0, 30*time.Second, "The system is being shut down for maintenance in 30 seconds.", s.User()) {
			return pending, false
		}
		return "System shutdown initiated. Terminating in 30 seconds...", false
	case up == "$PJES2,REIPL":
		if !s.srv.Shutdown(ExitREIPL, 30*time.Second, "The system is being re-IPLd for maintenance and software updates in 30 seconds.", s.User()) {
			return pending, false
		}
		return "System REIPL initiated. Restarting in 30 seconds...", false
	}
	return "", false
}

func (s *Session) startStop(name string, start bool) string {
	v := s.srv.Service(name)
	if v == nil {
		return ""
	}
	err := s.srv.control(v, start, s.User().Name)
	if err != nil && err != errStarted && err != errStopped {
		if start && v.Name == "FINGERD" {
			return "Finger server failed to start"
		}
		return v.Name + ": " + err.Error()
	}
	if start {
		return replies[v.Name][0]
	}
	return replies[v.Name][1]
}

// control starts or stops a service for the operator.
func (s *Server) control(v *Service, start bool, by string) error {
	verb, f := "STOPPED", v.Stop
	if start {
		verb, f = "STARTED", v.Start
	}
	err := f()
	if err != nil {
		log.Printf("%s NOT %s: %v", v.Name, verb, err)
		return err
	}
	port := ""
	if len(v.Ports) > 0 && v.Ports[0] > 0 {
		port = fmt.Sprintf(" ON PORT %d", v.Ports[0])
	}
	log.Printf("TSU %s %s%s BY %s", v.Name, verb, port, by)
	return nil
}

func (s *Session) cancelUser(name string) string {
	u, err := s.srv.DB.UserByName(name)
	if err != nil {
		return "User " + name + " not found"
	}
	found := false
	for _, st := range s.srv.Stations() {
		if o := st.User(); o != nil && o.ID == u.ID && st != s.Station {
			log.Printf("SDSF: %s DISCONNECTED BY %s", u.Name, s.User().Name)
			st.Hangup()
			found = true
		}
	}
	if !found {
		return "User " + u.Name + " not currently connected"
	}
	return "User " + u.Name + " disconnected successfully"
}

// scrollBox shows a framed list over a screen until a key other than F7 and
// F8 is pressed.
func (s *Session) scrollBox(base *Panel, row, col, w int, head string, lines []string) Response {
	top, size := 0, base.Rows-row-4
	for {
		p := base.Clone()
		p.Freeze()
		size = min(size, max(len(lines), 1))
		top = min(max(top, 0), max(0, len(lines)-size))
		show := slices.Clone(lines[top:min(len(lines), top+size)])
		for len(show) < size {
			show = append(show, "")
		}
		popup(p, row, col, w, green, show...)
		p.Text(row, col+2, white, " "+head+" ")
		foot := "Any key=Close"
		if len(lines) > size {
			foot = fmt.Sprintf("Lines %d-%d of %d ─ F7/F8=Scroll ─ Other keys=Close", top+1, top+len(show), len(lines))
		}
		p.Text(row+size+1, col+2, white, " "+foot+" ")
		p.Cursor(row+1, col+2)
		r := s.Show(p)
		switch r.Key {
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			top += size
		default:
			return r
		}
	}
}

// userInfo shows what is known about a user.
func (s *Session) userInfo(base *Panel, name string) {
	u, err := s.srv.DB.UserByName(name)
	if err != nil {
		return
	}
	loc := s.User().Location()
	when := func(t time.Time) string { return t.In(loc).Format("01-02 15:04:05") }
	yn := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	var l []string
	add := func(f string, a ...any) { l = append(l, fmt.Sprintf(f, a...)) }
	var on []*Station
	for _, st := range s.srv.Stations() {
		if o := st.User(); o != nil && o.ID == u.ID {
			on = append(on, st)
		}
	}
	add("|WCONNECTION")
	if len(on) == 0 {
		add("Status     : not connected")
	} else {
		add("Status     : connected, %d connection(s)", len(on))
		add("|TType     From                    Since          Online     Ban")
	}
	for _, st := range on {
		add("%-8s %-23s %-14s %-10s %s", map[string]string{"NoTLS": "3270", "TLS": "3270/TLS", "Web": "WEB3270"}[st.Via], st.IP, when(st.Started), ago(time.Since(st.Started)), yn(s.srv.Wall.Banned(st.IP)))
		ge := ""
		if st.term.Graphics {
			ge = " GE"
		}
		add("Terminal   : %dx80 Mod %s %s CP %s%s", st.term.Rows, st.term.Model()[:1], st.term.Type, st.term.Codepage, ge)
		last := time.Unix(st.lastInput.Load(), 0)
		add("Last %-6s: %s (%s ago)", tn3270.KeyName(tn3270.AID(st.lastKey.Load())), last.In(loc).Format("15:04:05"), ago(st.lastAct()))
		add("Traffic    : %d keys %d tx  in %s  out %s", st.inputs.Load(), st.term.Sent.Load(), size(st.term.BytesIn.Load()), size(st.term.BytesOut.Load()))
		if c := st.current(); c != nil {
			add("Activity   : %s", activity(c.At()))
		}
	}
	add("|WACCOUNT")
	add("User ID    : %-22d Karma      : %d", u.ID, u.Karma)
	add("Admin      : %-22s Moderator  : %s", yn(u.Admin.On()), yn(u.Mod.On()))
	add("Email      : %s", u.Email)
	add("Location   : %s, %s", u.City, u.Country)
	last := "never"
	if u.LastLogin != 0 {
		last = u.LastLogin.In(loc).Format("2006-01-02 15:04")
	}
	add("Registered : %-22s Last login : %s", u.Created.In(loc).Format("2006-01-02"), last)
	fails, locked := s.srv.Wall.Failures(u.Name)
	state := "not locked"
	if locked {
		state = "LOCKED"
	}
	add("Login lock : %s, %d failed attempt(s)", state, fails)
	for _, st := range on {
		add("|WVIRTUAL SESSIONS")
		add("|TSlot Screen                Started         In session")
		for i, x := range st.Sessions() {
			if x == nil {
				continue
			}
			star := " "
			if i+1 == st.Active() {
				star = "*"
			}
			add("%d%s    %-20s %-15s %s", i+1, star, tn3270.Cut(screenName(x.At()), 20), when(x.started), ago(time.Since(x.started)))
		}
	}
	add("|WRESOURCES")
	add("Processor  : %.1f%%", s.srv.perf.read().users[u.Name].now)
	add("|WACTIVITY")
	topics, posts := s.srv.DB.UserCounts(u.ID)
	pr, _ := s.srv.DB.Prefs(u.ID)
	add("Topics     : %-22d Posts      : %d", topics, posts)
	add("Chat lines : %-22d Notes      : %d", s.srv.DB.CountOf("chat", u.ID), s.srv.DB.CountOf("notes", u.ID))
	add("Logons     : %d", pr.LoginCount)
	add("|WLOGON HISTORY")
	n := 0
	for _, e := range s.srv.logins.list() {
		if e.User == u.Name && n < 10 {
			n++
			add("%s  %-23s %-10s %s", when(e.In), e.IP, ago(e.length()), e.Model)
		}
	}
	role := ""
	if u.Admin.On() {
		role = " (admin)"
	} else if u.Mod.On() {
		role = " (moderator)"
	}
	s.scrollBox(base, 2, 7, 70, "USER "+strings.ToUpper(u.Name)+role+" "+points(u.Karma), l)
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func portList(l []int) string {
	var out []string
	for _, p := range l {
		out = append(out, strconv.Itoa(p))
	}
	return strings.Join(out, ",")
}

// parsePortList reads the port list of the PORT CHANGE window.
func parsePortList(v, name string, limit int) ([]int, error) {
	if strings.TrimSpace(v) == "" {
		return nil, fmt.Errorf("No port given")
	}
	var out []int
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		n, err := strconv.Atoi(f)
		switch {
		case f == "":
			return nil, fmt.Errorf("Empty entry between commas")
		case strings.Contains(f, "-"):
			return nil, fmt.Errorf("No ranges, list each: %s", f)
		case err != nil || n < 1 || n > 65535:
			return nil, fmt.Errorf("Not a port 1-65535: %s", f)
		case slices.Contains(out, n):
			return nil, fmt.Errorf("Port %d is listed twice", n)
		}
		out = append(out, n)
	}
	if len(out) > 1 && limit == 1 {
		return nil, fmt.Errorf("One port only for %s", name)
	}
	if len(out) > limit {
		return nil, fmt.Errorf("At most %d ports allowed", limit)
	}
	return out, nil
}

// free checks that no other service has or keeps a port.
func (s *Server) free(v *Service, ports []int) error {
	for _, port := range ports {
		if port >= ftpPassive && port < ftpPassive+ftpPassivePorts {
			return fmt.Errorf("Port %d is in the FTP passive range", port)
		}
		for _, o := range s.services {
			if o != v && slices.Contains(o.Ports, port) {
				if o.Running() {
					return fmt.Errorf("Port %d is in use by %s", port, o.Name)
				}
				return fmt.Errorf("Port %d is kept for %s (stopped)", port, o.Name)
			}
		}
	}
	return nil
}

func (s *Session) changePort(base *Panel, v *Service) string {
	limit := 1
	if strings.HasPrefix(v.Name, "TN3270") {
		limit = 8
	}
	web := v.Name == "HTTPD"
	_, certErr := s.srv.certificate()
	first, second, msg := portList(v.Ports), "", ""
	if web {
		first, second = strconv.Itoa(v.Ports[0]), strconv.Itoa(v.Ports[1])
	}
	for {
		p := base.Clone()
		p.Freeze()
		state := "STARTED"
		if !v.Running() {
			state = "STOPPED"
		}
		l := []string{"", "Status     : " + state, "Current    : " + portList(v.Ports), "", "", "", "", "", "|R" + msg, "", "|WEnter=Apply F3/F12=Cancel    Runtime only, not saved"}
		if !slices.Equal(v.Ports, v.Config) {
			l[3] = "Configured : " + portList(v.Config) + " (restart returns here)"
		}
		popup(p, 2, 8, 70, green, l...)
		p.Text(2, 10, white, " PORT CHANGE ─ "+v.Name+" "+v.Kind+" ")
		label, hint := "New port   :", "one port"
		if limit > 1 {
			label, hint = "New ports  :", "comma separated, at most 8, no ranges"
		}
		if web {
			label = "HTTP port  :"
		}
		p.Text(8, 10, green, label)
		input(p, "port", 8, 24, 48, first, red)
		if web && certErr == nil {
			p.Text(9, 10, green, "HTTPS port :")
			input(p, "tls", 9, 24, 6, second, red)
		} else {
			p.Text(9, 24, turquoise, hint)
		}
		p.CursorTo("port")
		r := s.Show(p)
		switch r.Key {
		case tn3270.F3, tn3270.F12, tn3270.PA1, tn3270.PA2, tn3270.KeyClear:
			return v.Name + " port change cancelled"
		case tn3270.KeyEnter:
		default:
			continue
		}
		if !s.User().Admin.On() {
			return "Admins only"
		}
		first = field(r, "port")
		ports, err := parsePortList(first, v.Name, limit)
		if err == nil && web {
			if certErr == nil {
				second = field(r, "tls")
			}
			var t []int
			if t, err = parsePortList(second, v.Name, 1); err != nil {
				err = fmt.Errorf("HTTPS %w", err)
			} else if ports = append(ports, t...); ports[0] == ports[1] {
				err = fmt.Errorf("Port %d is given twice", ports[0])
			}
		}
		if err == nil {
			err = s.srv.free(v, ports)
		}
		if err == nil && slices.Equal(ports, v.Ports) {
			return v.Name + " port unchanged"
		}
		old, running := portList(v.Ports), v.Running()
		if err == nil {
			err = v.Move(ports)
		}
		if err != nil {
			msg = err.Error()
			continue
		}
		log.Printf("SDSF: %s PORT %s -> %s BY %s", v.Name, old, portList(ports), s.User().Name)
		word := "port"
		if len(ports) > 1 {
			word = "ports"
		}
		if !running {
			return fmt.Sprintf("%s is stopped; %s %s at next start (runtime only)", v.Name, word, portList(ports))
		}
		return fmt.Sprintf("%s now on %s %s (runtime only)", v.Name, word, portList(ports))
	}
}

// loginHistory shows all logons since the start.
func (s *Session) loginHistory() {
	s.at("login_history")
	loc := s.User().Location()
	cols := []column[loginEntry]{
		{1, 13, func(a, b loginEntry) int { return byText(a.User, b.User) }},
		{13, 29, func(a, b loginEntry) int { return compareIP(a.IP, b.IP) }},
		{29, 34, func(a, b loginEntry) int { return cmp.Compare(a.Model, b.Model) }},
		{34, 48, func(a, b loginEntry) int { return a.In.Compare(b.In) }},
		{48, 62, func(a, b loginEntry) int { return a.Out.Compare(b.Out) }},
		{62, 80, func(a, b loginEntry) int { return cmp.Compare(a.length(), b.length()) }},
	}
	names := []string{"USERNAME", "SOURCE IP", "TERM", "LOGIN", "LOGOUT", "DURATION"}
	order, top, amount := sorting{col: 4, desc: true}, 0, "HALF"
	for {
		l := s.srv.logins.list()
		sortBy(order, cols, l)
		p := s.panel()
		size := p.Rows - 6
		top = min(max(top, 0), max(0, len(l)-size))
		last := min(len(l), top+size)
		p.Text(0, 1, green, "LOGIN HISTORY").Text(0, 16, white, plural(len(l), "login")).
			Text(0, 31, yellow, "SORT "+names[order.col-1]+" "+order.direction()).Text(0, 59, white, fmt.Sprintf("%d-%d of %d", min(top+1, last), last, len(l)))
		p.Text(1, 1, white, "SCROLL ===>")
		input(p, "scroll", 1, 14, 5, amount, red)
		p.Text(1, 26, blue, "F11=Sort on column at cursor")
		for i, c := range cols {
			p.Text(2, c.from, turquoise, names[i])
		}
		for i := top; i < last; i++ {
			e, row := l[i], 3+i-top
			p.Text(row, 1, red, e.User).Text(row, 13, white, tn3270.Cut(e.IP, 15)).Text(row, 29, turquoise, e.Model).
				Text(row, 34, blue, e.In.In(loc).Format("15:04 2Jan06"))
			if e.Out.IsZero() {
				p.Text(row, 48, green, "active")
			} else {
				p.Text(row, 48, white, e.Out.In(loc).Format("15:04 2Jan06"))
			}
			p.Text(row, 62, blue, ago(e.length()))
		}
		keys(p, blue, "F3=Return  F5=Refresh  F7=Up  F8=Down  F11=Sort")
		p.CursorTo("scroll")
		r := s.Show(p)
		amount = scrollMode(field(r, "scroll"))
		step := scrollBy(amount, size, r.Row-3)
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F7:
			top -= step
		case tn3270.F8:
			top += step
		case tn3270.F11:
			choose(&order, cols, r.Col)
		}
	}
}

// scrollMode completes the abbreviation typed in a scroll field.
func scrollMode(v string) string {
	v = strings.ToUpper(v)
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return strconv.Itoa(min(n, 9999))
	}
	for _, m := range []string{"HALF", "PAGE", "CSR", "MAX", "DATA"} {
		if v != "" && strings.HasPrefix(m, v) {
			return m
		}
	}
	return "HALF"
}

// scrollBy is the number of lines that a scroll amount stands for. at is the
// line of the cursor.
func scrollBy(mode string, size, at int) int {
	switch mode {
	case "HALF":
		return max(1, size/2)
	case "DATA":
		return max(1, size-1)
	case "CSR":
		if at > 0 && at < size {
			return at
		}
	case "MAX":
		return 1 << 20
	default:
		if n, err := strconv.Atoi(mode); err == nil {
			return n
		}
	}
	return size
}

func compareIP(a, b string) int {
	x, err1 := netip.ParseAddr(a)
	y, err2 := netip.ParseAddr(b)
	if err1 != nil || err2 != nil {
		return strings.Compare(a, b)
	}
	return x.Compare(y)
}

// onlineUsers shows who is connected and who was within the last day.
func (s *Session) onlineUsers() {
	s.at("online_users")
	auto := false
	for {
		p := s.panel()
		on, gone := s.srv.Online(), s.srv.left(24*time.Hour)
		p.Text(0, 1, white, "ONLINE USERS").Text(0, 16, green, fmt.Sprintf("CONNECTED: %d RECENT: %d TOTAL: %d", len(on), len(on)+len(gone), len(on)+len(gone))).
			Text(0, 64, blue, "TIME: "+s.now().Format("15:04:05"))
		p.Text(1, 1, white, "COMMAND INPUT ===>")
		p.Field("cmd", 1, 20, 20, "", red)
		p.Text(2, 1, turquoise, "USER     CONN-TIME   LAST-ACT    TLS  7D  1M  PST   CHT    IP-ADDRESS")
		row := 3
		week, month := store.Now()-7*86400, store.Now()-30*86400
		line := func(c Color, name, flag string, conn, last time.Duration, tls bool, ip string) {
			u, err := s.srv.DB.UserByName(name)
			if err != nil || row >= p.Rows-3 {
				return
			}
			_, posts := s.srv.DB.UserCounts(u.ID)
			p.Text(row, 1, c, fmt.Sprintf("%-8s %-11s %-11s %-3s %3d %3d %4d %5d    %s", name+flag, ago(conn), ago(last), yes(tls),
				s.srv.DB.LogonsSince(u.ID, week), s.srv.DB.LogonsSince(u.ID, month), posts, s.srv.DB.CountOf("chat", u.ID), ip))
			row++
		}
		for _, st := range on {
			flag := ""
			if st.Via == "TLS" {
				flag = "!"
			}
			line(white, st.User().Name, flag, time.Since(st.Started), st.lastAct(), st.Via == "TLS", st.IP)
		}
		for _, e := range gone {
			line(blue, e.User, "", time.Since(e.Out), time.Since(e.Out), e.Via == "TLS", e.IP)
		}
		keys(p, blue, "F3=Return    F6=Auto-Refresh")
		p.CursorTo("cmd")
		var every time.Duration
		if auto {
			every = s.refresh()
		}
		r, tick := s.ShowFor(p, every, nil)
		if tick {
			continue
		}
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F6:
			auto = !auto
		}
	}
}

// logScreen displays the messages of this run.
func (s *Session) logScreen() {
	if !s.User().Admin.On() {
		return
	}
	s.at("log")
	const kept = 1000
	bottom, auto, msg, term, match := -1, false, "", "", -1 // bottom is the entry below the last one shown
	for {
		l := s.srv.Log.Lines()
		if len(l) > kept {
			l = l[len(l)-kept:]
		}
		p := s.panel()
		size := map[int]int{24: 18, 32: 27, 43: 37}[p.Rows]
		if size == 0 {
			size = p.Rows - 6
		}
		if bottom < 0 || bottom > len(l) || auto {
			bottom = len(l)
		}
		bottom = min(max(bottom, size), len(l))
		first := max(0, bottom-size)
		p.Text(0, 1, white, "SYSTEM LOG DISPLAY").Text(0, 21, turquoise, s.now().Format("15:04:05")).
			Text(0, 36, turquoise, fmt.Sprintf("PAGE %d OF %d", (len(l)-bottom)/size+1, max(1, (len(l)+size-1)/size))).
			Text(0, 56, turquoise, fmt.Sprintf("ENTRIES %d-%d (%d)", first+1, bottom, len(l)))
		p.Text(1, 1, white, "COMMAND ===>")
		if match >= 0 {
			p.Text(1, 38, yellow, tn3270.Cut(fmt.Sprintf("SEARCHING: %s MATCH %d OF %d", term, len(l)-match, len(l)), 41))
		} else if msg != "" {
			p.Text(1, 38, red, tn3270.Cut(msg, 41))
		} else if auto {
			p.Text(1, 38, green, "AUTO-REFRESH ON")
		}
		p.Field("cmd", 1, 15, 20, "", red)
		scale := "----+----1----+----2----+----3----+----4----+----5----+----6----+----7----+"
		p.Text(2, 1, turquoise, scale)
		for i := first; i < bottom; i++ {
			c, hl := blue, tn3270.Highlight(0)
			if i == match {
				c, hl = yellow, reverse
			}
			p.Text(3+i-first, 1, c, tn3270.Cut(l[i], 78), hl)
		}
		if bottom == len(l) {
			scale = scale[:35] + "END OF LOG" + scale[45:]
		}
		p.Text(3+size, 1, turquoise, scale)
		p.Text(4+size, 1, turquoise, "F2=SEARCH  F3=RETURN  F5=REFRESH  F6=AUTO-REFRESH  F7=PREVIOUS  F8=NEXT")
		p.CursorTo("cmd")
		var every time.Duration
		if auto {
			every = 5 * time.Second
		}
		r, tick := s.ShowFor(p, every, nil)
		if tick {
			continue
		}
		if auto && r.Key == tn3270.F2 {
			continue
		}
		auto = auto && r.Key == tn3270.F5
		msg = ""
		old := match
		match = -1
		switch r.Key {
		case tn3270.F2:
			if v := field(r, "cmd"); v != "" {
				term, old = v, -1
			}
			if term == "" {
				msg = "Please enter a search term"
				break
			}
			if old < 0 {
				old = bottom
			}
			find := func(from int) int {
				for i := from; i >= 0; i-- {
					if strings.Contains(strings.ToLower(l[i]), strings.ToLower(term)) {
						return i
					}
				}
				return -1
			}
			if match = find(old - 1); match < 0 {
				if match = find(len(l) - 1); match >= 0 {
					msg = "Search wrapped to bottom"
				} else {
					msg = "No matches found for: " + term
				}
			}
			if match >= 0 && (match < first || match >= bottom) {
				bottom = min(len(l), match+size/2+1)
			}
		case tn3270.F3:
			return
		case tn3270.F5:
			bottom = -1
		case tn3270.F6:
			auto = true
		case tn3270.F7:
			bottom = max(size, bottom-size)
		case tn3270.F8:
			bottom += size
		case tn3270.KeyEnter:
			verb, arg, _ := strings.Cut(strings.ToUpper(field(r, "cmd")), " ")
			n, err := strconv.Atoi(strings.TrimSpace(arg))
			if err != nil || n < 1 {
				n = size / 2
			}
			switch verb {
			case "TOP":
				bottom = size
			case "BOTTOM":
				bottom = -1
			case "UP":
				bottom = max(size, bottom-n)
			case "DOWN":
				bottom += n
			case "RETURN", "EXIT", "DA":
				return
			}
		}
		if bottom > len(l) {
			bottom = len(l)
		}
	}
}

// firewallScreen shows failed and successful logons and bans addresses.
func (s *Session) firewallScreen() {
	if !s.User().Admin.On() {
		return
	}
	s.at("firewall")
	loc := s.User().Location()
	failed, msg, page := true, "", 0
	cols := []column[Attempt]{
		{6, 22, func(a, b Attempt) int { return compareIP(a.IP, b.IP) }},
		{22, 31, func(a, b Attempt) int { return a.Time.Compare(b.Time) }},
		{31, 57, func(a, b Attempt) int { return byText(a.Text, b.Text) }},
		{57, 62, func(a, b Attempt) int { return cmp.Compare(a.Count, b.Count) }},
		{62, 71, func(a, b Attempt) int { return byText(a.Service, b.Service) }},
		{71, 80, func(a, b Attempt) int {
			switch {
			case a.Dropped == b.Dropped:
				return 0
			case a.Dropped:
				return 1
			}
			return -1
		}},
	}
	order := sorting{col: 2, desc: true}
	for {
		l := s.srv.Wall.Attempts(failed)
		sortBy(order, cols, l)
		n := func(name ...string) int {
			var k int64
			for _, x := range name {
				k += s.srv.Service(x).Conns.Load()
			}
			return int(k)
		}
		t := &table{n: len(l), first: 4, keep: 3, page: page, every: 3 * time.Minute}
		t.draw = func(p *Panel, at, count int) {
			p.Text(0, 29, red, "Firewall Administration", reverse).Text(0, 66, turquoise, "Update: 3 min")
			for _, c := range []struct {
				col  int
				name string
				n    int
			}{{2, "SMTP", n("SMTPD")}, {11, "TN3270", n("TN3270D")}, {23, "TLS3270", n("TN3270TS")}, {36, "SSH", n("SSHD")}, {44, "FTP", n("FTPD")}, {52, "HTTP", n("HTTPD", "WEB3270")}} {
				p.Text(1, c.col, yellow, fmt.Sprintf("%s:%d", c.name, c.n))
			}
			p.Text(2, cols[order.col-1].from, green, order.direction())
			p.Text(3, 1, green, "AI   IP Address").Text(3, 22, green, "Time").Text(3, 57, green, "Cnt").Text(3, 62, green, "Type")
			view := "SUCCESSFUL"
			if failed {
				p.Text(3, 31, green, "Reason").Text(3, 71, green, "Drop")
				view = "FAILED"
			} else {
				p.Text(3, 31, green, "Username")
			}
			p.Text(-3, 1, turquoise, fmt.Sprintf("  Failed: %-5d Successful: %-5d Banned: %-5d     Page %d of %d   %s", len(s.srv.Wall.Attempts(true)),
				len(s.srv.Wall.Attempts(false)), len(s.srv.Wall.Bans()), at, count, view))
			p.Text(-2, 1, red, tn3270.Cut(msg, 78))
			keys(p, blue, "F1=Help F3=Return F4=Sort F7=Prev F8=Next F9=Banned F10=Failed F11=Success")
		}
		type entry struct {
			name string
			i    int
		}
		var shown []entry
		t.row = func(p *Panel, row, i int) {
			a := l[i]
			name := "a" + strconv.Itoa(i)
			input(p, name, row, 1, 2, "", red)
			shown = append(shown, entry{name, i})
			p.Text(row, 6, turquoise, tn3270.Cut(a.IP, 15)).Text(row, 22, white, a.Time.In(loc).Format("15:04:05")).Text(row, 31, red, tn3270.Cut(a.Text, 25)).
				Text(row, 57, pink, fmt.Sprintf("%3d", a.Count)).Text(row, 62, white, a.Service)
			if failed {
				p.Text(row, 71, yellow, yes(a.Dropped))
			}
		}
		if len(l) > 0 {
			t.cursor = "a0"
		}
		r, _, _ := s.table(t)
		page = t.page
		if r.Key == tn3270.KeyNone {
			continue
		}
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 70, green, "|WFIREWALL HELP", "", "BA, BP  Ban the address permanently", "BT      Ban the address until 3270BBS is restarted", "",
				"F4   Sort by the column under the cursor", "F9   Banned addresses; type UB to remove a ban", "F10  Failed logons and dropped connections", "F11  Successful logons")
		case tn3270.F3:
			return
		case tn3270.F4:
			choose(&order, cols, r.Col)
		case tn3270.F9:
			s.bannedWindow(s.frozen(t))
		case tn3270.F10:
			failed, page = true, 0
		case tn3270.F11:
			failed, page = false, 0
		case tn3270.KeyEnter:
			for _, kind := range []bool{true, false} {
				k := 0
				for _, e := range shown {
					c := strings.ToUpper(field(r, e.name))
					if kind && c != "BA" && c != "BP" || !kind && c != "BT" {
						continue
					}
					if m := s.srv.Wall.Ban(l[e.i].IP, s.IP, kind); m != "" {
						msg = m
						continue
					}
					k++
					log.Printf("FIREWALL: %s BANNED BY %s", l[e.i].IP, s.User().Name)
				}
				if k > 0 {
					msg = fmt.Sprintf("%s banned %d IP(s)", map[bool]string{true: "Permanently", false: "Temporarily"}[kind], k)
				}
			}
		}
	}
}

func (s *Session) bannedWindow(base *Panel) {
	page, msg := 0, ""
	for {
		p := base.Clone()
		p.Freeze()
		l := s.srv.Wall.Bans()
		size := p.Rows - 12
		first, last, count := pages(len(l), size, &page)
		lines := make([]string, size+3)
		lines[0] = fmt.Sprintf("|WBanned IP Addresses                       Page %d of %d", page+1, count)
		lines[1] = "|T   IP Address                               Type       Banned at"
		lines[size+2] = "|WUB=Unban + Enter   F7/F8=Page   Other keys=Close"
		if msg != "" {
			lines[size+2] = "|R" + msg
		}
		popup(p, 3, 3, 74, green, lines...)
		for i := first; i < last; i++ {
			row, b := 6+i-first, l[i]
			kind := "Temporary"
			if b.Permanent {
				kind = "Permanent"
			}
			input(p, "b"+strconv.Itoa(i), row, 6, 2, "", red)
			p.Text(row, 9, turquoise, b.IP).Text(row, 50, white, kind).Text(row, 61, white, b.Since.In(s.User().Location()).Format("2Jan06 15:04"))
		}
		if len(p.Inputs) > 0 {
			p.CursorTo(p.Inputs[0].Name)
		}
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F7:
			page--
		case tn3270.F8:
			page++
		case tn3270.KeyEnter:
			n := 0
			for i := first; i < last; i++ {
				if strings.EqualFold(field(r, "b"+strconv.Itoa(i)), "UB") {
					s.srv.Wall.Unban(l[i].IP)
					log.Printf("FIREWALL: %s UNBANNED BY %s", l[i].IP, s.User().Name)
					n++
				}
			}
			if n == 0 {
				return
			}
			msg = fmt.Sprintf("Unbanned %d IP(s)", n)
		default:
			return
		}
	}
}
