package bbs

import (
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// mail shows the inbox and the sent messages.
func (s *Session) mail() {
	db := s.srv.DB
	sent, search, msg, note := false, "", "", ""
	t := &table{first: 4, keep: 3, sel: white}
	for !s.leave {
		s.at("mail")
		u := s.User()
		l, err := db.Messages(u.ID, sent, search)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			head, who := "Inbox", "From"
			if sent {
				head, who = "Sent Messages", "To"
			}
			p.Text(0, 31, white, " "+head)
			p.Text(1, 1, green, "Search:")
			input(p, "search", 1, 9, 17, search, green)
			p.Text(1, 29, blue, fmt.Sprintf("Total messages: %d", len(l))).Text(1, 61, blue, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(2, 1, white, "S").Text(2, 4, yellow, who).Text(2, 13, white, "Subject").Text(2, 61, white, "Date").Text(2, 71, white, "Status")
			rule(p, 3)
			if len(l) == 0 {
				p.Text(10, 11, white, "No messages found.")
			}
			message(p, msg)
			if note != "" {
				p.Text(-2, 1, green, note, reverse)
			}
			keys(p, blue, "F1=Help F3=Rtrn F5=New Message F6=Spam List F7=Up F8=Dwn F9=Purge F11=Rcv/Sent")
		}
		t.row = func(p *Panel, row, i int) {
			m := l[i]
			who, status, c := m.From, "Read", green
			switch {
			case sent:
				who, status = m.To, "Sent"
			case m.External() != "":
				who = "-EXT-"
			case m.NJE() != "":
				who = m.NJE()
				if o, _, via := strings.Cut(who, " via "); via {
					who = "!" + o
				}
			}
			if !sent {
				if m.Replied.On() {
					status = "Replied"
				}
				if !m.Read.On() {
					status, c = "Unread", red
				}
			}
			col, width := 13, 46
			if m.NJE() != "" && !sent {
				who = tn3270.Cut(who, 17)
				col = max(13, 5+len(who))
				width -= col - 13
			} else {
				who = tn3270.Cut(who, 8)
			}
			p.Text(row, 4, red, who).Text(row, col, white, tn3270.Ellipsis(preview(&m), width)).
				Text(row, 61, white, s.day(m.Created)).Text(row, 71, c, status)
		}
		r, marks, under := s.table(t)
		msg, note = "", ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.F5:
			note = s.compose(&draft{})
		case tn3270.F6:
			s.spamList()
		case tn3270.F9:
			s.purgeMail()
		case tn3270.F11:
			sent, t.page = !sent, 0
		case tn3270.KeyEnter:
			if v := field(r, "search"); v != search {
				search, t.page = v, 0
				continue
			}
			if i := pick(marks, under); i >= 0 {
				note = s.viewMessage(l[i].ID)
			}
		}
	}
}

func preview(m *store.Message) string {
	if m.External() != "" || m.NJE() != "" {
		return m.Subject()
	}
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", " ").Replace(store.StripTags(m.Text)))
}

