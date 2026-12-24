package bbs

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/nje"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

var njeHelp = []string{"|TNJE - Help", "",
	"|WM node user text   sends a MESSAGE to a person: a user logged on at that",
	"|W                   node sees it (a TSO or VM user, a 3270BBS user's log)",
	"|W                   e.g.  M HOUCICS HERC01 hello",
	"|WC node command     sends an operator COMMAND, in upper case, to the remote",
	"|W                   SYSTEM itself (JES2, NJE38, RSCS, VM). It runs it if it",
	"|W                   accepts commands from this node; the output comes back",
	"|W                   to you as messages. e.g. C HOUCICS D T   C HOUCICS $D A",
	"|WF2 Known Nodes: the NJE lines and their state; F5 there shows the routes.",
	"|WYour log: sent green, replies and output white, messages from users red.",
	"|WF4 NJE LOG: node traffic and the status of your NOTEs, in a window.",
	"|WF7/F8 scroll the log; it refreshes itself (F5 now). F12 puts your last",
	"|Wcommand lines back, newest first (up to 7).",
	"|WNJE is asynchronous: replies come later, maybe much later, maybe never;",
	"|Wthere is no delivery guarantee and no error when nobody answers.",
	"|WPress any key to close"}

type logRow struct {
	color Color
	text  string
}

// logRows folds the entries of a log to a width.
func logRows(l []njeEntry, loc *time.Location, width int) []logRow {
	var out []logRow
	for _, e := range l {
		head := e.at.In(loc).Format("15:04 ")
		for i, t := range pieces(e.text, width-6) {
			if i > 0 {
				head = "      "
			}
			out = append(out, logRow{e.color, head + t})
		}
	}
	return out
}

func njeStateColor(st nje.Status) Color {
	switch {
	case st.State == nje.Up:
		return green
	case st.State == nje.Down:
		return red
	case st.State == nje.Draining:
		return yellow
	}
	return turquoise
}

// njeHead writes the name of the node and whether it runs.
func (s *Session) njeHead(p *Panel, nameCol, stateCol int, name string) *nje.Node {
	n := s.srv.nje.Node()
	node, state, c := "none", "STOPPED", red
	if v := s.srv.nje.settings().Local; v != "" {
		node = v
	}
	if n != nil {
		node, state, c = n.Local(), "STARTED", turquoise
	}
	p.Text(0, nameCol, turquoise, name+node).Text(0, stateCol, c, state)
	return n
}

