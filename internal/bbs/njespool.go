package bbs

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/nje"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

func queueState(q nje.Queued) string {
	switch {
	case q.Held != "":
		return "held: " + q.Held
	case q.Sending:
		return "sending"
	case !q.Up:
		return "line down"
	}
	return "queued"
}

// spoolSize is a size in at most 6 characters.
func spoolSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	}
	return strconv.FormatInt(n, 10)
}

// party is the sender or the receiver of a received file.
func party(r *nje.Received, which string) string {
	return cmp.Or(r.Get(which+"_user"), "?") + "@" + r.Get(which+"_node")
}

// newestFirst lists the received files.
func newestFirst(n *nje.Node) []nje.Received {
	l := n.Received()
	slices.Reverse(l)
	return l
}

func fileKind(r *nje.Received) string { return r.Get("kind") }

// njeSpoolCommand is SPOOL on the command line of the lines.
func (s *Session) njeSpoolCommand(n *nje.Node, arg []string) (string, *njeText, error) {
	if len(arg) == 2 {
		id, err := strconv.Atoi(strings.TrimPrefix(arg[1], "#"))
		if err != nil || id < 1 {
			return "", nil, errors.New(useSpool)
		}
		switch strings.ToUpper(arg[0]) {
		case "DELETE":
			if err := n.Delete(id); err != nil {
				return "", nil, err
			}
			log.Printf("NJE ADMIN %s: spool #%d deleted", s.User().Name, id)
			return fmt.Sprintf("spool #%d deleted", id), nil, nil
		case "RELEASE":
			q, err := n.Release(id)
			if err != nil {
				return "", nil, err
			}
			log.Printf("NJE ADMIN %s: spool #%d released", s.User().Name, id)
			return fmt.Sprintf("spool #%d queued again via %s", id, q.Via), nil, nil
		}
		return "", nil, errors.New(useSpool)
	}
	if len(arg) > 2 {
		return "", nil, errors.New(useSpool)
	}
	if len(arg) == 1 {
		if strings.EqualFold(arg[0], "RELEASE") || strings.EqualFold(arg[0], "DELETE") {
			return "", nil, errors.New("Use: SPOOL " + strings.ToUpper(arg[0]) + " id")
		}
		id, err := strconv.Atoi(strings.TrimPrefix(arg[0], "#"))
		if err != nil {
			return "", nil, errors.New(useSpool)
		}
		v := &njeText{head: fmt.Sprintf("Spool #%d", id)}
		add := func(k, t string) { v.rows = append(v.rows, fmt.Sprintf("%-14s %s", k, t)) }
		for _, r := range n.Received() {
			if r.ID == id {
				add("file", r.Path)
				add("size", fmt.Sprintf("%d bytes", r.Size))
				for _, m := range r.Meta {
					add(m[0], m[1])
				}
				return "", v, nil
			}
		}
		for _, q := range n.Queue() {
			if q.ID == id {
				add("name", q.Name)
				add("from", q.From)
				add("to", q.DestUser+"@"+q.Dest)
				add("via", q.Via)
				add("records", strconv.Itoa(q.Records))
				add("size", fmt.Sprintf("%d bytes", q.Bytes))
				add("queued", q.Stored.In(s.User().Location()).Format("2006-01-02 15:04:05"))
				add("status", queueState(q))
				return "", v, nil
			}
		}
		return "", nil, fmt.Errorf("no spool file #%d", id)
	}
	v := &njeText{head: fmt.Sprintf("%5s %-11s %-17s %-17s %-8s %-6s %s", "#", "RECEIVED", "FROM", "TO", "JOBNAME", "KIND", "STATUS / DSNAME")}
	files := newestFirst(n)
	for i := range files {
		r := &files[i]
		v.rows = append(v.rows, fmt.Sprintf("%5d %-11s %-17s %-17s %-8s %-6s %s", r.ID, s.stamp(r.When), party(r, "from"), party(r, "to"), r.Get("jobname"), fileKind(r), r.Get("dsname")))
	}
	if n.Inbox() == "" {
		v.rows = append(v.rows, "NJE files are not received (nje_inbox was refused, see the log)")
	} else if len(files) == 0 {
		v.rows = append(v.rows, "No files in the NJE spool")
	}
	if q := n.Queue(); len(q) > 0 {
		v.rows = append(v.rows, "", fmt.Sprintf("%d outbound file(s) waiting (pending until their link is up):", len(q)))
		for _, x := range q {
			v.rows = append(v.rows, fmt.Sprintf("%5d %-11s %-17s %-17s %-8s %-6s %s", x.ID, s.stamp(x.Stored), x.From, x.DestUser+"@"+x.Dest, tn3270.Cut(x.Name, 8), "out", queueState(x)))
		}
	}
	return "", v, nil
}