// viewMessage shows one message and returns a line for the list.
func (s *Session) viewMessage(id int64) string {
	db := s.srv.DB
	u := s.User()
	m, err := db.Message(u.ID, id)
	if err != nil {
		return "That message is gone"
	}
	mine := m.ToID == u.ID
	ext, net := m.External(), m.NJE()
	out := ext + net // the sender, when he is not a user of this BBS
	netAddr, _, forged := strings.Cut(net, " via ")
	system := strings.EqualFold(m.From, "noreply")
	to, _ := db.Recipients(m)
	top, msg, note, help := 0, "", "", false
	for {
		s.at("mail_view")
		p := s.panel()
		p.Text(0, 31, blue, "View Message")
		first := 4
		p.Text(1, 1, blue, "From:").Text(2, 1, blue, "To:").Text(3, 1, blue, "Message:")
		if out != "" {
			p.Text(1, 11, red, tn3270.Cut(out, 68))
		} else {
			p.Text(1, 11, red, m.From).Text(1, 19, red, points(m.FromK))
		}
		if len(to) > 1 {
			p.Text(2, 11, yellow, tn3270.Cut(strings.Join(to, ", "), 68))
		} else {
			p.Text(2, 11, yellow, m.To).Text(2, 19, red, points(m.ToK))
		}
		p.Text(3, 11, white, fmt.Sprintf("#%d - %s", m.ID, dayTime(s.local(m.Created))))
		text := m.Text
		if out != "" {
			p.Text(4, 1, blue, "Subject:").Text(4, 11, white, tn3270.Cut(m.Subject(), 68))
			first, text = 6, m.Body()
		}
		lines := markup(text, 78, green)
		size := p.Rows - first - 3
		top = min(max(0, top), max(0, len(lines)-1))
		for i := 0; i < size && top+i < len(lines); i++ {
			spans(p, first+i, 1, lines[top+i])
		}
		if len(lines) > size {
			p.Text(0, 61, blue, fmt.Sprintf("Page %d of %d", top/size+1, (len(lines)+size-1)/size))
		}
		p.Text(-2, 1, red, msg)
		if note != "" {
			p.Text(-2, 1, green, note, reverse)
		}
		k := "F1=Help F3=Messages "
		if mine && !system && (ext == "" || s.srv.mailEnabled()) && (net == "" || !forged && s.srv.njeStarted()) {
			k += "F4=Reply "
		}
		k += "F5=About "
		p.Text(-1, 1, blue, k)
		x := 1 + len(k)
		p.Text(-1, x, red, "F9=Del").Text(-1, x+7, blue, "F10=Save2Notes")
		x += 22
		if m.NoticeTopic() != "" {
			p.Text(-1, x, blue, "F12=OptOut")
			x += 11
		}
		if ext != "" {
			p.Text(-1, x, blue, "F2=Forward F6=Block")
		} else if net != "" {
			p.Text(-1, x, blue, "F6=Block")
		} else {
			p.Text(-1, x, blue, "F22=FollowLink")
		}
		p.Cursor(p.Rows-1, 1)
		base := p.Clone()
		if help {
			var l []string
			for _, x := range []string{"View Message - Function Keys", "", "  F3  = Return to messages list", "  F4  = Reply to message", "  F5  = Sender's About Me (BBS users)",
				"  F7  = Previous page (if multi-page)", "  F8  = Next page (if multi-page)", "  F9  = Delete message", "  F10 = Save message to Notes",
				"  F12 = Opt-out (topic notifications)", "  F20 = Print message", "  F22 = Follow bbs:// link at cursor", "",
				"  F23 = Virtual Sessions list", "  F24 = Next Virtual Session", "", "  Press ENTER to close this help"} {
				l = append(l, "|T"+x)
			}
			popup(p, 1, 19, 43, turquoise, l...)
		}
		r := s.Show(p)
		msg, note = "", ""
		if help {
			help = false
			continue
		}
		switch r.Key {
		case tn3270.F1:
			help = true
		case tn3270.F3, tn3270.KeyEnter:
			return ""
		case tn3270.F2:
			if ext == "" {
				msg = "Only mail from outside the system can be forwarded"
			} else {
				msg = s.forward(m)
			}
		case tn3270.F4:
			switch {
			case !mine:
				msg = "You wrote this message yourself"
			case system:
				msg = "This message cannot be answered"
			case net != "" && forged:
				msg = "The sender is not known for certain: this NOTE cannot be answered"
			case net != "" && !s.srv.njeStarted():
				msg = "NJE is not running"
			case out != "":
				var quote []string
				for _, l := range plain(m.Body(), 74) {
					quote = append(quote, "> "+l)
				}
				if msg = s.compose(&draft{external: ext, nje: netAddr, subject: reSubject(m.Subject()), text: "\n\n" + strings.Join(quote, "\n"), answer: m.ID}); msg != "" {
					return msg
				}
			default:
				if msg = s.compose(&draft{to: [3]string{m.From}, subject: reSubject(m.Subject()), answer: m.ID}); msg != "" {
					return msg
				}
			}
		case tn3270.F5:
			if out != "" || !s.aboutUser(m.From) {
				msg = "No About Me."
			}
		case tn3270.F6:
			addr := netAddr
			if ext != "" {
				addr = senderAddress(ext)
			}
			if out == "" {
				msg = "Only senders outside the system can be blocked"
			} else if err := db.Block(u.ID, addr, true); err != nil {
				msg = failed(err)
			} else {
				note = "Blocked: " + tn3270.Cut(addr, 60)
			}
		case tn3270.F7:
			top = max(0, top-size)
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			}
		case tn3270.F9:
			if err := db.DeleteMessage(u.ID, m.ID); err != nil {
				msg = failed(err)
			} else {
				return "Message deleted"
			}
		case tn3270.F10:
			from := m.From
			if out != "" {
				from = out
			}
			subject := tn3270.Cut("Message from "+from, 60)
			if _, err := db.SaveNote(store.Note{UserID: u.ID, Subject: subject, Content: m.Text}); err != nil {
				msg = failed(err)
			} else {
				note = fmt.Sprintf("Saved as note %q in your Notes", subject)
			}
		case tn3270.F12:
			name := m.NoticeTopic()
			if name == "" {
				continue
			}
			t, err := db.TopicByTitle(u, name)
			if err == nil {
				err = db.OptOut(u.ID, t.ID)
			}
			if err != nil {
				msg = "That topic is gone"
			} else {
				note = "You will get no more notifications about this topic"
			}
		case tn3270.F20:
			msg = s.print(document{Title: m.Subject(), Kind: "Message", Lines: append([]string{"From: " + m.From, "To: " + strings.Join(to, ", "),
				"Date: " + dayTime(s.local(m.Created)), ""}, strings.Split(m.Text, "\n")...)})
		case tn3270.F22:
			if l := linkUnder(base, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else {
				msg = "No bbs:// link under the cursor"
			}
		}
	}
}

