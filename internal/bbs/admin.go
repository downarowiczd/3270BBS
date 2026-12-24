package bbs

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// allowed checks the authority again, as it may have been withdrawn.
func (s *Session) allowed(admin bool) bool {
	u, err := s.srv.DB.UserByID(s.User().ID)
	if err == nil && (u.Admin.On() || !admin && u.Mod.On()) {
		return true
	}
	s.menu.msg = "Access denied. Admin privileges required."
	if !admin {
		s.menu.msg = "Access denied. Admin or Moderator privileges required."
	}
	return false
}

// adminMenu shows the Admin Tasks screen.
func (s *Session) adminMenu() {
	msg, note := "", false
	opts := []option{
		{"6", "Users", "Manage user accounts", s.adminUsers}, {"7", "Topics", "Manage topics", s.adminTopics},
		{"8", "Posts", "Manage posts", s.adminPosts}, {"9", "Files", "Manage shared files", s.adminFiles},
		{"D", "DB Maint", "Database maintenance", s.adminDatabase}, {"P", "Performance", "DELTAMON performance monitor", s.deltamon},
		{"N", "NJE", "Manage NJE Lines", s.njeAdmin}, {"R", "Reports", "Posts that users have reported", s.reports},
	}
	for s.allowed(true) {
		s.at("admin")
		db := s.srv.DB
		p := s.panel()
		p.Text(0, 35, white, "Admin Tasks").Text(0, 78, green, strconv.Itoa(s.N))
		p.Text(2, 1, green, "Option ===>")
		input(p, "cmd", 2, 13, 42, "", turquoise)
		for i, o := range opts {
			p.Text(4+i, 1, white, o.key).Text(4+i, 4, turquoise, o.name).Text(4+i, 19, green, o.text)
		}
		c := db.TableCounts()
		p.Text(12, 1, turquoise, "Statistics")
		last, gone := "none", "none"
		if l, err := db.Activity("login", 1); err == nil && len(l) > 0 {
			last = fmt.Sprintf("%-7s %s", l[0].User, s.local(l[0].Created).Format("2006-01-02 15:04"))
		}
		if l, err := db.Users("", true); err == nil {
			var at store.Time
			for _, u := range l {
				if u.ClosedAt > at {
					at, gone = u.ClosedAt, u.Name
				}
			}
		}
		for i, x := range [][2]string{{"Users", strconv.Itoa(c["users"])}, {"Mail", strconv.Itoa(c["messages"])}, {"Topics", strconv.Itoa(c["topics"])},
			{"Posts", strconv.Itoa(c["posts"])}, {"Notes", strconv.Itoa(c["notes"])}, {"Logons/24h", strconv.Itoa(db.LogonsSince(0, store.Now()-86400))},
			{"Chat lines", strconv.Itoa(db.ChatLines(false))}, {"DM lines", strconv.Itoa(db.ChatLines(true))}, {"Last sign-on", last}, {"Last deleted", gone}} {
			col := 1 + i%2*39
			row := 13 + i/2
			if row > 16 {
				row++ // below the requests to the language models
			}
			p.Text(row, col, green, x[0]).Text(row, col+14, white, x[1])
		}
		p.Text(17, 1, green, "AI requests").Text(17, 15, white, strconv.FormatInt(s.srv.ai.requests(), 10))
		p.Text(17, 16+len(strconv.FormatInt(s.srv.ai.requests(), 10)), blue, "(since IPL)")
		p.Text(19, 1, green, "@ai chat").Text(20, 1, green, "@ai off for")
		state := ""
		if t := s.srv.ai.reason(); t != "" {
			p.Text(19, 15, red, "unavailable ("+t+")")
		} else {
			if state = "ON"; s.srv.ai.off.Load() {
				state = "OFF"
				p.Text(19, 19, yellow, "disabled by admin")
			} else {
				p.Text(19, 19, green, "enabled")
			}
			input(p, "bot", 19, 15, 3, state, turquoise)
		}
		p.Text(20, 15, white, someNames(s.srv.ai.names(), 62))
		if note {
			p.Text(-3, 1, turquoise, msg)
		} else {
			p.Text(-3, 1, red, msg)
		}
		keys(p, turquoise, "F1=Help  F3=Main Menu")
		r := s.Show(p.CursorTo("cmd"))
		msg, note = "", false
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.KeyEnter:
			v := strings.ToUpper(field(r, "cmd"))
			i := slices.IndexFunc(opts, func(o option) bool { return o.key == v })
			cmd := field(r, "cmd")
			if cmd != "" && cmd[0] != '/' {
				cmd = "/" + cmd
			}
			if want := strings.ToUpper(field(r, "bot")); want != "" && want != state {
				if want != "ON" && want != "OFF" {
					msg = "Enter ON or OFF"
					break
				}
				msg = s.srv.switchAI(want == "ON", s.User())
				note = true
			}
			if i >= 0 {
				opts[i].run()
			} else if t, ok := s.srv.aiCommand(cmd, s.User()); ok {
				msg, note = t, true
			} else if v != "" {
				msg, note = "Invalid option. Enter 6, 7, 8, 9, D, P, N, R, ai on|off [<user>] or ai status", false
			}
		}
		if s.leave {
			return
		}
	}
}

// someNames lists names as far as they fit in w columns.
func someNames(l []string, w int) string {
	if len(l) == 0 {
		return "nobody"
	}
	out := ""
	for i, n := range l {
		if i > 0 {
			n = ", " + n
		}
		more := fmt.Sprintf(" +%d more", len(l)-i)
		if room := w - len(out) - len(n); room < 0 || i < len(l)-1 && room < len(more) {
			return out + more
		}
		out += n
	}
	return out
}

