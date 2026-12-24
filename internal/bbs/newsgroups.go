package bbs

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/federated"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	noNews     = "Newsgroups feature not available"
	modsOnly   = "Administrators and moderators only"
	descFields = 3
	descWidth  = 77
)

// newsState is what the user has subscribed to and read.
func (s *Session) newsState() (store.NewsMail, federated.Visits) {
	m, err := s.srv.DB.NewsMail(s.User().ID)
	if err != nil {
		log.Printf("Error getting user newsgroup data: %v", err)
	}
	var v federated.Visits
	if err := json.Unmarshal([]byte(m.Data), &v); err != nil && m.Data != "" {
		log.Printf("Error getting user newsgroup data: %v", err)
	}
	return m, v
}

func (s *Session) saveVisits(change func(*federated.Visits)) {
	_, v := s.newsState()
	change(&v)
	b, err := json.Marshal(v)
	if err == nil {
		err = s.srv.DB.SetNewsData(s.User().ID, string(b))
	}
	if err != nil {
		log.Printf("Error saving user newsgroup data: %v", err)
	}
}

func (s *Session) newsDay(t time.Time) string {
	return s.local(store.Time(t.Unix())).Format("02Jan06")
}

// newsHead writes the lines above a list.
func newsHead(p *Panel, sel, cols string, page, pages int) {
	p.Text(1, 1, pink, sel)
	rule(p, 2)
	p.Text(3, 1, blue, cols)
	dashes(p, 4, blue)
	if pages > 1 {
		p.Text(0, 67, blue, fmt.Sprintf("Page %d/%d", page, pages))
	}
}

func failedTo(what string, err error) string { return tn3270.Cut(what+" failed: "+err.Error(), 78) }

// newsgroups is the list of the newsgroups.
func (s *Session) newsgroups() {
	n := s.srv.news
	if n == nil {
		s.menu.msg = noNews
		return
	}
	msg := ""
	t := &table{first: 5, keep: 3, sel: green}
	for !s.leave {
		s.at("newsgroups")
		mod := s.User().IsMod()
		l, err := n.Groups()
		if err != nil {
			log.Printf("Newsgroups: %v", err)
			msg = "Failed to load newsgroups"
		}
		settings, v := s.newsState()
		mail := s.srv.mailEnabled()
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 27, blue, "Federated Newsgroups")
			sel := "S: S=Subscribe  U=Unsubscribe  V=View     -    *=Subscribed"
			if mod {
				sel = "S: S=Subscribe  U=Unsubscribe  V=View  E=Edit  D=Delete  -  *=Subscribed"
			}
			newsHead(p, sel, "S *  Newsgroup      Description                     LastAct  Subjs  Sub#  New", page, pages)
			if mail {
				on, mode := "N", "D"
				if settings.On == "yes" {
					on = "Y"
				}
				if settings.Mode == "all" {
					mode = "A"
				}
				p.Text(-3, 1, green, "Email updates:")
				input(p, "mail", -3, 16, 1, on, red)
				p.Text(-3, 21, green, "Mode: All/Daily Summary")
				input(p, "mode", -3, 47, 1, mode, red)
				p.Text(-3, 51, turquoise, "(All sends daily for now)")
				p.Text(-2, 1, red, msg)
			} else {
				p.Text(-3, 1, red, msg)
			}
			k := "F3=Back  F6=About  F7=Up  F8=Down"
			if mod {
				k = "F3=Back  F5=Create  F6=About  F7=Up  F8=Down"
			}
			keys(p, blue, k)
		}
		t.row = func(p *Panel, row, i int) {
			g := l[i]
			c, act := turquoise, "Never"
			if g.Activity.Valid {
				act = s.newsDay(g.Activity.Time)
			}
			if slices.Contains(v.Subscribed, g.Name) {
				p.Text(row, 3, green, "*")
				if g.Activity.Valid && !federated.Seen(v.Groups, g.Name, g.Activity.Time) {
					c = pink
					p.Text(row, 76, pink, "NEW")
				}
			}
			p.Text(row, 6, c, tn3270.Cut(g.Name, 14)).Text(row, 21, white, tn3270.Ellipsis(g.Description, 32)).Text(row, 54, yellow, act).
				Text(row, 62, yellow, fmt.Sprintf("%5d", g.Subjects)).Text(row, 68, green, fmt.Sprintf("%5d", g.Subscribers))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.F5:
			if !mod {
				msg = modsOnly
				break
			}
			msg = s.editGroup(federated.Group{})
		case tn3270.F6:
			if under >= 0 {
				s.groupInfo(t.last, l[under])
			}
		case tn3270.F22:
			if under < 0 {
				msg = noCopy
				break
			}
			msg = s.copyLink("group", l[under].Name, l[under].ID)
		case tn3270.KeyEnter:
			if mail {
				on, mode := "no", "daily"
				if isYes(field(r, "mail")) {
					on = "yes"
				}
				if strings.EqualFold(field(r, "mode"), "A") {
					mode = "all"
				}
				if on != settings.On || mode != settings.Mode {
					if err := s.srv.DB.SetNewsMail(s.User().ID, on, mode); err != nil {
						msg = failed(err)
					} else {
						msg = "Email updates: " + on
						if on == "yes" && s.User().Email == "" {
							msg = "No email address in your profile"
						}
					}
				}
			}
			for _, m := range marks {
				if msg = s.newsSelect(l[m.i], m.ch, mod); s.leave {
					return
				}
			}
		}
	}
}

