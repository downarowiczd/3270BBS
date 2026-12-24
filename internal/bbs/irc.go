package bbs

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/irc"
	"github.com/downarowiczd/3270BBS/internal/remote"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// irc runs the IRC command and returns the line that it leaves behind.
func (s *Session) irc(args string) string {
	f := strings.Fields(args)
	if len(f) > 2 {
		return "USAGE: IRC [SERVER] [PORT]"
	}
	host, port := "irc.efnet.org", 6667
	if len(f) > 0 {
		host = strings.TrimSuffix(strings.TrimPrefix(f[0], "["), "]")
	}
	if !remote.ValidHost(host) {
		return "IRC: INVALID HOST NAME"
	}
	if len(f) == 2 {
		n, ok := remote.Port(f[1])
		if !ok {
			return "IRC: INVALID PORT " + f[1]
		}
		port = n
	}
	for _, o := range s.Sessions() {
		if o != nil && o != s && o.At() == "irc" {
			return "IRC: ALREADY CONNECTED - USE F23/F24 TO RETURN TO IT, OR F3 THERE TO QUIT"
		}
	}
	u := s.User()
	if why := s.srv.outbound.take(u.ID); why != "" {
		return "IRC: " + why
	}
	defer s.srv.outbound.release(u.ID)
	s.at("irc")
	defer s.at("tso")
	nick := irc.Nick(u.Name)
	for msg := ""; ; {
		p := s.panel()
		for i, t := range []string{"IRC - " + irc.Client, "", fmt.Sprintf("Server:  %s  port %d", host, port), "This connection is plaintext - it is NOT encrypted.",
			"Everything you type is visible to the IRC network.", "", "Confirm or change your nick (at most 16 characters), then press Enter.", "", "Nick:"} {
			p.Text(i, 1, white, tn3270.Cut(t, 78))
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "Enter=Connect  F3=Cancel  F23/F24=Virtual sessions")
		input(p, "nick", 8, 7, 16, nick, white)
		r := s.Show(p.CursorTo("nick"))
		if r.Key == tn3270.F3 {
			return "IRC: CANCELLED"
		}
		if nick = field(r, "nick"); r.Key != tn3270.KeyEnter {
			continue
		}
		if irc.ValidNick(nick) {
			break
		}
		msg = "Invalid nick: 1-16 letters, digits or -[]\\`_^{|}, not starting with a digit"
	}
	target := remote.Target(host, port)
	note := func(outcome string) { log.Printf("IRC %s: %s as %s %s", u.Name, target, nick, outcome) }
	note("connecting")
	c := irc.New(host, port, nick, nick)
	go c.Run(func(ctx context.Context) (net.Conn, string, error) {
		conn, a, err := remote.Dial(ctx, host, port, u.Admin.On())
		return conn, a.String(), err
	}, func(err error) string {
		if errors.Is(err, remote.ErrNotAllowed) {
			return "IRC: DESTINATION NOT ALLOWED"
		}
		return "IRC: CANNOT CONNECT TO " + target + " - " + remote.Reason(err)
	})
	defer func() {
		c.Quit("")
		_, outcome, _ := c.Closed()
		note(outcome)
	}()
	x := &ircScreen{s: s, c: c}
	return x.run()
}

const (
	ircGutter = 10 // columns for the name
	ircText   = 69 // columns for the text of a message
)

type ircRow struct {
	who      string // text of the left column
	nick     string // whole nick, for F5
	text     string
	whoColor Color
	color    Color
}

type ircScreen struct {
	s      *Session
	c      *irc.Conn
	typed  string
	back   int // rows that the window is scrolled back
	window string
	added  int
	rows   []ircRow
	panel  string // the list that covers the chat: help or names
	top    int
	info   bool // the box about a user
	infoAt int
	quit   bool
}

func ircRows(l irc.Line) []ircRow {
	r := ircRow{whoColor: white, color: white}
	switch l.Kind {
	case irc.Said, irc.Action:
		r.who, r.nick, r.whoColor, r.color = l.From, l.From, blue, green
		if l.Kind == irc.Action {
			r.who = "*" + r.who
		}
	case irc.Notice:
		r.who, r.nick, r.whoColor = l.From, l.From, blue
	case irc.ServerNotice:
		r.who = l.From
	case irc.Event:
		r.who = "-!-"
	case irc.Echo:
		r.who = "->"
	case irc.Error:
		r.who = "!!!"
	}
	if tn3270.Width(r.who) > ircGutter-1 {
		r.who = tn3270.Cut(r.who, ircGutter-2) + "+"
	}
	var out []ircRow
	for i, t := range fold([]string{l.Text}, ircText) {
		if i > 0 {
			r.who, r.nick = "", ""
		}
		r.text = t
		out = append(out, r)
	}
	return out
}