func (s *Session) stamp(t time.Time) string { return t.In(s.User().Location()).Format("01/02 15:04") }

// spoolRow is a line of the NJE Spool screen: a heading, a received file or
// one that waits.
type spoolRow struct {
	text string
	c    Color
	file *nje.Received
	out  *nje.Queued
}

func (r spoolRow) name() string {
	if r.file != nil {
		return fmt.Sprintf("#%d %s from %s", r.file.ID, r.file.Get("dsname"), party(r.file, "from"))
	}
	return fmt.Sprintf("#%d %s", r.out.ID, r.out.Name)
}

func (s *Session) spoolRows(n *nje.Node) (rows []spoolRow, files, queued int) {
	l, q := newestFirst(n), n.Queue()
	line := strings.Repeat("=", 62)
	rows = append(rows, spoolRow{text: "SPOOL " + line, c: blue},
		spoolRow{text: fmt.Sprintf("  %5s %-17s %-20s %-6s %7s %-11s %s", "#", "FROM", "NAME", "KIND", "SIZE", "RECEIVED", "MAIL"), c: turquoise})
	if n.Inbox() == "" {
		rows = append(rows, spoolRow{text: "NJE files are not received (nje_inbox was refused, see the log)", c: yellow})
	} else if len(l) == 0 {
		rows = append(rows, spoolRow{text: "      none", c: white})
	}
	for i := range l {
		r := &l[i]
		mail := ""
		if r.Get("delivered_mail") != "" {
			mail = "yes"
		}
		rows = append(rows, spoolRow{file: r, c: white, text: fmt.Sprintf("%5d %-17s %-20s %-6s %7s %-11s %s", r.ID, tn3270.Cut(party(r, "from"), 17),
			tn3270.Cut(r.Get("dsname"), 20), fileKind(r), spoolSize(r.Size), s.stamp(r.When), mail)})
	}
	rows = append(rows, spoolRow{}, spoolRow{text: "OUTBOUND " + line[3:], c: blue},
		spoolRow{text: fmt.Sprintf("  %5s %-17s %-8s %-13s %7s %-11s %s", "#", "TO", "VIA", "NAME", "SIZE", "QUEUED", "STATUS"), c: turquoise})
	if len(q) == 0 {
		rows = append(rows, spoolRow{text: "      none", c: white})
	}
	for i := range q {
		x := &q[i]
		state, c := queueState(*x), green
		if x.Held != "" {
			c = red
		} else if !x.Up {
			c = yellow
		}
		name, _, _ := strings.Cut(x.Name, " to ")
		id := strconv.Itoa(x.ID)
		if n.Inbox() == "" {
			id = "-"
		}
		rows = append(rows, spoolRow{out: x, c: c, text: fmt.Sprintf("%5s %-17s %-8s %-13s %7s %-11s %s", id, tn3270.Cut(x.DestUser+"@"+x.Dest, 17), x.Via,
			tn3270.Cut(name, 13), spoolSize(int64(x.Bytes)), s.stamp(x.Stored), tn3270.Cut(state, 9))})
	}
	return rows, len(l), len(q)
}

