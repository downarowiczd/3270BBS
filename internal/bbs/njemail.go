package bbs

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/nje"
	"github.com/downarowiczd/3270BBS/internal/store"
)

const (
	njeRecipients = 5
	njeNoteLines  = 2000
)

// njeAddress is a user of another node.
type njeAddress struct{ user, node string }

func (a njeAddress) String() string { return a.user + "@" + a.node }

// njeAddresses reads the recipients of a NOTE.
func (s *Server) njeAddresses(text string) ([]njeAddress, error) {
	l := addresses(text)
	if len(l) > njeRecipients {
		return nil, fmt.Errorf("too many NJE recipients (%d), the limit is %d", len(l), njeRecipients)
	}
	var out []njeAddress
	for _, t := range l {
		u, n, ok := strings.Cut(t, "@")
		if !ok || u == "" || n == "" || strings.Contains(n, "@") {
			return nil, fmt.Errorf("NJE address must be user@node: %s", t)
		}
		user, ok := nje.NodeName(u)
		if !ok {
			return nil, fmt.Errorf("invalid NJE user (1-8 of A-Z 0-9 @#$): %s", u)
		}
		node, ok := nje.NodeName(n)
		if !ok {
			return nil, fmt.Errorf("NJE node %s is not defined", strings.ToUpper(n))
		}
		d := s.nje.Node()
		if d == nil {
			return nil, errNJEOff
		}
		if node == d.Local() {
			if s.njeUser(user) == nil {
				return nil, fmt.Errorf("user %s not known at %s", user, node)
			}
		} else if _, err := d.Route(node); err != nil {
			return nil, fmt.Errorf("NJE node %s is not defined", node)
		}
		a := njeAddress{user, node}
		if slices.Contains(out, a) {
			return nil, fmt.Errorf("duplicate NJE recipient: %s", a)
		}
		out = append(out, a)
	}
	return out, nil
}

// noteLines writes the NOTE as VM and MVS users know it.
func noteLines(from, node string, to njeAddress, cc []njeAddress, subject, text string, now time.Time) []string {
	out := []string{"Date: " + now.Format("2 January 2006, 15:04:05 -0700"), "From: " + from + " at " + node}
	list := func(head string, l []njeAddress) {
		line := head
		for i, a := range l {
			t := a.user + " at " + a.node
			if i < len(l)-1 {
				t += ", "
			}
			if len(line)+len(t) > 74 && line != head {
				out = append(out, strings.TrimRight(line, " "))
				line = "      "
			}
			line += t
		}
		out = append(out, line)
	}
	list("To:   ", []njeAddress{to})
	if len(cc) > 0 {
		list("cc:   ", cc)
	}
	out = append(out, "Subject: "+njeClean(store.StripTags(subject)), "")
	return append(out, plain(text, 80)...)
}

// noteRecords writes lines as card images.
func noteRecords(lines []string) [][]byte {
	var out [][]byte
	for _, l := range lines {
		l = strings.Map(func(r rune) rune {
			if r > 0xFF {
				return '?'
			}
			return r
		}, l)
		b := nje.Encode(l)
		for len(b) < 80 {
			b = append(b, 0x40)
		}
		out = append(out, b[:80])
	}
	return out
}

// sendNotes sends a NOTE to users of other nodes.
func (s *Server) sendNotes(u *store.User, to []njeAddress, subject, text string) error {
	n := s.nje.Node()
	if n == nil {
		return errNJEOff
	}
	from, now := strings.ToUpper(u.Name), time.Now().In(u.Location())
	lines := make([][]string, len(to))
	for i, a := range to {
		others := slices.Concat(to[:i], to[i+1:])
		lines[i] = noteLines(from, n.Local(), a, others, subject, text, now)
		if len(lines[i]) > njeNoteLines {
			return fmt.Errorf("mail too long for NJE (%d lines, max %d)", len(lines[i]), njeNoteLines)
		}
	}
	if err := s.nje.allow(u.ID, len(to)); err != nil {
		return err
	}
	up := map[string]bool{}
	for _, l := range n.Lines() {
		up[l.Node] = l.State == nje.Up
	}
	for i, a := range to {
		if a.node == n.Local() {
			if err := s.noteHere(u, a, lines[i], subject); err != nil {
				return err
			}
			continue
		}
		recs, now := noteRecords(lines[i]), now.UTC()
		f := &nje.File{From: n.Local(), FromUser: from, To: a.node, ToUser: a.user, Job: from, Programmer: from, DSName: "NOTE", Step: "NOTE", Proc: from,
			Punch: true, RecFM: 0x80, LRECL: 80, Entered: now,
			Records: nje.EncodeNetData(&nje.NetData{From: n.Local(), FromUser: from, To: a.node, ToUser: a.user, Time: now, DSName: "NOTE", RecFM: 0x9000, LRECL: 80, Note: true, Records: recs})}
		_, err := n.Send("NOTE to "+a.String(), f, func(err error) {
			switch {
			case err == nil:
				s.nje.add(u.ID, green, true, "NOTE to %s sent", a)
			case errors.Is(err, nje.ErrDeleted):
				s.nje.add(u.ID, red, true, "NOTE to %s deleted by an admin, not sent", a)
			default:
				s.nje.add(u.ID, red, true, "NOTE to %s failed: %v", a, err)
				log.Printf("NJE NOTE to %s failed: %v, from %s", a, err, u.Name)
			}
		})
		if err != nil {
			return fmt.Errorf("NJE %s: %w", a, err)
		}
		state := "queued"
		if via, err := n.Route(a.node); err == nil && !up[via] {
			state = "queued, line down"
		}
		s.nje.add(u.ID, green, true, "NOTE to %s %s, %d records", a, state, len(recs))
		log.Printf("NJE NOTE to %s %s, %d records, from %s", a, state, len(recs), u.Name)
	}
	return nil
}