// pageHead writes the heading that the management lists share.
func pageHead(p *Panel, name string, page, pages int) {
	p.Text(0, 1+max(0, (61-1-len(name))/2), red, name, reverse).Text(0, 61, white, fmt.Sprintf("Page %d/%d", page, pages))
}

// adminUsers is the User Management list.
func (s *Session) adminUsers() {
	search, closed, page, msg, note, under := "", false, 0, "", "", -1
	for s.allowed(true) {
		s.at("admin_users")
		l, err := s.srv.DB.Users(search, closed)
		if err != nil {
			msg = failed(err)
		}
		public := s.srv.DB.WithNote("PUBLIC")
		t := &table{n: len(l), first: 4, keep: 3, page: page, sel: turquoise, cursor: "search"}
		if closed {
			t.sel = 0
		}
		t.draw = func(p *Panel, at, count int) {
			head, total, last, foot, other := "User Management", "Total users", "Last Login", "D delete, E edit, P change password.", "Closed"
			if closed {
				head, total, last, foot, other = "Closed Accounts", "Closed accounts", "Closed On", "Closed accounts are read-only.", "Active"
			}
			if search != "" {
				head, total = "Users matching '"+tn3270.Cut(search, 11)+"'", "Matching"
			}
			pageHead(p, head, at, count)
			p.Text(0, 1, yellow, fmt.Sprintf("%s: %d", total, len(l)))
			p.Text(1, 1, blue, "Search:")
			input(p, "search", 1, 9, 41, search, turquoise)
			p.Text(2, 1, green, "S ID    Username   Email                        Adm/Mo AboutMe "+last)
			rule(p, 3)
			p.Text(-3, 1, white, foot)
			if msg != "" {
				p.Text(-2, 1, red, msg)
			} else {
				p.Text(-2, 1, green, note)
			}
			keys(p, blue, "F2=Top F3=Return F5=AboutUsr F7=Up F8=Down F10=Bottom ENTER=Search F12="+other)
		}
		t.row = func(p *Panel, row, i int) {
			u := l[i]
			role, c := "None", white
			switch {
			case u.Admin.On() && u.Mod.On():
				role, c = "Adm/Mo", yellow
			case u.Admin.On():
				role, c = "Adm", yellow
			case u.Mod.On():
				role, c = "Mod", yellow
			}
			at := u.LastLogin
			if closed {
				at = u.ClosedAt
			}
			when := "Never"
			if at != 0 {
				when = s.local(at).Format("2Jan06 15:04")
			}
			about, ac := "NO", white
			if public[u.ID] {
				about, ac = "YES", green
			}
			p.Text(row, 3, blue, strconv.FormatInt(u.ID, 10)).Text(row, 9, red, tn3270.Cut(u.Name, 10)).Text(row, 20, blue, tn3270.Cut(u.Email, 28)).
				Text(row, 49, c, role).Text(row, 56, ac, about).Text(row, 64, blue, fmt.Sprintf("%13s", when))
		}
		var r Response
		var marks []mark
		r, marks, under = s.table(t)
		page, msg, note = t.page, "", ""
		if v := field(r, "search"); v != search {
			search, page = v, 0
			if len(marks) > 0 {
				msg = "List changed while you typed - check your selection"
			}
			continue
		}
		switch r.Key {
		case tn3270.F2:
			page = 0
		case tn3270.F3:
			return
		case tn3270.F5:
			if under < 0 {
				msg = "Put the cursor on a user's row and press F5"
			} else if !s.aboutUser(l[under].Name) {
				msg = l[under].Name + " has no About Me."
			}
		case tn3270.F10:
			page = 1 << 20
		case tn3270.F12:
			closed, page, search = !closed, 0, ""
		case tn3270.KeyEnter:
			if len(marks) == 0 {
				break
			}
			kinds := map[string][]*store.User{}
			for _, m := range marks {
				kinds[m.ch] = append(kinds[m.ch], l[m.i])
			}
			d, e, w := kinds["D"], kinds["E"], kinds["P"]
			switch {
			case len(d)+len(e)+len(w) != len(marks) || len(d) > 0 && len(d) != len(marks):
				msg = "Invalid selection"
			case len(e) > 0 && len(w) > 0:
				msg = "Please select only one operation type at a time"
			case len(e) > 1:
				msg = "Please select only one user to edit"
			case len(w) > 1:
				msg = "Please select only one user to reset password"
			case len(e) == 1:
				note = s.editUser(e[0].ID)
			case len(w) == 1:
				note = s.resetPassword(e, w[0])
			case slices.ContainsFunc(d, func(u *store.User) bool { return u.ID == s.User().ID }):
				msg = "You cannot delete your own account"
			default:
				if i := slices.IndexFunc(d, (*store.User).System); i >= 0 {
					msg = "The " + d[i].Name + " system account cannot be deleted"
					break
				}
				var names []string
				for _, u := range d {
					names = append(names, u.Name)
				}
				if !s.confirmDelete(fmt.Sprintf("%d user(s)", len(d)), "", "Users to delete:", names) || !s.allowed(true) {
					break
				}
				for _, u := range d {
					if err := s.srv.closeAccount(u); err != nil {
						msg = "Error deleting user: " + err.Error()
						break
					}
					log.Printf("ACCOUNT %s CLOSED BY %s", u.Name, s.User().Name)
				}
				if msg == "" {
					note = fmt.Sprintf("%d user(s) deleted", len(d))
				}
			}
		}
	}
}