func reSubject(s string) string {
	if strings.HasPrefix(strings.ToLower(s), "re:") {
		return tn3270.Cut(s, 57)
	}
	return tn3270.Cut("Re: "+s, 57)
}

// senderAddress is the address in a From line such as "Name <a@b.c>".
func senderAddress(s string) string {
	if i, j := strings.LastIndex(s, "<"), strings.LastIndex(s, ">"); i >= 0 && j > i {
		return s[i+1 : j]
	}
	return strings.TrimSpace(s)
}

// draft is a message being written.
type draft struct {
	to       [3]string
	external string // Internet addresses
	nje      string // users of other NJE nodes
	cc       string
	subject  string
	text     string
	answer   int64 // the message this answers
}

func addresses(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' })
}

// compose asks for the recipients and the text of a message and sends it. It
// returns the line that says so.
func (s *Session) compose(d *draft) string {
	db := s.srv.DB
	u := s.User()
	msg, cursor := "", "to0"
	enabled := s.srv.mailEnabled()
	var to []*store.User
	var out, cc []string
	var notes []njeAddress
	for {
		s.at("compose")
		p := s.panel()
		p.Text(0, 29, white, "Message Recipients")
		p.Text(2, 1, green, "Please enter up to 3 message recipients (leave blank if not needed):")
		p.Text(4, 3, blue, "Internal users:")
		for i := range 3 {
			input(p, "to"+strconv.Itoa(i), 4, 20+10*i, 7, d.to[i], green)
		}
		p.Text(6, 3, blue, "Subject:")
		input(p, "subject", 6, 20, 57, d.subject, turquoise)
		row := 9
		if enabled {
			p.Text(8, 3, blue, "and/or Email to:")
			input(p, "ext", 8, 20, 57, d.external, green)
			p.Text(10, 3, blue, "cc:")
			input(p, "cc", 10, 20, 57, d.cc, green)
			row = 13
		}
		net := s.srv.njeStarted()
		if net {
			p.Text(row-1, 3, blue, "NJE to:")
			input(p, "nje", row-1, 20, 57, d.nje, green)
			row += 2
		}
		if u.Admin.On() {
			p.Text(row, 3, yellow, "Administrator note: Enter *ALL* to send to all registered users")
		}
		message(p, msg)
		p.Text(-1, 2, blue, "F1=Help  F3=Cancel").Text(-1, 22, turquoise, "F9=Find Username").Text(-1, 44, blue, "Enter=Continue")
		r := s.Show(p.CursorTo(cursor))
		if r.Key == tn3270.F3 {
			return ""
		}
		for i := range 3 {
			d.to[i] = field(r, "to"+strconv.Itoa(i))
		}
		d.subject, d.external, d.cc = field(r, "subject"), field(r, "ext"), field(r, "cc")
		if net {
			d.nje = field(r, "nje")
		}
		msg, cursor = "", "to0"
		switch r.Key {
		case tn3270.F1:
			s.help()
			continue
		case tn3270.F9:
			picked := s.findUsers(p, 3)
			for _, n := range picked {
				if slices.Contains(d.to[:], n) {
					continue
				}
				if i := slices.Index(d.to[:], ""); i >= 0 {
					d.to[i] = n
				}
			}
			continue
		case tn3270.KeyEnter:
		default:
			continue
		}
		to, out, cc = nil, addresses(d.external), addresses(d.cc)
		everybody := false
		for i, n := range d.to {
			if n == "" {
				continue
			}
			if n == "*ALL*" && u.Admin.On() {
				everybody = true
				continue
			}
			o, err := db.UserByName(n)
			if err != nil || o.Closed.On() || o.System() {
				msg, cursor = "Recipient not found: "+n, "to"+strconv.Itoa(i)
				break
			}
			if !slices.ContainsFunc(to, func(x *store.User) bool { return x.ID == o.ID }) {
				to = append(to, o)
			}
		}
		if everybody && msg == "" {
			all, err := db.Users("", false)
			if err != nil {
				msg = failed(err)
				continue
			}
			to = slices.DeleteFunc(all, func(o *store.User) bool { return o.System() })
		}
		for _, a := range append(slices.Clone(out), cc...) {
			if !store.ValidEmail(a) && msg == "" {
				msg, cursor = "Not a valid address: "+tn3270.Cut(a, 50), "ext"
			}
		}
		if notes = nil; d.nje != "" && msg == "" {
			var err error
			if notes, err = s.srv.njeAddresses(d.nje); err != nil {
				msg = err.Error()
				if net {
					cursor = "nje"
				}
			}
		}
		switch {
		case msg != "":
		case len(to) == 0 && len(out) == 0 && len(notes) == 0:
			msg = "Please enter at least one recipient"
		case len(out)+len(cc) > 10:
			msg, cursor = "No more than 10 Internet recipients are allowed", "ext"
		case d.subject == "":
			msg, cursor = "Please enter a subject", "subject"
		}
		if msg == "" {
			break
		}
	}
	names := []string{}
	for _, o := range to {
		names = append(names, o.Name)
	}
	names = append(names, out...)
	for _, a := range notes {
		names = append(names, a.String())
	}
	saved := s.edit("Message to: "+strings.Join(names, ", "), d.text, func(text string) string {
		if store.Words(text) == 0 {
			return "The message is empty"
		}
		body := text
		if len(out)+len(cc) > 0 {
			if err := s.srv.mayMail(u, len(out)+len(cc)); err != nil {
				return err.Error()
			}
			err := s.srv.sendOut(letter{From: strings.ToLower(u.Name) + "@" + s.srv.Cfg().SMTPDomain, FromName: u.Name, To: out, CC: cc,
				Subject: d.subject, Text: strings.Join(plain(text, 10000), "\n")})
			if err != nil {
				return err.Error()
			}
			body += "\n\n-- \nAlso sent to: " + strings.Join(append(slices.Clone(out), cc...), ", ")
		}
		if len(notes) > 0 {
			if err := s.srv.sendNotes(u, notes, d.subject, text); err != nil {
				return err.Error()
			}
		}
		if len(to) > 0 {
			if err := db.SendMail(u, to, d.subject, body); err != nil {
				return failed(err)
			}
		}
		if d.answer != 0 {
			db.Replied(u.ID, d.answer)
		}
		log.Printf("MAIL from %s to %s", u.Name, plural(len(names), "recipient"))
		for _, o := range to {
			if o.ID != u.ID {
				s.srv.poke(o.ID, "New mail from "+u.Name)
			}
		}
		s.srv.DB.UpdateKarma(u)
		return ""
	})
	if !saved {
		return ""
	}
	return "Message sent"
}

