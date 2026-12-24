package bbs

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// maxReminder is how long before an event a reminder can be sent.
const maxReminder = 30 * 24 * 60

// events is the calendar of the community, with the user's private entries.
func (s *Session) events() {
	db := s.srv.DB
	msg, note, past := "", "", false
	t := &table{first: 4, keep: 3, sel: white}
	for !s.leave {
		s.at("events")
		u := s.User()
		now := store.Now()
		// An event stays in the list for some hours after its begin.
		from, to, head := now-4*3600, store.Time(0), "Coming Events"
		if past {
			from, to, head = now-365*86400, now, "Past Events"
		}
		l, err := db.Events(u.ID, from, to)
		if err != nil {
			msg = failed(err)
		}
		if past {
			for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
				l[i], l[j] = l[j], l[i]
			}
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 1, white, head).Text(0, 28, blue, "Times are "+u.TimeZone()).Text(0, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(1, 1, blue, "S=View  R=Remind me / do not  E=Edit  D=Delete")
			p.Text(2, 1, green, "S When").Text(2, 24, green, "Event").Text(2, 62, green, "By").Text(2, 71, green, "Reminder")
			rule(p, 3)
			if len(l) == 0 {
				p.Text(6, 15, yellow, "Nothing in the calendar - press F5 to add an event")
			}
			p.Text(-2, 1, red, msg)
			p.Text(-2, 1, green, note)
			k := "F10=Past events"
			if past {
				k = "F10=Coming events"
			}
			keys(p, blue, "F1=Help  F3=Return  F5=Add  F7=Prev  F8=Next  "+k+"  F22=Link")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			at := s.local(x.Starts)
			c := turquoise
			if at.Format(time.DateOnly) == s.now().Format(time.DateOnly) {
				c = yellow
			}
			p.Text(row, 3, c, at.Format("Mon 02Jan2006 15:04")).Text(row, 24, white, tn3270.Ellipsis(x.Title, 36))
			if x.Private.On() {
				p.Text(row, 62, pink, "private")
			} else {
				p.Text(row, 62, red, tn3270.Cut(x.Author, 8))
			}
			if x.Minutes >= 0 && x.Starts > now {
				p.Text(row, 71, green, lead(x.Minutes))
			}
		}
		r, marks, under := s.table(t)
		msg, note = "", ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 76, green, "|TCalendar - Help", "", "Everyone sees the events in this list, except your private ones.", "All times are in your own time zone.", "",
				"F5    Add an event, public or private", "F10   Switch between coming and past events", "F22   Copy the link of the event under the cursor", "",
				"R     Remind me: you get a mail before the event begins, and a line on", "      your screen if you are logged on. R again takes it back.", "",
				"To be reminded of something, type on the menu:", "|W  REMIND 30 Take the bread out         in 30 minutes; also 2h or 3d", "|W  REMIND 18:30 Call Bob                today, or tomorrow if it is later",
				"|W  REMIND 2027-01-15 18:30 Meeting      on that day", "", "|YPress Enter to close")
		case tn3270.F3:
			return
		case tn3270.F5:
			if e := s.editEvent(store.CalendarEvent{UserID: u.ID, Minutes: 60}); e != nil {
				note, past = "Added: "+e.Title, false
			}
		case tn3270.F10:
			past, t.page = !past, 0
		case tn3270.F22:
			if under < 0 {
				msg = noCopy
			} else {
				msg = s.copyLink("event", l[under].Title, l[under].ID)
			}
		case tn3270.KeyEnter:
			if i := pick(marks, under); i >= 0 {
				op := "S"
				if len(marks) > 0 {
					op = marks[0].ch
				}
				if len(marks) > 1 {
					msg = "Please select one event at a time"
					break
				}
				msg, note = s.eventAction(op, l[i])
			}
		}
	}
}