// closeAccount deletes what an account owns and ends its sessions.
func (s *Server) closeAccount(u *store.User) error {
	l, _ := s.DB.Pastes(u.ID)
	if err := s.DB.CloseAccount(u.ID); err != nil {
		return err
	}
	for _, p := range l {
		s.removePaste(p.ID)
	}
	s.dropSheets(u)
	for _, st := range s.Stations() {
		if o := st.User(); o != nil && o.ID == u.ID {
			st.Hangup()
		}
	}
	return nil
}

// confirmDelete asks before something is deleted for good.
func (s *Session) confirmDelete(what, warning, head string, items []string) bool {
	p := s.panel()
	title(p, "Confirm Delete")
	p.Text(3, 12, white, "Are you sure you want to delete "+what+"?")
	p.Text(5, 12, red, warning)
	p.Text(7, 12, blue, head)
	for i, t := range items {
		if i == 9 && len(items) > 10 {
			p.Text(8+i, 14, white, fmt.Sprintf("... and %d more", len(items)-i))
			break
		}
		p.Text(8+i, 14, white, "- "+tn3270.Ellipsis(t, 60))
	}
	p.Text(19, 12, yellow, "Press ENTER to confirm deletion, or F3 to cancel")
	keys(p, blue, "F3=Cancel    ENTER=Confirm Delete")
	p.Cursor(p.Rows-1, 1)
	return s.Show(p).Key == tn3270.KeyEnter
}

// adminUser is the Edit User Profile screen as the rolodex calls it.
func (s *Session) adminUser(id int64) { s.editUser(id) }

func (s *Session) editUser(id int64) string {
	msg := ""
	u, err := s.srv.DB.UserByID(id)
	if err != nil {
		return failed(err)
	}
	v := map[string]string{"name": u.Name, "email": u.Email, "city": u.City, "country": u.Country, "admin": yes(u.Admin.On()), "mod": yes(u.Mod.On()), "zone": u.TimeZone()}
	for s.allowed(true) {
		s.at("admin_user")
		p := s.panel()
		title(p, "Edit User Profile - Admin")
		p.Text(2, 1, blue, "User ID:").Text(2, 19, white, strconv.FormatInt(u.ID, 10))
		p.Text(3, 1, blue, "Username:")
		if len(u.Name) > 7 {
			p.Text(3, 19, white, u.Name).Text(3, 32, blue, "(name longer than the field; cannot be changed here)")
		} else {
			input(p, "name", 3, 19, 7, v["name"], green)
		}
		p.Text(4, 1, blue, "Email:")
		input(p, "email", 4, 19, 50, v["email"], green)
		p.Text(5, 1, blue, "Password Hash:").Text(5, 19, white, tn3270.Cut(u.Hash, 30))
		p.Text(6, 1, blue, "New Password:")
		secret(p, "password", 6, 19, 22)
		p.Text(7, 1, blue, "City:")
		input(p, "city", 7, 19, 29, v["city"], green)
		p.Text(8, 1, blue, "Country:")
		input(p, "country", 8, 19, 29, v["country"], green)
		p.Text(9, 1, blue, "Admin (Y/N):")
		input(p, "admin", 9, 19, 1, v["admin"], green)
		p.Text(9, 45, blue, "Moderator (Y/N):")
		input(p, "mod", 9, 63, 1, v["mod"], green)
		p.Text(10, 1, blue, "Time Zone:")
		input(p, "zone", 10, 19, 30, v["zone"], green)
		p.Text(13, 1, turquoise, "Press Enter to save, F3 to cancel. Leave New Password blank to keep current.")
		message(p, msg)
		keys(p, blue, "F1=Help    F3=Cancel    ENTER=Save Changes")
		r := s.Show(p.CursorTo("password"))
		msg = ""
		for k := range v {
			if x, ok := r.Values[k]; ok {
				v[k] = strings.TrimSpace(x)
			}
		}
		switch r.Key {
		case tn3270.F1:
			s.help()
			continue
		case tn3270.F3:
			return ""
		case tn3270.KeyEnter:
		default:
			continue
		}
		n := *u
		note := ""
		if v["name"] != u.Name {
			if err := store.CheckUsername(v["name"]); err != nil {
				msg = err.Error()
				continue
			}
			if !strings.EqualFold(v["name"], u.Name) && s.srv.DB.NameTaken(v["name"]) {
				msg = "Username already exists"
				continue
			}
			n.Name = v["name"]
		}
		if v["email"] != u.Email && !store.ValidEmail(v["email"]) || v["email"] == "" {
			msg = "Invalid email address"
			continue
		}
		n.Email, n.City = v["email"], v["city"]
		if c, err := country(v["country"]); err != nil {
			n.Country, note = v["country"], ". "+err.Error()
		} else {
			if c != v["country"] {
				note = ". Country saved as " + c
			}
			n.Country = c
		}
		admin, mod := strings.ToUpper(v["admin"]), strings.ToUpper(v["mod"])
		if !strings.Contains("YN", admin) || !strings.Contains("YN", mod) || admin == "" || mod == "" {
			msg = "Admin and Moderator must be Y or N"
			continue
		}
		if u.ID == s.User().ID && admin == "N" && u.Admin.On() {
			msg = "You cannot withdraw your own administrator authority"
			continue
		}
		n.Admin, n.Mod = store.B(admin == "Y"), store.B(mod == "Y")
		if _, err := time.LoadLocation(v["zone"]); err != nil || v["zone"] == "" {
			msg = "Unknown time zone. Use a name like America/New_York or UTC"
			continue
		}
		n.SetTimeZone(v["zone"])
		pw := strings.TrimRight(r.Values["password"], " ")
		if pw != "" {
			if err := store.CheckPassword(pw); err != nil {
				msg = err.Error()
				continue
			}
		}
		err := s.srv.DB.SaveUser(&n)
		if err == nil && pw != "" {
			err = s.srv.DB.SetPassword(n.ID, pw)
			note = " (password changed)" + note
		}
		if err != nil {
			msg = failed(err)
			continue
		}
		log.Printf("ACCOUNT %s CHANGED BY %s", n.Name, s.User().Name)
		s.srv.reload(n.ID)
		return n.Name + " updated" + note
	}
	return ""
}

