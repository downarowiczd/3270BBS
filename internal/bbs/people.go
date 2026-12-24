package bbs

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// directMessages lists the private conversations and the invites.
func (s *Session) directMessages() {
	db := s.srv.DB
	msg := ""
	t := &table{first: 4, keep: 3, sel: white, every: 10 * time.Second, wake: s.wake()}
	for !s.leave {
		s.at("direct_messages")
		u := s.User()
		l, err := db.Conversations(u.ID)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 33, white, "Direct Messages").Text(0, 78, green, strconv.Itoa(s.N))
			p.Text(1, 1, blue, fmt.Sprintf("Conversations: %d", len(l))).Text(1, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(2, 1, green, "S With").Text(2, 11, green, "Karma").Text(2, 17, green, "Status").Text(2, 35, green, "Msgs").Text(2, 41, green, "Last activity")
			dashes(p, 3, blue)
			if len(l) == 0 {
				p.Text(6, 3, yellow, "No conversations yet - press F4 on the Main Menu to invite someone.")
			}
			p.Text(-2, 1, red, msg)
			keys(p, blue, "F1=Help  F3=Return  F7=Up  F8=Down  I=Ignore")
		}
		t.row = func(p *Panel, row, i int) {
			c := l[i]
			name := c.Other
			if c.Closed {
				name = "(closed)"
			}
			p.Text(row, 3, red, tn3270.Cut(name, 8)).Text(row, 11, red, points(c.Karma))
			switch {
			case !c.Accepted && c.FromID == u.ID:
				p.Text(row, 17, turquoise, "Waiting")
			case !c.Accepted:
				p.Text(row, 17, yellow, "Invited you")
			case slices.ContainsFunc(s.srv.Chat.present(c.Room), func(x seat) bool { return x.user.ID == c.OtherID }):
				p.Text(row, 17, green, "ONLINE IN DM NOW", blink)
			case s.srv.StationOf(c.OtherID) != nil:
				p.Text(row, 17, green, "LOGGED IN")
			default:
				p.Text(row, 17, red, "LOGGED OUT")
			}
			p.Text(row, 34, green, fmt.Sprintf("%5d", c.Lines)).Text(row, 41, green, s.when(c.LastTime))
			if c.Unread && c.Accepted {
				p.Text(row, 63, red, "Unread messages")
			}
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 72, green, "|YDirect Messages - Help", "", "Mark a conversation, or put the cursor on it, and press ENTER to open",
				"it. ENTER on an invite accepts it. I removes an invite to you.", "", "F4 on the main menu invites a user. A line stays Waiting until the",
				"other user accepts.", "", "|YPress Enter to close")
		case tn3270.F3:
			return
		case tn3270.KeyEnter:
			if len(marks) > 1 {
				msg = "Please mark only one row at a time"
				continue
			}
			i := pick(marks, under)
			if i < 0 {
				continue
			}
			c := &l[i]
			switch {
			case len(marks) == 1 && marks[0].ch == "I":
				if c.Accepted || c.FromID == u.ID {
					msg = "Only an invite to you can be ignored"
				} else if err := db.Ignore(c); err != nil {
					msg = failed(err)
				} else {
					msg = "Invite of " + c.Other + " removed"
				}
			case !c.Accepted && c.FromID == u.ID:
				msg = "Waiting for " + c.Other + " to accept"
			default:
				if !c.Accepted {
					if err := db.Accept(c); err != nil {
						msg = failed(err)
						continue
					}
					s.srv.poke(c.OtherID, u.Name+" accepted your invite - see 5 Direct Messages")
				}
				s.conversation(c)
				msg, s.menu.msg = s.menu.msg, ""
			}
		}
	}
}

// when formats a recent moment like "Today 08:15".
func (st *Station) when(t store.Time) string {
	x, now := st.local(t), st.now()
	c := x.Format("15:04")
	if u := st.User(); u != nil && u.Units != "metric" {
		c = x.Format("03:04PM")
	}
	switch x.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return "Today      " + c
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return "Yesterday  " + c
	}
	return x.Format(time.DateOnly) + " " + c
}

// nextInvite finds an invite that the user has not seen since the logon.
func (s *Session) nextInvite() *store.Conversation {
	l, _ := s.srv.DB.Conversations(s.User().ID)
	for i := range l {
		if c := &l[i]; !c.Accepted && c.FromID != s.User().ID && !s.menu.shown[c.Room] && !c.Closed {
			return c
		}
	}
	return nil
}