// rule draws a white line across the screen with a text in it.
func (x *ircScreen) rule(p *Panel, row int, text string) {
	t := "── " + text + " "
	p.Text(row, 0, white, t+strings.Repeat("─", max(0, p.Cols-1-tn3270.Width(t))))
}

func (x *ircScreen) body(p *Panel) int { return p.Rows - 5 }

// draw returns the panel and how many lines the list on it has.
func (x *ircScreen) draw(v irc.View) (*Panel, int) {
	p := x.s.panel()
	body := x.body(p)
	if v.Window != x.window {
		x.window, x.back, x.added = v.Window, 0, v.Added
	}
	x.rows = x.rows[:0]
	fresh := v.Added - x.added
	x.added = v.Added
	for i, l := range v.Lines {
		r := ircRows(l)
		if x.back > 0 && i >= len(v.Lines)-fresh {
			x.back += len(r) // what the user reads stays in place
		}
		x.rows = append(x.rows, r...)
	}
	x.back = min(x.back, max(0, len(x.rows)-body))
	p.Text(0, 1, red, tn3270.Ellipsis(v.Head, 68))
	if x.back > 0 {
		p.Text(0, 72, pink, "-MORE-")
	}
	p.Text(1, 0, turquoise, tn3270.Ellipsis(v.Topic, p.Cols-1))
	first := max(0, len(x.rows)-body-x.back)
	x.rows = x.rows[first:min(len(x.rows), first+body)]
	for i, r := range x.rows {
		p.Text(2+i, 0, r.whoColor, r.who).Text(2+i, ircGutter, r.color, r.text)
	}
	lines := 0
	switch x.panel {
	case "help":
		lines = len(irc.Help)
		x.list(p, "IRC help", "", lines, func(row, i int) {
			p.Text(row, 0, white, irc.Help[i][0]).Text(row, 17, green, irc.Help[i][1])
		})
	case "names":
		ch, names, _ := x.c.Names()
		lines = (len(names) + 3) / 4
		x.list(p, fmt.Sprintf("Participants of %s (%d)", ch, len(names)), "F5=AboutUser ─ ", lines, func(row, i int) {
			for j, n := range names[i*4 : min(len(names), i*4+4)] {
				p.Text(row, j*20, blue, tn3270.Ellipsis(n, 19))
			}
		})
	}
	p.Text(-3, 0, turquoise, "==>")
	color := white
	if v.Bad {
		color = red
	}
	p.Text(-2, 1, color, tn3270.Cut(v.Note, 78))
	legend := "F1=Help F2=Users F3=Quit F5=AboutUser F7/F8=Scroll F10/F11=Window F12=JoinAlrt-"
	if v.Quiet {
		legend = legend[:len(legend)-1] + "+"
	}
	p.Text(-1, 0, blue, legend)
	in := p.Field("line", -3, 4, 75, x.typed, turquoise)
	in.Attr.HL = tn3270.Underline
	p.CursorTo("line")
	return p, lines
}

// list covers the chat with a list.
func (x *ircScreen) list(p *Panel, head, legend string, lines int, line func(row, i int)) {
	size := x.body(p) - 2
	x.top = max(0, min(x.top, lines-size))
	for r := 2; r < 2+x.body(p); r++ {
		p.Text(r, 0, green, strings.Repeat(" ", p.Cols-1))
	}
	x.rule(p, 2, head)
	for i := x.top; i < min(lines, x.top+size); i++ {
		line(3+i-x.top, i)
	}
	x.rule(p, 1+x.body(p), fmt.Sprintf("Lines %d-%d of %d ─ %sF7/F8=Scroll ─ Other keys=Close", min(x.top+1, lines), min(lines, x.top+size), lines, legend))
}

func (x *ircScreen) nickAt(row, col int) string {
	if x.panel == "names" {
		_, names, _ := x.c.Names()
		if i := (x.top+row-3)*4 + col/20; row >= 3 && i < len(names) && col%20 < tn3270.Width(names[i]) {
			return names[i]
		}
		return ""
	}
	if i := row - 2; i >= 0 && i < len(x.rows) && col < ircGutter {
		return x.rows[i].nick
	}
	return ""
}

