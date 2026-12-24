package bbs

import (
	"fmt"
	"hash/fnv"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/federated"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// openFederation connects to the servers that are shared with other systems.
func (s *Server) openFederation() {
	c := s.Cfg()
	report := func(what string, v federated.Server, as string, ping func() error) {
		if err := ping(); err != nil {
			log.Printf("%s: FAILED (%s:%s) - %v", what, v.Host, v.Port, err)
			return
		}
		log.Printf("%s: Connected (%s:%s%s)", what, v.Host, v.Port, as)
	}
	if !c.News.Complete() || c.BBSName == "" {
		log.Printf("Newsgroups: Disabled")
	} else if n, err := federated.OpenNews(c.News, c.BBSName); err != nil {
		log.Printf("Newsgroups: FAILED (%s:%s) - %v", c.News.Host, c.News.Port, err)
	} else {
		s.news = n
		go report("Newsgroups", c.News, " as "+n.BBS(), n.Ping)
		if s.mailEnabled() {
			go s.newsDigests()
		}
	}
	if c.GlobalChat.Complete() {
		f, err := federated.OpenChat(c.GlobalChat, c.BBSName)
		if err != nil {
			log.Printf("GlobalChat: FAILED (%s:%s) - %v", c.GlobalChat.Host, c.GlobalChat.Port, err)
			return
		}
		s.fed = &fedRoom{Chat: f}
		go report("GlobalChat", c.GlobalChat, "", f.Ping)
	}
}

// fedRoom is the federated chat with the topic of this system.
type fedRoom struct {
	*federated.Chat
	mu     sync.Mutex
	topic  string
	active int // users in the last five minutes
	asked  time.Time
}

// count is the number of users for the logon screen. It never waits for the
// server: a new number is shown the next time.
func (f *fedRoom) count() int {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if time.Since(f.asked) > 30*time.Second {
		f.asked = time.Now()
		go func() {
			n, err := f.Active()
			if err != nil {
				n = 0
			}
			f.mu.Lock()
			f.active = n
			f.mu.Unlock()
		}()
	}
	return f.active
}

func (f *fedRoom) title(set *string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if set != nil {
		f.topic = *set
	}
	return f.topic
}

func fedColor(user, me string) Color {
	if user == me {
		return green
	}
	h := fnv.New32a()
	h.Write([]byte(user))
	return []Color{red, blue, pink, yellow, white}[h.Sum32()%5]
}

// fedRow is a line of the federated chat on the screen.
type fedRow struct {
	when, user, text string
	color            Color
	day, mention     bool
}

func (s *Session) fedRows(l []federated.Line, me string) []fedRow {
	var out []fedRow
	day := ""
	own := strings.ToLower("@" + s.User().Name)
	for i, x := range l {
		at := s.local(store.Time(x.At.Unix()))
		if d := strings.ToUpper(at.Format("02 Jan 2006")); d != day {
			if day = d; i > 0 {
				line := strings.Repeat("-", 23)
				out = append(out, fedRow{day: true, text: line + " " + d + " " + line})
			}
		}
		r := fedRow{when: at.Format("15:04"), user: tn3270.Cut(federated.Short(x.User), 10), color: fedColor(x.User, me)}
		r.mention = x.User != me && (strings.Contains(strings.ToLower(x.Text), own) || strings.Contains(strings.ToLower(x.Text), strings.ToLower(federated.Short(me))))
		for j, t := range plain(njeClean(x.Text), 61) {
			if j > 0 {
				r = fedRow{color: r.color}
			}
			r.text = t
			out = append(out, r)
		}
	}
	return out
}

// fedChat is the chat with the users of other systems.
func (s *Session) fedChat() {
	f := s.srv.fed
	if f == nil {
		s.menu.msg = "Federated chat is not available: no globalchat_db keys in 3270bbs.cnf"
		return
	}
	u := s.User()
	me := f.Name(u.Name)
	wake := make(chan struct{}, 1)
	defer f.Enter(wake)()
	msg, text, scroll, last, input1 := "", "", 0, 0, turquoise
	var marks []int
	for !s.leave {
		s.at("global_chat")
		lines, st, err := f.Lines()
		rows := s.fedRows(lines, me)
		p := s.panel()
		size := p.Rows - 6
		if scroll > 0 && len(rows) > last {
			scroll += len(rows) - last // stay where the user reads
		}
		last = len(rows)
		scroll = min(max(scroll, 0), max(0, len(rows)-size))
		end := len(rows) - scroll
		first := max(0, end-size)
		state := "real-time"
		if scroll > 0 {
			if state = "history scroll mode"; first == 0 {
				state = "top of chat history"
			}
		}
		head := "Federated Chat"
		if t := f.title(nil); t != "" {
			head += ": " + t
		}
		p.Text(0, 1, pink, head).Text(0, max(18, 3+len([]rune(head))), turquoise, s.now().Format("15:04:05"))
		if s.srv.DB.Unread(u.ID) > 0 {
			p.Text(0, 56, red, "New Mail", blink)
		}
		p.Text(1, 1, yellow, state).Text(1, 26, green, fmt.Sprintf("Stats: %d msgs/24h, %d users/5min", st.Messages, st.Users))
		for i, x := range rows[first:end] {
			row := p.Rows - 4 - (end - first) + i
			if x.day {
				p.Text(row, 18, white, x.text, reverse)
				continue
			}
			if x.mention {
				p.Text(row, 1, turquoise, ">>>>", reverse)
			} else {
				p.Text(row, 1, white, x.when)
			}
			p.Text(row, 7, x.color, x.user).Text(row, 18, x.color, x.text)
		}
		p.Text(-3, 1, green, tn3270.Cut(federated.Short(me), 10)).Text(-3, 12, green, "====>")
		input(p, "line", -3, 18, 60, text, input1)
		if msg == "" && err != nil {
			p.Text(-2, 1, red, "The chat server does not answer, trying again")
		}
		p.Text(-2, 1, red, msg)
		for _, m := range marks {
			p.Text(-2, 18+m, red, "%")
		}
		p.Text(-1, 1, white, "F2=Spell  F3=Exit  F4=Complete  F7=Up  F8=Down  F10=Screenshot")
		p.CursorAfter("line")
		base := p.Clone()
		r, tick := s.ShowFor(p, 2*time.Second, wake)
		if tick {
			continue
		}
		msg, marks, input1 = "", nil, turquoise
		text = r.Values["line"]
		switch r.Key {
		case tn3270.KeyEnter:
			v := strings.TrimSpace(text)
			text = ""
			if v == "" {
				break
			}
			if low := strings.ToLower(v); low == "/topic" || strings.HasPrefix(low, "/topic ") {
				if !u.IsMod() {
					msg = "Only admins/moderators can set the chat topic"
					break
				}
				t := tn3270.Cut(strings.TrimSpace(v[6:]), 20)
				if f.title(&t); t == "" {
					msg = "Chat topic cleared"
				} else {
					msg = "Chat topic updated"
				}
				break
			}
			if err := f.Say(u.Name, v); err != nil {
				log.Printf("Federated chat: %v", err)
				msg, text = "Error posting message to global chat", v
				break
			}
			scroll = 0
		case tn3270.F2:
			if marks = unknownWords(text); len(marks) > 0 {
				input1 = yellow
			} else {
				input1 = green
			}
		case tn3270.F3:
			return
		case tn3270.F4:
			text, msg = completeFed(text, lines)
		case tn3270.F7:
			scroll += size
		case tn3270.F8:
			scroll -= size
		case tn3270.F10, tn3270.F20:
			title := "Federated Chat Screenshot - " + s.now().Format("2006-01-02 15:04:05")
			shot := strings.TrimRight(base.String(), "\n")
			if l, err := s.srv.DB.Notes(u.ID, "Federated Chat Screenshot"); err == nil && len(l) > 0 && l[0].Content == shot {
				msg = "Identical screenshot already exists in your notes"
			} else if id, err := s.srv.DB.SaveNote(store.Note{UserID: u.ID, Subject: title, Content: shot}); err != nil {
				msg = failed(err)
			} else {
				msg = fmt.Sprintf("Screenshot saved as Note #%d", id)
			}
		default:
			msg = fmt.Sprintf("%s: unknown key", keyName(r.Key))
		}
	}
}

// completeFed finishes the name at the end of the line from those who have
// written in the chat, with or without the letters of their system.
func completeFed(text string, l []federated.Line) (string, string) {
	text = strings.TrimRight(text, " ")
	i := strings.LastIndex(text, " ") + 1
	word := strings.ToLower(strings.TrimPrefix(text[i:], "@"))
	if word == "" {
		return text, "Type the first characters of a name"
	}
	seen := map[string]bool{}
	var hits []string
	for j := len(l) - 1; j >= 0; j-- {
		n := federated.Short(l[j].User)
		_, short, _ := strings.Cut(n, ":")
		if !seen[n] && (strings.HasPrefix(strings.ToLower(n), word) || strings.HasPrefix(strings.ToLower(short), word)) {
			seen[n] = true
			hits = append(hits, n)
		}
	}
	switch len(hits) {
	case 0:
		return text, "No user name begins with " + word
	case 1:
		return text[:i] + "@" + hits[0] + " ", ""
	}
	return text, tn3270.Ellipsis("Which one? "+strings.Join(hits, ", "), 78)
}