// unreadDM reports whether a conversation has lines the user has not read.
func (s *Session) unreadDM() bool {
	l, _ := s.srv.DB.Conversations(s.User().ID)
	return slices.ContainsFunc(l, func(c store.Conversation) bool { return c.Unread })
}

// inviteWindow is F4 on the main menu.
func (s *Session) inviteWindow(base *Panel) {
	db, u := s.srv.DB, s.User()
	name, text, msg := "", "", ""
	for {
		p := base.Clone()
		popup(p, 6, 6, 70, white, "|WDIRECT MESSAGE", "", "", "", "", "", "|R"+msg, "", "|BEnter=Send invite  F3=Cancel")
		p.Text(9, 8, green, "Username:").Text(9, 26, blue, "(max 7 chars)").Text(11, 8, white, "Message:")
		input(p, "name", 9, 18, 7, name, turquoise)
		input(p, "text", 11, 17, 54, text, turquoise)
		r := s.Show(p.CursorTo("name"))
		if r.Key != tn3270.KeyEnter {
			return
		}
		name, text = field(r, "name"), field(r, "text")
		if name == "" {
			return
		}
		o, err := db.UserByName(name)
		switch {
		case err != nil || o.Closed.On() || o.System():
			msg = "User not found: " + name
			continue
		case o.ID == u.ID:
			msg = "You cannot invite yourself"
			continue
		}
		c, err := db.Between(u.ID, o.ID)
		switch {
		case err == nil && c.Accepted:
			s.conversation(c)
			return
		case err == nil && c.FromID == u.ID:
			msg = "You have already invited " + o.Name
			continue
		case err == nil:
			if db.Accept(c) == nil {
				s.conversation(c)
			}
			return
		}
		if text == "" {
			text = invitation
		}
		if err := db.Invite(u, o.ID, text); err != nil {
			msg = failed(err)
			continue
		}
		s.srv.ringUser(o.ID)
		s.menu.note = "Invite sent to " + o.Name
		return
	}
}

// rolodex is the directory of the users.
func (s *Session) rolodex() {
	db := s.srv.DB
	search, msg := "", ""
	cols := []column[store.RolodexEntry]{
		{0, 11, func(a, b store.RolodexEntry) int { return byText(a.Name, b.Name) }},
		{11, 15, func(a, b store.RolodexEntry) int { return cmp.Compare(a.Mod, b.Mod) }},
		{15, 19, func(a, b store.RolodexEntry) int { return cmp.Compare(a.Admin, b.Admin) }},
		{19, 27, func(a, b store.RolodexEntry) int { return cmp.Compare(a.Topics, b.Topics) }},
		{27, 34, func(a, b store.RolodexEntry) int { return cmp.Compare(a.Posts, b.Posts) }},
		{34, 42, func(a, b store.RolodexEntry) int {
			on := func(e store.RolodexEntry) int {
				if s.srv.StationOf(e.ID) != nil {
					return 1
				}
				return 0
			}
			return on(a) - on(b)
		}},
		{42, 53, func(a, b store.RolodexEntry) int { return cmp.Compare(a.LastLogin, b.LastLogin) }},
		{53, 68, func(a, b store.RolodexEntry) int { return byText(a.Country, b.Country) }},
		{68, 74, func(a, b store.RolodexEntry) int { return cmp.Compare(a.Karma, b.Karma) }},
		{74, 80, func(a, b store.RolodexEntry) int { return cmp.Compare(a.About, b.About) }},
	}
	order := sorting{col: 7, desc: true}
	t := &table{first: 4, keep: 3, cursor: "search"}
	for !s.leave {
		s.at("rolodex")
		l, err := db.Rolodex(search)
		if err != nil {
			msg = failed(err)
		}
		sortBy(order, cols, l)
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 1, blue, fmt.Sprintf("Total users: %d", len(l))).Text(0, 31, white, "User Rolodex").Text(0, 61, white, fmt.Sprintf("Page %d/%d", page, pages))
			p.Text(1, 1, white, "Search:")
			input(p, "search", 1, 9, 7, search, green)
			p.Text(2, 1, green, "Username  Mod Adm Topics  Posts  Online  Last Login Country        Karma About")
			rule(p, 3)
			p.Text(3, max(1, cols[order.col-1].from)+4, green, " "+order.direction())
			message(p, msg)
			k := "F1=Help F3=Rtrn F5=About F7=Up F8=Down F10=Point&Msg F11=Point&Sort"
			if s.User().Admin.On() {
				k += " F12=Admin"
			}
			keys(p, blue, k)
		}
		t.row = func(p *Panel, row, i int) {
			e := l[i]
			flag := func(col int, on store.Bool) {
				c, v := white, "No"
				if on.On() {
					c, v = red, "Yes"
				}
				p.Text(row, col, c, v)
			}
			p.Text(row, 1, red, e.Name)
			flag(11, e.Mod)
			flag(15, e.Admin)
			p.Text(row, 19, white, strconv.FormatInt(e.Topics, 10)).Text(row, 27, white, strconv.FormatInt(e.Posts, 10))
			if s.srv.StationOf(e.ID) != nil {
				p.Text(row, 34, green, "Online")
			} else {
				p.Text(row, 34, blue, "Offline")
			}
			when := "Never"
			if e.LastLogin > 0 {
				when = s.day(e.LastLogin)
			}
			c := e.Country
			if c == "" {
				c = "N/A"
			}
			p.Text(row, 44, white, fmt.Sprintf("%8s", when)).Text(row, 53, turquoise, tn3270.Cut(c, 14)).Text(row, 68, red, points(e.Karma))
			if e.About > 0 {
				p.Text(row, 75, green, "Yes")
			}
		}
		r, _, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.F5:
			if under < 0 {
				msg = "Position cursor on a user and press F5 to view their PUBLIC note"
			} else if !s.aboutUser(l[under].Name) {
				msg = l[under].Name + " has no About Me."
			}
		case tn3270.F10:
			if under < 0 {
				msg = "Position cursor on a user and press F10 to send a message"
			} else {
				msg = s.compose(&draft{to: [3]string{l[under].Name}})
			}
		case tn3270.F11:
			if choose(&order, cols, r.Col) {
				t.page = 0
			}
		case tn3270.F12:
			if s.User().Admin.On() {
				if under < 0 {
					msg = "Position cursor on a user and press F12"
				} else {
					s.adminUser(l[under].ID)
				}
			}
		case tn3270.KeyEnter:
			if v := field(r, "search"); v != search {
				search, t.page = v, 0
			}
		}
	}
}