// findUsers is the window with the list of users. It returns up to n names.
func (s *Session) findUsers(base *Panel, n int) []string {
	const size = 11
	search, page, msg := "", 0, "Selected: none"
	for {
		all, _ := s.srv.DB.Users(search, false)
		all = slices.DeleteFunc(all, func(u *store.User) bool { return u.System() })
		first, last, _ := pages(len(all), size, &page)
		p := base.Clone().Freeze()
		p.Box(3, 19, 18, 48, white)
		p.Text(4, 21, white, fmt.Sprintf("Select User (%d-%d of %d)", min(first+1, last), last, len(all)))
		p.Text(5, 21, blue, "Search:")
		input(p, "search", 5, 29, 12, search, turquoise)
		p.Text(6, 21, blue, "S Username Last Login")
		for i := first; i < last; i++ {
			u := all[i]
			input(p, "s"+strconv.Itoa(i-first), 7+i-first, 21, 1, "", green)
			when := "Never"
			if u.LastLogin > 0 {
				when = s.local(u.LastLogin).Format("02Jan06 15:04")
			}
			p.Text(7+i-first, 23, red, u.Name).Text(7+i-first, 32, blue, when)
		}
		p.Text(18, 21, yellow, msg).Text(19, 21, turquoise, "Mark+Enter=Select F3=Cancel F7=Up F8=Down")
		r := s.Show(p.CursorTo("search"))
		switch r.Key {
		case tn3270.F3:
			return nil
		case tn3270.F7:
			page--
			continue
		case tn3270.F8:
			page++
			continue
		}
		var out []string
		for i := first; i < last; i++ {
			if field(r, "s"+strconv.Itoa(i-first)) != "" {
				out = append(out, all[i].Name)
			}
		}
		if len(out) > n {
			msg = fmt.Sprintf("Mark no more than %d", n)
			continue
		}
		if len(out) > 0 {
			return out
		}
		if v := field(r, "search"); v != search {
			search, page = v, 0
		} else if i := first + r.Row - 7; r.Row >= 7 && i < last {
			return []string{all[i].Name}
		}
	}
}

