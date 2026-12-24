package bbs

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// notes lists the personal notes of the user.
func (s *Session) notes() {
	db := s.srv.DB
	search, msg := "", ""
	t := &table{first: 5, keep: 3, sel: white, cursor: "search"}
	for !s.leave {
		s.at("notes")
		u := s.User()
		l, err := db.Notes(u.ID, search)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 31, white, "Personal Notes")
			p.Text(1, 1, green, "Search:")
			input(p, "search", 1, 9, 31, search, green)
			p.Text(1, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(2, 1, blue, "Total notes: "+strconv.Itoa(len(l)))
			p.Text(3, 1, green, "S Subject").Text(3, 37, green, "Viewed").Text(3, 45, green, "Size").Text(3, 51, green, "Updated").Text(3, 64, green, "Created")
			rule(p, 4)
			if len(l) == 0 {
				p.Text(5, 3, yellow, "No notes found. Press F5 to create a new note.")
			}
			message(p, msg)
			keys(p, blue, "F1=Help  F3=Main Menu  F5=New Note  F7=Prev  F8=Next")
		}
		t.row = func(p *Panel, row, i int) {
			n := l[i]
			p.Text(row, 3, turquoise, tn3270.Cut(n.Subject, 33))
			if n.Subject == "PUBLIC" || n.Subject == "FINGER" {
				p.Text(row, 37, yellow, map[bool]string{true: "YES", false: "NO"}[s.srv.viewed(n.ID, n.Updated)])
			}
			p.Text(row, 44, green, fmt.Sprintf("%5d", len(n.Content))).Text(row, 51, blue, s.local(n.Updated).Format("02 Jan 2006")).
				Text(row, 64, white, s.local(n.Created).Format("02 Jan 2006"))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.notesHelp(s.frozen(t))
		case tn3270.F3:
			return
		case tn3270.F5:
			msg = s.newNote()
		case tn3270.KeyEnter:
			if v := field(r, "search"); v != search {
				search, t.page = v, 0
				continue
			}
			var del []store.Note
			open := -1
			for _, m := range marks {
				if m.ch == "D" {
					del = append(del, l[m.i])
				} else if open < 0 {
					open = m.i
				}
			}
			switch {
			case len(del) > 1:
				msg = "Please mark only one note for deletion at a time"
			case len(del) == 1:
				msg = s.deleteNote(&del[0])
			case open >= 0:
				msg = s.viewNote(l[open].ID)
			case under >= 0:
				msg = s.viewNote(l[under].ID)
			}
		}
	}
}

func (s *Session) notesHelp(p *Panel) {
	l := []string{"Notes - Function Keys", "", "  F3  = Return to main menu", "  F5  = Create new note", "  F7  = Previous page", "  F8  = Next page", "",
		"  Enter on a note to view/edit it", "  Type 'D' in selector to delete", "", "Special Note Names (MUST be UPPERCASE):", "  FINGER    = Displayed when someone",
		"              fingers your username", "  PUBLIC    = Your public 'About Me'", "              visible to all users", "  SIGNATURE = F21 during Post and Mail edit",
		"              appends this signature", "  F23 = Virtual Sessions list", "  F24 = Next Virtual Session", "  Press ENTER to close this help"}
	for i := range l {
		if l[i] != "" {
			l[i] = "|R" + l[i]
		}
	}
	popup(p, 1, 16, 49, red, l...)
	s.Show(p)
}

func (s *Session) deleteNote(n *store.Note) string {
	for {
		p := s.panel()
		p.Text(0, 31, red, "Confirm Delete")
		p.Text(5, 16, white, "Are you sure you want to delete this note?")
		p.Text(7, 16, white, "Subject: "+tn3270.Cut(n.Subject, 50))
		p.Text(9, 16, red, "This action cannot be undone.")
		p.Text(12, 21, blue, "Press F9 to confirm deletion").Text(13, 21, blue, "Press F3 to cancel")
		p.Text(-1, 2, blue, "F3=Cancel  F9=Confirm Delete")
		p.Cursor(12, 20)
		switch s.Show(p).Key {
		case tn3270.F3:
			return "Note not deleted"
		case tn3270.F9:
			if err := s.srv.DB.DeleteNote(s.User().ID, n.ID); err != nil {
				return failed(err)
			}
			return "Note deleted"
		}
	}
}