// whoisCommand is WHOIS with a user name.
func (s *Session) whoisCommand(arg string) {
	if arg == "" {
		s.menu.msg = "Usage: WHOIS <user>"
		return
	}
	db := s.srv.DB
	u, err := db.UserByName(arg)
	if err != nil {
		s.menu.msg = "User not found: " + arg
		return
	}
	msg := ""
	for {
		s.at("whois")
		p := s.panel()
		p.Text(0, 1, green, "WHOIS").Text(0, 7, turquoise, u.Name)
		_, posts := db.UserCounts(u.ID)
		last := "Never"
		if u.LastLogin > 0 {
			last = s.local(u.LastLogin).Format("02Jan06 15:04")
		}
		for i, l := range [][2]string{{"Registered:", s.local(u.Created).Format("02Jan06 15:04")}, {"Last login:", last}, {"Posts:", strconv.Itoa(posts)}, {"Karma:", strconv.FormatInt(u.Karma, 10)}} {
			p.Text(2+i, 1, green, l[0]).Text(2+i, 13, white, l[1])
		}
		p.Text(6, 1, turquoise, "About Me:")
		if n, err := db.NoteBySubject(u.ID, "PUBLIC"); err == nil {
			for i, l := range markup(n.Content, 78, white) {
				if 7+i > p.Rows-4 {
					break
				}
				spans(p, 7+i, 1, l)
			}
			if u.ID != s.User().ID {
				s.srv.views.Store(n.ID, store.Now())
			}
		} else {
			p.Text(7, 1, white, "No About Me.")
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F1=Help  F3=Return")
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F22:
			if l := linkUnder(p, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else {
				msg = s.copyLink("user", u.Name, u.ID)
			}
		case tn3270.F3, tn3270.KeyEnter, tn3270.F12:
			return
		}
	}
}

// oneLiners is the wall of one-liners.
func (s *Session) oneLiners() {
	db := s.srv.DB
	text, msg := "", ""
	back := 0 // pages scrolled back
	edit := int64(0)
	for !s.leave {
		s.at("oneliners")
		u := s.User()
		l, err := db.OneLiners()
		if err != nil {
			msg = failed(err)
		}
		p := s.panel()
		size := max(1, (p.Rows-5)/2)
		back = min(max(back, 0), max(0, (len(l)-1)/size))
		end := len(l) - back*size
		first := max(0, end-size)
		p.Text(0, 2, white, "Wall of One-Liners").Text(0, 61, yellow, fmt.Sprintf("%d msgs", len(l)))
		p.Text(1, 1, blue, strings.Repeat("*", 79))
		if len(l) == 0 {
			p.Text(4, 21, yellow, "No one-liners yet. Be the first!")
		}
		for i, o := range l[first:end] {
			row := 2 + 2*i
			p.Text(row, 2, red, tn3270.Cut(o.Author, 7)).Text(row, 10, green, s.local(o.Created).Format("02Jan2006"))
			c := colorOf((o.Color + "W")[0])
			for _, x := range markup(o.Content, 60, c)[:1] {
				spans(p, row, 20, x)
			}
			p.Text(row+1, 2, blue, strings.Repeat("-", 78))
		}
		p.Text(-3, 2, red, u.Name+":")
		x := 4 + len(u.Name)
		input(p, "text", -3, x, 59, text, green)
		p.Text(-2, 1, red, msg)
		p.Text(-1, 1, blue, "F3=Menu F5=AboutUser F7=Up F8=Down").Text(-1, 36, turquoise, "F9=Revise").Text(-1, 46, blue, "F22=Cpy/Paste ENTER=Post")
		if u.IsMod() {
			p.Text(-1, 71, blue, "F12=Edit")
		}
		r := s.Show(p.CursorAfter("text"))
		msg = ""
		text = field(r, "text")
		under := -1
		if i := first + (r.Row-2)/2; r.Row >= 2 && i < end {
			under = i
		}
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F5:
			if under < 0 || !s.aboutUser(l[under].Author) {
				msg = "Put the cursor on a line of a user with an About Me page"
			}
		case tn3270.F7:
			back++
		case tn3270.F8:
			back--
		case tn3270.F9:
			edit = 0
			for i := len(l) - 1; i >= 0; i-- {
				if l[i].UserID == u.ID {
					edit, text = l[i].ID, l[i].Content
					break
				}
			}
			if edit == 0 {
				msg = "You have not written on the wall yet"
			} else {
				msg = "Change your last line and press ENTER"
			}
		case tn3270.F12:
			if !u.IsMod() {
				continue
			}
			if under < 0 {
				msg = "Put the cursor on the line to change"
				continue
			}
			edit, text, msg = l[under].ID, l[under].Content, "Change the line and press ENTER; an empty line deletes it"
		case tn3270.F22:
			if in := p.Input("text"); r.Row == in.Row {
				text, msg = s.pasteInto(in, r)
			} else if x := linkUnder(p, r.Row, r.Col); x != "" {
				msg = s.follow(x)
			} else {
				msg = noCopy
			}
		case tn3270.KeyEnter:
			if edit != 0 {
				if text != "" || u.IsMod() {
					msg = failed(db.EditOneLiner(edit, text))
				}
				edit, text = 0, ""
				continue
			}
			if text == "" {
				continue
			}
			color, final := s.colorFor(p, text)
			if color == "" {
				continue
			}
			if msg = failed(db.AddOneLiner(u.ID, final, color)); msg == "" {
				text, back = "", 0
				s.srv.DB.UpdateKarma(u)
			}
		}
	}
}

