package bbs

import (
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/nje"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	useDefine  = "Use: DEFINE line node [addr|- [port [keepalive [bufsize [password]]]]] [SAVE]"
	useChange  = "Use: CHANGE node [ADDR a|-] [PORT p] [KEEPALIVE k] [BUFSIZE b] [PASSWORD p|-] [LINE n] [NATOUT ip|-] [NATIN ip|-] [SAVE]"
	useRoute   = "Use: ROUTE dest TO via [ALT alt] | ROUTE DELETE dest | ROUTE DEFAULT node|DELETE [SAVE]"
	useSpool   = "Use: SPOOL | SPOOL id | SPOOL DELETE id | SPOOL RELEASE id"
	njeStopped = "NJE is not running (S NJE on SDSF first)"
	notSaved   = " (until restart; add SAVE to keep it)"
)

// njeText is a list that a command shows in place of the lines.
type njeText struct {
	head string
	rows []string
	make func() []string // reads it again at each refresh
}

// njeAdmin is the Manage NJE Lines screen.
func (s *Session) njeAdmin() {
	msg, good, page, cmd := "", false, 0, ""
	var view *njeText
	if t := s.njeLoadNew(); t != "" {
		msg, good = t, true
	}
	for s.allowed(true) {
		s.at("nje_admin")
		p := s.panel()
		n := s.njeHead(p, 1, 15, "Node ")
		p.Text(0, 32, white, "Manage NJE Lines").Text(0, 71, turquoise, s.now().Format("15:04:05"))
		size := (p.Rows - 6) / 2
		var lines []nje.Status
		first, last, count := 0, 0, 1
		if n != nil {
			lines = n.Lines()
		}
		switch {
		case view != nil:
			rows := view.rows
			if view.make != nil {
				rows = view.make()
			}
			size = p.Rows - 6
			first, last, count = pages(len(rows), size, &page)
			p.Text(1, 1, blue, view.head)
			for i, l := range rows[first:last] {
				p.Text(2+i, 1, white, tn3270.Cut(l, 78))
			}
			p.Text(-4, 1, blue, fmt.Sprintf("Rows %d-%d of %d  (F3=back to the lines)", min(first+1, last), last, len(rows)))
		case n == nil:
			p.Text(1, 1, blue, "S Line Node    State      Since Last KA  Msgs i/o  Cmd i/o Fil i/o Q")
			t := njeStopped
			if d := s.srv.nje; d.why() != "" {
				t = "NJE could not be started: " + d.why()
			}
			p.Text(2, 1, yellow, tn3270.Cut(t, 78))
		default:
			p.Text(1, 1, blue, "S Line Node    State      Since Last KA  Msgs i/o  Cmd i/o Fil i/o Q")
			first, last, count = pages(len(lines), size, &page)
			if len(lines) == 0 {
				p.Text(2, 1, yellow, "No NJE Lines have been defined. DEFINE line node [addr] adds one.")
			}
			for i, l := range lines[first:last] {
				s.njeLineRows(p, 2+2*i, i, l)
			}
			p.Text(-4, 1, blue, s.srv.njeUsage())
			if count > 1 {
				p.Text(-4, 66, blue, fmt.Sprintf("Page %d of %d", page+1, count))
			}
		}
		p.Text(-3, 1, white, "Command ===>")
		input(p, "cmd", p.Rows-3, 14, 65, cmd, turquoise)
		c := red
		if good {
			c = green
		}
		p.Text(-2, 1, c, tn3270.Cut(msg, 78))
		p.Text(-1, 1, blue, "F1=Help F3=Back F7/F8=Page F10=Spool  S=start P=stop D=drain K=kill I=info")
		r, tick := s.ShowFor(p.CursorTo("cmd"), 2*time.Second, nil)
		if tick {
			continue
		}
		msg, good, cmd = "", false, ""
		switch r.Key {
		case tn3270.F1:
			q := p.Clone().Freeze()
			popup(q, 1, 3, 74, green, njeAdminHelp...)
			s.Show(q)
		case tn3270.F3:
			if view == nil {
				return
			}
			view, page = nil, 0
		case tn3270.F7:
			page--
		case tn3270.F8:
			page++
		case tn3270.F10:
			s.njeSpool()
		case tn3270.KeyEnter:
			var out []string
			var show *njeText
			for i, l := range lines[min(first, len(lines)):min(last, len(lines))] {
				v := strings.ToUpper(field(r, "s"+strconv.Itoa(i)))
				if v == "" || view != nil {
					continue
				}
				if v == "I" {
					show = s.njeDetails(l.Node)
					continue
				}
				t, ok := s.njeSelect(n, v, l)
				out = append(out, t)
				good = ok
			}
			if v := field(r, "cmd"); v != "" {
				t, sh, err := s.njeAdminCommand(v)
				if err != nil {
					out, good, cmd = append(out, err.Error()), false, v
				} else {
					good = true
					if t != "" {
						out = append(out, t)
					}
				}
				if sh != nil {
					show = sh
				}
			}
			if msg = strings.Join(out, "; "); show != nil {
				view, page = show, 0
			}
		}
		if s.leave {
			return
		}
	}
}

