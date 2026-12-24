package bbs

import (
	"cmp"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// date formats the day of a post like 5 Sep 2026.
func (st *Station) date(t store.Time) string { return st.local(t).Format("2 Jan 2006") }

// points formats karma points like +59.
func points(k int64) string { return fmt.Sprintf("%+d", k) }

// failed records an internal error and returns the text for the user.
func failed(err error) string {
	if err == nil {
		return ""
	}
	log.Printf("ERROR %v", err)
	return "The system could not do that; please try again"
}

// conferences lists the conferences and, among them, the polls.
func (s *Session) conferences() {
	db := s.srv.DB
	order := sorting{}
	msg := ""
	t := &table{first: 4, keep: 3, sel: 0}
	t.sel = tn3270.Color(white)
	cols := []column[store.Conference]{
		{0, 25, func(a, b store.Conference) int { return byText(a.Name, b.Name) }},
		{25, 33, func(a, b store.Conference) int { return cmp.Compare(a.Topics, b.Topics) }},
		{33, 41, func(a, b store.Conference) int { return cmp.Compare(a.Subscribed, b.Subscribed) }},
		{41, 80, func(a, b store.Conference) int { return cmp.Compare(a.LatestTime, b.LatestTime) }},
	}
	order = sorting{col: 4, desc: true}
	for !s.leave {
		s.at("conferences")
		u := s.User()
		l, err := db.Conferences(u)
		if err != nil {
			msg = failed(err)
		}
		topics := int64(0)
		for _, c := range l {
			topics += c.Topics
		}
		confs := len(l)
		n, question, last := db.PollActivity()
		polls := store.Conference{ID: -1, Name: "Polls", Topics: int64(n), Latest: question, LatestTime: last}
		sortBy(order, cols, l)
		at := len(l)
		if order == (sorting{col: 4, desc: true}) && n > 0 && !slices.ContainsFunc(l, func(c store.Conference) bool { return c.LatestTime >= last }) {
			at = 0
		}
		l = slices.Insert(l, at, polls)
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 23, white, "Available Conferences")
			p.Text(1, 3, blue, "Total conferences: "+strconv.Itoa(confs)).Text(1, 28, blue, fmt.Sprintf("Total topics: %d", topics))
			p.Text(1, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(2, 1, green, "S Conference Name").Text(2, 26, green, "Topics").Text(2, 33, green, "Subscrd").Text(2, 41, green, "Latest Topic")
			rule(p, 3)
			p.Text(3, max(cols[order.col-1].from, 3)+4, green, " "+order.direction())
			message(p, msg)
			k := "F3=Return  F5=My Subscriptions  F7=Prev  F8=Next"
			if u.IsMod() {
				p.Text(-1, 50, white, "F10=Admin")
			}
			p.Text(-1, 1, blue, k).Text(-1, 61, blue, "F11=Point&Sort")
		}
		t.row = func(p *Panel, row, i int) {
			c := l[i]
			if c.LatestTime > u.LastLogin && u.LastLogin > 0 {
				p.Text(row, 3, pink, tn3270.Cut(c.Name, 22), underline)
			} else {
				p.Text(row, 3, turquoise, tn3270.Cut(c.Name, 22))
			}
			p.Text(row, 26, green, strconv.FormatInt(c.Topics, 10))
			if c.Subscribed.On() {
				p.Text(row, 33, green, "YES")
			}
			latest := c.Latest
			if latest == "" && c.ID > 0 {
				latest = "No topics"
			}
			p.Text(row, 41, white, tn3270.Ellipsis(store.StripTags(latest), 35))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.F5:
			s.subscriptions()
		case tn3270.F10:
			if u.IsMod() {
				s.adminConferences()
			}
		case tn3270.F11:
			if choose(&order, cols, r.Col) {
				t.page = 0
			} else {
				msg = "Put the cursor on a column heading to sort by it"
			}
		case tn3270.F22:
			if under < 0 || l[under].ID < 0 {
				msg = noCopy
			} else {
				msg = s.copyLink("conf", l[under].Name, l[under].ID)
			}
		case tn3270.KeyEnter:
			if i := pick(marks, under); i >= 0 {
				if l[i].ID < 0 {
					s.polls()
				} else {
					s.topics(l[i].ID)
				}
			}
		}
	}
}