// njeScreen is the NJE Network screen of the main menu.
func (s *Session) njeScreen() {
	line, msg, good, up, last := "", "", false, 0, 0
	d := s.srv.nje
	for !s.leave {
		s.at("nje")
		u := s.User()
		p := s.panel()
		p.Text(0, 1, white, "NJE Network")
		n := s.njeHead(p, 13, 46, "Node ")
		nodes, routes := 0, 0
		if n != nil {
			nodes = len(n.Lines())
			r, _ := n.Routes()
			routes = len(r)
		}
		p.Text(0, 55, green, fmt.Sprintf("Nodes: %d", nodes)).Text(0, 66, white, fmt.Sprintf("Routes: %d", routes))
		rows := logRows(d.entries(u.ID, false), u.Location(), p.Cols-2)
		size := p.Rows - 5
		if len(rows) > last && up > 0 {
			up += len(rows) - last // stay where the user reads
		}
		last = len(rows)
		up = min(max(up, 0), max(0, len(rows)-size))
		end := len(rows) - up
		first := max(0, end-size)
		if len(rows) == 0 {
			p.Text(0, 27, blue, "Log empty")
		} else {
			p.Text(0, 27, blue, fmt.Sprintf("Log %d-%d of %d", first+1, end, len(rows)))
		}
		for i, r := range rows[first:end] {
			p.Text(1+i, 1, r.color, r.text)
		}
		p.Text(-4, 1, white, "===>")
		input(p, "cmd", p.Rows-4, 6, 72, line, turquoise)
		if msg != "" {
			c := red
			if good {
				c = green
			}
			p.Text(-2, 1, c, tn3270.Cut(msg, 78))
		}
		p.Text(-1, 1, blue, "F1=Help").Text(-1, 9, turquoise, "F2=Known Nodes").Text(-1, 24, blue, "F3=Exit F4=NJELOG F5=Refresh F7/F8=Log F12=Redo")
		r, tick := s.ShowFor(p.CursorTo("cmd"), 2*time.Second, nil)
		if tick {
			continue
		}
		line = strings.TrimSpace(r.Values["cmd"])
		msg, good = "", false
		switch r.Key {
		case tn3270.F1:
			q := p.Clone().Freeze()
			popup(q, 1, 1, 78, green, njeHelp...)
			s.Show(q)
		case tn3270.F2:
			s.njeNodes(p)
		case tn3270.F3:
			return
		case tn3270.F4:
			s.njeLogWindow(p)
		case tn3270.F7:
			up += size
		case tn3270.F8:
			up -= size
		case tn3270.F12:
			if len(s.njeRedo) == 0 {
				msg = "No commands to redo"
				break
			}
			line = s.njeRedo[s.njeAt%len(s.njeRedo)]
			s.njeAt++
		case tn3270.KeyEnter:
			if line == "" {
				break
			}
			var err error
			if msg, err = s.njeLine(line); err != nil {
				msg = err.Error()
				break
			}
			s.remember(line)
			line, good, up = "", true, 0
		}
	}
}

// remember keeps the last command lines for F12.
func (s *Session) remember(line string) {
	l := []string{line}
	for _, x := range s.njeRedo {
		if x != line && len(l) < 7 {
			l = append(l, x)
		}
	}
	s.njeRedo, s.njeAt = l, 0
}

var njeLineRE = regexp.MustCompile(`^(\S+)(?:\s+(\S+))?(?:\s+(.*))?$`)

// njeLine runs a line of the NJE screen.
func (s *Session) njeLine(line string) (string, error) {
	f := njeLineRE.FindStringSubmatch(line)
	node, _ := nje.NodeName(f[2])
	if node == "" {
		node = strings.ToUpper(f[2])
	}
	switch strings.ToUpper(f[1]) {
	case "M", "MSG", "MESSAGE":
		user, text, _ := strings.Cut(f[3], " ")
		if text = strings.TrimSpace(text); text == "" {
			return "", fmt.Errorf("Use: M node user text")
		}
		user = strings.ToUpper(user)
		return fmt.Sprintf("Message sent to %s/%s", node, user), s.srv.njeSend(s.User(), node, user, text)
	case "C", "CMD", "COMMAND":
		if f[3] == "" {
			return "", fmt.Errorf("Use: C node command")
		}
		if s.srv.nje.settings().AdminsOnly && !s.User().Admin.On() {
			return "", fmt.Errorf("NJE commands are limited to administrators")
		}
		return fmt.Sprintf("Command sent to %s, responses show in the log", node), s.srv.njeCommand(s.User(), node, f[3])
	}
	return "", fmt.Errorf("Unknown command. Use M node user text or C node command")
}