// reload gives the terminals of a user the changed account.
func (s *Server) reload(id int64) {
	for _, st := range s.Stations() {
		if o := st.User(); o != nil && o.ID == id {
			if u, err := s.DB.UserByID(id); err == nil {
				u.LastLogin = o.LastLogin
				st.user.Store(u)
			}
		}
	}
}

func (s *Session) resetPassword(_ []*store.User, u *store.User) string {
	msg := ""
	for s.allowed(true) {
		p := s.panel()
		title(p, "Reset Password")
		hash := u.Hash
		if len(hash) > 48 {
			hash = hash[:45] + "..."
		}
		p.Text(3, 12, blue, "User:").Text(3, 34, red, u.Name)
		p.Text(4, 12, blue, "Current Hash:").Text(4, 30, white, tn3270.Cut(hash, 48))
		p.Text(6, 12, blue, "New Password:")
		secret(p, "new", 6, 34, 22)
		p.Text(7, 12, blue, "Confirm Password:")
		secret(p, "again", 7, 34, 22)
		message(p, msg)
		keys(p, blue, "F1=Help    F3=Cancel   ENTER=Save Password")
		r := s.Show(p.CursorTo("new"))
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
			continue
		case tn3270.F3:
			return ""
		case tn3270.KeyEnter:
		default:
			continue
		}
		pw, again := strings.TrimRight(r.Values["new"], " "), strings.TrimRight(r.Values["again"], " ")
		switch err := store.CheckPassword(pw); {
		case pw == "" || again == "":
			msg = "Both fields must be filled in"
		case pw != again:
			msg = "New passwords do not match. Please try again."
		case err != nil:
			msg = err.Error()
		default:
			if err := s.srv.DB.SetPassword(u.ID, pw); err != nil {
				msg = failed(err)
				continue
			}
			log.Printf("PASSWORD OF %s RESET BY %s", u.Name, s.User().Name)
			return "Password for " + u.Name + " is reset"
		}
	}
	return ""
}

// operation sorts the marks of a management list. single letters act on one
// entry only.
func operation(marks []mark, letters, single string, nouns map[string]string) (string, error) {
	op := ""
	for _, m := range marks {
		if !strings.Contains(letters, m.ch) {
			l := strings.Split(letters, "")
			return "", fmt.Errorf("Invalid selector '%s': use %s or %s", m.ch, strings.Join(l[:len(l)-1], ", "), l[len(l)-1])
		}
		if op != "" && op != m.ch {
			return "", errors.New("Please select only one operation type at a time")
		}
		op = m.ch
	}
	if len(marks) > 1 && strings.Contains(single, op) {
		return "", fmt.Errorf("Please select only one %s", nouns[op])
	}
	return op, nil
}

// adminTopics is the Topic Management list.
func (s *Session) adminTopics() {
	search, page, msg, note := "", 0, "", ""
	for s.allowed(false) {
		s.at("admin_topics")
		all, err := s.srv.DB.Topics(s.User(), 0, "")
		if err != nil {
			msg = failed(err)
		}
		var l []store.Topic
		for _, t := range all {
			if strings.Contains(strings.ToLower(t.Title), strings.ToLower(search)) {
				l = append(l, t)
			}
		}
		slices.SortStableFunc(l, func(a, b store.Topic) int { return int(b.ID - a.ID) })
		t := &table{n: len(l), first: 4, keep: 3, page: page, sel: turquoise, cursor: "s0"}
		t.draw = func(p *Panel, at, count int) {
			head := "Topic Management"
			if search != "" {
				head = "Topics matching '" + tn3270.Cut(search, 11) + "'"
			}
			pageHead(p, head, at, count)
			s.searchLine(p, search, msg, note, "D=delete E=edit V=view P=pin on/off L=lock on/off. Colors= G, R, Y, B, W")
			p.Text(2, 1, green, "S  Title                                      Creator   Posts  Views Created")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			c := white
			if x.Color != "" {
				c = colorOf(x.Color[0])
			}
			at := 4
			if f := flags(&x); f != "" {
				p.Text(row, 4, yellow, f)
				at += 5
			}
			p.Text(row, at, c, tn3270.Ellipsis(x.Title, 45-at)).Text(row, 47, red, x.Author).Text(row, 57, blue, strconv.Itoa(int(x.Posts))).
				Text(row, 64, blue, strconv.FormatInt(int64(x.Views), 10)).Text(row, 70, blue, s.day(x.Created))
		}
		r, marks, _ := s.table(t)
		page, msg, note = t.page, "", ""
		if done, again := s.searched(r, &search, &page); done {
			return
		} else if again || len(marks) == 0 {
			continue
		}
		op, err := operation(marks, "DEVPLGRYBW", "EV", map[string]string{"E": "topic to edit", "V": "topic to view"})
		if err != nil {
			msg = err.Error()
			continue
		}
		var picked []*store.Topic
		var names []string
		for _, m := range marks {
			x, err := s.srv.DB.Topic(s.User(), l[m.i].ID)
			if err != nil {
				msg = "Access denied: topic is in a conference you cannot access"
				break
			}
			picked, names = append(picked, x), append(names, x.Title)
		}
		if msg != "" {
			continue
		}
		switch op {
		case "V":
			s.topicAt(picked[0], 0)
		case "E":
			if s.editTopic(picked[0]) {
				note = "Topic updated"
			}
		case "D":
			if !s.confirmDelete(fmt.Sprintf("%d topic(s)", len(names)), "This will permanently delete all posts in these topics!", "Topics to delete:", names) || !s.allowed(false) {
				continue
			}
			for _, x := range picked {
				if err := s.srv.DB.DeleteTopic(x.ID); err != nil {
					msg = failed(err)
					break
				}
				log.Printf("TOPIC %d DELETED BY %s", x.ID, s.User().Name)
			}
			note = fmt.Sprintf("%d topic(s) deleted", len(picked))
		case "P", "L":
			for _, x := range picked {
				if op == "P" {
					x.Pinned = 1 - x.Pinned
				} else {
					x.Locked = 1 - x.Locked
				}
				if err := s.srv.DB.FlagTopic(x.ID, x.Pinned.On(), x.Locked.On()); err != nil {
					msg = failed(err)
					break
				}
				log.Printf("TOPIC %d PINNED=%s LOCKED=%s BY %s", x.ID, yes(x.Pinned.On()), yes(x.Locked.On()), s.User().Name)
			}
			note = fmt.Sprintf("%d topic(s) changed", len(picked))
		default:
			color := map[string]string{"G": "green", "R": "red", "Y": "yellow", "B": "blue", "W": "white"}[op]
			for _, x := range picked {
				if err := s.srv.DB.ColorTopic(x.ID, color); err != nil {
					msg = failed(err)
				}
			}
			note = fmt.Sprintf("%d topic(s) set to %s", len(picked), color)
		}
	}
}