// subscriptions is Conference Subscription Management.
func (s *Session) subscriptions() {
	db := s.srv.DB
	t := &table{first: 4, keep: 3, sel: white}
	msg := ""
	for {
		s.at("subscriptions")
		l, err := db.Conferences(s.User())
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 21, white, "Conference Subscription Management").Text(0, 61, blue, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(1, 3, blue, "Total conferences: "+strconv.Itoa(len(l)))
			p.Text(2, 1, green, "S Conference").Text(2, 26, green, "Topics").Text(2, 33, green, "Subscribed").Text(2, 45, green, "Latest Post")
			rule(p, 3)
			p.Text(-3, 1, green, msg)
			p.Text(-2, 1, white, "S=subscribe, U=unsubscribe (then press ENTER)")
			keys(p, blue, "ENTER=Process Actions  F3=Return")
		}
		t.row = func(p *Panel, row, i int) {
			c := l[i]
			p.Text(row, 3, turquoise, tn3270.Cut(c.Name, 22)).Text(row, 26, green, strconv.FormatInt(c.Topics, 10))
			if c.Subscribed.On() {
				p.Text(row, 33, green, "YES")
			} else {
				p.Text(row, 33, red, "NO")
			}
			latest := c.Latest
			if latest == "" {
				latest = "No topics"
			}
			p.Text(row, 45, white, tn3270.Ellipsis(store.StripTags(latest), 32))
		}
		r, marks, _ := s.table(t)
		msg = ""
		if r.Key == tn3270.F3 {
			return
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		done := 0
		for _, m := range marks {
			if m.ch != "S" && m.ch != "U" {
				msg = "Type S to subscribe or U to unsubscribe"
				continue
			}
			if err := db.Subscribe(s.User().ID, l[m.i].ID, m.ch == "S"); err != nil {
				msg = failed(err)
				continue
			}
			done++
		}
		if done > 0 {
			msg = plural(done, "subscription") + " changed"
		}
	}
}

var titleColors = map[string]Color{"R": red, "B": blue, "G": green, "Y": yellow, "P": pink, "T": turquoise, "W": white}

// topics lists the topics of a conference; 0 stands for all of them.
func (s *Session) topics(conf int64) { s.topicList(conf, "") }