// newsSelect runs the letter in front of a newsgroup.
func (s *Session) newsSelect(g federated.Group, ch string, mod bool) string {
	n, u := s.srv.news, s.User()
	switch {
	case ch == "S" || ch == "U":
		if err := n.Subscribe(g.ID, u.Name, ch == "S"); err != nil {
			return failedTo(map[string]string{"S": "Subscribe", "U": "Unsubscribe"}[ch], err)
		}
		s.saveVisits(func(v *federated.Visits) {
			v.Subscribed = slices.DeleteFunc(v.Subscribed, func(x string) bool { return x == g.Name })
			if ch == "S" {
				v.Subscribed = append(v.Subscribed, g.Name)
			}
		})
	case ch == "V" || ch == "R":
		return s.subjects(g.ID)
	case (ch == "E" || ch == "D") && !mod:
		return modsOnly
	case ch == "E":
		return s.editGroup(g)
	case ch == "D":
		if !s.confirmNews("NEWSGROUP", "Delete newsgroup: "+g.Name, "This will delete ALL subjects and posts!") {
			return ""
		}
		if err := n.DeleteGroup(g.ID); err != nil {
			return failedTo("Delete", err)
		}
		log.Printf("NEWSGROUPS: %s DELETED BY %s", g.Name, u.Name)
		return fmt.Sprintf("Newsgroup '%s' deleted", g.Name)
	case mod:
		return "Invalid operation (S/U/V/E/D)"
	default:
		return "Invalid operation (S/U/V)"
	}
	return ""
}

// confirmNews asks before something is deleted on every system.
func (s *Session) confirmNews(kind, what, warning string) bool {
	p := s.panel()
	p.Text(0, 26, red, "DELETE "+kind+" - CONFIRM")
	p.Text(5, 11, white, tn3270.Cut(what, 67)).Text(7, 11, red, warning)
	p.Text(9, 11, yellow, "Press F10 to CONFIRM deletion").Text(10, 11, green, "Press F3 to CANCEL")
	keys(p, blue, "F3=Cancel  F10=DELETE")
	p.Cursor(p.Rows-1, 1)
	return s.Show(p).Key == tn3270.F10 && s.User().IsMod()
}

// infoWindow shows the data of a newsgroup or a subject over the list.
func (s *Session) infoWindow(base *Panel, head string, rows [][2]string) {
	l := []string{"|T" + head, ""}
	for range rows {
		l = append(l, "")
	}
	p := base.Clone().Freeze()
	popup(p, 7, 11, 60, green, append(l, "", "|YPress F6 or any key to close")...)
	for i, r := range rows {
		c := white
		if _, err := strconv.Atoi(strings.TrimSpace(strings.Split(r[1], "/")[0])); err == nil {
			c = yellow
		}
		p.Text(10+i, 15, green, r[0]).Text(10+i, 36, c, tn3270.Cut(r[1], 33))
	}
	s.Show(p)
}

func (s *Session) dayOr(t time.Time, ok bool) string {
	if !ok {
		return "Never"
	}
	return s.newsDay(t)
}

