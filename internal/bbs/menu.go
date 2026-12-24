package bbs

import (
	"fmt"
	"log"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/market"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// errNothing leaves the menu as it is, without a message.
type option struct {
	key, name, text string
	run             func()
}

// menuState is what the menus of a session remember.
type menuState struct {
	months int           // the calendar shown, relative to the current month
	msg    string        // red line
	note   string        // green line
	fill   string        // text for the command field
	quote  *market.Quote // for the window of STOCK
	window string        // overlay: "", "commands", "sessions" or "system"
	scheme int           // colors
	news   []store.News
	invite bool // the list of invites has been looked through
	shown  map[string]bool
}

var schemes = [][3]Color{{white, turquoise, green}, {yellow, white, turquoise}, {green, green, green}, {turquoise, yellow, white}, {pink, white, turquoise}}

func (s *Session) mainOptions() []option {
	o := []option{
		{"1", "Conferences", "Organized community discussions", s.conferences},
		{"2", "My Subscriptions", "Manage conference subscriptions", s.subscriptions},
		{"P", "New Posts", "What you have not read yet", s.newPosts},
		{"3", "Search Content", "Full text search", s.searchMenu},
		{"4", "Mail", "Send and receive Mail", func() { s.mail() }},
		{"5", "Direct Messages", "Conversations with friends", s.directMessages},
		{"L", "One Liners", "Short messages to community", s.oneLiners},
		{"R", "Chat", "Local real-time chat", s.chat},
		{"U", "User Rolodex", "Look up users", s.rolodex},
		{"J", "NJE Network", "Messages to other systems", s.njeScreen},
		{"N", "Notes", "Personal notes", s.notes},
		{"S", "SDSF", "System activity", s.sdsf},
		{"0", "Edit Profile", "Update your account information", func() { s.profile("") }},
	}
	if s.User().IsMod() && !s.User().Admin.On() {
		o = append(o, option{"7", "Mod Topics", "Manage topics", s.adminTopics}, option{"8", "Mod Posts", "Manage posts", s.adminPosts},
			option{"9", "Mod Files", "Manage shared files", s.adminFiles})
	}
	if s.User().Admin.On() {
		o = append(o, option{"A", "Admin Tasks", "Manage the BBS", s.adminMenu})
	}
	return append(o, option{"M", "Extended Menu", "More applications", s.extendedMenu}, option{"X", "Logoff", "Exit to TSO", s.tso})
}

func (s *Session) extendedOptions() []option {
	return []option{
		{"E", "Events", "Calendar and reminders", s.events},
		{"4", "Doors", "Connect to other mainframes", s.doors},
		{"7", "Marketplace", "Buy and sell items", s.market},
		{"G", "Games", "Fun 3270 Games", s.gamesMenu},
		{"C", "Outshine", "Excel compatible spreadsheet", s.spreadsheet},
		{"P", "DELTAMON", "Performance monitor", s.deltamon},
		{"F", "Forex", "Real time forex exchange prices", s.forex},
		{"R", "Federated Chat", "Worldwide 3270BBS chat", s.fedChat},
		{"U", "Newsgroups", "Worldwide, federated newsgroups", s.newsgroups},
		{"Q", "Stock Quotron", "View financial markets data", s.quotron},
		{"O", "MVS Console", "Operator Console", s.console},
		{"B", "BASIC", "Program in BASIC", s.basic},
		{"A", "Assembler", "S/360 assembly learning environment", s.assembler},
		{"M", "Screen Saver", "Burn-in protector for CRT/OLED", s.saverNow},
	}
}

func (s *Session) gameOptions() []option {
	return []option{
		{"1", "Clock", "Wall clock", s.clockScreen},
		{"2", "Infocom", "Play text adventure", s.infocom},
		{"3", "Blackjack", "Play some blackjack", s.blackjack},
		{"4", "Space Invaders", "Famous 1970s game", s.invaders},
		{"5", "Flappy Bird", "Endless side-scroller", s.flappy},
		{"6", "Wordle", "Word guessing game", s.wordle},
		{"7", "Checkers", "Classic board game", s.checkers},
		{"8", "Chess", "Play, problems and solver", s.chess},
	}
}

// commands that can be typed on the menus.
type command struct {
	name, text string
	admin      bool
	run        func(arg string)
}

func (s *Session) commands() []command {
	no := func(f func()) func(string) { return func(string) { f() } }
	l := []command{
		{"SD", "SDSF system activity", false, no(s.sdsf)},
		{"CLOCK", "Wall clock", false, no(s.clockScreen)},
		{"INFOCOM", "Infocom text adventures", false, no(s.infocom)},
		{"CHECKERS", "Checkers game", false, no(s.checkers)},
		{"CHESS", "Chess game", false, no(s.chess)},
		{"CALC", "Outshine spreadsheet", false, no(s.spreadsheet)},
		{"CONSOLE", "MVS operator console", false, no(s.console)},
		{"NEWS", "News headlines", false, no(s.newsCommand)},
		{"NJE", "NJE network", false, no(s.njeScreen)},
		{"DBMON", "DB transaction monitor", false, no(s.dbmon)},
		{"DSLIST", "Data set list utility", false, no(s.dslist)},
		{"LASTPOST", "Latest post; -n = nth last", false, s.lastPost},
		{"MAIL", "Mail: MAIL <user|address>", false, s.mailCommand},
		{"WHOIS", "User card: WHOIS <user>", false, s.whoisCommand},
		{"STOCK", "Stock quote: STOCK <sym>", false, s.stockCommand},
		{"PASTEBIN", "Share a file via the web", false, no(s.pastebin)},
		{"POLLS", "Vote in the polls", false, no(s.polls)},
		{"NEWPOSTS", "Posts you have not read", false, no(s.newPosts)},
		{"WATCH", "Topics you watch", false, no(s.watchList)},
		{"EVENTS", "Calendar of events", false, no(s.events)},
		{"REMIND", "REMIND <when> <text>", false, s.remindCommand},
		{"HELD", "Your held output", false, func(a string) { s.held(a) }},
		{"CLEAR", "Clear the link clipboard", false, func(string) { s.setClip(""); s.menu.note = "Link clipboard cleared" }},
		{"COMMANDS", "Show this command list", false, func(string) { s.menu.window = "commands" }},
		{"LOG", "System log", true, no(s.logScreen)},
		{"FIREWALL", "Firewall administration", true, no(s.firewallScreen)},
		{"SMTPMON", "SMTP performance monitor", true, no(s.smtpMonitor)},
	}
	if s.User().IsMod() {
		l = append(l, command{"REPORTS", "Posts that users reported", false, no(s.reports)})
	}
	return l
}

// mainMenu shows the main menu until the line drops or the user logs off.
func (s *Session) mainMenu() {
	s.menu.shown = map[string]bool{}
	if s.greeting != "" {
		s.menu.note, s.greeting = s.greeting, ""
	}
	if s.menu.note == "" && s.User().IsMod() {
		if l, err := s.srv.DB.Reports(s.User()); err == nil && len(l) > 0 {
			s.menu.note = plural(len(l), "report") + " waiting for a moderator - type REPORTS"
		}
	}
	for {
		s.leave = false
		s.at("main_menu")
		s.menuScreen(false)
		if s.logoff {
			s.logoff = false
			return
		}
	}
}

func (s *Session) extendedMenu() {
	for !s.leave && !s.logoff {
		s.at("extended_menu")
		if s.menuScreen(true) {
			return
		}
	}
}

// menuScreen shows one of the two menus once and runs what was chosen. It
// returns true when the extended menu is to be left.
func (s *Session) menuScreen(extended bool) bool {
	m := &s.menu
	var invite *store.Conversation
	if !extended && s.N == 1 {
		invite = s.nextInvite()
	}
	p := s.menuPanel(extended, invite)
	fill := m.fill
	m.msg, m.note, m.fill = "", "", ""
	r, tick := s.showMenu(p, 20*time.Second, !extended && invite == nil && !s.welcome && m.window == "" && len(m.news) == 0)
	if tick {
		m.fill = fill
		return false
	}
	if invite != nil {
		m.shown[invite.Room] = true
		if r.Key == tn3270.KeyEnter {
			if err := s.srv.DB.Accept(invite); err == nil {
				s.srv.poke(invite.OtherID, s.User().Name+" accepted your invite - see 5 Direct Messages")
				s.conversation(invite)
			}
		}
		return false
	}
	if s.welcome {
		if r.Key == tn3270.F3 {
			s.welcome = false
			s.oneLiners()
		}
		return false
	}
	if len(m.news) > 0 {
		m.news = nil
		return false
	}
	window := m.window
	m.window = ""
	if window == "stock" || window != "" && r.Key != tn3270.KeyEnter {
		return false
	}
	switch r.Key {
	case tn3270.F1:
		s.help()
	case tn3270.F2:
		l, err := s.srv.DB.NewActivity(s.since())
		if err != nil || len(l) == 0 {
			m.note = "No new activity since your last logon"
		}
		m.news = l
	case tn3270.F3:
		return extended
	case tn3270.F4:
		if !extended {
			s.inviteWindow(p)
		}
	case tn3270.F5:
		m.window = "sessions"
	case tn3270.F6:
		m.window = "system"
	case tn3270.F7:
		s.pastebin()
	case tn3270.F10:
		m.months--
	case tn3270.F11:
		m.months++
	case tn3270.F12:
		if n := len(s.recall); n > 0 {
			m.fill = s.recall[n-1]
		}
	case tn3270.F13:
		m.scheme = (m.scheme + 1) % len(schemes)
	case tn3270.F22:
		s.paste()
	case tn3270.KeyEnter:
		if v := field(r, "cmd"); v != "" {
			s.recall = append(s.recall, v)
			s.choose(v, extended)
		}
	}
	return false
}

// since is the user as of the previous logon.
func (s *Session) since() *store.User { return s.User() }

// choose runs a menu option or a typed command.
func (s *Session) choose(v string, extended bool) {
	m := &s.menu
	word, arg, _ := strings.Cut(v, " ")
	word, arg = strings.ToUpper(word), strings.TrimSpace(arg)
	if strings.HasPrefix(strings.ToLower(v), "bbs://") {
		m.msg = s.follow(v)
		return
	}
	direct := strings.HasPrefix(word, "=")
	if direct {
		word, extended = word[1:], false
	}
	opts := s.mainOptions()
	if extended {
		opts = s.extendedOptions()
	}
	head, rest, _ := strings.Cut(word, ";")
	if direct && head == "G" && rest == "" {
		s.newsgroups()
		return
	}
	for _, o := range opts {
		if o.key != head {
			continue
		}
		switch {
		case rest == "":
			o.run()
		case !extended && head == "M":
			s.choose(rest, true)
		case extended && head == "G":
			s.choosing(rest, s.gameOptions())
		default:
			m.msg = "Invalid option. Please try again."
		}
		return
	}
	if strings.HasPrefix(word, "LASTPOST-") {
		word, arg = "LASTPOST", word[8:]+arg
	}
	for _, c := range s.commands() {
		if c.name == word {
			if c.admin && !s.User().Admin.On() {
				m.msg = "Access denied. Admin privileges required."
				return
			}
			c.run(arg)
			return
		}
	}
	m.msg = "Invalid option. Please try again."
}

func (s *Session) choosing(key string, opts []option) bool {
	for _, o := range opts {
		if o.key == strings.ToUpper(key) {
			o.run()
			return true
		}
	}
	s.menu.msg = "Invalid option. Please try again."
	return false
}

func (s *Session) menuPanel(extended bool, invite *store.Conversation) *Panel {
	m := &s.menu
	p := s.panel()
	u := s.User()
	c := schemes[m.scheme]
	name := s.srv.Cfg().BBSName
	opts, calendar := s.mainOptions(), 11
	if extended {
		p.Text(0, 23, blue, name+" - Extended Menu")
		opts = s.extendedOptions()
	} else {
		p.Text(0, 23, c[0], name+" - a 3270 BBS")
	}
	if s.clip() != "" {
		p.Text(0, 76, white, "*")
	}
	p.Text(0, 78, green, strconv.Itoa(s.N))
	p.Text(1, 1, green, "Option ===>")
	input(p, "cmd", 1, 13, 43, m.fill, turquoise)
	for i, o := range opts {
		p.Text(3+i, 1, c[0], o.key).Text(3+i, 4, c[1], o.name).Text(3+i, 22, c[2], tn3270.Cut(o.text, 35))
	}
	unread, uc := "No", turquoise
	if s.srv.DB.Unread(u.ID) > 0 {
		unread, uc = "Mail", red
	}
	if s.unreadDM() {
		if unread = "DM"; uc == red {
			unread = "Mail/DM"
		}
		uc = red
	}
	fresh, _ := s.srv.DB.NewPosts(u)
	for i, l := range [][2]string{{"User ID . :", u.Name}, {"Time. . . :", s.clock(s.now())}, {"Online .  :", strconv.Itoa(len(s.srv.Online()))},
		{"In chat . :", strconv.Itoa(s.srv.Chat.count())}, {"Unread Msg:", unread}, {"Release . :", Version}, {"Terminal. :", s.term.Model()}, {"New Posts :", newCount(fresh)}} {
		if extended && i > 4 {
			break
		}
		p.Text(3+i, 58, green, l[0])
		if i == 4 && uc == red {
			p.Text(3+i, 70, red, l[1], blink)
		} else {
			p.Text(3+i, 70, turquoise, l[1])
		}
	}
	s.calendar(p, calendar)
	message(p, m.msg)
	good(p, "")
	if m.note != "" {
		p.Text(-3, max(1, (78-tn3270.Width(m.note))/2+1), green, tn3270.Cut(m.note, 78), reverse)
	}
	if motd := s.srv.MOTD(); motd != "" {
		p.Center(-2+p.Rows, yellow, tn3270.Cut(motd, 78))
	}
	if extended {
		p.Text(-1, 1, turquoise, "F2=WhatsNew").Text(-1, 13, blue, "F3=Main Menu F5=VirtualSess F7=PasteBin F10=Month- F11=Month+")
	} else {
		p.Text(-1, 1, blue, "F1=Help").Text(-1, 9, turquoise, "F2=WhatsNew").Text(-1, 21, blue, "F4=DirectMsg F5=VirtSess F7=PasteBin F10=Month- F11=Month+")
	}
	p.CursorAfter("cmd")
	switch {
	case invite != nil:
		text := invite.LastText
		popup(p, 6, 9, 64, turquoise, "|R"+invite.Other+" invites you to a direct conversation", "", "|BMessage:", "|W  "+tn3270.Cut(text, 56), "",
			"|YSent: "+s.local(invite.LastTime).Format("2006-01-02 15:04"), "", "|BEnter=Accept  F3=Later")
		p.Alarm = !m.shown[invite.Room]
	case s.welcome:
		s.welcomeWindow(p)
	case len(m.news) > 0:
		s.newsWindow(p)
	case m.window == "commands":
		s.commandsWindow(p, extended)
	case m.window == "sessions":
		s.sessionsWindow(p)
	case m.window == "stock":
		stockWindow(p, m.quote)
	case m.window == "system":
		up := time.Since(s.srv.Started)
		popup(p, 6, 18, 52, turquoise, "|YSystem Information", "", "  Major Version . . : "+Version, "  Minor Version . . : "+Version,
			fmt.Sprintf("  Uptime. . . . . . : %02dh %02dm", int(up.Hours()), int(up.Minutes())%60), "  Architecture. . . : "+strings.ToUpper(runtime.GOARCH),
			"  Database. . . . . : "+s.srv.DB.Engine(), "  Build Date. . . . : "+Build, "", "|BPress any key to close")
	}
	return p
}

// newCount is the number of topics with unread posts, for the menu.
func newCount(l []store.UnreadTopic) string {
	switch len(l) {
	case 0:
		return "None"
	case 1:
		return "1 topic"
	}
	return short99(int64(len(l))) + " topics"
}

func (s *Session) calendar(p *Panel, row int) {
	now := s.now()
	first := time.Date(now.Year(), now.Month()+time.Month(s.menu.months), 1, 0, 0, 0, 0, now.Location())
	busy := map[int]bool{} // days with events
	if l, err := s.srv.DB.Events(s.User().ID, store.Time(first.Unix()), store.Time(first.AddDate(0, 1, 0).Unix())); err == nil {
		for _, e := range l {
			busy[s.local(e.Starts).Day()] = true
		}
	}
	name := first.Format("January   2006")
	p.Text(row, 58+(21-len(name))/2, blue, name)
	p.Text(row+1, 58, green, "Su Mo Tu We Th Fr Sa")
	r, c := row+2, int(first.Weekday())
	for d := first; d.Month() == first.Month(); d = d.AddDate(0, 0, 1) {
		color := white
		if d.Year() == now.Year() && d.YearDay() == now.YearDay() {
			color = red
		} else if busy[d.Day()] {
			color = yellow
		}
		if busy[d.Day()] {
			p.Text(r, 58+3*c, color, fmt.Sprintf("%2d", d.Day()), underline)
		} else {
			p.Text(r, 58+3*c, color, fmt.Sprintf("%2d", d.Day()))
		}
		if c++; c == 7 {
			r, c = r+1, 0
		}
	}
	if c == 0 {
		r--
	}
	p.Text(max(r+1, row+7), 61, blue, "Day of year").Text(max(r+1, row+7), 73, turquoise, strconv.Itoa(now.YearDay()))
}

func (s *Session) welcomeWindow(p *Panel) {
	popup(p, 5, 3, 76, green, "Welcome to "+s.srv.Cfg().BBSName, "", "|W1. A mail has been delivered to your inbox (option 4 from main menu)",
		"|W   with a simple tutorial and a few rules.", "", "", "|W2. Go to Notes (option N from main menu) to create a PUBLIC note",
		"|W   where you can describe yourself to the community.", "", "", "|W3. Go to the Wall of One-Liners (option L from main menu) to greet",
		"|W   the whole community with a one-liner message.", "", "", "|YF3=Close and go to One-Liners", "")
}

func (s *Session) newsWindow(p *Panel) {
	lines := []string{"|YNew Activity Since Your Last Logon", ""}
	n := p.Rows - 12
	for i, w := range s.menu.news {
		if i == n {
			lines = append(lines, fmt.Sprintf("|W... and %d more", len(s.menu.news)-n))
			break
		}
		lines = append(lines, "|T"+tn3270.Fit(w.Conference, 15)+" "+tn3270.Fit(tn3270.Ellipsis(store.StripTags(w.Title), 38), 38)+" "+
			tn3270.Fit(w.Author, 7)+" "+s.local(w.Updated).Format("02Jan 15:04"))
	}
	centered(p, 78, green, append(lines, "", "|BPress any key to close")...)
}

func (s *Session) commandsWindow(p *Panel, extended bool) {
	var cells []string
	for _, c := range s.commands() {
		if !c.admin || s.User().Admin.On() {
			cells = append(cells, tn3270.Fit(c.name, 9)+c.text)
		}
	}
	title := "|YCommands available to you - Main Menu"
	if extended {
		title = "|YCommands available to you - Extended Menu"
	}
	lines := []string{title, ""}
	half := (len(cells) + 1) / 2
	for i := range half {
		l := tn3270.Fit(cells[i], 37)
		if half+i < len(cells) {
			l += cells[half+i]
		}
		lines = append(lines, l)
	}
	popup(p, 3, 1, 78, green, append(lines, "", "|YF3=Close")...)
}

func (s *Session) sessionsWindow(p *Panel) {
	lines := []string{"|YVirtual Session Status", ""}
	for i, o := range s.Sessions() {
		c, where, state := "|W", "Not in use", "Empty"
		if o != nil {
			c, where, state = "|T", screenName(o.At()), "Background"
			if o == s {
				c, state = "|Y", "Active"
			}
		}
		lines = append(lines, fmt.Sprintf("%s  Session %d . . . . :  %-16s %s", c, i+1, tn3270.Cut(where, 16), state))
	}
	popup(p, 7, 8, 66, blue, append(lines, "", "F23   Virtual Sessions list: times, CPU, and a direct", "      switch to session 1, 2 or 3.",
		"F24   Switch to the next session and resume where it was.", "      An empty slot starts at the Main Menu.", "F5    Close this window")...)
}

func (s *Session) gamesMenu() {
	msg := ""
	for !s.leave {
		s.at("games")
		p := s.panel()
		p.Text(0, 32, white, s.srv.Cfg().BBSName+" - Games").Text(0, 78, green, strconv.Itoa(s.N))
		p.Text(1, 1, yellow, "Option ===>")
		input(p, "cmd", 1, 13, 43, "", green)
		for i, o := range s.gameOptions() {
			p.Text(3+i, 1, turquoise, o.key).Text(3+i, 4, green, o.name).Text(3+i, 22, yellow, o.text)
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F3=Extended Menu  F23=Session List  F24=Next Session")
		r := s.Show(p.CursorTo("cmd"))
		msg = ""
		if r.Key == tn3270.F3 {
			return
		}
		if v := field(r, "cmd"); r.Key == tn3270.KeyEnter && v != "" && !s.choosing(v, s.gameOptions()) {
			msg = "Invalid option. Please try again."
		}
		s.menu.msg = ""
	}
}

func (s *Session) searchMenu() {
	msg := ""
	for {
		s.at("search")
		p := s.panel()
		p.Text(0, 29, white, "Search and Data Set List")
		p.Text(2, 1, green, "Option ===>")
		input(p, "cmd", 2, 13, 42, "", turquoise)
		p.Text(4, 1, white, "1").Text(4, 4, turquoise, "Search").Text(4, 19, green, "Search for content throughout "+s.srv.Cfg().BBSName)
		p.Text(5, 1, white, "4").Text(5, 4, turquoise, "DSLIST").Text(5, 19, green, "Process data sets from a catalog list")
		p.Text(-3, 1, red, msg)
		keys(p, turquoise, "F1=Help  F3=Main Menu")
		r := s.Show(p.CursorTo("cmd"))
		msg = ""
		switch {
		case r.Key == tn3270.F3:
			return
		case r.Key == tn3270.F1:
			s.help()
		case field(r, "cmd") == "1":
			s.search()
		case field(r, "cmd") == "4":
			s.dslist()
		case field(r, "cmd") != "":
			msg = "Invalid option. Enter 1 or 4."
		}
	}
}

// MOTD is the message of the day.
func (s *Server) MOTD() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.motd
}

func (s *Server) setMOTD(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.motd = text
}

var lastPostRE = regexp.MustCompile(`^-?\s*(\d+)$`)

func (s *Session) lastPost(arg string) {
	n := 1
	if arg = strings.TrimSpace(arg); arg != "" {
		f := lastPostRE.FindStringSubmatch(arg)
		if f != nil {
			n, _ = strconv.Atoi(f[1])
		}
		if f == nil || n < 1 || n > 1000000 {
			s.menu.msg = "Usage: LASTPOST [-n], where n is 1 to 1000000"
			return
		}
	}
	db := s.srv.DB
	post, err := db.NthLatestPost(s.User(), n)
	if err != nil {
		s.menu.msg = "There are not that many posts"
		return
	}
	t, err := db.Topic(s.User(), post.Topic)
	if err != nil {
		log.Printf("LASTPOST: %v", err)
		return
	}
	s.topicAt(t, post.ID)
	s.topics(t.Conf)
}