// noteHere delivers a NOTE to a user of this node.
func (s *Server) noteHere(from *store.User, a njeAddress, lines []string, subject string) error {
	u := s.njeUser(a.user)
	if u == nil {
		return fmt.Errorf("user %s not known at %s", a.user, a.node)
	}
	if err := s.DB.SendMail(from, []*store.User{u}, subject, strings.Join(lines, "\n")); err != nil {
		return err
	}
	s.nje.add(from.ID, green, true, "NOTE to %s delivered here", a)
	s.poke(u.ID, "New mail from "+from.Name)
	return nil
}

// isNJENote tells whether a file is a NOTE and not some data set.
func isNJENote(a *nje.Arrival) bool {
	for i, l := range a.Lines {
		if i == 5 {
			break
		}
		if l = strings.ToUpper(strings.TrimSpace(l)); strings.HasPrefix(l, "DATE:") || strings.HasPrefix(l, "FROM:") {
			return true
		}
	}
	return false
}

// noteSubject is that of the header, which ends with an empty line.
func noteSubject(lines []string, from string) string {
	for i, l := range lines {
		if l = strings.TrimSpace(l); l == "" && i > 0 {
			break
		}
		if len(l) > 8 && strings.EqualFold(l[:8], "subject:") {
			if t := strings.TrimSpace(njeClean(l[8:])); t != "" {
				return t
			}
		}
	}
	return "NOTE from " + from
}

// tooMany counts a NOTE for one sender, recipient or line and reports whether
// there were more than the limit in the last minute.
func (d *njeDesk) tooMany(what, name string, limit int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	key, now := what+" "+name, time.Now()
	for k, l := range d.notes {
		if l = slices.DeleteFunc(l, func(t time.Time) bool { return now.Sub(t) > time.Minute }); len(l) == 0 {
			delete(d.notes, k)
		} else {
			d.notes[k] = l
		}
	}
	if len(d.notes[key]) >= limit {
		return true
	}
	d.notes[key] = append(d.notes[key], now)
	return false
}

// njeNoteIn delivers a NOTE from another node as mail.
func (s *Server) njeNoteIn(a *nje.Arrival, u *store.User) {
	f := a.File
	who := njeAddress{f.FromUser, f.From}
	if who.user == "" {
		who.user = "UNKNOWN"
	}
	origin := who.String()
	if n := s.nje.Node(); n != nil && f.From == n.Local() {
		origin += " via " + a.Line // it only says that it is from here
	}
	for _, c := range []struct {
		what, name string
		limit      int
	}{{"sender", origin, 10}, {"recipient", u.Name, 30}, {"link", a.Line, 60}} {
		if s.nje.tooMany(c.what, c.name, c.limit) {
			log.Printf("NJE NOTEs to %s over the %s cap: spool only, from %s via %s", u.Name, c.what, origin, a.Line)
			return
		}
	}
	var body []string
	for _, l := range a.Lines {
		if !strings.HasPrefix(strings.ToUpper(l), "USEROPTIONS:") {
			body = append(body, strings.TrimRight(l, " "))
		}
	}
	subject := noteSubject(body, origin)
	ok, err := s.DB.ReceiveNote(u, origin, subject, strings.Join(body, "\n"))
	switch {
	case err != nil:
		log.Printf("NJE NOTE to %s not mailed: %v", u.Name, err)
	case !ok:
		log.Printf("NJE NOTE to %s dropped: blocked sender %s", u.Name, origin)
	default:
		if a.Path != "" {
			if err := nje.AddMeta(a.Path, "delivered_mail", u.Name); err != nil {
				log.Printf("NJE: %v", err)
			}
		}
		log.Printf("NJE NOTE to %s mailed: from %s, %s", u.Name, origin, plural(len(a.Records), "record"))
		s.nje.add(u.ID, white, true, "NOTE from %s delivered to your mail", origin)
		s.poke(u.ID, "New mail from "+origin)
	}
}