// forward mails a message from outside on to another address.
func (s *Session) forward(m *store.Message) string {
	if !s.srv.mailEnabled() {
		return "External mail is not available: SendGrid is not configured"
	}
	msg := ""
	for {
		p := s.panel()
		title(p, "Forward Message")
		p.Text(3, 1, green, "Forward to this Internet address:")
		input(p, "to", 5, 3, 60, "", turquoise)
		message(p, msg)
		keys(p, blue, "F3=Cancel  Enter=Send")
		r := s.Show(p.CursorTo("to"))
		if r.Key == tn3270.F3 {
			return ""
		}
		to := field(r, "to")
		if !store.ValidEmail(to) {
			msg = "Not a valid address"
			continue
		}
		if err := s.srv.mayMail(s.User(), 1); err != nil {
			return err.Error()
		}
		err := s.srv.sendOut(letter{To: []string{to}, FromName: s.User().Name, Subject: "Fwd: " + m.Subject(), Text: "Original sender: " + m.External() + "\n\n" + m.Body()})
		if err != nil {
			return err.Error()
		}
		return "Forwarded to " + to
	}
}

func (s *Session) spamList() {
	db := s.srv.DB
	msg := ""
	t := &table{first: 4, keep: 3, sel: white}
	for {
		s.at("spam_list")
		l, err := db.SpamList(s.User().ID)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 1, yellow, fmt.Sprintf("Total blocked: %d", len(l))).Text(0, 26, white, "Spam Management - Blocked Senders").Text(0, 61, white, fmt.Sprintf("Page %d/%d", page, pages))
			p.Text(2, 1, green, "S").Text(2, 4, green, "Sender Email").Text(2, 38, green, "Count").Text(2, 45, green, "Blocked Date").Text(2, 61, green, "Last Dropped")
			rule(p, 3)
			p.Text(-2, 1, red, msg)
			keys(p, blue, "F3=Return  F7=Up  F8=Dwn  X=Unblock sender  ENTER=Process")
		}
		t.row = func(p *Panel, row, i int) {
			b := l[i]
			p.Text(row, 4, red, tn3270.Cut(b.Address, 33)).Text(row, 38, white, strconv.FormatInt(b.Count, 10)).Text(row, 45, blue, dayTime(s.local(b.Since)))
			if b.Last > 0 {
				p.Text(row, 61, blue, dayTime(s.local(b.Last)))
			}
		}
		r, marks, _ := s.table(t)
		msg = ""
		if r.Key == tn3270.F3 {
			return
		}
		for _, m := range marks {
			if m.ch != "X" {
				msg = "Type X to unblock a sender"
				continue
			}
			if err := db.Block(s.User().ID, l[m.i].Address, false); err != nil {
				msg = failed(err)
			} else {
				msg = "Unblocked: " + l[m.i].Address
			}
		}
	}
}