func (s *Session) groupInfo(base *Panel, g federated.Group) {
	s.infoWindow(base, "Newsgroup Information", [][2]string{{"Name. . . . . . . :", g.Name}, {"Description . . . :", g.Description},
		{"Created . . . . . :", s.newsDay(g.Created) + " by " + g.By.String()}, {"Subjects. . . . . :", strconv.Itoa(g.Subjects)},
		{"Posts . . . . . . :", strconv.Itoa(s.srv.news.PostCount(g.ID))}, {"Last Subject. . . :", s.dayOr(g.LastSubject.Time, g.LastSubject.Valid)},
		{"Last Post . . . . :", s.dayOr(g.Activity.Time, g.Activity.Valid)}})
}

func (s *Session) subjectInfo(base *Panel, x federated.Subject) {
	last := "N/A"
	if x.LastPost.Valid {
		last = s.newsDay(x.LastPost.Time) + " by " + x.LastBy().String()
	}
	s.infoWindow(base, "Subject Information", [][2]string{{"Title . . . . . . :", x.Title}, {"Created . . . . . :", s.newsDay(x.Created) + " by " + x.By.String()},
		{"Posts . . . . . . :", strconv.Itoa(x.Posts)}, {"Last Post . . . . :", last},
		{"Views/Likes/Dislikes", fmt.Sprintf("%d / %d / %d", x.Views, x.Likes, x.Dislike)}})
}

// editGroup is the form of a newsgroup; g.ID 0 creates one.
func (s *Session) editGroup(g federated.Group) string {
	msg, cursor := "", "name"
	desc := []rune(g.Description)
	for {
		s.at("newsgroups")
		p := s.panel()
		k := "F3=Cancel  F10=Save"
		if g.ID == 0 {
			p.Text(0, 29, blue, "Create Newsgroup")
			k = "F3=Cancel F10=Accept"
		} else {
			p.Text(0, 29, blue, "Edit Newsgroup")
		}
		p.Text(1, 1, yellow, "Administrators and moderators only")
		p.Text(3, 1, white, "Name (3-21 chars, alphanumeric+dots/hyphens):")
		input(p, "name", 4, 6, 21, g.Name, green)
		p.Text(6, 1, white, fmt.Sprintf("Description (optional, max %d chars):", descFields*descWidth))
		for i := range descFields {
			a, b := min(len(desc), i*descWidth), min(len(desc), (i+1)*descWidth)
			input(p, "desc"+strconv.Itoa(i), 7+i, 1, descWidth, string(desc[a:b]), green)
		}
		p.Text(-3, 1, red, msg)
		keys(p, blue, k)
		r := s.Show(p.CursorTo(cursor))
		if r.Key == tn3270.F3 {
			return ""
		}
		g.Name = field(r, "name")
		text := ""
		for i := range descFields {
			text += tn3270.Fit(r.Values["desc"+strconv.Itoa(i)], descWidth)
		}
		desc = []rune(strings.TrimRight(text, " "))
		g.Description = string(desc)
		msg, cursor = "", "name"
		if r.Key != tn3270.F10 && r.Key != tn3270.KeyEnter {
			continue
		}
		if g.Name == "" {
			msg = "Name is required"
			continue
		}
		if r.Key != tn3270.F10 {
			continue
		}
		if !s.User().IsMod() {
			return modsOnly
		}
		if err := s.srv.news.SaveGroup(g, s.User().Name); err != nil {
			if msg = err.Error(); g.ID == 0 {
				msg = tn3270.Cut("Failed to create newsgroup: "+msg, 78)
			} else {
				msg = tn3270.Cut("Failed to update: "+msg, 78)
			}
			continue
		}
		if g.ID == 0 {
			log.Printf("NEWSGROUPS: %s CREATED BY %s", g.Name, s.User().Name)
			return fmt.Sprintf("Newsgroup '%s' created", g.Name)
		}
		return fmt.Sprintf("Newsgroup '%s' updated", g.Name)
	}
}

func goneOr(what string, err error) string {
	if errors.Is(err, federated.ErrGone) {
		return noLink
	}
	log.Printf("Newsgroups: %v", err)
	return "Failed to load " + what
}