func (x *ircScreen) run() string {
	c := x.c
	for {
		if why, _, over := c.Closed(); over {
			return why
		}
		p, lines := x.draw(c.View())
		// The boxes hide the input field; what was typed comes back later.
		switch {
		case x.quit:
			host := strings.Fields(c.View().Head)[1]
			text := "Quit IRC and disconnect from " + tn3270.Ellipsis(host, 34) + "?"
			w := max(tn3270.Width(text), 26)
			x.box(p, (p.Rows-6)/2, (p.Cols-w-6)/2, w, yellow, "", "", []string{text, "F3=Quit  Other keys=Back"})
		case x.info:
			nick, items := c.Info()
			var l []string
			for _, i := range items {
				t := i[1]
				if i[0] != "" {
					t = tn3270.Fit(i[0], 12) + t
				}
				l = append(l, fold([]string{t}, 70)...)
			}
			size := x.body(p) - 4
			x.infoAt = max(0, min(x.infoAt, len(l)-size))
			show := l[x.infoAt:min(len(l), x.infoAt+size)]
			foot := fmt.Sprintf("Lines %d-%d of %d ─ F7/F8=Scroll ─ Other keys=Back", x.infoAt+1, x.infoAt+len(show), len(l))
			for len(show) < size {
				show = append(show, "")
			}
			x.box(p, 3, 1, 70, pink, "User info: "+nick, foot, show)
		}
		r, tick := x.s.ShowFor(p, 0, c.Wake())
		if tick {
			continue
		}
		x.typed = strings.TrimRight(r.Values["line"], " ")
		switch {
		case x.quit:
			x.quit = false
			if r.Key == tn3270.F3 {
				c.Quit("")
			}
			continue
		case x.info:
			switch r.Key {
			case tn3270.F7:
				x.infoAt -= x.body(p) - 4
			case tn3270.F8:
				x.infoAt += x.body(p) - 4
			default:
				x.info = false
				c.Forget()
			}
			continue
		}
		if r.Key == tn3270.F5 {
			switch nick := x.nickAt(r.Row, r.Col); {
			case nick == "":
				c.Note("Put the cursor on a name, then F5", true)
			case !c.About(nick):
				c.Note("Still waiting for the last user info reply - try again", true)
			default:
				x.info, x.infoAt = true, 0
				c.Note("", false)
			}
			continue
		}
		page := x.body(p) - 1
		if x.panel != "" {
			switch r.Key {
			case tn3270.F7:
				x.top -= page - 1
			case tn3270.F8:
				if x.top+page-1 < lines {
					x.top += page - 1
				}
			default:
				x.panel = ""
			}
			continue
		}
		switch r.Key {
		case tn3270.F1:
			x.panel, x.top = "help", 0
		case tn3270.F2:
			if _, _, ok := c.Names(); ok {
				x.panel, x.top = "names", 0
			} else {
				c.Note("F2 lists the participants of a channel window", true)
			}
		case tn3270.F3:
			x.quit = true
		case tn3270.F7:
			x.back += page
		case tn3270.F8:
			x.back = max(0, x.back-page)
		case tn3270.F10:
			c.Turn(-1)
		case tn3270.F11:
			c.Turn(1)
		case tn3270.F12:
			c.ToggleAlerts()
		case tn3270.KeyEnter:
			line := x.typed
			x.typed, x.back = "", 0
			switch c.Enter(line) {
			case irc.ShowHelp:
				x.panel, x.top = "help", 0
			case irc.ShowNames:
				x.panel, x.top = "names", 0
			}
		}
	}
}

// box draws a frame with lines of width w over the chat.
func (x *ircScreen) box(p *Panel, row, col, w int, color Color, head, foot string, lines []string) {
	edge := func(row int, left, right, t string) {
		if t != "" {
			t = "── " + t + " "
		}
		p.Text(row, col-1, color, " "+left+t+strings.Repeat("─", w+2-tn3270.Width(t))+right+" ")
	}
	edge(row, "┌", "┐", head)
	for i, l := range lines {
		p.Text(row+1+i, col-1, color, " │ "+tn3270.Fit(l, w)+" │ ")
	}
	edge(row+1+len(lines), "└", "┘", foot)
}