func (s *Session) topicList(conf int64, search string) {
	db := s.srv.DB
	order := sorting{}
	msg, window := "", []string(nil)
	name := "All"
	if conf != 0 {
		c, err := db.Conference(s.User(), conf)
		if err != nil {
			return
		}
		name = c.Name
	}
	cols := []column[store.Topic]{
		{0, 45, func(a, b store.Topic) int { return byText(a.Title, b.Title) }},
		{45, 54, func(a, b store.Topic) int { return byText(a.Author, b.Author) }},
		{54, 60, func(a, b store.Topic) int { return cmp.Compare(a.Posts, b.Posts) }},
		{60, 66, func(a, b store.Topic) int { return cmp.Compare(a.Views, b.Views) }},
		{66, 72, func(a, b store.Topic) int { return cmp.Compare(a.Likes, b.Likes) }},
		{72, 80, func(a, b store.Topic) int { return cmp.Compare(a.Created, b.Created) }},
	}
	t := &table{first: 3, keep: 2, sel: white, cursor: "search"}
	for !s.leave {
		s.at("topics")
		u, prefs := s.User(), s.Prefs()
		l, err := db.Topics(u, conf, search)
		if err != nil {
			msg = failed(err)
		}
		how := "Topic Creation Date"
		if prefs.TopicsActive {
			how = "Activity"
			slices.SortStableFunc(l, func(a, b store.Topic) int {
				pin := 0
				if conf != 0 {
					pin = cmp.Compare(b.Pinned, a.Pinned)
				}
				return cmp.Or(pin, cmp.Compare(b.LastPost, a.LastPost))
			})
		}
		sortBy(order, cols, l)
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 1, white, "Conference: "+tn3270.Cut(name, 24)+" - Sorted by "+how).Text(0, 61, yellow, "Page "+strconv.Itoa(page))
			p.Text(1, 1, green, "S Topic Title").Text(1, 45, green, "Author").Text(1, 54, green, "Posts").Text(1, 60, green, "Views").
				Text(1, 66, green, "Likes").Text(1, 72, yellow, "Created")
			p.Text(2, 1, blue, strings.Repeat("*", 79))
			if order.col > 0 {
				p.Text(2, max(cols[order.col-1].from, 3), green, order.direction())
			}
			p.Text(-2, 3, turquoise, "Search:")
			input(p, "search", -2, 11, 22, search, green)
			p.Text(-2, 43, turquoise, tn3270.Cut(msg, 36))
			p.Text(-1, 2, blue, "F3=Conferences").Text(-1, 18, white, "F5=Add Topic").Text(-1, 31, blue, "  F7=Up F8=Dn")
			if prefs.TopicsActive {
				p.Text(-1, 45, blue, "F10=SortCreated F11=Sort").Text(-1, 70, turquoise, "F22=Link")
			} else {
				p.Text(-1, 45, blue, "F10=SortActive F11=Sort").Text(-1, 70, turquoise, "F22=Link")
			}
			if window != nil {
				popup(p, 8, 16, 50, green, window...)
				window = nil
			}
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			at := 3
			if f := flags(&x); f != "" {
				p.Text(row, 3, yellow, f)
				at += 5
			}
			title := tn3270.Ellipsis(store.StripTags(x.Title), 44-at)
			if x.LastPost > u.LastLogin && u.LastLogin > 0 {
				p.Text(row, at, pink, title, underline)
			} else {
				c := titleColors[strings.ToUpper(x.Color)]
				if c == 0 {
					c = white
				}
				p.Text(row, at, c, title)
			}
			p.Text(row, 45, red, tn3270.Cut(x.Author, 8)).Text(row, 54, white, strconv.FormatInt(x.Posts, 10)).Text(row, 60, turquoise, strconv.FormatInt(x.Views, 10)).
				Text(row, 66, pink, strconv.FormatInt(x.Likes, 10)).Text(row, 72, blue, s.day(x.Created))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.F5:
			if title := s.newTopic(conf); title != "" {
				window = []string{"|TTopic Created Successfully", "", "Your Topic: " + tn3270.Cut(title, 26) + " has been created", "", "|YPress any key to continue..."}
				t.page = 0
			}
		case tn3270.F10:
			prefs.TopicsActive = !prefs.TopicsActive
			s.savePrefs(prefs)
			t.page = 0
		case tn3270.F11:
			if choose(&order, cols, r.Col) {
				t.page = 0
			} else {
				msg = "Put the cursor on a heading first"
			}
		case tn3270.F22:
			if under < 0 {
				msg = tn3270.Cut(noCopy, 36)
				continue
			}
			if msg = s.copyLink("topic", l[under].Title, l[under].ID); len(msg) > 36 {
				msg = "Link copied: bbs://topic" + strconv.FormatInt(l[under].ID, 10)
			}
		case tn3270.KeyEnter:
			if v := field(r, "search"); v != search {
				search, t.page = v, 0
				continue
			}
			if i := pick(marks, under); i >= 0 {
				s.topicAt(&l[i], 0)
			}
		}
	}
}

// flags is the word in front of the title of a pinned or locked topic.
func flags(t *store.Topic) string {
	switch {
	case t.Pinned.On() && t.Locked.On():
		return "P+L"
	case t.Pinned.On():
		return "PIN"
	case t.Locked.On():
		return "LOCK"
	}
	return ""
}

// savePrefs stores changed preferences and puts them into effect.
func (s *Session) savePrefs(p store.Prefs) {
	if err := s.srv.DB.SavePrefs(s.User().ID, p); err != nil {
		log.Printf("ERROR saving preferences of %s: %v", s.name(), err)
		return
	}
	s.prefs.Store(&p)
}

