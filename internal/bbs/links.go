package bbs

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	noLink    = "That link is not available"
	noCopy    = "Nothing to copy here - put the cursor on an item"
	noneSaved = "No link copied yet - PF22"
)

// clip is the copied link, shared by the virtual sessions.
func (st *Station) clip() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.link
}

func (st *Station) setClip(link string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.link = link
}

// linkTo makes the bbs:// link of a thing. The name is only an ornament.
func linkTo(kind, name string, id int64) string {
	limit := 24
	if kind == "paste" {
		limit = 19
	}
	var b strings.Builder
	upper := true
	for _, r := range name {
		switch {
		case r > 126 || !unicode.IsLetter(r) && !unicode.IsDigit(r):
			upper = true
			continue
		case unicode.IsDigit(r):
			continue // digits would run into the number
		case upper:
			r = unicode.ToUpper(r)
			upper = false
		}
		if b.Len() < limit {
			b.WriteRune(r)
		}
	}
	return "bbs://" + kind + b.String() + strconv.FormatInt(id, 10)
}

// copyLink puts a link on the clipboard and returns the message about it.
func (s *Session) copyLink(kind, name string, id int64) string {
	l := linkTo(kind, name, id)
	s.setClip(l)
	return "Link copied: " + l
}

// pasteInto inserts the clipboard at the cursor of an input field. The text
// is returned unchanged with a message when it does not fit.
func (s *Session) pasteInto(in *tn3270.Input, r Response) (value, msg string) {
	v := r.Values[in.Name]
	l := s.clip()
	if l == "" {
		return v, noneSaved
	}
	at := min(max(r.Col-in.Col, 0), tn3270.Width(v))
	u := []rune(v)
	joined := string(u[:at]) + l + string(u[at:])
	if tn3270.Width(joined) > in.Len {
		return v, "The link does not fit into this field"
	}
	return joined, ""
}

// paste handles F22 on the menus.
func (s *Session) paste() {
	if s.clip() == "" {
		s.menu.msg = noneSaved
		return
	}
	s.menu.fill = s.clip()
}

var parseRE = regexp.MustCompile(`^bbs://(topic|post|item|user|conf|chat|paste|poll|group|subject|article|event)[A-Za-z]*(\d+)$`)

// follow opens what a link refers to. It returns a message if that is not
// there, or not for this user.
func (s *Session) follow(link string) string {
	link = strings.TrimSpace(link)
	if m := sheetLink.FindStringSubmatch(link); m != nil {
		return s.openSheet(m[1], m[2], 0)
	}
	m := parseRE.FindStringSubmatch(link)
	if m == nil {
		return noLink
	}
	id, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return noLink
	}
	db, u := s.srv.DB, s.User()
	switch m[1] {
	case "topic":
		t, err := db.Topic(u, id)
		if err != nil {
			return noLink
		}
		s.topicAt(t, 0)
	case "post":
		p, err := db.Post(id)
		if err != nil {
			return noLink
		}
		t, err := db.Topic(u, p.Topic)
		if err != nil {
			return noLink
		}
		s.topicAt(t, id)
	case "conf":
		c, err := db.Conference(u, id)
		if err != nil {
			return noLink
		}
		s.topics(c.ID)
	case "item":
		i, err := db.Item(id)
		if err != nil {
			return noLink
		}
		s.itemView(i)
	case "user":
		o, err := db.UserByID(id)
		if err != nil || o.System() || !s.aboutUser(o.Name) {
			return noLink
		}
	case "chat":
		l, err := db.ChatLine(id)
		if err != nil {
			return "That chat message is not available"
		}
		s.chatAt(l.ID)
	case "poll":
		if _, err := db.Poll(id, u.ID); err != nil {
			return noLink
		}
		s.pollView(id)
	case "group", "subject", "article":
		return s.followNews(m[1], id)
	case "event":
		return s.eventView(id)
	case "paste":
		p, err := db.Paste(id)
		if err != nil {
			return noLink
		}
		s.pasteView(p)
	}
	return ""
}