// subjects lists the subjects of a newsgroup.
func (s *Session) subjects(group int64) string {
	n := s.srv.news
	msg := ""
	t := &table{first: 5, keep: 3, sel: green}
	for !s.leave {
		s.at("newsgroups")
		mod := s.User().IsMod()
		g, err := n.Group(group)
		if err != nil {
			return goneOr("newsgroup", err)
		}
		l, err := n.Subjects(group)
		if err != nil {
			return goneOr("subjects", err)
		}
		_, v := s.newsState()
		s.saveVisits(func(v *federated.Visits) { v.VisitGroup(g.Name, time.Now()) })
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 29, white, "Newsgroup: ").Text(0, 40, turquoise, g.Name)
			sel := "Select: R=Read  N=New Subject"
			if mod {
				sel += "  E=Edit  D=Delete"
			}
			newsHead(p, sel, "Sel  Subject                   User@BBS         Last Post  Posts  Views  +/-", page, pages)
			p.Text(-3, 1, red, msg)
			keys(p, blue, "F3=Back  F5=New  F6=About  F7=Up  F8=Down")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			last, c := "Never", turquoise
			if x.LastPost.Valid {
				last = s.newsDay(x.LastPost.Time)
				if !federated.Seen(v.Subjects, strconv.FormatInt(x.ID, 10), x.LastPost.Time) {
					c = pink
				}
			}
			p.Text(row, 6, c, tn3270.Ellipsis(x.Title, 25)).Text(row, 32, green, tn3270.Cut(x.By.String(), 18)).Text(row, 51, yellow, last).
				Text(row, 61, yellow, fmt.Sprintf("%4d", x.Posts)).Text(row, 68, yellow, fmt.Sprintf("%4d", x.Views)).Text(row, 74, green, fmt.Sprintf("%d/%d", x.Likes, x.Dislike))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return ""
		case tn3270.F5:
			msg = s.newSubject(g)
		case tn3270.F6:
			if under >= 0 {
				s.subjectInfo(t.last, l[under])
			}
		case tn3270.F22:
			if under < 0 {
				msg = noCopy
				break
			}
			msg = s.copyLink("subject", l[under].Title, l[under].ID)
		case tn3270.KeyEnter:
			for _, m := range marks {
				x := l[m.i]
				switch {
				case m.ch == "R" || m.ch == "V" || m.ch == "S":
					msg = s.newsPosts(x.ID)
				case m.ch == "N":
					msg = s.newSubject(g)
				case (m.ch == "E" || m.ch == "D") && !mod:
					msg = "Admin/Moderator only"
				case m.ch == "E":
					msg = s.retitle(x)
				case m.ch == "D":
					if !s.confirmNews("SUBJECT", "Delete subject: "+x.Title, "This will delete ALL posts in this subject!") {
						break
					}
					if err := n.DeleteSubject(x.ID); err != nil {
						msg = failedTo("Delete", err)
						break
					}
					log.Printf("NEWSGROUPS: SUBJECT %d DELETED BY %s", x.ID, s.User().Name)
					msg = tn3270.Cut("Subject deleted: "+x.Title, 78)
				case mod:
					msg = "Invalid operation (R/N/E/D)"
				default:
					msg = "Invalid operation (R/N)"
				}
				if s.leave {
					return ""
				}
			}
			if len(marks) == 0 && under >= 0 {
				msg = s.newsPosts(l[under].ID)
			}
		}
	}
	return ""
}

// askTitle is the form with the title of a subject.
func (s *Session) askTitle(head, group, title, k string, save tn3270.AID) string {
	msg := ""
	for {
		p := s.panel()
		p.Text(0, 31, white, head)
		if group != "" {
			p.Text(1, 1, pink, "Newsgroup: "+group)
		}
		p.Text(3, 1, green, "Title:")
		input(p, "title", 3, 21, 56, title, green)
		p.Text(-3, 1, red, msg)
		keys(p, blue, k)
		r := s.Show(p.CursorTo("title"))
		if r.Key == tn3270.F3 {
			return ""
		}
		title = field(r, "title")
		if r.Key != save {
			continue
		}
		switch {
		case title == "":
			msg = "Subject is required"
		case len([]rune(title)) < 3:
			msg = "Title must be at least 3 characters"
		default:
			return title
		}
	}
}

func (s *Session) newSubject(g *federated.Group) string {
	title := s.askTitle("Create New Subject", g.Name, "", "F3=Cancel  ENTER=Continue to Content", tn3270.KeyEnter)
	if title == "" {
		return ""
	}
	u := s.User()
	if !s.edit("New Subject: "+title, "", func(text string) string {
		id, err := s.srv.news.NewSubject(g.ID, u.Name, title, strings.TrimRight(text, "\n "))
		if err != nil {
			return err.Error()
		}
		log.Printf("NEWSGROUPS: SUBJECT %d IN %s BY %s", id, g.Name, u.Name)
		s.saveVisits(func(v *federated.Visits) { v.VisitSubject(id, time.Now()) })
		go s.srv.announceSubject(*g, title, text, u)
		return ""
	}) {
		return ""
	}
	return "Subject created successfully"
}