func (s *Session) newNote() string {
	subject, msg := "", ""
	for {
		s.at("new_note")
		p := s.panel()
		p.Text(0, 31, white, "Create New Note")
		p.Text(3, 3, blue, "Subject:")
		input(p, "subject", 3, 12, 58, subject, green)
		p.Text(5, 3, green, "Enter the subject for your note, then press Enter.")
		p.Text(6, 3, green, "You'll be able to enter the note content in the next step.")
		message(p, msg)
		p.Text(-1, 2, blue, "F3=Cancel")
		r := s.Show(p.CursorTo("subject"))
		if r.Key == tn3270.F3 {
			return ""
		}
		subject = field(r, "subject")
		if r.Key != tn3270.KeyEnter {
			continue
		}
		if subject == "" {
			msg = "Subject cannot be empty"
			continue
		}
		if slices.Contains(store.Reserved, subject) {
			if _, err := s.srv.DB.NoteBySubject(s.User().ID, subject); err == nil {
				msg = "You already have a " + subject + " note; edit it instead"
				continue
			}
		}
		break
	}
	if s.editNote(&store.Note{UserID: s.User().ID, Subject: subject}) {
		return "Note saved"
	}
	return ""
}

func (s *Session) editNote(n *store.Note) bool {
	return s.edit("Note: "+n.Subject, n.Content, func(text string) string {
		if n.Subject == ".FORWARD" && !store.ValidEmail(strings.TrimSpace(text)) {
			return "A .FORWARD note holds one Internet address"
		}
		n.Content = text
		id, err := s.srv.DB.SaveNote(*n)
		if err != nil {
			return err.Error()
		}
		n.ID = id
		return ""
	})
}

func (s *Session) viewNote(id int64) string {
	db := s.srv.DB
	top, msg := 0, ""
	for !s.leave {
		s.at("note_view")
		n, err := db.Note(s.User().ID, id)
		if err != nil {
			return "That note is gone"
		}
		lines := fold(strings.Split(strings.ReplaceAll(n.Content, "\r", ""), "\n"), 79)
		p := s.panel()
		p.Text(0, 31, white, "View Note")
		p.Text(1, 1, white, "Note #"+strconv.FormatInt(n.ID, 10)).Text(1, 19, blue, "Created: "+s.local(n.Created).Format("02 Jan 2006")).
			Text(1, 50, blue, "Updated: "+s.local(n.Updated).Format("02 Jan 2006"))
		p.Text(2, 1, blue, "Subject:").Text(2, 10, red, n.Subject)
		size := p.Rows - 5
		top = min(top, max(0, len(lines)-1))
		for i := 0; i < size && top+i < len(lines); i++ {
			p.Text(3+i, 1, white, lines[top+i])
		}
		p.Text(-2, 1, red, msg)
		p.Text(-1, 2, blue, "F3=Back F5=Edit F7=Prev F8=Next F9=Delete F10=Post as Topic F22=Link")
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F3:
			return ""
		case tn3270.F5:
			s.editNote(n)
		case tn3270.F7:
			top = max(0, top-size)
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			}
		case tn3270.F9:
			if m := s.deleteNote(n); m == "Note deleted" {
				return m
			}
		case tn3270.F10:
			msg = s.postNote(n)
		case tn3270.F20:
			msg = s.print(document{Title: n.Subject, Kind: "Note", Lines: lines})
		case tn3270.F22, tn3270.KeyEnter:
			if l := linkUnder(p, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else if r.Key == tn3270.F22 {
				msg = "No bbs:// link under the cursor"
			}
		}
	}
	return ""
}

// postNote makes a topic of a note.
func (s *Session) postNote(n *store.Note) string {
	name, msg := tn3270.Cut(n.Subject, 45), ""
	for {
		p := s.panel()
		p.Text(0, 31, white, "New Topic Title")
		p.Text(3, 3, blue, "Title:")
		input(p, "title", 3, 10, 45, name, green)
		p.Text(-2, 1, red, msg)
		p.Text(-1, 2, blue, "F3=Cancel")
		r := s.Show(p.CursorTo("title"))
		if r.Key == tn3270.F3 {
			return ""
		}
		if name = field(r, "title"); r.Key != tn3270.KeyEnter {
			continue
		}
		if name == "" {
			msg = "Topic title cannot be empty"
			continue
		}
		break
	}
	conf := s.chooseConference("Select a conference for your topic")
	if conf == 0 {
		return ""
	}
	if _, err := s.srv.DB.CreateTopic(s.User().ID, conf, name, n.Content); err != nil {
		return failed(err)
	}
	s.srv.DB.UpdateKarma(s.User())
	return "Posted as topic " + name
}

// viewed reports whether somebody has read a public note since its last change.
func (s *Server) viewed(note int64, updated store.Time) bool {
	v, ok := s.views.Load(note)
	return ok && v.(store.Time) >= updated
}