// lead writes the time between a reminder and its event.
func lead(minutes int64) string {
	switch {
	case minutes == 0:
		return "on time"
	case minutes%1440 == 0:
		return fmt.Sprintf("%dd", minutes/1440)
	case minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dm", minutes)
}

// mayChange reports whether the user may edit or delete an event.
func (s *Session) mayChange(e *store.CalendarEvent) bool {
	return e.UserID == s.User().ID || !e.Private.On() && s.User().IsMod()
}

// eventAction does what a letter in the list or a key of the view stands for.
func (s *Session) eventAction(op string, e store.CalendarEvent) (msg, note string) {
	db, u := s.srv.DB, s.User()
	switch op {
	case "S", "V", "X", "/":
		return s.eventView(e.ID), ""
	case "R":
		if e.Minutes >= 0 {
			return failed(db.Remind(u.ID, &e, -1)), "You will not be reminded of " + e.Title
		}
		if e.Starts <= store.Now() {
			return "That event has begun already", ""
		}
		return failed(db.Remind(u.ID, &e, min(60, int64(e.Starts-store.Now())/60))), "You will be reminded of " + e.Title
	case "E":
		if !s.mayChange(&e) {
			return "You can only change your own events", ""
		}
		if x := s.editEvent(e); x != nil {
			return "", "Changed: " + x.Title
		}
	case "D":
		if !s.mayChange(&e) {
			return "You can only delete your own events", ""
		}
		if !s.confirmDelete("this event", "", "Event to delete:", []string{e.Title}) {
			return "", "Not deleted"
		}
		if msg = failed(db.DeleteEvent(e.ID)); msg != "" {
			return msg, ""
		}
		log.Printf("EVENT %d DELETED BY %s", e.ID, u.Name)
		return "", "Deleted: " + e.Title
	default:
		return "Type S, R, E or D in front of an event", ""
	}
	return "", ""
}

// eventView shows one event. It returns a message if it is not there.
func (s *Session) eventView(id int64) string {
	msg, note := "", ""
	for !s.leave {
		s.at("event_view")
		e, err := s.srv.DB.CalendarEvent(s.User().ID, id)
		if err != nil {
			return "That event is not available"
		}
		p := s.panel()
		title(p, "Event")
		p.Text(2, 1, white, e.Title)
		at := s.local(e.Starts)
		p.Text(4, 1, blue, "When:").Text(4, 12, turquoise, at.Format("Monday, 2 January 2006, 15:04")+" ("+s.User().TimeZone()+")")
		p.Text(5, 1, blue, "Where:").Text(5, 12, green, e.Place)
		p.Text(6, 1, blue, "Entered:").Text(6, 12, red, e.Author)
		if e.Private.On() {
			p.Text(6, 22, pink, "Private: only you see this")
		} else {
			p.Text(6, 22, green, plural(int(e.Reminded), "user")+" with a reminder")
		}
		p.Text(7, 1, blue, "Reminder:")
		if e.Minutes >= 0 {
			p.Text(7, 12, green, s.local(e.Starts-store.Time(e.Minutes*60)).Format("2 January 2006, 15:04"))
		} else {
			p.Text(7, 12, green, "none")
		}
		for i, l := range strings.Split(e.Details, "\n") {
			p.Text(9+i, 1, green, tn3270.Cut(l, 78))
		}
		p.Text(-2, 1, red, msg)
		p.Text(-2, 1, green, note)
		k := "F3=Return  F4=Remind me / do not"
		if s.mayChange(e) {
			k += "  F6=Edit  F9=Delete"
		}
		keys(p, blue, k+"  F22=Link")
		r := s.Show(p.Cursor(p.Rows-1, 1))
		msg, note = "", ""
		switch r.Key {
		case tn3270.F3, tn3270.KeyEnter:
			return ""
		case tn3270.F4:
			msg, note = s.eventAction("R", *e)
		case tn3270.F6:
			msg, note = s.eventAction("E", *e)
		case tn3270.F9:
			msg, note = s.eventAction("D", *e)
			if strings.HasPrefix(note, "Deleted") {
				return ""
			}
		case tn3270.F22:
			if l := linkUnder(p, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else {
				note = s.copyLink("event", e.Title, e.ID)
			}
		}
	}
	return ""
}

// detailRows is the number of lines for the description of an event.
const detailRows = 4

// editEvent asks for the fields of an event and stores it. It returns nil if
// the user cancels.
func (s *Session) editEvent(e store.CalendarEvent) *store.CalendarEvent {
	v := map[string]string{"title": e.Title, "place": e.Place, "private": yes(e.Private.On()), "remind": ""}
	head := "New Event"
	if e.Minutes >= 0 {
		v["remind"] = strconv.FormatInt(e.Minutes, 10)
	}
	if e.ID != 0 {
		head = "Edit Event"
		at := s.local(e.Starts)
		v["date"], v["time"] = at.Format("2006-01-02"), at.Format("15:04")
	}
	for i, l := range strings.Split(e.Details, "\n") {
		v["d"+strconv.Itoa(i)] = l
	}
	msg, cursor := "", "title"
	for {
		s.at("events")
		p := s.panel()
		title(p, head)
		p.Text(2, 1, green, "Event:")
		input(p, "title", 2, 12, 50, v["title"], turquoise)
		p.Text(4, 1, green, "Date:")
		input(p, "date", 4, 12, 10, v["date"], turquoise)
		p.Text(4, 24, blue, "YYYY-MM-DD, today is "+s.now().Format("2006-01-02"))
		p.Text(5, 1, green, "Time:")
		input(p, "time", 5, 12, 5, v["time"], turquoise)
		p.Text(5, 24, blue, "HH:MM, "+tn3270.Cut(s.User().TimeZone(), 40))
		p.Text(7, 1, green, "Where:")
		input(p, "place", 7, 12, 50, v["place"], turquoise)
		p.Text(9, 1, green, "Details:")
		for i := range detailRows {
			n := "d" + strconv.Itoa(i)
			input(p, n, 10+i, 3, 74, v[n], turquoise)
		}
		p.Text(15, 1, green, "Private (Y/N):")
		input(p, "private", 15, 32, 1, v["private"], turquoise)
		p.Text(15, 35, blue, "Y: only you see it")
		p.Text(16, 1, green, "Remind me, minutes before:")
		input(p, "remind", 16, 32, 5, v["remind"], turquoise)
		p.Text(16, 39, blue, "blank: no reminder; 1440 is a day")
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F3=Cancel  Enter=Save")
		r := s.Show(p.CursorTo(cursor))
		if r.Key == tn3270.F3 || s.leave {
			return nil
		}
		for k := range r.Values {
			v[k] = field(r, k)
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", v["date"]+" "+v["time"], s.User().Location())
		minutes := int64(-1)
		if v["remind"] != "" {
			n, err := strconv.ParseInt(v["remind"], 10, 64)
			if err != nil || n < 0 || n > maxReminder {
				msg, cursor = fmt.Sprintf("The reminder is a number of minutes from 0 to %d", maxReminder), "remind"
				continue
			}
			minutes = n
		}
		starts := store.Time(at.Unix())
		switch {
		case v["title"] == "":
			msg, cursor = "The event needs a name", "title"
			continue
		case err != nil:
			msg, cursor = "Enter a date like "+s.now().Format("2006-01-02")+" and a time like 18:30", "date"
			continue
		case starts <= store.Now() && starts != e.Starts:
			msg, cursor = "That is in the past", "date"
			continue
		case !isYes(v["private"]) && !strings.EqualFold(v["private"], "N"):
			msg, cursor = "Enter Y or N", "private"
			continue
		case isYes(v["private"]) && e.UserID != s.User().ID:
			msg, cursor = "Only the owner can make an event private", "private"
			continue
		}
		x := e
		x.Title, x.Place, x.Starts, x.Private = v["title"], v["place"], starts, store.B(isYes(v["private"]))
		var d []string
		for i := range detailRows {
			d = append(d, v["d"+strconv.Itoa(i)])
		}
		x.Details = strings.TrimRight(strings.Join(d, "\n"), "\n")
		if x.ID, err = s.srv.DB.SaveEvent(s.User().ID, x, minutes); err != nil {
			msg, cursor = err.Error(), "title"
			log.Printf("ERROR saving an event of %s: %v", s.name(), err)
			continue
		}
		return &x
	}
}

const remindUsage = "Usage: REMIND 30 text, REMIND 18:30 text or REMIND 2027-01-15 18:30 text"

var spanRE = regexp.MustCompile(`^(\d{1,5})([mhdMHD]?)$`)

// reminder reads the argument of REMIND: when, in the time zone of now, and
// what about.
func reminder(arg string, now time.Time) (at time.Time, text string, err error) {
	when, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
	text = strings.TrimSpace(text)
	if m := spanRE.FindStringSubmatch(when); m != nil {
		n, _ := strconv.Atoi(m[1])
		switch strings.ToLower(m[2]) {
		case "h":
			at = now.Add(time.Duration(n) * time.Hour)
		case "d":
			at = now.AddDate(0, 0, n)
		default:
			at = now.Add(time.Duration(n) * time.Minute)
		}
	} else if t, err := time.Parse("15:04", when); err == nil {
		at = time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
		if !at.After(now) {
			at = time.Date(now.Year(), now.Month(), now.Day()+1, t.Hour(), t.Minute(), 0, 0, now.Location())
		}
	} else if day, err := time.Parse("2006-01-02", when); err == nil {
		clock, rest, _ := strings.Cut(text, " ")
		t, err := time.Parse("15:04", clock)
		if err != nil {
			return at, "", errors.New(remindUsage)
		}
		text = strings.TrimSpace(rest)
		at = time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	}
	switch {
	case at.IsZero() || text == "":
		return at, "", errors.New(remindUsage)
	case !at.After(now):
		return at, "", errors.New("That is in the past")
	}
	return at, text, nil
}

// remindCommand makes a private event of REMIND; without an argument it opens
// the calendar.
func (s *Session) remindCommand(arg string) {
	if arg == "" {
		s.events()
		return
	}
	at, text, err := reminder(arg, s.now())
	if err != nil {
		s.menu.msg = err.Error()
		return
	}
	if _, err := s.srv.DB.SaveEvent(s.User().ID, store.CalendarEvent{UserID: s.User().ID, Title: tn3270.Cut(text, 50), Starts: store.Time(at.Unix()), Private: 1}, 0); err != nil {
		s.menu.msg = err.Error()
		return
	}
	s.menu.note = "I will remind you on " + at.Format("Mon 2 Jan at 15:04") + ": " + text
}

// sendReminders delivers the reminders that are due: as mail, so that nothing
// is lost, and on the screen of those who are logged on.
func (s *Server) sendReminders() {
	l, err := s.DB.DueReminders()
	if err != nil {
		log.Printf("ERROR reading the reminders: %v", err)
	}
	if len(l) == 0 {
		return
	}
	from, err := s.DB.UserByName("noreply")
	if err != nil {
		log.Printf("ERROR sending the reminders: %v", err)
		return
	}
	for _, d := range l {
		to, err := s.DB.UserByID(d.User)
		if err != nil || to.Closed.On() {
			continue
		}
		at := d.Starts.In(to.Location())
		text := "<<white>>" + d.Title + "\n<<green>>" + at.Format("Monday, 2 January 2006, 15:04") + " (" + to.TimeZone() + ")"
		if d.Place != "" {
			text += "\nWhere: " + d.Place
		}
		if d.Details != "" {
			text += "\n\n" + d.Details
		}
		text += "\n\n" + linkTo("event", d.Title, d.ID)
		if err := s.DB.SendMail(from, []*store.User{to}, "Reminder: "+d.Title, text); err != nil {
			log.Printf("ERROR reminding %s: %v", to.Name, err)
		}
		s.poke(to.ID, "REMINDER "+at.Format("15:04")+": "+d.Title)
	}
}