// searchLine draws what the topic and post lists have in common.
func (s *Session) searchLine(p *Panel, search, msg, note, help string) {
	p.Text(1, 1, turquoise, "Search:")
	input(p, "search", 1, 9, 29, search, green)
	rule(p, 3)
	p.Text(-3, 1, white, help)
	if msg != "" {
		p.Text(-2, 1, red, tn3270.Cut(msg, 78))
	} else {
		p.Text(-2, 1, green, note)
	}
	keys(p, blue, "F1=Help F3=Return F5=Refresh F7=Up F8=Down ENTER=Search/Process")
}

// searched handles the keys of these lists.
func (s *Session) searched(r Response, search *string, page *int) (done, again bool) {
	switch r.Key {
	case tn3270.F1:
		s.help()
		return false, true
	case tn3270.F3:
		return true, false
	case tn3270.KeyEnter:
	default:
		return false, true
	}
	if v := field(r, "search"); v != *search {
		*search, *page = v, 0
		return false, true
	}
	return false, false
}

// editTopic changes the title, the conference and the text of a topic.
func (s *Session) editTopic(t *store.Topic) bool {
	name, conf, msg := t.Title, t.ConfName, ""
	posts, err := s.srv.DB.Posts(t.ID)
	if err != nil || len(posts) == 0 {
		return false
	}
	for {
		s.at("admin_topic")
		p := s.panel()
		title(p, "Edit Topic")
		p.Text(3, 12, blue, "Topic ID:").Text(3, 30, white, strconv.FormatInt(t.ID, 10))
		p.Text(5, 12, blue, "Title:")
		input(p, "title", 5, 30, 45, name, green)
		p.Text(7, 12, blue, "Conference:")
		input(p, "conf", 7, 30, 18, conf, green)
		p.Text(9, 12, blue, "Creator:").Text(9, 30, red, t.Author)
		p.Text(11, 12, blue, "Created:").Text(11, 30, white, s.local(t.Created).Format("02 Jan 2006"))
		p.Text(13, 12, blue, "Posts:").Text(13, 30, white, strconv.Itoa(len(posts)))
		p.Text(18, 12, yellow, "Press Enter to edit content, or F3 to cancel; changes save together")
		message(p, msg)
		keys(p, blue, "F1=Help    F3=Cancel    F5=Select Conference        ENTER=Continue to Content")
		r := s.Show(p.CursorTo("title"))
		msg = ""
		name, conf = field(r, "title"), field(r, "conf")
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return false
		case tn3270.F5:
			if id := s.chooseConference("Select Conference"); id != 0 {
				if c, err := s.srv.DB.Conference(s.User(), id); err == nil {
					conf = c.Name
				}
			}
		case tn3270.KeyEnter:
			if name == "" {
				msg = "The title may not be blank"
				continue
			}
			all, err := s.srv.DB.AllConferences(s.User().ID)
			i := slices.IndexFunc(all, func(c store.Conference) bool { return strings.EqualFold(c.Name, conf) })
			switch {
			case err != nil:
				msg = failed(err)
				continue
			case i < 0:
				msg = "Conference '" + conf + "' does not exist"
				continue
			case !all[i].Allows(s.User()):
				msg = "Access denied: you cannot move a topic into that conference"
				continue
			}
			return s.edit("Edit Content for Topic: "+tn3270.Ellipsis(name, 30), posts[0].Content, func(text string) string {
				return failed(s.srv.DB.EditTopic(t.ID, all[i].ID, name, text))
			})
		}
	}
}