// njeLogWindow shows the traffic of the node and the NOTEs of the user.
func (s *Session) njeLogWindow(base *Panel) {
	back := 0
	for {
		p := base.Clone().Freeze()
		rows := logRows(s.srv.nje.entries(s.User().ID, true), s.User().Location(), 72)
		size := p.Rows - 10
		back = min(max(back, 0), max(0, len(rows)-size))
		end := len(rows) - back
		first := max(0, end-size)
		l := []string{"|TNJE LOG", "|BNode traffic and the status of your NOTEs, newest at the bottom"}
		for _, r := range rows[first:end] {
			l = append(l, "|"+letterOf(r.color)+r.text)
		}
		if len(rows) == 0 {
			l = append(l, "|YThe NJE LOG is empty.")
		}
		for len(l) < size+2 {
			l = append(l, "")
		}
		foot := "|BF7/F8=Scroll F4/F3/F12=Close"
		if len(rows) > size {
			foot += fmt.Sprintf("   Rows %d-%d of %d", first+1, end, len(rows))
		}
		popup(p, 1, 1, 78, green, append(l, foot)...)
		r, _ := s.ShowFor(p, 2*time.Second, nil)
		switch r.Key {
		case tn3270.F3, tn3270.F4, tn3270.F12:
			return
		case tn3270.F7:
			back += size
		case tn3270.F8:
			back -= size
		}
	}
}

func letterOf(c Color) string {
	return map[Color]string{green: "G", red: "R", white: "W", blue: "B", yellow: "Y", turquoise: "T"}[c]
}

// njeNodes is the window with the lines, and with the routes after F5.
func (s *Session) njeNodes(base *Panel) {
	routes, top := false, 0
	for {
		p := base.Clone().Freeze()
		size := p.Rows - 9
		n := s.srv.nje.Node()
		loc := s.User().Location()
		var rows []string
		var states []nje.Status
		head, foot := "|TKnown Nodes", "|BF5=Routes F7/F8=Scroll F2/F3/F12=Close"
		cols := fmt.Sprintf("|B%4s %-8s  %-10s %-11s %-16s %s", "Line", "Node", "State", "Since", "Last keepalive", "Msgs in/out")
		none := "No NJE Lines have been defined."
		if routes {
			head, foot = "|TKnown Routes", "|BF5=Nodes F7/F8=Scroll F2/F3/F12=Close"
			cols, none = fmt.Sprintf("|B%-8s %-8s %-9s %s", "Dest", "Via", "Alt", "In use"), "No routes defined."
			if n != nil {
				for _, r := range s.srv.njeRoutes(n) {
					use := r.using
					if use == "" {
						use = "none"
					}
					if r.fallback {
						use += "  default route"
						if r.automatic {
							use += ", automatic (line)"
						}
					}
					rows = append(rows, fmt.Sprintf("|W%-8s %-8s %-9s %s", r.Dest, r.Via, r.Alt, use))
				}
			}
		} else if n != nil {
			for _, l := range n.Lines() {
				keep := ""
				if !l.Total.LastKeep.IsZero() {
					keep = l.Total.LastKeep.In(loc).Format("15:04:05 ") + ageOf(l.Total.LastKeep) + " ago"
				}
				rows = append(rows, fmt.Sprintf("|W%4d %-8s  %-10s %-11s %-16s %d/%d", l.Number, l.Node, "", l.Since.In(loc).Format("01/02 15:04"), keep, l.Total.MsgsIn, l.Total.MsgsOut))
				states = append(states, l)
			}
		}
		top = min(max(top, 0), max(0, len(rows)-size))
		show := rows[top:min(len(rows), top+size)]
		l := append([]string{head, cols}, show...)
		if len(rows) == 0 {
			l = append(l, "|Y"+none)
		}
		for len(l) < min(size, 12)+2 {
			l = append(l, "")
		}
		if len(rows) > size {
			foot += fmt.Sprintf("   Rows %d-%d of %d", top+1, top+len(show), len(rows))
		}
		popup(p, 1, 1, 78, green, append(l, foot)...)
		if !routes {
			for i := range show {
				p.Text(4+i, 18, njeStateColor(states[top+i]), states[top+i].State.String())
			}
		}
		r, _ := s.ShowFor(p, 2*time.Second, nil)
		switch r.Key {
		case tn3270.F2, tn3270.F3, tn3270.F12:
			return
		case tn3270.F5:
			routes, top = !routes, 0
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			top += size
		}
	}
}

// ageOf is a short elapsed time: 6s, 12m, 3h, 5d.
func ageOf(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