// newTopic asks for a title and the first post. It returns the title of the
// topic that was created.
func (s *Session) newTopic(conf int64) string {
	title, msg := "", ""
	for {
		p := s.panel()
		p.Text(0, 31, white, "Create New Topic")
		p.Text(2, 1, green, "Enter a title for your new topic:")
		p.Text(5, 1, blue, "Topic Title")
		input(p, "title", 5, 13, 45, title, turquoise)
		p.Text(-2, 1, red, msg)
		p.Text(-1, 2, blue, "F3=Cancel  Enter=Continue")
		r := s.Show(p.CursorTo("title"))
		title = field(r, "title")
		if r.Key == tn3270.F3 {
			return ""
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		if store.Words(title) == 0 {
			msg = "Topic title cannot be empty"
			continue
		}
		break
	}
	if conf == 0 {
		if conf = s.chooseConference("Select a conference for your topic"); conf == 0 {
			return ""
		}
	}
	saved := s.edit("Create Topic: "+title, "", func(text string) string {
		if store.Words(text) == 0 {
			return "The first post cannot be empty"
		}
		_, err := s.srv.newTopic(s.User(), conf, title, text)
		if err == nil {
			log.Printf("TOPIC created by %s: %s", s.name(), title)
			s.srv.DB.UpdateKarma(s.User())
		}
		return failed(err)
	})
	if !saved {
		return ""
	}
	return title
}

// chooseConference returns the conference the user marks, or 0.
func (s *Session) chooseConference(head string) int64 {
	l, err := s.srv.DB.Conferences(s.User())
	if err != nil {
		return 0
	}
	t := &table{n: len(l), first: 4, keep: 3, sel: white}
	t.draw = func(p *Panel, page, pages int) {
		title(p, head)
		p.Text(2, 1, green, "S Conference Name").Text(2, 26, green, "Description")
		rule(p, 3)
		keys(p, blue, "F3=Cancel  F7=Prev  F8=Next  Enter=Select")
	}
	t.row = func(p *Panel, row, i int) {
		p.Text(row, 3, turquoise, tn3270.Cut(l[i].Name, 22)).Text(row, 26, white, tn3270.Cut(l[i].Description, 53))
	}
	for {
		r, marks, under := s.table(t)
		if r.Key == tn3270.F3 {
			return 0
		}
		if i := pick(marks, under); r.Key == tn3270.KeyEnter && i >= 0 {
			return l[i].ID
		}
	}
}

// topicLine is a line of a topic as displayed.
type topicLine struct {
	post int // index of the post
	head bool
	text []span
}

func topicLines(posts []store.Post) []topicLine {
	var out []topicLine
	for i, p := range posts {
		if i > 0 {
			out = append(out, topicLine{post: i - 1})
		}
		out = append(out, topicLine{post: i, head: true})
		for _, l := range markup(p.Content, 78, green) {
			out = append(out, topicLine{post: i, text: l})
		}
	}
	return out
}

const columnRuler = "---+----1----+----2----+----3----+----4----+----5----+----6----+----7----+---"

// topicAt displays a topic, beginning with the page that holds post.
func (s *Session) topicAt(t *store.Topic, post int64) {
	db := s.srv.DB
	db.Viewed(t.ID)
	newest := s.Prefs().PostsNewest
	top, msg := 0, ""
	like, help := "", false
	read := int64(0)
	for !s.leave {
		s.at("topic_view")
		u := s.User()
		posts, err := db.Posts(t.ID)
		if err != nil || len(posts) == 0 {
			return
		}
		first, last := posts[0].ID, posts[len(posts)-1].ID
		edit := int64(0) // the latest post that can still be changed
		for _, x := range posts {
			if x.Editable(u.ID) {
				edit = x.ID
			}
		}
		if newest {
			slices.Reverse(posts)
		}
		lines := topicLines(posts)
		size := s.Rows() - 5
		watched := db.Watches(u.ID, t.ID)
		if post != 0 {
			for i, l := range lines {
				if l.head && posts[l.post].ID == post {
					top = i / size * size
				}
			}
			post = 0
		}
		top = min(max(top, 0), max(0, len(lines)-1))

		p := s.panel()
		if now, err := db.Topic(u, t.ID); err == nil {
			t = now
		}
		p.Text(0, 1, turquoise, "Topic:").Text(0, 8, white, tn3270.Ellipsis(store.StripTags(t.Title), 39))
		p.Text(0, 48, turquoise, "Conference:").Text(0, 60, pink, tn3270.Cut(t.ConfName, 19))
		p.Text(1, 1, white, "By:").Text(1, 5, red, tn3270.Cut(t.Author, 7)).Text(1, 13, red, points(t.Karma))
		p.Text(1, 19, green, "on "+s.date(t.Created)).Text(1, 34, white, fmt.Sprintf("Replies: %d", len(posts)-1)).Text(1, max(45, 35+len(fmt.Sprintf("Replies: %d", len(posts)-1))), turquoise, fmt.Sprintf("Views: %d", t.Views))
		p.Text(1, 68, white, fmt.Sprintf("Page %d of %d", (top+size-1)/size+1, max(1, (len(lines)+size-1)/size)))
		p.Text(2, 2, red, columnRuler)
		if msg != "" {
			p.Text(2, 2, blue, tn3270.Cut(msg, 77))
			if n := tn3270.Width(msg); n < 77 {
				p.Text(2, 2+n, red, columnRuler[n:])
			}
		}
		msg = ""
		for i := 0; i < size && top+i < len(lines); i++ {
			l, row := lines[top+i], 3+i
			if !l.head {
				spans(p, row, 1, l.text)
				continue
			}
			x := posts[l.post]
			p.Text(row, 1, blue, tn3270.Cut(x.Author, 7))
			if x.ID != first {
				p.Text(row, 9, red, points(x.Karma))
			}
			if x.Edited != 0 {
				p.Text(row, 15, blue, "wrote and edited on "+s.date(x.Edited)+":")
			} else {
				p.Text(row, 15, blue, "wrote on "+s.date(x.Created)+":")
			}
			mark := ""
			if x.ID == first {
				mark = "First Post"
			} else if x.ID == last {
				mark = "Last Post"
			}
			if mark != "" && x.Edited == 0 {
				p.Text(row, 45, yellow, mark, reverse)
			} else if mark != "" {
				p.Text(row, 54, yellow, mark, reverse)
			}
			if x.Editable(u.ID) {
				p.Text(row, 72, white, "F6=Edit", blink)
			}
		}
		end := top+size >= len(lines) && top > 0
		f9 := "F9=LastPost"
		if newest != end {
			f9 = "F9=FirstPost"
		}
		watch := "F16=Watch  "
		if watched {
			watch = "F16=Unwatch"
		}
		p.Text(-2, 1, turquoise, "F2=Oldest F12=Newest F13=User F14/F15=HalfPage "+watch+" F17=Report F22=Link")
		p.Text(-1, 1, blue, "F1=Help F3=Topics")
		if t.Locked.On() {
			p.Text(-1, 19, red, "Locked")
		} else {
			p.Text(-1, 19, white, "F4=Reply")
		}
		p.Text(-1, 28, pink, "F5=I Like").Text(-1, 38, blue, "F7=Up  F8=Down").
			Text(-1, 53, yellow, f9).Text(-1, 66, blue, "F10=Save2Note")
		// What has been on the screen is read.
		seen := int64(0)
		for _, l := range lines[top:min(top+size, len(lines))] {
			seen = max(seen, posts[l.post].ID)
		}
		if seen > read {
			if err := db.MarkTopicRead(u.ID, t.ID, seen); err != nil {
				log.Printf("ERROR marking topic %d as read: %v", t.ID, err)
			}
			read = seen
		}
		p.Cursor(p.Rows-2, 1)
		base := p.Clone()
		if like != "" {
			popup(p, 8, 21, 40, green, "|TLike Confirmation", "", like, "", "|YPress Enter to close")
		}
		if help {
			topicHelp(p)
		}
		r := s.Show(p)
		if like != "" || help {
			like, help = "", false
			continue
		}
		under := -1
		if i := top + r.Row - 3; r.Row >= 3 && r.Row < 3+size && i < len(lines) {
			under = lines[i].post
		}
		switch r.Key {
		case tn3270.F1:
			help = true
		case tn3270.F2:
			newest, top = false, 0
		case tn3270.F12:
			newest, top = true, 0
		case tn3270.F3:
			return
		case tn3270.F4:
			text := ""
			if t.Locked.On() && !u.IsMod() {
				msg = "This topic is locked "
				continue
			}
			if s.edit("Reply to: "+store.StripTags(t.Title), text, func(v string) string {
				if store.Words(v) < 8 {
					return "Please elaborate more..."
				}
				id, err := s.srv.reply(u, t, v)
				post = id
				return refused(err)
			}) {
				s.srv.DB.UpdateKarma(u)
			}
		case tn3270.F5:
			liked, err := db.LikeTopic(u.ID, t.ID)
			switch {
			case err != nil:
				msg = failed(err)
			case liked:
				like = "Topic liked"
			default:
				like = "You already liked this topic"
			}
		case tn3270.F6:
			id := edit
			if under >= 0 && posts[under].Editable(u.ID) {
				id = posts[under].ID
			}
			if id == 0 {
				msg = "No post of yours can be edited here "
				continue
			}
			x, err := db.Post(id)
			if err != nil {
				continue
			}
			if s.edit("Edit your post in: "+store.StripTags(t.Title), x.Content, func(v string) string {
				if err := db.EditOwnPost(u.ID, id, v); err != nil {
					return err.Error()
				}
				return ""
			}) {
				post = id
			}
		case tn3270.F7:
			top = max(0, top-size)
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			}
		case tn3270.F14:
			top = max(0, top-size/2)
		case tn3270.F15, tn3270.F11:
			if top+size/2 < len(lines) {
				top += size / 2
			}
		case tn3270.F9:
			if end {
				top = 0
			} else {
				top = (len(lines) - 1) / size * size
			}
		case tn3270.F10:
			var b strings.Builder
			for row := 0; row < base.Rows-2; row++ {
				if row != 2 {
					b.WriteString(base.RowText(row) + "\n")
				}
			}
			_, err := db.SaveNote(store.Note{UserID: u.ID, Subject: tn3270.Cut("Topic: "+store.StripTags(t.Title), 60), Content: strings.TrimRight(b.String(), "\n")})
			if msg = failed(err); err == nil {
				msg = "Saved to your Notes "
			}
		case tn3270.F13:
			if under < 0 || !s.aboutUser(posts[under].Author) {
				msg = "Put the cursor on a user who has a PUBLIC note "
			}
		case tn3270.F16:
			if err := db.Watch(u.ID, t.ID, !watched); err != nil {
				msg = failed(err)
			} else if watched {
				msg = "You no longer watch this topic "
			} else {
				msg = "You will get mail about new replies. WATCH lists your topics. "
			}
		case tn3270.F17:
			if under < 0 {
				msg = "Put the cursor on the post you want to report "
			} else {
				msg = s.reportPost(base, &posts[under]) + " "
			}
		case tn3270.F20:
			msg = s.print(document{Title: store.StripTags(t.Title), Kind: "Topic", Lines: s.topicText(t)}) + " "
		case tn3270.F22, tn3270.KeyEnter:
			if l := linkUnder(base, r.Row, r.Col); l != "" && r.Row >= 3 && under >= 0 {
				msg = s.follow(l)
				continue
			}
			if r.Key == tn3270.KeyEnter {
				continue
			}
			if under >= 0 {
				msg = s.copyLink("post", t.Title, posts[under].ID)
			} else {
				msg = s.copyLink("topic", t.Title, t.ID)
			}
		}
	}
}

