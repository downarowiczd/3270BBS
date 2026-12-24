package bbs

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// chatLimit is the number of lines a room keeps ready for scrolling back.
const chatLimit = 500

// typingFor is how long the dots behind a name stay without a keystroke.
const typingFor = 10 * time.Second

// ChatRoom holds the users in local chat and in private conversations.
type ChatRoom struct {
	mu    sync.Mutex
	seats []*seat
	lines map[string][]store.ChatLine
	asked map[[2]int64]time.Time // when a user last signalled another
}

// seat is one user in one room.
type seat struct {
	room    string
	user    *store.User
	name    string // with a trailing @ for SSH users
	station *Station
	wake    chan struct{}
	typed   time.Time
	last    time.Time // when the user last said something
	signal  *store.User
	notice  string // a message of @ai
}

func newChatRoom() *ChatRoom {
	return &ChatRoom{lines: map[string][]store.ChatLine{}, asked: map[[2]int64]time.Time{}}
}

func (c *ChatRoom) enter(room string, u *store.User, name string, st *Station) *seat {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &seat{room: room, user: u, name: name, station: st, wake: make(chan struct{}, 1)}
	c.seats = append(c.seats, t)
	c.wakeRoom(room)
	return t
}

func (c *ChatRoom) leave(t *seat) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seats = slices.DeleteFunc(c.seats, func(o *seat) bool { return o == t })
	if !slices.ContainsFunc(c.seats, func(o *seat) bool { return o.room == t.room }) {
		delete(c.lines, t.room)
	}
	c.wakeRoom(t.room)
}

// leaveAll removes a terminal that has disconnected.
func (c *ChatRoom) leaveAll(st *Station) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seats = slices.DeleteFunc(c.seats, func(o *seat) bool { return o.station == st })
	c.wakeRoom("")
}

// wakeRoom refreshes the screens in a room, or in all rooms for "".
func (c *ChatRoom) wakeRoom(room string) {
	for _, t := range c.seats {
		if room == "" || t.room == room {
			select {
			case t.wake <- struct{}{}:
			default:
			}
		}
	}
}

// count is the number of users in local chat.
func (c *ChatRoom) count() int { return len(c.present(store.Global)) }

// present lists the seats of a room, one for each user.
func (c *ChatRoom) present(room string) []seat {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []seat
	for _, t := range c.seats {
		if t.room == room && !slices.ContainsFunc(out, func(o seat) bool { return o.name == t.name }) {
			out = append(out, *t)
		}
	}
	return out
}

// seated reports whether a terminal already is in local chat, or, with
// private set, in a conversation.
func (c *ChatRoom) seated(st *Station, private bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.seats, func(o *seat) bool { return o.station == st && (o.room != store.Global) == private })
}

// history returns the lines of a room.
func (c *ChatRoom) history(db *store.DB, room string) []store.ChatLine {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.lines[room]
	if !ok {
		var err error
		if l, err = db.ChatHistory(room, chatLimit); err != nil {
			log.Printf("ERROR reading chat: %v", err)
			return nil
		}
		c.lines[room] = l
	}
	return slices.Clone(l)
}

// say adds a line to a room.
func (c *ChatRoom) say(db *store.DB, room string, u *store.User, text string) (store.ChatLine, error) {
	return c.post(db, room, u, text, nil)
}

// refresh repaints the screens in a room.
func (c *ChatRoom) refresh(room string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wakeRoom(room)
}

// tell shows a message to one user in a room.
func (c *ChatRoom) tell(t *seat, msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t.notice = msg
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (c *ChatRoom) takeNotice(t *seat) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	msg := t.notice
	t.notice = ""
	return msg
}