func (d *njeDesk) why() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failed
}

var njeAdminHelp = []string{"|TManage NJE Lines - Help",
	"|WSelectors: S start (connect)  P stop (drop, no reconnect)  I counters",
	"|W           D drain (sign off after transfers)  K kill (reconnects)",
	"|WDEFINE line node [addr|- [port [keepalive [bufsize [password]]]]]",
	"|WCHANGE node [ADDR a|-] [PORT p] [KEEPALIVE k] [BUFSIZE b]",
	"|W       [PASSWORD p|-] [LINE n] [NATOUT ip|-] [NATIN ip|-]",
	"|WDELETE node",
	"|WROUTE dest TO via [ALT alt]   ROUTE DELETE dest   ROUTES",
	"|WROUTE DEFAULT node|DELETE     SPOOL [id | DELETE id | RELEASE id]",
	"|WRESET FRAMING node            forget the learned DLE STX framing",
	"|WChanges apply at once and last until a restart. End DEFINE, CHANGE,",
	"|WDELETE or ROUTE with SAVE to write them to the configuration file.",
	"|WA line used by a route cannot be deleted: change the route first.",
	"|WEntering this screen adds new lines of the config file, stopped.",
	"|WF10 Spool: received and outbound files, D=delete R=release",
	"|WF7/F8 page, F3 leaves a view (ROUTES, SPOOL, I), then the screen.",
	"", "|YPress any key to close"}

func inOut(a, b int64) string { return short(float64(a)) + "/" + short(float64(b)) }

func njeAddr(l nje.Line) string {
	if l.Addr == "" {
		return "(accept only)"
	}
	return net.JoinHostPort(l.Addr, strconv.Itoa(l.Port))
}

func (s *Session) njeLineRows(p *Panel, row, i int, l nje.Status) {
	input(p, "s"+strconv.Itoa(i), row, 1, 1, "", turquoise)
	loc := s.User().Location()
	keep := "-"
	if !l.Total.LastKeep.IsZero() {
		keep = l.Total.LastKeep.In(loc).Format("15:04:05")
	}
	t := &l.Total
	p.Text(row, 3, white, fmt.Sprintf("%3d %-8s", l.Number, l.Node)).Text(row, 16, njeStateColor(l), l.State.String())
	p.Text(row, 27, white, fmt.Sprintf("%-5s %-8s %-9s %-7s %-7s %d", l.Since.In(loc).Format("15:04"), keep, inOut(t.MsgsIn, t.MsgsOut),
		inOut(t.CmdsIn+t.AnswersIn, t.CmdsOut+t.AnswersOut), inOut(t.FilesIn, t.FilesOut), l.Queued))
	below := njeAddr(l.Line)
	if l.Held > 0 {
		below += fmt.Sprintf("  %d held", l.Held)
	}
	if l.Stopped {
		below += "  stopped"
	}
	if l.LastErr != "" {
		below += "  last error: " + l.LastErr + " " + l.ErrAt.In(loc).Format("15:04")
	}
	p.Text(row+1, 7, blue, tn3270.Cut(below, 72))
}

// njeSelect runs the letter in front of a line.
func (s *Session) njeSelect(n *nje.Node, v string, l nje.Status) (string, bool) {
	var t string
	var err error
	switch v {
	case "S":
		if t, err = n.Connect(l.Node); err == nil {
			t = ": " + t
		}
	case "P":
		t, err = " stopped: no reconnect, its calls refused; S starts it", n.StopLine(l.Node)
	case "D":
		t, err = ": draining, signs off after the transfers", n.Drain(l.Node)
	case "K":
		t, err = " killed (reconnects as usual)", n.Kill(l.Node)
	default:
		return "Selectors: S=start P=stop D=drain K=kill I=details", false
	}
	if err != nil {
		return fmt.Sprintf("Line %d: %v", l.Number, err), false
	}
	log.Printf("NJE ADMIN %s: %s line %d %s", s.User().Name, map[string]string{"S": "START", "P": "STOP", "D": "DRAIN", "K": "KILL"}[v], l.Number, l.Node)
	return fmt.Sprintf("Line %d %s%s", l.Number, l.Node, t), true
}