// topicText is the whole topic as text with color tags, for printing.
func (s *Session) topicText(t *store.Topic) []string {
	posts, _ := s.srv.DB.Posts(t.ID)
	out := []string{"Topic: " + store.StripTags(t.Title), "Conference: " + t.ConfName, "By: " + t.Author + " on " + s.date(t.Created), ""}
	for _, p := range posts {
		out = append(out, "<<blue>>"+p.Author+" wrote on "+s.date(p.Created)+":<<green>>")
		out = append(out, strings.Split(p.Content, "\n")...)
		out = append(out, "<<green>>")
	}
	return out
}

func topicHelp(p *Panel) {
	l := []string{"Topic View - Function Keys", ""}
	for _, k := range []string{"F2  = Show oldest first (this topic only)", "F3  = Return to topics list", "F4  = Reply to topic", "F5  = I like this topic",
		"F6  = Edit your own post (within 3 hours)", "F7  = Scroll up     F14 = Half-scroll up", "F8  = Scroll down   F15 = Half-scroll down",
		"F10 = Save topic to Notes", "F12 = Show newest first (this topic only)", "F13 = View PUBLIC note (cursor on user)",
		"F16 = Watch topic: mail about new replies", "F17 = Report post at cursor to moderators", "F20 = Send topic as PDF email",
		"F22 = Copy/follow bbs:// link at cursor", "", "F23 = Virtual Sessions list", "F24 = Next Virtual Session"} {
		if k != "" {
			k = "  " + k
		}
		l = append(l, k)
	}
	l = append(l, "", "  Press ENTER to close this help")
	for i := range l {
		if l[i] != "" {
			l[i] = "|T" + l[i]
		}
	}
	popup(p, 1, 16, 49, turquoise, l...)
}