// adminPosts is the Post Management list.
func (s *Session) adminPosts() {
	search, page, msg, note := "", 0, "", ""
	for s.allowed(false) {
		s.at("admin_posts")
		l, err := s.srv.DB.AllPosts(search)
		if err != nil {
			msg = failed(err)
		}
		t := &table{n: len(l), first: 4, keep: 3, page: page, sel: turquoise, cursor: "s0"}
		t.draw = func(p *Panel, at, count int) {
			head := "Post Management"
			if search != "" {
				head = "Posts matching '" + tn3270.Cut(search, 11) + "'"
			}
			pageHead(p, head, at, count)
			s.searchLine(p, search, msg, note, "D=delete  E=edit  V=view post  T=view topic")
			p.Text(2, 1, green, "S ID     Topic Content                                      Author   Created")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			text := store.Preview(x.Content)
			if len([]rune(text)) > 44 {
				text = tn3270.Cut(text, 42) + ".."
			}
			p.Text(row, 3, white, strconv.FormatInt(x.ID, 10)).Text(row, 10, blue, fmt.Sprintf("#%d", x.Topic)).Text(row, 16, turquoise, text).
				Text(row, 61, red, x.Author).Text(row, 70, blue, s.day(x.Created))
		}
		r, marks, _ := s.table(t)
		page, msg, note = t.page, "", ""
		if done, again := s.searched(r, &search, &page); done {
			return
		} else if again || len(marks) == 0 {
			continue
		}
		op, err := operation(marks, "DEVT", "EVT", map[string]string{"E": "post to edit", "V": "post to view", "T": "topic to view"})
		if err != nil {
			msg = err.Error()
			continue
		}
		x := l[marks[0].i]
		topic, err := s.srv.DB.Topic(s.User(), x.Topic)
		switch op {
		case "V", "T":
			if err != nil {
				msg = "Topic not found or access denied"
				break
			}
			post := x.ID
			if op == "T" {
				post = 0
			}
			s.topicAt(topic, post)
		case "E":
			name := ""
			if err == nil {
				name = topic.Title
			}
			if s.edit(fmt.Sprintf("Edit Post #%d in Topic: %s", x.ID, tn3270.Ellipsis(name, 27)), x.Content, func(text string) string {
				return failed(s.srv.DB.ModEditPost(x.ID, text))
			}) {
				note = "Post updated"
			}
		case "D":
			var names []string
			for _, m := range marks {
				names = append(names, store.Preview(l[m.i].Content))
			}
			if !s.confirmDelete(fmt.Sprintf("%d post(s)", len(marks)), "", "Posts to delete:", names) || !s.allowed(false) {
				continue
			}
			n := 0
			for _, m := range marks {
				if err := s.srv.DB.DeletePost(l[m.i].ID); err != nil {
					msg = "Delete failed: " + err.Error()
					break
				}
				n++
				log.Printf("POST %d DELETED BY %s", l[m.i].ID, s.User().Name)
			}
			if msg == "" {
				note = fmt.Sprintf("%d post(s) deleted", n)
			}
		}
	}
}

// adminConferences is the Conference Administration list.
func (s *Session) adminConferences() {
	page, msg, note := 0, "", ""
	yn := func(b store.Bool) string { return yes(b.On()) }
	for s.allowed(false) {
		s.at("admin_conferences")
		l, err := s.srv.DB.AllConferences(s.User().ID)
		if err != nil {
			msg = failed(err)
		}
		t := &table{n: len(l), first: 4, keep: 3, page: page, sel: turquoise}
		t.draw = func(p *Panel, at, count int) {
			p.Text(0, 23, white, "Conference Administration").Text(0, 61, blue, fmt.Sprintf("Page %d of %d", at, count))
			p.Text(1, 3, blue, fmt.Sprintf("Total conferences: %d", len(l)))
			p.Text(2, 1, green, "S Conference Name             Description                    A M Banned Users")
			rule(p, 3)
			if msg != "" {
				p.Text(-2, 1, red, tn3270.Cut(msg, 78))
			} else {
				p.Text(-2, 1, green, tn3270.Cut(note, 78))
			}
			keys(p, blue, "F1=Help F3=Return  F5=CreateConf  F7=Prev  F8=Next  E=EditConf  D=DelConf")
		}
		t.row = func(p *Panel, row, i int) {
			c := l[i]
			ban := c.Banned
			if ban == "" {
				ban = "(none)"
			}
			p.Text(row, 3, turquoise, c.Name).Text(row, 31, green, tn3270.Ellipsis(c.Description, 29)).Text(row, 62, yellow, yn(c.AdminOnly)).
				Text(row, 64, yellow, yn(c.ModOnly)).Text(row, 66, red, tn3270.Ellipsis(ban, 13))
		}
		r, marks, _ := s.table(t)
		page, msg, note = t.page, "", ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 44, green, "|WConference Administration - Help", "", "Function Keys:", "   F3 = Return to previous screen", "   F5 = Create new conference",
				"   F7 = Previous page", "   F8 = Next page", "   F9 = Confirm deletion", "", "Line Commands:", "   E  = Edit conference", "   D  = Delete conference",
				"        (type in selector column)", "", "   Press ENTER to close this help")
		case tn3270.F3:
			return
		case tn3270.F5:
			note = s.editConference(store.Conference{})
		case tn3270.KeyEnter:
			if len(marks) == 0 {
				break
			}
			op, err := operation(marks, "DE", "DE", map[string]string{"D": "conference to delete", "E": "conference to edit"})
			if err != nil {
				msg = err.Error()
				break
			}
			c := l[marks[0].i]
			if op == "E" {
				note = s.editConference(c)
				break
			}
			i := slices.IndexFunc(l, func(c store.Conference) bool { return strings.EqualFold(c.Name, "General") })
			if i < 0 || strings.EqualFold(c.Name, "General") {
				msg = "Cannot delete the General conference."
				break
			}
			if s.tell(s.frozen(t), 52, yellow, "   Delete conference: "+c.Name, "", "   All topics will be reassigned to General.", "",
				"   Press F9 to confirm deletion.", "   Press any other key to cancel.").Key != tn3270.F9 || !s.allowed(false) {
				break
			}
			if err := s.srv.DB.DeleteConference(c.ID, l[i].ID); err != nil {
				msg = failed(err)
				break
			}
			log.Printf("CONFERENCE %s DELETED BY %s", c.Name, s.User().Name)
			note = fmt.Sprintf("Conference '%s' deleted. %d topics moved to General", c.Name, c.Topics)
			if c.Topics == 0 {
				note = "Conference '" + c.Name + "' deleted successfully (no topics to move)"
			}
		}
	}
}

