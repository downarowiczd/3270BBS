package bbs

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/basic"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// basicFront connects the interpreter with the terminal and the board.
type basicFront struct {
	*programScreen
	lib *basic.Library
}

// basic is Timesharing BASIC.
func (s *Session) basic() {
	s.at("BASIC")
	lib := s.library(".bas")
	t := newProgramScreen(s, "BASIC")
	front := basicFront{t, lib}
	sh := basic.NewShell(front, *lib)
	t.add(outRow{col: 25, text: "TIMESHARING BASIC/3270BBS V3.0.1", color: turquoise})
	t.say("512135 bytes free", "TYPE HELP FOR COMMANDS, BYE TO EXIT", "LANGUAGE MANUAL: https://tinyurl.com/TIMESHARINGBASIC", "READY")
	for {
		in, key := t.read(">", true)
		switch key {
		case tn3270.KeyEnter:
		case tn3270.KeyClear:
			t.paging = nil
			t.clear()
			t.say("READY")
			continue
		case tn3270.F3:
			return
		default:
			continue
		}
		if strings.TrimSpace(in) == "" {
			if t.more() && t.paging == nil {
				t.say("READY")
			}
			continue
		}
		t.paging = nil
		stay, ready := true, false
		t.work(func() { stay, ready = sh.Exec(in) })
		if !stay {
			return
		}
		if ready && t.paging == nil {
			t.say("READY")
		}
	}
}

func basicColor(c basic.Color) Color {
	switch c {
	case basic.White:
		return white
	case basic.Red:
		return red
	case basic.Yellow:
		return yellow
	case basic.Pink:
		return pink
	case basic.Green:
		return green
	case basic.Blue:
		return blue
	}
	return turquoise
}

func outputRow(o basic.Output) outRow {
	r := outRow{col: 1, text: o.Text, color: basicColor(o.Color)}
	switch o.Effect {
	case "BLINK":
		r.hl = tn3270.Blink
	case "REVERSEVIDEO":
		r.hl = reverse
	}
	return r
}

func (f basicFront) Show(o basic.Output) { f.add(outputRow(o)) }
func (f basicFront) Clear()              { f.clear() }

// Partial shows a line that is not finished yet.
func (f basicFront) Partial(o basic.Output) {
	r := outputRow(o)
	f.mu.Lock()
	f.part = &r
	f.mu.Unlock()
	f.wake()
}

func (f basicFront) Ask(prompt string) (string, error) { return f.ask(prompt) }
func (f basicFront) Sleep(d time.Duration) error       { return f.wait(d) }
func (f basicFront) Stopped() error                    { return f.check() }
func (f basicFront) Now() time.Time                    { return f.s.now() }

func (f basicFront) Code(lines []basic.Line) {
	rows := []outRow{{col: 1}}
	for _, l := range lines {
		text := strconv.Itoa(l.Num) + " " + l.Text
		rows = append(rows, outRow{text: text, colors: basic.Paint(text, true)})
	}
	rows = append(rows, outRow{col: 1})
	if len(rows) < f.s.Rows() {
		f.add(rows...)
		return
	}
	f.pager(rows)
}

func (f basicFront) Page(lines []string) {
	var rows []outRow
	for _, l := range lines {
		rows = append(rows, outRow{col: 1, text: l, color: turquoise})
	}
	f.pager(rows)
}

func (f basicFront) Edit(file, text string, readOnly bool) (string, string, bool) {
	return f.edit(f.lib, file, text, readOnly)
}

func (f basicFront) Browse() (name string) {
	f.onSession(func() { name = f.s.fileBrowser(f.lib) })
	return name
}

func (f basicFront) Email(file, text string) { f.mail("BASIC", file, text) }