// post is say with a function that gets the number of the line before anybody
// sees it.
func (c *ChatRoom) post(db *store.DB, room string, u *store.User, text string, known func(id int64)) (store.ChatLine, error) {
	l, err := db.AddChat(room, u, text)
	if err != nil {
		return l, err
	}
	if known != nil {
		known(l.ID)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if h, ok := c.lines[room]; ok {
		c.lines[room] = append(h[max(0, len(h)-chatLimit+1):len(h):len(h)], l)
	}
	for _, t := range c.seats {
		if t.room == room && t.user.ID == u.ID {
			t.typed, t.last = time.Time{}, time.Now()
		}
	}
	c.wakeRoom(room)
	return l, nil
}

// revise replaces a line; an empty text removes it.
func (c *ChatRoom) revise(db *store.DB, l store.ChatLine, text string) error {
	var err error
	if text == "" {
		err = db.DeleteChat(l.UserID, l.ID)
	} else {
		err = db.EditChat(l.UserID, l.ID, text)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	h := slices.Clone(c.lines[l.Room])
	for i := range h {
		if h[i].ID == l.ID {
			if h[i].Content = text; text == "" {
				h = slices.Delete(h, i, i+1)
			}
			c.lines[l.Room] = h
			break
		}
	}
	c.wakeRoom(l.Room)
	return err
}

// typing records whether the input line of a seat has text that changed.
func (c *ChatRoom) typing(t *seat, on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := time.Since(t.typed) < typingFor
	if t.typed = (time.Time{}); on {
		t.typed = time.Now()
	}
	if was != on {
		c.wakeRoom(t.room)
	}
}

// names is the Online: line of a room.
func (c *ChatRoom) names(room string, width int) string {
	var out []string
	for _, t := range c.present(room) {
		n := t.name
		if time.Since(t.typed) < typingFor {
			n += ".."
		}
		out = append(out, n)
	}
	return tn3270.Ellipsis("Online: "+strings.Join(out, ", "), width)
}

// chat is the local chat.
func (s *Session) chat() { s.chatAt(0) }

// chatAt opens the local chat, scrolled back to a line.
func (s *Session) chatAt(line int64) {
	if s.srv.Chat.seated(s.Station, false) {
		s.menu.msg = "You are already in chat in another virtual session"
		return
	}
	s.at("chat")
	s.talk(store.Global, nil, line)
}

// conversation opens a private conversation.
func (s *Session) conversation(c *store.Conversation) {
	if s.srv.Chat.seated(s.Station, true) {
		s.menu.msg = "You are already in direct messages in another session"
		return
	}
	s.at("dm")
	s.talk(c.Room, c, 0)
	if h, err := s.srv.DB.ChatHistory(c.Room, 1); err == nil && len(h) > 0 {
		s.srv.DB.MarkRead(c, s.User().ID, h[0].ID)
	}
}

var chatColors = []Color{blue, green, turquoise, pink, yellow, white}

// talk is the screen of a chat. For a private conversation dm is set.
func (s *Session) talk(room string, dm *store.Conversation, line int64) {
	db, c := s.srv.DB, s.srv.Chat
	u := s.User()
	me := c.enter(room, u, u.Name, s.Station)
	defer c.leave(me)
	var (
		msg, text  string
		scroll     int // lines hidden below the screen
		window     string
		inputColor = turquoise
		marks      []int
		mine       store.ChatLine // the last line written here
		revising   bool
		withAI     = room == store.Global
		lastTyped  string
		unread     = db.Unread(u.ID)
		checked    = time.Now()
		search     string
		show       = line
	)
	for {
		h := c.history(db, room)
		p := s.panel()
		size := p.Rows - 6
		type shown struct {
			line store.ChatLine
			head bool
			text []span
		}
		var all []shown
		for _, l := range h {
			color := lineColor(l, dm)
			for i, x := range markup(l.Content, 63, color) {
				all = append(all, shown{l, i == 0, x})
			}
		}
		if show != 0 {
			for i, x := range all {
				if x.line.ID == show {
					scroll = max(0, len(all)-i-size/2)
					break
				}
			}
			show = 0
		}
		scroll = min(max(scroll, 0), max(0, len(all)-size))
		end := len(all) - scroll
		first := max(0, end-size)

		state, head := "real-time", "Local Chat"
		col := 16
		if dm != nil {
			state, head, col = "Bottom of DMs", "Direct Messages", 21
		}
		if scroll > 0 {
			if state = "history scroll"; first == 0 {
				state = "top of chat history"
				col = max(col, 21)
			}
		}
		if room == store.Global {
			if t := db.ChatTopic(); t != "" {
				head += ": " + t
			}
		}
		p.Text(0, 1, yellow, state).Text(0, col, blue, head)
		if withAI {
			p.Text(0, 46, white, s.srv.ai.heading())
		}
		p.Text(0, 59, turquoise, s.now().Format("15:04:05"))
		if time.Since(checked) > 10*time.Second {
			checked = time.Now()
			if n := db.Unread(u.ID); n > unread {
				unread = n
				p.Alarm = true
			}
		}
		if db.Unread(u.ID) > 0 {
			p.Text(0, 70, red, "New Mail", blink)
		}
		p.Text(1, 1, green, c.names(room, 78))
		for i, x := range all[first:end] {
			row := p.Rows - 4 - (end - first) + i
			if x.head {
				if dm == nil && s.srv.ai.startsAnswer(x.line.ID) {
					p.Text(row, 1, turquoise, ">>>>", reverse)
				} else {
					p.Text(row, 1, white, s.local(x.line.Created).Format("15:04"))
				}
				p.Text(row, 7, lineColor(x.line, dm), tn3270.Cut(x.line.Author, 8))
			}
			spans(p, row, 16, x.text)
		}
		p.Text(-3, 1, green, tn3270.Fit(u.Name, 8)+" ====>")
		input(p, "line", -3, 16, 62, text, inputColor)
		if t := c.takeNotice(me); t != "" {
			msg = t
		}
		if msg == noCredits {
			p.Text(-2, 1, red, msg, reverse)
		} else {
			p.Text(-2, 1, red, msg)
		}
		for _, m := range marks {
			p.Text(-2, 16+m, red, "%")
		}
		if dm != nil {
			p.Text(-1, 1, white, "F2=Spell Check  F3=Exit  F7=Up  F8=Down").Text(-1, 42, turquoise, "F9=Recall").Text(-1, 53, white, "F10=Screenshot")
		} else {
			p.Text(-1, 1, white, "F1=Help F2=Spell F3=Out F4=Complete F5=About F7=Up F8=Dn").Text(-1, 58, turquoise, "F9=Recall").Text(-1, 68, white, "F10=Online")
		}
		p.CursorAfter("line")
		base := p.Clone()
		var picked []chatter
		switch window {
		case "help":
			chatHelp(p, withAI && s.srv.ai.reason() == "")
		case "online":
			picked = s.onlineWindow(p, room, search)
		}
		if t := s.takeSignal(me); t != nil {
			if s.answerSignal(base, t) {
				return
			}
			continue
		}
		r, tick := s.ShowFor(p, 2*time.Second, me.wake)
		if tick {
			if window == "" {
				// What the terminal has answered since the last request.
				if in := p.Input("line"); in != nil {
					switch now := strings.TrimSpace(in.Value); {
					case now == "" && lastTyped != "":
						c.typing(me, false)
					case now != lastTyped:
						c.typing(me, true)
					}
					lastTyped = strings.TrimSpace(in.Value)
					text = in.Value
				}
				s.do(func() {
					if o := s.current(); o == s && s.pending != nil && !s.asleep.Load() && s.overlay == nil {
						s.term.RequestBuffer()
					}
				})
			}
			continue
		}
		msg, marks, inputColor = "", nil, turquoise
		if window == "online" {
			switch r.Key {
			case tn3270.F3:
				window = ""
			case tn3270.KeyEnter:
				if v := field(r, "search"); v != search {
					search = v
				} else if i := r.Row - 5; i >= 0 && i < len(picked) {
					s.aboutUser(picked[i].name)
				}
			}
			continue
		}
		if window != "" {
			window = ""
			continue
		}
		text = r.Values["line"]
		lastTyped = strings.TrimSpace(text)
		rowLine := func() *store.ChatLine {
			i := first + r.Row - (p.Rows - 4 - (end - first))
			if r.Row < 2 || i < first || i >= end {
				return nil
			}
			return &all[i].line
		}
		switch r.Key {
		case tn3270.KeyEnter:
			v := strings.TrimSpace(text)
			text = ""
			switch {
			case revising:
				revising = false
				if time.Since(mine.Created.In(time.UTC)) > time.Minute {
					msg = "Too late to change that line"
				} else if err := c.revise(db, mine, v); err != nil {
					msg = failed(err)
				}
			case v == "":
			case strings.HasPrefix(v, "/") && dm != nil:
				msg = "Commands are not available in direct messages"
			case strings.EqualFold(v, "/topic") || strings.HasPrefix(strings.ToLower(v), "/topic "):
				if !u.IsMod() {
					msg = "Only admins/moderators can set the chat topic"
				} else if err := db.SetChatTopic(tn3270.Cut(strings.TrimSpace(v[6:]), 20)); err != nil {
					msg = failed(err)
				}
				c.mu.Lock()
				c.wakeRoom(room)
				c.mu.Unlock()
			default:
				if withAI {
					if t, ok := s.srv.aiCommand(v, u); ok {
						msg = t
						break
					}
					if _, ok := question(v); ok && s.srv.ai.isBlocked(u.ID) {
						msg = noCredits
						break
					}
				}
				l, err := c.say(db, room, u, v)
				if err != nil {
					msg, text = failed(err), v
					break
				}
				mine, scroll = l, 0
				if withAI {
					msg = s.srv.ask(v, u, func(t string) { c.tell(me, t) })
				}
			}
		case tn3270.F1:
			if dm != nil {
				msg = "PF1: unknown key"
			} else {
				window = "help"
			}
		case tn3270.F2:
			if withAI {
				text = s.srv.correctChat(text, 62)
			}
			if marks = unknownWords(text); len(marks) > 0 {
				inputColor = yellow
			} else {
				inputColor = green
			}
		case tn3270.F3:
			return
		case tn3270.F4:
			text, msg = s.completeName(room, text)
		case tn3270.F5, tn3270.F13:
			name := wordAt(base, r.Row, r.Col)
			if o, err := db.UserByName(name); name == "" || err != nil {
				msg = "Put the cursor on a user name first"
			} else if r.Key == tn3270.F13 {
				msg = s.signal(o)
			} else if !s.aboutUser(o.Name) {
				msg = "No About Me."
			}
		case tn3270.F7:
			scroll += size
		case tn3270.F8:
			scroll -= size
		case tn3270.F9:
			if mine.ID == 0 || time.Since(mine.Created.In(time.UTC)) > 15*time.Second {
				msg = "You can recall a line for 15 seconds only"
			} else {
				text, revising = mine.Content, true
				msg = "Editing last message (F9 recalled)"
			}
		case tn3270.F10, tn3270.F20:
			if dm == nil && r.Key == tn3270.F10 {
				window, search = "online", ""
				continue
			}
			if _, err := hold(u.Name, document{Title: head, Kind: "Chat", Lines: strings.Split(strings.TrimRight(base.String(), "\n"), "\n")}); err != nil {
				msg = failed(err)
			} else {
				msg = "Screenshot saved to your HELD output"
			}
		case tn3270.F22:
			in := p.Input("line")
			if r.Row == in.Row {
				text, msg = s.pasteInto(in, r)
				continue
			}
			if l := linkUnder(base, r.Row, r.Col); l != "" {
				msg = s.follow(l)
				continue
			}
			l := rowLine()
			switch {
			case dm != nil:
				msg = "Links to direct messages are not allowed"
			case l == nil:
				msg = noCopy
			default:
				msg = s.copyLink("chat", l.Author, l.ID)
			}
		default:
			msg = fmt.Sprintf("%s: unknown key", keyName(r.Key))
		}
	}
}

// lineColor is the color of a user in a chat. In a private conversation it
// tells the two users apart.
func lineColor(l store.ChatLine, dm *store.Conversation) Color {
	switch {
	case dm != nil && l.UserID == dm.FromID:
		return green
	case dm != nil:
		return white
	case l.Author == botName:
		return turquoise
	}
	return chatColors[l.UserID%int64(len(chatColors))]
}

func keyName(k tn3270.AID) string { return strings.Replace(tn3270.KeyName(k), "F", "PF", 1) }

// chatter is a line of the window with the users in chat.
type chatter struct {
	name  string
	karma int64
	last  string
}

func (s *Session) onlineWindow(p *Panel, room, search string) []chatter {
	var l []chatter
	h := s.srv.Chat.history(s.srv.DB, room)
	for _, t := range s.srv.Chat.present(room) {
		if !strings.Contains(strings.ToLower(t.name), strings.ToLower(search)) {
			continue
		}
		x := chatter{name: strings.TrimSuffix(t.name, "@"), karma: t.user.Karma, last: "-"}
		for i := len(h) - 1; i >= 0; i-- {
			if h[i].UserID == t.user.ID {
				x.last = s.local(h[i].Created).Format("Jan 02 15:04")
				break
			}
		}
		l = append(l, x)
	}
	slices.SortFunc(l, func(a, b chatter) int { return byText(a.name, b.name) })
	p.Freeze()
	p.Box(1, 42, p.Rows-4, 37, white)
	p.Text(2, 45, turquoise, fmt.Sprintf("Online: %-15d Page 1/1", len(l)))
	p.Text(3, 45, green, "Search:")
	input(p, "search", 3, 53, 7, search, green)
	p.Text(4, 45, turquoise, "User       Karma   Last Chat")
	for i, x := range l {
		if 5+i >= p.Rows-5 {
			break
		}
		p.Text(5+i, 45, green, fmt.Sprintf("%-10s %5s   %s", x.name, points(x.karma), x.last))
	}
	p.Text(-5, 45, blue, "F3=Close  ENTER=About")
	p.CursorTo("search")
	return l
}

func chatHelp(p *Panel, bot bool) {
	if bot {
		popup(p, 5, 3, 74, green, "|YFunction Key Help", "", "F1   - Display this help screen", "F2   - Spell check, with AI correction",
			"F3   - Exit chat and return to main menu", "F4   - Complete username by typing first few unique characters",
			"F5   - Cursor on any username, press F5 for their About Me page", "F7/8 - Scroll up / down through chat history",
			"F9   - Recall your last sent message within 15 seconds to edit it", "F10  - Who is online, latest chat post first, with search",
			"F13  - Cursor on a username: invite them to Direct Messages", "F20  - Take screenshot of current chat screen to held output",
			"F22  - Chat line: follow or copy a bbs:// link. Input line: paste", "F23  - Virtual Sessions list, F24 = Next Virtual Session",
			"@ai  - Start a line with @ai and a question to ask AI-bot", "|YPress Enter to close")
		return
	}
	popup(p, 3, 3, 74, green, "|YFunction Key Help", "", "F1   - Display this help screen", "F2   - Spell check your message before sending",
		"F3   - Exit chat and return to main menu", "F4   - Complete username by typing first few unique characters",
		"F5   - Cursor on any username, press F5 for their About Me page", "F7   - Scroll up through chat history", "F8   - Scroll down through chat history",
		"F9   - Recall your last sent message within 15 seconds to edit it", "F10  - List the users in chat", "F13  - Cursor on a username: ask for direct messages",
		"F20  - Take screenshot of current chat screen to held output", "F22  - Chat line: follow or copy a bbs:// link. Input line: paste", "F23  - Virtual Sessions list",
		"F24  - Next Virtual Session", "", "|YPress Enter to close")
}

// wordAt is the word under the cursor.
func wordAt(p *Panel, row, col int) string {
	r := []rune(tn3270.Fit(p.RowText(row), p.Cols))
	in := func(i int) bool {
		return i >= 0 && i < len(r) && (r[i] >= 'a' && r[i] <= 'z' || r[i] >= 'A' && r[i] <= 'Z' || r[i] >= '0' && r[i] <= '9' || r[i] == '_' || r[i] == '-')
	}
	if !in(col) {
		return ""
	}
	a, b := col, col
	for in(a - 1) {
		a--
	}
	for in(b) {
		b++
	}
	return string(r[a:b])
}

// completeName finishes the user name at the end of the input line.
func (s *Session) completeName(room, text string) (string, string) {
	text = strings.TrimRight(text, " ")
	i := strings.LastIndex(text, " ") + 1
	word := strings.TrimPrefix(text[i:], "@")
	if word == "" {
		return text, "Type the first characters of a name"
	}
	var hits []string
	for _, t := range s.srv.Chat.present(room) {
		if n := strings.TrimSuffix(t.name, "@"); strings.HasPrefix(strings.ToLower(n), strings.ToLower(word)) {
			hits = append(hits, n)
		}
	}
	if len(hits) == 0 {
		l, _ := s.srv.DB.Users(word, false)
		for _, u := range l {
			if !u.System() && strings.HasPrefix(strings.ToLower(u.Name), strings.ToLower(word)) {
				hits = append(hits, u.Name)
			}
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

// unknownWords returns the positions of the words the dictionary lacks.
func unknownWords(text string) []int {
	var out []int
	r := []rune(text)
	for i := 0; i < len(r); {
		if r[i] == ' ' {
			i++
			continue
		}
		j := i
		for j < len(r) && r[j] != ' ' {
			j++
		}
		if misspelled(string(r[i:j])) > 0 {
			out = append(out, i)
		}
		i = j
	}
	return out
}

const invitation = "(invites you to a direct conversation)"

// signal asks a user in chat for a private conversation.
func (s *Session) signal(o *store.User) string {
	u, c, db := s.User(), s.srv.Chat, s.srv.DB
	if o.ID == u.ID || o.System() || o.Closed.On() {
		return "You cannot invite " + o.Name
	}
	c.mu.Lock()
	k := [2]int64{u.ID, o.ID}
	early := time.Since(c.asked[k]) < 10*time.Second
	if !early {
		c.asked[k] = time.Now()
	}
	c.mu.Unlock()
	if early {
		return "Already signalled " + o.Name + ", wait a moment"
	}
	if x, err := db.Between(u.ID, o.ID); err != nil {
		if err := db.Invite(u, o.ID, invitation); err != nil {
			return failed(err)
		}
	} else if !x.Accepted && x.FromID == o.ID {
		if err := db.Accept(x); err != nil {
			return failed(err)
		}
	}
	c.mu.Lock()
	for _, t := range c.seats {
		if t.user.ID == o.ID && t.room == store.Global && t.station != nil {
			t.signal = u
		}
	}
	c.wakeRoom(store.Global)
	c.mu.Unlock()
	s.srv.ringUser(o.ID)
	return "Invite sent to " + o.Name
}

func (s *Server) ringUser(id int64) {
	for _, st := range s.Stations() {
		if u := st.User(); u != nil && u.ID == id {
			st.ring()
		}
	}
}

func (s *Session) takeSignal(t *seat) *store.User {
	c := s.srv.Chat
	c.mu.Lock()
	defer c.mu.Unlock()
	u := t.signal
	t.signal = nil
	return u
}

// answerSignal shows the box with a request from another user. It returns
// true when the user has accepted and has been in the conversation.
func (s *Session) answerSignal(base *Panel, from *store.User) bool {
	x, err := s.srv.DB.Between(s.User().ID, from.ID)
	if err != nil {
		return false
	}
	p := base.Clone()
	p.Alarm = true
	popup(p, 4, 8, 64, red, "|TUser "+from.Name+" would like a DM chat with you.", "", "|BMessage:", "|W  "+tn3270.Cut(store.StripTags(x.LastText), 56), "",
		"|YSent: "+s.local(x.LastTime).Format("2006-01-02 15:04"), "", "|BEnter=Accept  F3=Later")
	if s.Show(p).Key != tn3270.KeyEnter {
		return false
	}
	if !x.Accepted {
		if err := s.srv.DB.Accept(x); err != nil {
			return false
		}
	}
	s.conversation(x)
	return true
}