// colorFor asks for the color of a one-liner. It returns "" when the user
// does not want to write it after all.
func (s *Session) colorFor(base *Panel, text string) (color, final string) {
	color = "G"
	for {
		p := base.Clone().Freeze()
		border := "+" + strings.Repeat("-", 74) + "+"
		p.Text(7, 3, red, border)
		for r := 8; r < 15; r++ {
			p.Text(r, 3, red, "|"+strings.Repeat(" ", 74)+"|")
		}
		p.Text(15, 3, red, border)
		p.Text(8, 6, white, "Choose a color for your message:")
		input(p, "color", 10, 6, 1, color, green)
		input(p, "text", 10, 9, 59, text, colorOf(color[0]))
		for i, c := range []string{"B=Blue", "T=Turq", "G=Green", "W=White", "Y=Yellow", "P=Pink"} {
			p.Text(12, []int{6, 16, 26, 38, 50, 64}[i], colorOf(c[0]), c)
		}
		p.Text(14, 6, blue, "ENTER=Post  F3=Cancel")
		r := s.Show(p.CursorTo("color"))
		text = field(r, "text")
		if r.Key == tn3270.F3 {
			return "", ""
		}
		v := strings.ToUpper(field(r, "color"))
		if v == "" {
			v = "W"
		}
		if !strings.Contains("BTGWYP", v) {
			continue
		}
		color = v
		if r.Key == tn3270.KeyEnter {
			return color, text
		}
	}
}