func (s *Session) retitle(x federated.Subject) string {
	title := s.askTitle("Edit Subject", "", x.Title, "F3=Cancel  F10=Save", tn3270.F10)
	if title == "" {
		return ""
	}
	if err := s.srv.news.Retitle(x.ID, title); err != nil {
		return tn3270.Cut("Failed to update: "+err.Error(), 78)
	}
	return "Subject updated"
}

// announceSubject tells the subscribers of this system about a new subject.
func (s *Server) announceSubject(g federated.Group, title, text string, by *store.User) {
	l, err := s.news.Subscribers(g.ID)
	if err == nil && len(l) > 0 {
		var from *store.User
		if from, err = s.DB.UserByName("noreply"); err == nil {
			body := fmt.Sprintf("A new subject was created in the newsgroup you're subscribed to:\n\nNewsgroup: %s\nSubject: %s\nBy: %s@%s\n\nFirst post:\n%s\n\n---\nVisit Newsgroups (U on the Extended Menu) to read and reply.\nThis is an automated notification. Do not reply.",
				g.Name, title, by.Name, s.news.BBS(), text)
			for _, name := range l {
				o, err := s.DB.UserByName(name)
				if err != nil || o.ID == by.ID {
					continue
				}
				if err := s.DB.SendMail(from, []*store.User{o}, "", body); err != nil {
					log.Printf("Notify user %d failed: %v", o.ID, err)
					continue
				}
				s.poke(o.ID, "New subject in "+g.Name)
			}
		}
	}
	if err != nil {
		log.Printf("Failed to notify subscribers: %v", err)
	}
}

// newsPosts lists the posts of a subject.
func (s *Session) newsPosts(subject int64) string {
	n := s.srv.news
	msg := ""
	t := &table{first: 5, keep: 3, sel: green}
	n.Viewed(subject)
	for !s.leave {
		s.at("newsgroups")
		mod := s.User().IsMod()
		x, err := n.Subject(subject)
		if err != nil {
			return goneOr("subject", err)
		}
		l, err := n.Posts(subject)
		if err != nil {
			return goneOr("posts", err)
		}
		s.saveVisits(func(v *federated.Visits) { v.VisitSubject(subject, time.Now()) })
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 27, white, "Subject: ").Text(0, 36, turquoise, tn3270.Ellipsis(x.Title, 30))
			sel := "Select: R=Read Post"
			if mod {
				sel += "  E=Edit  D=Delete"
			}
			newsHead(p, sel, "Sel  Author@BBS         Date    Post Preview", page, pages)
			p.Text(-3, 1, red, msg)
			keys(p, blue, "F3=Back  F4=Reply  F7=Up  F8=Down")
		}
		t.row = func(p *Panel, row, i int) {
			o := l[i]
			p.Text(row, 6, green, tn3270.Cut(o.By.String(), 18)).Text(row, 25, yellow, s.newsDay(o.At)).
				Text(row, 33, white, tn3270.Ellipsis(strings.Join(plain(strings.ReplaceAll(o.Text, "\n", " "), 10000), " "), 45))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return ""
		case tn3270.F4:
			msg = s.newsReply(x)
		case tn3270.F22:
			if under < 0 {
				msg = noCopy
				break
			}
			msg = s.copyLink("article", l[under].By.User, l[under].ID)
		case tn3270.KeyEnter:
			for _, m := range marks {
				o := l[m.i]
				switch {
				case m.ch == "R" || m.ch == "V" || m.ch == "S":
					msg = s.newsPost(o.ID)
				case (m.ch == "E" || m.ch == "D") && !mod:
					msg = "Admin/Moderator only"
				case m.ch == "E":
					if s.edit(fmt.Sprintf("Edit Post #%d: %s", o.ID, x.Title), o.Text, func(text string) string {
						if err := n.EditPost(o.ID, strings.TrimRight(text, "\n ")); err != nil {
							return err.Error()
						}
						return ""
					}) {
						msg = "Post updated"
					}
				case m.ch == "D":
					if !s.confirmNews("POST", fmt.Sprintf("Delete post #%d", o.ID), "This cannot be undone!") {
						break
					}
					if err := n.DeletePost(o.ID); err != nil {
						msg = failedTo("Delete", err)
						break
					}
					log.Printf("NEWSGROUPS: POST %d DELETED BY %s", o.ID, s.User().Name)
					msg = "Post deleted"
				case mod:
					msg = "Invalid operation (R/E/D)"
				default:
					msg = "Invalid operation (R)"
				}
				if s.leave {
					return ""
				}
			}
			if len(marks) == 0 && under >= 0 {
				msg = s.newsPost(l[under].ID)
			}
		}
	}
	return ""
}