// njeDetails are the counters of a line.
func (s *Session) njeDetails(node string) *njeText {
	v := &njeText{}
	v.make = func() []string {
		n := s.srv.nje.Node()
		if n == nil {
			return []string{njeStopped}
		}
		all := n.Lines()
		i := slices.IndexFunc(all, func(l nje.Status) bool { return l.Node == node })
		if i < 0 {
			return []string{node + " is gone"}
		}
		l := all[i]
		loc := s.User().Location()
		v.head = fmt.Sprintf("Line %d  node %s  %s", l.Number, l.Node, l.State)
		at := func(t time.Time) string {
			if t.IsZero() {
				return "-"
			}
			return t.In(loc).Format("2006-01-02 15:04:05")
		}
		var out []string
		add := func(name, f string, a ...any) { out = append(out, fmt.Sprintf("%-22s %s", name, fmt.Sprintf(f, a...))) }
		t := &l.Total
		stopped := yn(l.Stopped)
		if l.Stopped {
			stopped += " (calls refused while true)"
		}
		role := map[string]string{"primary": "primary (we called)", "secondary": "secondary (they called us)"}[l.Role]
		if role == "" {
			role = "-"
		}
		agreed := "-"
		if l.Agreed > 0 {
			agreed = strconv.Itoa(l.Agreed)
		}
		add("Address", "%s", njeAddr(l.Line))
		add("Session since", "%s", at(l.Up))
		add("Role", "%s", role)
		add("Framing", "%s", l.Framing)
		add("Agreed buffer size", "%s", agreed)
		add("Our buffer size", "%d", l.BufSize)
		add("Connects / failures", "%d / %d", l.Connects, l.Failures)
		add("Connected time", "%s", hms(l.Online))
		add("Last keepalive in", "%s", at(t.LastKeep))
		add("Last block in", "%s", at(t.LastBlock))
		add("Keepalives in / out", "%d / %d", t.KeepIn, t.KeepOut)
		add("Blocks in / out", "%d / %d", t.BlocksIn, t.BlocksOut)
		add("Bytes in / out", "%d / %d", t.BytesIn, t.BytesOut)
		add("Messages in / out", "%d / %d", t.MsgsIn, t.MsgsOut)
		add("Commands in / out", "%d / %d", t.CmdsIn, t.CmdsOut)
		add("Responses in / out", "%d / %d", t.AnswersIn, t.AnswersOut)
		add("Files in / out", "%d / %d", t.FilesIn, t.FilesOut)
		add("File bytes in / out", "%d / %d", t.FileBytesIn, t.FileBytesOut)
		add("Records in / out", "%d / %d", t.RecordsIn, t.RecordsOut)
		add("Files rejected", "%d", t.Rejected)
		add("Transfers active", "%d", l.Active)
		add("Queued to send", "%d", l.Queued)
		add("BCB errors / NAKs in", "%d / %d", t.BCBErrors, t.NAKs)
		add("Held", "%d", l.Held)
		add("Stopped by admin", "%s", stopped)
		add("Last error at", "%s", at(l.ErrAt))
		add("Last error", "%s", l.LastErr)
		return out
	}
	v.make()
	return v
}