func (s *Session) purgeMail() {
	db := s.srv.DB
	days, inbox, sent, msg := "14", "X", "", ""
	counted := -1
	for {
		s.at("purge_mail")
		p := s.panel()
		p.Text(0, 26, red, "Purge Old Messages")
		p.Text(3, 4, white, "Purge affects your own view only; the other party keeps their copy.")
		p.Text(4, 4, red, "This action cannot be undone.")
		p.Text(8, 4, blue, "Delete messages older than:")
		p.Field("days", 8, 36, 4, days, green)
		p.Text(8, 41, blue, "days")
		p.Text(10, 4, blue, "Message type to purge:")
		p.Field("in", 10, 36, 1, inbox, green)
		p.Text(10, 38, blue, "Inbox messages")
		input(p, "out", 10, 54, 1, sent, green)
		p.Text(10, 56, blue, "Sent messages")
		k := "F3=Cancel  ENTER=Calculate Count"
		if counted >= 0 {
			p.Text(15, 4, red, fmt.Sprintf("%s will be deleted. Press F9 to delete.", plural(counted, "message")))
			k += "  F9=Purge"
		} else {
			p.Text(15, 4, blue, "Press ENTER to see how many messages will be affected.")
		}
		p.Text(20, 4, white, "FYI: You can save individual messages using F10 from the message view screen")
		message(p, msg)
		p.Text(-1, 2, blue, k)
		r := s.Show(p.CursorTo("days"))
		msg = ""
		if r.Key == tn3270.F3 {
			return
		}
		same := days == field(r, "days") && inbox == field(r, "in") && sent == field(r, "out")
		days, inbox, sent = field(r, "days"), field(r, "in"), field(r, "out")
		n, err := strconv.Atoi(days)
		if err != nil || n < 0 {
			msg, counted = "Type the number of days", -1
			continue
		}
		if inbox == "" && sent == "" {
			msg, counted = "Mark inbox messages, sent messages, or both", -1
			continue
		}
		before := store.Now() - store.Time(n)*86400
		id := s.User().ID
		switch {
		case r.Key == tn3270.F9 && counted >= 0 && same:
			total := int64(0)
			for _, x := range []struct {
				on   string
				sent bool
			}{{inbox, false}, {sent, true}} {
				if x.on == "" {
					continue
				}
				k, err := db.PurgeMail(id, x.sent, before)
				if err != nil {
					msg = failed(err)
				}
				total += k
			}
			if msg == "" {
				msg = plural(int(total), "message") + " deleted"
			}
			counted = -1
		case r.Key == tn3270.KeyEnter || r.Key == tn3270.F9:
			counted = 0
			if inbox != "" {
				counted += db.CountMail(id, false, before)
			}
			if sent != "" {
				counted += db.CountMail(id, true, before)
			}
		}
	}
}

// mailCommand is MAIL with an optional recipient.
func (s *Session) mailCommand(arg string) {
	if arg == "" {
		s.mail()
		return
	}
	d := &draft{}
	if strings.Contains(arg, "@") {
		if !s.srv.mailEnabled() {
			s.menu.msg = "External mail is not available: SendGrid is not configured"
			return
		}
		d.external = arg
	} else {
		o, err := s.srv.DB.UserByName(arg)
		if err != nil {
			s.menu.msg = "Recipient not found: " + arg
			return
		}
		d.to[0] = o.Name
	}
	s.menu.note = s.compose(d)
}

// poke shows a line on the terminal of a user who is logged on.
func (s *Server) poke(user int64, text string) {
	for _, st := range s.Stations() {
		if u := st.User(); u != nil && u.ID == user {
			st.Notify(text)
			st.ring()
		}
	}
}