// mail sends a listing to the user, or puts it into held output.
func (t *programScreen) mail(what, file, text string) {
	u := t.s.User()
	d := document{Title: file, Wide: true}
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		d.Lines = append(d.Lines, untag(l))
	}
	if t.s.Prefs().PrintHeld {
		t.say("PRINTING TO HELD OUTPUT...")
		if _, err := hold(u.Name, d); err != nil {
			t.say("?" + strings.ToUpper(err.Error()))
			return
		}
		t.say("LISTING SENT TO HELD OUTPUT")
		return
	}
	switch {
	case !t.s.srv.mailEnabled():
		t.say("?EMAIL FUNCTIONALITY NOT CONFIGURED")
		return
	case u.Email == "":
		t.say("?NO EMAIL ADDRESS IN YOUR PROFILE", "SET YOUR EMAIL ADDRESS IN PROFILE SETTINGS")
		return
	case t.s.srv.mayMail(u, 1) != nil:
		t.say("?DAILY EMAIL LIMIT REACHED", "TRY AGAIN TOMORROW")
		return
	}
	t.say("GENERATING PDF...", "SENDING EMAIL TO "+u.Email+"...")
	if err := t.s.srv.mailDocument(u, d); err != nil {
		t.say("?" + strings.ToUpper(err.Error()))
		return
	}
	t.say("EMAIL SENT SUCCESSFULLY", "LISTING "+file+" EMAILED TO "+u.Email)
}

func (f basicFront) Started() {
	f.mu.Lock()
	f.log = nil
	f.mu.Unlock()
	f.started()
}

func (f basicFront) Ended(name, source string, err error) {
	rc := 0
	if err != nil && !errors.Is(err, basic.ErrBreak) {
		rc = 8
	}
	f.ended(name+".bas", rc)
}

// Data reads the board for $Mail, $Topic and the others.
func (f basicFront) Data(source string, args []int) map[string]string {
	s, db := f.s, f.s.srv.DB
	u := s.User()
	out := map[string]string{}
	iso := func(t store.Time) string { return s.local(t).Format("2006-01-02T15:04:05") }
	bit := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	n := 0
	if len(args) > 0 {
		n = args[len(args)-1]
	}
	switch source {
	case "USERINFO":
		out["username"], out["country"] = u.Name, u.Country
	case "TERMINFO":
		out["model"], out["codepage"] = "Mod2", "037"
		switch rows := s.Rows(); {
		case rows >= 43:
			out["model"] = "Mod4"
		case rows >= 32:
			out["model"] = "Mod3"
		}
		if s.term.Graphics {
			out["codepage"] = "310"
		}
	case "CHATMESSAGE":
		if l, _ := db.ChatHistory(store.Global, min(n, 10000)+1); len(l) > n {
			out["datetime"], out["username"], out["message"] = iso(l[0].Created), l[0].Author, store.StripTags(l[0].Content)
		}
	case "MAIL":
		if l, _ := db.Messages(u.ID, false, ""); n < len(l) {
			m := l[n]
			out["datetime"], out["from"], out["body"] = iso(m.Created), m.From, m.Text
			out["read"], out["replied"], out["id"] = bit(m.Read != 0), bit(m.Replied != 0), strconv.FormatInt(m.ID, 10)
		}
	case "TOPIC":
		if l := topicsOf(db, u); n < len(l) {
			t := l[n]
			out["id"], out["title"], out["author"] = strconv.FormatInt(t.ID, 10), t.Title, t.Author
			out["conference"], out["datetime"] = t.ConfName, iso(t.Created)
			out["posts"], out["views"], out["likes"] = strconv.FormatInt(t.Posts, 10), strconv.FormatInt(t.Views, 10), strconv.FormatInt(t.Likes, 10)
		}
	case "POST":
		t, err := db.Topic(u, int64(args[0]))
		if err != nil {
			break
		}
		if l, _ := db.Posts(t.ID); n < len(l) {
			x := l[n]
			k := db.Reactions(t.ID)[x.ID]
			out["id"], out["author"], out["body"] = strconv.FormatInt(x.ID, 10), x.Author, x.Content
			out["datetime"], out["likes"], out["dislikes"] = iso(x.Created), strconv.Itoa(k[0]), strconv.Itoa(k[1])
		}
	}
	return out
}

func topicsOf(db *store.DB, u *store.User) []store.Topic {
	l, _ := db.Topics(u, 0, "")
	return l
}