func yn(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// njeLoadNew adds the lines that the configuration file has gained since the
// start. They stay stopped until an administrator starts them.
func (s *Session) njeLoadNew() string {
	n := s.srv.nje.Node()
	if n == nil {
		return ""
	}
	c, err := config.Load(s.srv.Cfg().Path)
	if err != nil {
		return ""
	}
	have := n.Lines()
	added := 0
	var skipped []string
	for _, l := range c.NJE.Lines {
		if slices.ContainsFunc(have, func(o nje.Status) bool { return o.Node == l.Node }) {
			continue
		}
		err := n.Define(l, true)
		if err != nil {
			skipped = append(skipped, err.Error())
			continue
		}
		added++
	}
	if added+len(skipped) == 0 {
		return ""
	}
	s.srv.njeFirstLine(n)
	t := fmt.Sprintf("%d line(s) loaded from %s (stopped)", added, c.Path)
	if len(skipped) > 0 {
		t += fmt.Sprintf(", %d skipped: %s", len(skipped), skipped[0])
	}
	log.Printf("NJE ADMIN %s: %s", s.User().Name, t)
	return t
}

// njeFirstLine makes the first line the default route while none is set.
func (s *Server) njeFirstLine(n *nje.Node) {
	if !s.nje.automatic() {
		if _, def := n.Routes(); def != "" {
			return
		}
		s.nje.setAutomatic(true)
	}
	first := ""
	if l := n.Lines(); len(l) > 0 {
		first = l[0].Node
	}
	n.SetDefault(first)
}

// number reads one of the numbers of a command.
func njeNumber(what, v string, to *int) error {
	i, err := strconv.Atoi(v)
	if err != nil {
		return fmt.Errorf("%s %q is not a number", what, v)
	}
	*to = i
	return nil
}

func noDash(v string) string {
	if v == "-" {
		return ""
	}
	return v
}

// njeAdminCommand runs a line of the Manage NJE Lines screen.
func (s *Session) njeAdminCommand(line string) (msg string, view *njeText, err error) {
	n := s.srv.nje.Node()
	if n == nil {
		return "", nil, errors.New(njeStopped)
	}
	f := strings.Fields(line)
	verb := strings.ToUpper(f[0])
	save := false
	if len(f) > 1 && strings.EqualFold(f[len(f)-1], "SAVE") {
		save, f = true, f[:len(f)-1]
	}
	arg := f[1:]
	up := func(i int) string {
		if i < len(arg) {
			return strings.ToUpper(arg[i])
		}
		return ""
	}
	path := s.srv.Cfg().Path
	var file func() error // writes the change to the configuration file
	switch verb {
	case "DEFINE":
		if len(arg) < 2 || len(arg) > 7 {
			return "", nil, errors.New(useDefine)
		}
		l := nje.Line{Node: up(1)}
		if err := njeNumber("line", arg[0], &l.Number); err != nil {
			return "", nil, err
		}
		if len(arg) > 2 {
			l.Addr = noDash(arg[2])
		}
		for i, x := range []struct {
			what string
			to   *int
		}{{"port", &l.Port}, {"keepalive", &l.Keepalive}, {"buffersize", &l.BufSize}} {
			if len(arg) > 3+i && arg[3+i] != "-" {
				if err := njeNumber(x.what, arg[3+i], x.to); err != nil {
					return "", nil, err
				}
			}
		}
		if len(arg) > 6 {
			l.Password = noDash(arg[6])
		}
		if err := l.Check(n.Local()); err != nil {
			return "", nil, err
		}
		if err := n.Define(l, false); err != nil {
			return "", nil, err
		}
		s.srv.njeFirstLine(n)
		msg = fmt.Sprintf("Line %d %s defined", l.Number, l.Node)
		file = func() error { return config.SaveNJELine(path, l) }
	case "CHANGE":
		if len(arg) < 3 || len(arg)%2 == 0 {
			return "", nil, errors.New(useChange)
		}
		all := n.Lines()
		i := slices.IndexFunc(all, func(l nje.Status) bool { return l.Node == up(0) })
		if i < 0 {
			return "", nil, fmt.Errorf("no such line: %s", up(0))
		}
		l := all[i].Line
		for i := 1; i < len(arg); i += 2 {
			v := arg[i+1]
			var err error
			switch up(i) {
			case "ADDR":
				l.Addr = noDash(v)
			case "PORT":
				err = njeNumber("port", v, &l.Port)
			case "KEEPALIVE":
				err = njeNumber("keepalive", v, &l.Keepalive)
			case "BUFSIZE":
				err = njeNumber("buffersize", v, &l.BufSize)
			case "PASSWORD":
				l.Password = noDash(v)
			case "LINE":
				err = njeNumber("line", v, &l.Number)
			case "NATOUT":
				l.NatOut = noDash(v)
			case "NATIN":
				l.NatIn = noDash(v)
			default:
				err = errors.New(useChange)
			}
			if err != nil {
				return "", nil, err
			}
		}
		if err := n.Change(l); err != nil {
			return "", nil, err
		}
		if s.srv.nje.automatic() {
			s.srv.njeFirstLine(n)
		}
		msg = fmt.Sprintf("Line %s changed (used from its next connect)", l.Node)
		file = func() error { return config.SaveNJELine(path, l) }
	case "DELETE":
		if len(arg) != 1 {
			return "", nil, errors.New("Use: DELETE node [SAVE]")
		}
		node := up(0)
		if !slices.ContainsFunc(n.Lines(), func(l nje.Status) bool { return l.Node == node }) {
			c, err := config.Load(path)
			if err != nil {
				return "", nil, err
			}
			i := slices.IndexFunc(c.NJE.Lines, func(l nje.Line) bool { return l.Node == node })
			if i < 0 || !save {
				return "", nil, fmt.Errorf("no such line: %s", node)
			}
			if err := config.DeleteNJELine(path, node); err != nil {
				return "", nil, err
			}
			return fmt.Sprintf("Line %d %s (not live) removed from %s", c.NJE.Lines[i].Number, node, path), nil, nil
		}
		if _, def := n.Routes(); s.srv.nje.automatic() && def == node {
			other := ""
			for _, l := range n.Lines() {
				if l.Node != node {
					other = l.Node
					break
				}
			}
			n.SetDefault(other)
		}
		l, lost, err := n.Remove(node)
		if err != nil {
			if s.srv.nje.automatic() {
				s.srv.njeFirstLine(n)
			}
			return "", nil, err
		}
		if msg = fmt.Sprintf("Line %d %s deleted", l.Number, l.Node); lost > 0 {
			msg += fmt.Sprintf(", %d queued file(s) discarded", lost)
		}
		file = func() error { return config.DeleteNJELine(path, node) }
	case "ROUTE":
		switch {
		case len(arg) == 2 && up(0) == "DELETE":
			dest := up(1)
			if err := n.DeleteRoute(dest); err != nil {
				return "", nil, err
			}
			msg = "Route to " + dest + " deleted"
			file = func() error { return config.SaveNJERoute(path, nje.Route{Dest: dest}) }
		case len(arg) == 2 && up(0) == "DEFAULT" && up(1) == "DELETE":
			s.srv.nje.setAutomatic(true)
			s.srv.njeFirstLine(n)
			msg = "Default route is the first line again"
			file = func() error { return config.SaveNJEDefault(path, "") }
		case len(arg) == 2 && up(0) == "DEFAULT":
			via := up(1)
			if err := n.SetDefault(via); err != nil {
				return "", nil, err
			}
			s.srv.nje.setAutomatic(false)
			msg = "Default route via " + via
			file = func() error { return config.SaveNJEDefault(path, via) }
		case (len(arg) == 3 || len(arg) == 5 && up(3) == "ALT") && up(1) == "TO":
			r := nje.Route{Dest: up(0), Via: up(2), Alt: up(4)}
			if err := n.SetRoute(r); err != nil {
				return "", nil, err
			}
			if msg = "Route to " + r.Dest + " via " + r.Via; r.Alt != "" {
				msg += " (alt " + r.Alt + ")"
			}
			file = func() error { return config.SaveNJERoute(path, r) }
		default:
			return "", nil, errors.New(useRoute)
		}
	case "ROUTES":
		if save {
			return "", nil, errors.New("SAVE goes after a DEFINE, CHANGE, DELETE or ROUTE command")
		}
		v := &njeText{head: fmt.Sprintf("%-8s %-8s %-8s %s", "DEST", "VIA", "ALT", "USING")}
		v.make = func() []string {
			n := s.srv.nje.Node()
			if n == nil {
				return []string{njeStopped}
			}
			var out []string
			for _, r := range s.srv.njeRoutes(n) {
				use := r.using
				if use == "" {
					use = "(no link up)"
				}
				dest := r.Dest
				if r.fallback {
					use += "  * default"
					if r.automatic {
						use += ", the first line"
					}
				}
				out = append(out, fmt.Sprintf("%-8s %-8s %-8s %s", dest, r.Via, r.Alt, use))
			}
			if len(out) == 0 {
				out = []string{"No routes: only directly linked nodes can be reached"}
			}
			return out
		}
		return "", v, nil
	case "RESET":
		switch {
		case len(arg) != 2 || up(0) != "FRAMING":
			return "", nil, errors.New("Use: RESET FRAMING node")
		case save:
			return "", nil, errors.New("SAVE does not apply to RESET FRAMING")
		}
		if err := n.ResetFraming(up(1)); err != nil {
			return "", nil, err
		}
		log.Printf("NJE ADMIN %s: %s", s.User().Name, strings.ToUpper(line))
		return "Framing of " + up(1) + " forgotten: learned again on the next signon", nil, nil
	case "SPOOL":
		if save {
			return "", nil, errors.New("SAVE does not apply to SPOOL")
		}
		return s.njeSpoolCommand(n, arg)
	case "SAVE":
		return "", nil, errors.New("SAVE goes after a DEFINE, CHANGE, DELETE or ROUTE command")
	default:
		return "", nil, errors.New("Unknown command (F1=Help): DEFINE CHANGE DELETE ROUTE ROUTES SPOOL RESET")
	}
	log.Printf("NJE ADMIN %s: %s", s.User().Name, msg)
	if !save {
		return msg + notSaved, nil, nil
	}
	if err := file(); err != nil {
		log.Printf("NJE ADMIN: %s not saved: %v", path, err)
		return "", nil, fmt.Errorf("%s: live, but not saved: %w", msg, err)
	}
	return msg + ", saved", nil, nil
}