// aboutUser shows the PUBLIC note of a user, or that there is none. It returns
// false if there is no such user.
func (s *Session) aboutUser(name string) bool {
	u, err := s.srv.DB.UserByName(name)
	if err != nil {
		return false
	}
	from := map[string]string{"rolodex": "User Rolodex", "topic_view": "Topic", "mail_view": "Message", "oneliners": "One Liners", "chat": "Chat"}[s.At()]
	if from == "" {
		from = screenName(s.At())
	}
	defer s.at(s.At())
	n, err := s.srv.DB.NoteBySubject(u.ID, "PUBLIC")
	lines := markup("No About Me.", 79, white)
	if err == nil {
		lines = markup(n.Content, 79, green)
		if u.ID != s.User().ID {
			s.srv.views.Store(n.ID, store.Now())
		}
	}
	top, msg := 0, ""
	for {
		s.at("about_user")
		p := s.panel()
		p.Text(0, 1, red, tn3270.Cut(u.Name, 7)).Text(0, 9, turquoise, points(u.Karma)).Text(0, 15, white, "About Me")
		if err == nil {
			p.Text(0, 38, blue, "Created: "+s.local(n.Created).Format("02 Jan 2006")).Text(0, 59, green, "Updated: "+s.local(n.Updated).Format("02 Jan 2006"))
		}
		rule(p, 1)
		size := p.Rows - 5
		for i := 0; i < size && top+i < len(lines); i++ {
			spans(p, 2+i, 1, lines[top+i])
		}
		message(p, msg)
		k := "F3=Return to " + from
		if len(lines) > size {
			k += "  F7=Up  F8=Down"
		}
		keys(p, blue, k)
		p.Cursor(1, 1)
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F7:
			top = max(0, top-size)
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			}
		case tn3270.F22:
			if l := linkUnder(p, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else {
				msg = "No bbs:// link under the cursor"
			}
		case tn3270.F3, tn3270.KeyEnter, tn3270.F12:
			return true
		}
	}
}

// search asks for a text and lists the topics that contain it.
func (s *Session) search() {
	msg, v := "", ""
	for {
		s.at("search")
		p := s.panel()
		title(p, "Search Content")
		p.Text(3, 1, green, "Search for:")
		input(p, "text", 3, 13, 40, v, turquoise)
		p.Text(5, 1, blue, "Topic titles are searched first, then the text of all posts.")
		message(p, msg)
		keys(p, blue, "F3=Return  Enter=Search")
		r := s.Show(p.CursorTo("text"))
		msg = ""
		if r.Key == tn3270.F3 {
			return
		}
		if v = field(r, "text"); r.Key != tn3270.KeyEnter || v == "" {
			continue
		}
		l, err := s.srv.DB.Topics(s.User(), 0, v)
		if err != nil {
			msg = failed(err)
			continue
		}
		if len(l) == 0 {
			msg = "Nothing found for " + v
			continue
		}
		s.topicList(0, v)
	}
}
