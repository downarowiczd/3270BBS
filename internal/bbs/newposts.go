package bbs

import (
	"cmp"
	"fmt"
	"strconv"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// newPosts lists the topics with posts that the user has not read yet.
func (s *Session) newPosts() {
	db := s.srv.DB
	msg, note := "", ""
	t := &table{first: 4, keep: 3, sel: white}
	open := func(x store.UnreadTopic) {
		topic, err := db.Topic(s.User(), x.ID)
		if err != nil {
			msg = noLink
			return
		}
		s.topicAt(topic, x.First)
	}
	for !s.leave {
		s.at("new_posts")
		u := s.User()
		latest, err := db.LatestPost()
		l, err2 := db.NewPosts(u)
		if err = cmp.Or(err, err2); err != nil {
			msg = failed(err)
		}
		posts := int64(0)
		for _, x := range l {
			posts += x.New
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 34, white, "New Posts").Text(0, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(1, 3, blue, fmt.Sprintf("Unread: %s in %s", plural(int(posts), "post"), plural(len(l), "topic")))
			p.Text(2, 1, green, "S New  Conference").Text(2, 22, green, "Topic").Text(2, 57, green, "Last by").Text(2, 67, green, "Date")
			rule(p, 3)
			if len(l) == 0 {
				p.Text(6, 15, yellow, "You have read everything").Text(8, 15, green, "This list covers the conferences you subscribe to (all if you").
					Text(9, 15, green, "have no subscription) and the topics you watch.")
			}
			p.Text(-2, 1, red, msg)
			p.Text(-2, 1, green, note)
			keys(p, blue, "F1=Help  F3=Return  F5=Read next  F7=Prev  F8=Next  F9=Mark all as read")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			c := white
			if x.Watched.On() {
				c = yellow
			}
			p.Text(row, 3, pink, fmt.Sprintf("%3s", short99(x.New))).Text(row, 8, turquoise, tn3270.Cut(x.ConfName, 13)).
				Text(row, 22, c, tn3270.Ellipsis(store.StripTags(x.Title), 34)).Text(row, 57, red, tn3270.Cut(x.LastBy, 8)).
				Text(row, 67, blue, s.local(x.LastTime).Format("02Jan 15:04"))
		}
		r, marks, under := s.table(t)
		msg, note = "", ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 74, green, "|TNew Posts - Help", "", "Lists the topics in which others have posted since you last read them.",
				"A topic opens at the first post you have not read. What was on your", "screen counts as read, also in the web interface and over SSH.", "",
				"Enter Open a topic: mark it with any character, or use the cursor", "F5    Open the first topic of the list", "F9    Mark everything as read, without opening it", "",
				"Topics you watch are yellow. They are listed even if you do not", "subscribe to their conference.", "", "|YPress Enter to close")
		case tn3270.F3:
			return
		case tn3270.F5:
			if len(l) == 0 {
				note = "There is nothing left to read"
			} else {
				open(l[0])
			}
		case tn3270.F9:
			if len(l) > 0 && err == nil {
				if msg = failed(db.MarkAllRead(u.ID, latest)); msg == "" {
					note = plural(int(posts), "post") + " marked as read"
				}
			}
		case tn3270.KeyEnter:
			if i := pick(marks, under); i >= 0 {
				open(l[i])
			}
		}
	}
}

// short99 writes a number in at most three characters.
func short99(n int64) string {
	if n > 99 {
		return "99+"
	}
	return strconv.FormatInt(n, 10)
}

// watchList lists the topics the user watches.
func (s *Session) watchList() {
	db := s.srv.DB
	msg, note := "", ""
	t := &table{first: 4, keep: 3, sel: white}
	for !s.leave {
		s.at("watched_topics")
		u := s.User()
		l, err := db.Watched(u)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 32, white, "Watched Topics").Text(0, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(1, 3, blue, "You get mail about every reply in these topics")
			p.Text(2, 1, green, "S Topic").Text(2, 45, green, "Conference").Text(2, 60, green, "Posts").Text(2, 67, green, "Last post")
			rule(p, 3)
			if len(l) == 0 {
				p.Text(6, 15, yellow, "You watch no topics - press F16 in a topic to begin")
			}
			p.Text(-2, 1, red, msg)
			p.Text(-2, 1, green, note)
			keys(p, blue, "S=Open  U=Unwatch  F3=Return  F7=Prev  F8=Next")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			p.Text(row, 3, white, tn3270.Ellipsis(store.StripTags(x.Title), 41)).Text(row, 45, turquoise, tn3270.Cut(x.ConfName, 14)).
				Text(row, 60, white, strconv.FormatInt(x.Posts, 10)).Text(row, 67, blue, s.local(x.LastPost).Format("02Jan 15:04"))
		}
		r, marks, under := s.table(t)
		msg, note = "", ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.KeyEnter:
			done := 0
			for _, m := range marks {
				if m.ch != "U" {
					continue
				}
				if err := db.Watch(u.ID, l[m.i].ID, false); err != nil {
					msg = failed(err)
					break
				}
				done++
			}
			if done > 0 {
				note = plural(done, "topic") + " no longer watched"
			} else if i := pick(marks, under); i >= 0 && msg == "" {
				s.topicAt(&l[i], 0)
			}
		}
	}
}