func (s *Session) newsReply(x *federated.Subject) string {
	if !s.edit("Reply to: "+x.Title, "", func(text string) string {
		if err := s.srv.news.Reply(x.ID, s.User().Name, strings.TrimRight(text, "\n ")); err != nil {
			return err.Error()
		}
		return ""
	}) {
		return ""
	}
	s.saveVisits(func(v *federated.Visits) { v.VisitSubject(x.ID, time.Now()) })
	return "Reply posted successfully"
}

// newsPost shows one post. F7 and F8 go on to the posts before and after it.
func (s *Session) newsPost(id int64) string {
	n := s.srv.news
	top, msg := 0, ""
	for !s.leave {
		s.at("newsgroups")
		o, err := n.Post(id)
		if err != nil {
			return goneOr("post", err)
		}
		x, err := n.Subject(o.Subject)
		if err != nil {
			return goneOr("subject", err)
		}
		all, err := n.Posts(o.Subject)
		if err != nil {
			return goneOr("posts", err)
		}
		at := slices.IndexFunc(all, func(p federated.Post) bool { return p.ID == id })
		p := s.panel()
		p.Text(0, 34, white, fmt.Sprintf("Post #%d", o.ID))
		p.Text(2, 1, green, "From: "+o.By.String()).Text(3, 1, white, "Date: "+dayTime(s.local(store.Time(o.At.Unix())))).Text(4, 1, turquoise, tn3270.Cut("Subject: "+x.Title, 78))
		dashes(p, 5, blue)
		lines := markup(o.Text, 78, white)
		size := p.Rows - 11
		top = min(max(0, top), max(0, len(lines)-size))
		for i := 0; i < size && top+i < len(lines); i++ {
			spans(p, 7+i, 1, lines[top+i])
		}
		if len(lines) > size {
			p.Text(-4, 1, blue, fmt.Sprintf("Viewing lines %d-%d of %d", top+1, min(len(lines), top+size), len(lines)))
		}
		if msg == "" {
			switch at {
			case len(all) - 1:
				msg = "Bottom post reached"
			case 0:
				msg = "Top post reached"
			}
		}
		p.Text(-3, 1, yellow, msg)
		keys(p, blue, "F3=Back  F4=Reply  F7=Prev  F8=Next  F9=Like  F10=Dislike")
		p.Cursor(p.Rows-1, 1)
		base := p.Clone()
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3, tn3270.KeyEnter:
			return ""
		case tn3270.F4:
			msg = s.newsReply(x)
		case tn3270.F7:
			if top > 0 {
				top -= size
			} else if at > 0 {
				id, top = all[at-1].ID, 0
			}
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			} else if at >= 0 && at < len(all)-1 {
				id, top = all[at+1].ID, 0
			}
		case tn3270.F9, tn3270.F10:
			like := r.Key == tn3270.F9
			if err := n.React(x.ID, s.User().Name, like); err != nil {
				msg = failedTo(map[bool]string{true: "Like", false: "Dislike"}[like], err)
			} else {
				msg = map[bool]string{true: "Subject liked", false: "Subject disliked"}[like]
			}
		case tn3270.F22:
			if l := linkUnder(base, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else {
				msg = s.copyLink("article", o.By.User, o.ID)
			}
		}
	}
	return ""
}

// followNews opens a link to a newsgroup, a subject or a post.
func (s *Session) followNews(kind string, id int64) string {
	switch {
	case s.srv.news == nil:
		return noNews
	case kind == "group":
		return s.subjects(id)
	case kind == "subject":
		return s.newsPosts(id)
	}
	return s.newsPost(id)
}

