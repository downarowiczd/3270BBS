package bbs

import (
	"fmt"
	"log"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// reportPost asks why a post needs the attention of the moderators and tells
// them.
func (s *Session) reportPost(base *Panel, x *store.Post) string {
	u := s.User()
	if x.UserID == u.ID {
		return "This is your own post"
	}
	p := base.Clone()
	popup(p.Freeze(), 7, 5, 70, yellow, "|WReport this post by "+x.Author+" to the moderators", "", "|G"+tn3270.Ellipsis(store.Preview(x.Content), 62), "",
		"What is wrong with it?", "", "", "|BEnter=Send  F3=Cancel")
	input(p, "why", 13, 8, 60, "", white)
	r := s.Show(p.CursorTo("why"))
	why := field(r, "why")
	switch {
	case r.Key != tn3270.KeyEnter:
		return "Not reported"
	case why == "":
		return "Not reported: please say what is wrong"
	}
	if err := s.srv.DB.ReportPost(u.ID, x.ID, why); err != nil {
		return err.Error()
	}
	log.Printf("POST %d REPORTED BY %s", x.ID, u.Name)
	for _, st := range s.srv.Online() {
		m := st.User()
		if !m.IsMod() || m.ID == u.ID {
			continue
		}
		if _, err := s.srv.DB.Topic(m, x.Topic); err == nil {
			s.srv.poke(m.ID, "A post by "+x.Author+" was reported - type REPORTS on the menu")
		}
	}
	return "Thank you. The moderators have been told"
}

// reports lists what users have reported, for moderators.
func (s *Session) reports() {
	db := s.srv.DB
	msg, note := "", ""
	t := &table{first: 4, keep: 3, height: 2, sel: white}
	for !s.leave && s.allowed(false) {
		s.at("reports")
		l, err := db.Reports(s.User())
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 32, white, "Reported Posts").Text(0, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(1, 1, blue, "V=view  D=delete the post  C=close: nothing wrong with it")
			p.Text(2, 1, green, "S Author").Text(2, 12, green, "Post").Text(2, 58, green, "By").Text(2, 67, green, "Reported")
			rule(p, 3)
			if len(l) == 0 {
				p.Text(6, 15, yellow, "No reports are waiting")
			}
			p.Text(-2, 1, red, msg)
			p.Text(-2, 1, green, note)
			keys(p, blue, "F1=Help  F3=Return  F7=Prev  F8=Next  ENTER=Process")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			p.Text(row, 3, red, tn3270.Cut(x.Author, 8)).Text(row, 12, white, tn3270.Ellipsis(store.Preview(x.Content), 45)).
				Text(row, 58, red, tn3270.Cut(x.By, 8)).Text(row, 67, blue, s.local(x.Created).Format("02Jan 15:04"))
			p.Text(row+1, 12, yellow, tn3270.Cut("Reason: "+x.Reason, 66))
		}
		r, marks, _ := s.table(t)
		msg, note = "", ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		}
		if r.Key != tn3270.KeyEnter || len(marks) == 0 {
			continue
		}
		op, err := operation(marks, "VDC", "V", map[string]string{"V": "post to view"})
		if err != nil {
			msg = err.Error()
			continue
		}
		// Several users may have reported the same post.
		var picked []store.Report
		var names []string
		seen := map[int64]bool{}
		for _, m := range marks {
			if x := l[m.i]; !seen[x.PostID] {
				seen[x.PostID] = true
				picked, names = append(picked, x), append(names, store.Preview(x.Content))
			}
		}
		by := s.User()
		switch op {
		case "V":
			if topic, err := db.Topic(by, picked[0].TopicID); err != nil {
				msg = noLink
			} else {
				s.topicAt(topic, picked[0].PostID)
			}
		case "C":
			for _, x := range picked {
				if err := db.CloseReports(x.PostID, by.ID); err != nil {
					msg = failed(err)
					break
				}
				log.Printf("REPORTS ON POST %d CLOSED BY %s", x.PostID, by.Name)
			}
			if msg == "" {
				note = "Closed: " + plural(len(picked), "post")
			}
		case "D":
			if !s.confirmDelete(plural(len(picked), "post"), "", "Posts to delete:", names) || !s.allowed(false) {
				continue
			}
			for _, x := range picked {
				if err := db.DeletePost(x.PostID); err != nil {
					msg = "Delete failed: " + err.Error()
					break
				}
				log.Printf("POST %d DELETED BY %s AFTER A REPORT", x.PostID, by.Name)
			}
			if msg == "" {
				note = "Deleted: " + plural(len(picked), "post")
			}
		}
	}
}