var confName = regexp.MustCompile(`^[A-Za-z0-9 _.\-$&#()"':{}|/]+$`)

// editConference creates a conference or changes one.
func (s *Session) editConference(c store.Conference) string {
	old, admin := c.Name, s.User().Admin.On()
	v := map[string]string{"name": c.Name, "admin": yes(c.AdminOnly.On()), "mod": yes(c.ModOnly.On())}
	split := func(prefix, t string) {
		r := []rune(t)
		for i := range 3 {
			n := min(len(r), 78)
			v[prefix+strconv.Itoa(i)] = string(r[:n])
			r = r[n:]
		}
	}
	split("d", c.Description)
	split("b", c.Banned)
	msg := ""
	for {
		p := s.panel()
		head, key := "Create Conference", "ENTER=Create Conference"
		if c.ID != 0 {
			head, key = "Edit Conference", "ENTER=Save Changes"
		}
		p.Text(0, 28, white, head)
		p.Text(2, 1, blue, "Conference Name:")
		input(p, "name", 2, 19, 18, v["name"], green)
		p.Text(4, 1, blue, "Description (3 rows, max 239 chars):")
		p.Text(9, 1, blue, "Admin Only (Y/N):")
		if admin {
			input(p, "admin", 9, 27, 1, v["admin"], green)
		} else {
			p.Text(9, 27, white, v["admin"]).Text(9, 31, blue, "(administrators only)")
		}
		p.Text(10, 1, blue, "Moderator Only (Y/N):")
		input(p, "mod", 10, 27, 1, v["mod"], green)
		p.Text(12, 1, blue, "Banned Users (comma-separated, max 239 chars):")
		for i := range 3 {
			n := strconv.Itoa(i)
			input(p, "d"+n, 5+i, 1, 78, v["d"+n], green)
			input(p, "b"+n, 13+i, 1, 78, v["b"+n], green)
		}
		message(p, msg)
		keys(p, blue, "F3=Cancel    "+key)
		r := s.Show(p.CursorTo("name"))
		for k := range v {
			if x, ok := r.Values[k]; ok {
				v[k] = strings.TrimRight(x, " ")
			}
		}
		if r.Key == tn3270.F3 {
			return ""
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		var bad []string
		join := func(prefix, sep string) string {
			return strings.Trim(strings.Join(strings.Fields(v[prefix+"0"]+sep+v[prefix+"1"]+sep+v[prefix+"2"]), " "), " ,")
		}
		c.Name, c.Description = strings.TrimSpace(v["name"]), join("d", " ")
		switch {
		case c.Name == "":
			bad = append(bad, "Conference name cannot be empty")
		case !confName.MatchString(c.Name):
			bad = append(bad, "Conference name contains invalid characters")
		case strings.EqualFold(old, "General") && c.Name != old:
			bad = append(bad, "The General conference cannot be renamed")
		}
		if len(c.Description) > 239 {
			bad = append(bad, "Description too long (max 239 characters)")
		}
		var ban []string
		for _, n := range strings.Split(join("b", " "), ",") {
			if n = strings.TrimSpace(n); len(n) > 20 {
				bad = append(bad, "Username '"+n+"' too long (max 20 chars)")
			} else if n != "" {
				ban = append(ban, n)
			}
		}
		if len(ban) > 50 {
			bad = append(bad, "too many banned users (max 50)")
		}
		if c.Banned = strings.Join(ban, ","); len(c.Banned) > 239 {
			bad = append(bad, "Banned users list too long (max 239 characters)")
		}
		mod := strings.ToUpper(v["mod"])
		if !strings.Contains("YN", mod) {
			bad = append(bad, "Moderator Only must be Y or N")
		}
		c.ModOnly = store.B(mod == "Y")
		if admin {
			c.AdminOnly = store.B(isYes(v["admin"]))
		}
		all, _ := s.srv.DB.AllConferences(s.User().ID)
		if slices.ContainsFunc(all, func(o store.Conference) bool { return o.ID != c.ID && strings.EqualFold(o.Name, c.Name) }) {
			bad = append(bad, "A conference with this name already exists")
		}
		if msg = strings.Join(bad, "; "); msg != "" {
			continue
		}
		if err := s.srv.DB.SaveConference(c); err != nil {
			msg = failed(err)
			continue
		}
		verb := "created"
		if c.ID != 0 {
			verb = "updated"
		}
		log.Printf("CONFERENCE %s %s BY %s", c.Name, verb, s.User().Name)
		return "Conference '" + c.Name + "' " + verb + " successfully"
	}
}

// adminDatabase is the DB Maint screen.
func (s *Session) adminDatabase() {
	msg, note := "", ""
	type task struct {
		name, text string
		table      string // rows dated before a day are deleted
		what, op   string
	}
	tasks := []task{{"Trim Activity", "Prune oldest N% of activity rows", "activity", "activity rows", ""},
		{"Trim Mail", "Delete mail dated before a date", "messages", "mail messages", ""}, {"Trim Chat", "Delete chat messages before a date", "chat", "chat messages", ""},
		{"Trim One-Liners", "Delete wall messages before a date", "oneliners", "one-liners", ""}, {"Trim Marketplace", "Delete listings before a date", "market", "listings", ""},
		{"Purge Orphans", "Remove rows for deleted users", "", "rows", "ORPHANS"}, {"Analyze", "Refresh planner stats", "", "", "ANALYZE"},
		{"Re-index", "Recreate all indices", "", "", "REINDEX"}, {"Vacuum", "Reclaim freed space", "", "", "VACUUM"},
		{"Integrity Check", "Verify pages/indices (read-only)", "", "", "CHECK"},
		{"Backup", "Write a copy of the database", "", "", "BACKUP"}}
	db := s.srv.DB
	for s.allowed(true) {
		s.at("admin_database")
		p := s.panel()
		p.Text(0, 25, red, "3270BBS - Database Maintenance", reverse).Text(0, 62, turquoise, "DB: "+db.Label())
		p.Text(1, 1, green, "Option ===>")
		input(p, "cmd", 1, 13, 2, "", turquoise)
		p.Text(2, 1, yellow, strings.Repeat("*", 78))
		for i, x := range db.Facts() {
			row, col := 3+i/2, 1+i%2*40
			p.Text(row, col, green, x[0]).Text(row, col+22, white, tn3270.Cut(x[1], 17))
		}
		p.Text(8, 1, yellow, tn3270.Cut("** Pool: "+db.Pool()+" "+strings.Repeat("*", 78), 78))
		for i, t := range tasks {
			row := 9 + i
			if i >= 5 {
				row++
			}
			if i >= 6 {
				row++
			}
			p.Text(row, 1, white, fmt.Sprintf("%2d", i+1)).Text(row, 4, turquoise, t.name).Text(row, 27, green, t.text)
		}
		message(p, "")
		if msg != "" {
			p.Text(-2, 1, red, msg)
		} else {
			p.Text(-2, 1, green, note)
		}
		keys(p, blue, "F3=Return")
		r := s.Show(p.CursorTo("cmd"))
		msg, note = "", ""
		if r.Key == tn3270.F3 {
			return
		}
		v := field(r, "cmd")
		if r.Key != tn3270.KeyEnter || v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > len(tasks) {
			msg = "Invalid option. Choose 1-11."
			continue
		}
		t := tasks[n-1]
		ask := func(head, text, foot string, length int) (string, bool) {
			bad := ""
			for {
				q := p.Clone()
				q.Freeze()
				popup(q, 6, 11, 58, yellow, "|W"+head, "", text, "", "|R"+bad, "", foot)
				input(q, "v", 10, 13, length, "", white)
				if bad != "" {
					q.Text(11, 13, red, bad)
				}
				r := s.Show(q.CursorTo("v"))
				v := field(r, "v")
				if r.Key != tn3270.KeyEnter {
					return "", false
				}
				if length == 1 || length == 3 {
					return v, true
				}
				if length == 2 {
					if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 100 {
						return v, true
					}
					bad = "Enter an integer between 1 and 99."
					continue
				}
				if _, err := time.Parse("2006-01-02", v); err == nil {
					return v, true
				}
				bad = "Use YYYY-MM-DD (e.g. 2024-01-31)."
			}
		}
		var run func() (string, error)
		question := t.name + " will be performed now."
		switch {
		case n == 1:
			v, ok := ask("Trim Activity Table", "Percentage of the oldest rows to delete (1-99):", "Rows of the last 8 days are always kept. F3 cancels.", 2)
			if !ok {
				note = "Cancelled"
				continue
			}
			percent, _ := strconv.Atoi(v)
			before, count := db.OldestActivity(percent, store.Now()-8*86400)
			question = fmt.Sprintf("Will delete %d activity rows.", count)
			run = func() (string, error) {
				k, err := db.TrimActivity(before)
				return fmt.Sprintf("%d rows deleted.", k), err
			}
		case t.table != "":
			v, ok := ask(t.name+" Table", "Delete "+t.what+" older than (YYYY-MM-DD):", "Everything dated before this date is removed. F3 cancels.", 10)
			if !ok {
				note = "Cancelled"
				continue
			}
			day, _ := time.ParseInLocation("2006-01-02", v, s.User().Location())
			before := store.Time(day.Unix())
			question = fmt.Sprintf("Will delete %d %s dated before %s.", db.CountBefore(t.table, before), t.what, v)
			run = func() (string, error) {
				k, err := db.TrimTable(t.table, before)
				return fmt.Sprintf("%d %s deleted.", k, t.what), err
			}
		case t.op == "ORPHANS":
			question = fmt.Sprintf("Will delete %d rows of users who no longer exist.", db.Orphans())
			run = func() (string, error) {
				k, err := db.PurgeOrphans()
				return fmt.Sprintf("%d rows deleted.", k), err
			}
		case t.op == "CHECK":
			run = func() (string, error) {
				return "No problems found. Pages and indices are consistent.", db.Integrity()
			}
		case t.op == "BACKUP":
			question = "Will write to " + tn3270.Cut(s.srv.Cfg().BackupDir, 38) + "."
			run = s.srv.backup
		default:
			run = func() (string, error) { return "The operation is complete.", db.Maintain(t.op) }
		}
		if v, ok := ask("Confirm "+t.name, question, "Anything other than Y cancels. F3 also cancels.", 3); !ok || !isYes(v) || !s.allowed(true) {
			note = "Cancelled"
			continue
		}
		start := time.Now()
		result, err := run()
		head := t.name + " Complete"
		if err != nil {
			log.Printf("DB MAINT %s FAILED: %v", t.name, err)
			head, result = t.name+" Failed", "|R"+tn3270.Cut(err.Error(), 52)
		}
		log.Printf("DB MAINT: %s BY %s IN %v", t.name, s.User().Name, time.Since(start).Round(time.Millisecond))
		popup(p.Freeze(), 6, 11, 58, yellow, "|W"+head, "", result, "", "", "", "Press Enter to return.")
		s.Show(p)
	}
}