// njeSpool shows the received files and those that wait.
func (s *Session) njeSpool() {
	msg, good, page := "", false, 0
	for s.allowed(true) {
		s.at("nje_spool")
		p := s.panel()
		n := s.njeHead(p, 1, 15, "Node ")
		p.Text(0, 35, white, "NJE Spool").Text(0, 71, turquoise, s.now().Format("15:04:05"))
		size := p.Rows - 5
		var rows []spoolRow
		var files, queued int
		if n != nil {
			rows, files, queued = s.spoolRows(n)
		} else {
			p.Text(2, 1, yellow, njeStopped)
		}
		first, last, _ := pages(len(rows), size, &page)
		if n != nil {
			p.Text(1, 1, blue, fmt.Sprintf("Spool %d  Outbound %d  Rows %d-%d of %d", files, queued, first+1, last, len(rows)))
		}
		for i, r := range rows[first:last] {
			if r.file != nil || r.out != nil {
				input(p, "s"+strconv.Itoa(i), 2+i, 1, 1, "", turquoise)
				p.Text(2+i, 3, r.c, tn3270.Cut(r.text, 76))
			} else {
				p.Text(2+i, 1, r.c, tn3270.Cut(r.text, 78))
			}
		}
		c := red
		if good {
			c = green
		}
		p.Text(-2, 1, c, tn3270.Cut(msg, 78))
		p.Text(-1, 1, blue, "F1=Help F3=Back F5=Refresh F7/F8=Page  Sel: D=delete R=release")
		p.Cursor(p.Rows-1, 1)
		if len(p.Inputs) > 0 {
			p.CursorTo(p.Inputs[0].Name)
		}
		r := s.Show(p)
		msg, good = "", false
		switch r.Key {
		case tn3270.F1:
			q := p.Clone().Freeze()
			popup(q, 1, 3, 72, green, "|TNJE Spool - Help", "", "|WSpool (received): files NJE stored in nje_inbox, newest first.",
				"|W  MAIL = delivered as BBS mail. D deletes the file and its .meta.", "|WOutbound: files waiting for a line, on disk (# = spool id):",
				"|W  queued / line down: sent when the line is up; held: a send or", "|W  route failed, R routes it again. Files queued in memory (# -)",
				"|W  only exist without a usable nje_inbox.", "|WD deletes any file (asks, F9 confirms), a queued one unless it is",
				"|W  being sent right now. Deleted outbound files are logged.", "", "|WEnter/F5 refresh  F7/F8 page  F3 back to Manage NJE Lines", "", "|YPress any key to close")
			s.Show(q)
		case tn3270.F3:
			return
		case tn3270.F7:
			page--
		case tn3270.F8:
			page++
		case tn3270.KeyEnter:
			var drop, free []spoolRow
			for i, x := range rows[first:last] {
				switch v := strings.ToUpper(field(r, "s"+strconv.Itoa(i))); v {
				case "":
				case "D":
					drop = append(drop, x)
				case "R":
					free = append(free, x)
				default:
					msg = "Selectors: D=delete R=release"
				}
			}
			if msg != "" {
				break
			}
			var out []string
			good = true
			for _, x := range free {
				t, err := s.spoolRelease(n, x)
				if err != nil {
					t, good = err.Error(), false
				}
				out = append(out, t)
			}
			if len(drop) > 0 {
				t, ok := s.spoolDelete(p, n, drop)
				out, good = append(out, t), good && ok
			}
			msg = strings.Join(out, "; ")
		}
		if s.leave {
			return
		}
	}
}

func (s *Session) spoolRelease(n *nje.Node, x spoolRow) (string, error) {
	switch {
	case x.file != nil:
		return "", fmt.Errorf("#%d is a received file: R releases held outbound files", x.file.ID)
	case x.out.Held == "":
		return "", fmt.Errorf("#%d is not held (%s via %s): nothing to release", x.out.ID, queueState(*x.out), x.out.Via)
	}
	q, err := n.Release(x.out.ID)
	if err != nil {
		return "", err
	}
	log.Printf("NJE ADMIN %s: spool #%d released", s.User().Name, q.ID)
	return fmt.Sprintf("#%d queued again", q.ID), nil
}

func (s *Session) spoolDelete(base *Panel, n *nje.Node, l []spoolRow) (string, bool) {
	head := "Delete spool file " + l[0].name() + "?"
	if len(l) > 1 {
		head = fmt.Sprintf("Delete %d spool files?", len(l))
	} else if l[0].out != nil {
		head = "Delete queued " + l[0].name() + "?"
	}
	q := base.Clone().Freeze()
	centered(q, 66, red, "|W"+tn3270.Cut(head, 62), "", "|YPress F9 to DELETE", "|TPress any other key to cancel")
	if s.Show(q).Key != tn3270.F9 || !s.allowed(true) {
		return "Nothing deleted", false
	}
	var done, failed []string
	for _, x := range l {
		id := 0
		if x.file != nil {
			id = x.file.ID
		} else {
			id = x.out.ID
		}
		if err := n.Delete(id); err != nil {
			failed = append(failed, err.Error())
			continue
		}
		done = append(done, x.name())
		log.Printf("NJE ADMIN %s: deleted %s", s.User().Name, x.name())
	}
	if len(failed) > 0 {
		return failed[0], false
	}
	if len(done) == 1 {
		return "Deleted " + done[0], true
	}
	return fmt.Sprintf("%d spool files: %s", len(done), "deleted"), true
}