// newsDigests mails the users who want it, between midnight and one o'clock
// UTC, what is new in their newsgroups.
func (s *Server) newsDigests() {
	log.Printf("Newsgroup digest sender started")
	for {
		time.Sleep(10 * time.Minute)
		if now := time.Now().UTC(); now.Hour() == 0 {
			s.sendDigests(now)
		}
	}
}

func (s *Server) sendDigests(now time.Time) {
	users, err := s.DB.NewsMailers()
	if err != nil {
		log.Printf("Digest send error: %v", err)
		return
	}
	groups, err := s.news.Groups()
	if err != nil {
		log.Printf("Digest send error: %v", err)
		return
	}
	sent := 0
	for _, u := range users {
		var v federated.Visits
		if json.Unmarshal([]byte(u.Data), &v) != nil || u.Email == "" {
			continue
		}
		since := now.Add(-24 * time.Hour)
		if t, err := time.Parse(time.RFC3339, v.Digest); err == nil {
			if now.Sub(t) < 12*time.Hour {
				continue // today's is done
			}
			since = t
		}
		if since.Before(now.Add(-7 * 24 * time.Hour)) {
			since = now.Add(-7 * 24 * time.Hour)
		}
		text, page := s.digest(groups, v.Subscribed, since, now)
		if page != "" {
			if err := s.sendOut(letter{To: []string{u.Email}, Subject: "Daily Newsgroups Digest - " + now.Format("2006-01-02"), Text: text, HTML: page}); err != nil {
				log.Printf("Daily digest to %s failed", u.Name)
				continue
			}
			sent++
		}
		// The user may have read something in the meantime.
		if m, err := s.DB.NewsMail(u.UserID); err == nil && json.Unmarshal([]byte(m.Data), &v) == nil {
			v.Digest = now.Format(time.RFC3339)
			if b, err := json.Marshal(v); err == nil {
				s.DB.SetNewsData(u.UserID, string(b))
			}
		}
	}
	if sent > 0 {
		log.Printf("Sent %d newsgroup digests", sent)
	}
}

// digest writes the mail about the new subjects, as text and as a page. Both
// are empty when there are none.
func (s *Server) digest(groups []federated.Group, names []string, since, now time.Time) (text, page string) {
	var a, b strings.Builder
	for _, g := range groups {
		if !slices.Contains(names, g.Name) {
			continue
		}
		l, err := s.news.NewSubjects(g.ID, since)
		if err != nil || len(l) == 0 {
			continue
		}
		fmt.Fprintf(&a, "%s\n", g.Name)
		fmt.Fprintf(&b, `<div style="margin: 20px 0; border-left: 3px solid #4a90e2; padding-left: 10px;">`+"\n"+`<h3 style="color: #333;">%s</h3>`+"\n<ul>\n", html.EscapeString(g.Name))
		for _, x := range l {
			first := ""
			if p, err := s.news.Posts(x.ID); err == nil && len(p) > 0 {
				first = tn3270.Ellipsis(strings.Join(plain(p[0].Text, 10000), " "), 200)
			}
			fmt.Fprintf(&a, "  - %s, by %s\n    %s\n", x.Title, x.By, first)
			fmt.Fprintf(&b, `<li style="margin: 10px 0;"><strong>%s</strong> by %s<br>`+"\n"+`<em style="color: #666;">%s</em></li>`+"\n",
				html.EscapeString(x.Title), html.EscapeString(x.By.String()), html.EscapeString(first))
		}
		b.WriteString("</ul></div>\n")
	}
	if a.Len() == 0 {
		return "", ""
	}
	day := now.Format("January 2, 2006")
	bye := "To reply or read more, login to " + s.Cfg().BBSName
	more := "This is an automated digest. Manage settings in the Newsgroups menu."
	return "Your Daily Newsgroups Digest - " + day + "\n\n" + a.String() + "\n" + bye + "\n" + more + "\n",
		`<!DOCTYPE html>
<html>
<head><meta charset="UTF-8"></head>
<body style="font-family: Arial, sans-serif; max-width: 800px; margin: 0 auto; padding: 20px;">
<h2 style="color: #4a90e2;">Your Daily Newsgroups Digest - ` + day + `</h2>
<p>Here are new subjects in your subscribed newsgroups:</p>
` + b.String() + `<hr style="margin: 30px 0;">
<p>` + html.EscapeString(bye) + `</p>
<p><small style="color: #999;">` + more + `</small></p>
</body>
</html>
`
}
