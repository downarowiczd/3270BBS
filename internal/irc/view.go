package irc

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

func plural(n int) string { return strconv.Itoa(n) }

// View is what a screen shows.
type View struct {
	Head   string // the server, the nick and the windows
	Topic  string
	Lines  []Line // of the current window
	Added  int    // lines that the window has had in all
	Window string
	Note   string // for the row below the input
	Bad    bool   // Note is an error
	Quiet  bool   // no joins, parts and quits
}

func (c *Conn) View() View {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.window()
	v := View{Window: w.Name, Lines: slices.Clone(w.lines), Added: w.added, Note: c.note, Bad: c.bad, Quiet: c.quiet}
	v.Head = fmt.Sprintf("IRC %s %s  [%d:%s]", c.host, c.nick, c.cur+1, Clean(w.Name))
	if w.channel && w.joined {
		v.Head += fmt.Sprintf(" %du", len(w.members))
	}
	var act []string
	for i, x := range c.windows {
		if x.unread > 0 {
			t := strconv.Itoa(i + 1)
			if x.mention {
				t += "!"
			}
			act = append(act, t)
		}
	}
	if act != nil {
		v.Head += "  Act:" + strings.Join(act, ",")
	}
	switch {
	case w == c.windows[0]:
		v.Topic = fmt.Sprintf("Status - %s:%d", c.host, c.port)
	case !w.channel:
		v.Topic = "Private conversation with " + w.Name
	case !w.joined:
		v.Topic = "You are not in " + w.Name + " - /join " + w.Name + " to rejoin, /close to close"
	case w.topic == "":
		v.Topic = "Topic: (none)"
	default:
		v.Topic = "Topic: " + w.topic
	}
	v.Topic = Clean(v.Topic)
	return v
}

// Note puts a message below the input.
func (c *Conn) Note(text string, bad bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.note, c.bad = text, bad
}

// Turn goes to the next or the previous window.
func (c *Conn) Turn(by int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.windows)
	c.show(c.windows[((c.cur+by)%n+n)%n])
	c.note = ""
}

// ToggleAlerts turns the joins, parts and quits of others off or on.
func (c *Conn) ToggleAlerts() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quiet = !c.quiet
	c.note, c.bad = "Join/part/quit messages "+map[bool]string{true: "off", false: "on"}[c.quiet], false
}

// Names lists who is in the current channel: operators first, then the
// others with a sign, then everybody else.
func (c *Conn) Names() (channel string, names []string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.window()
	if !w.channel {
		return "", nil, false
	}
	rank := func(m *member) int {
		if m.modes == "" {
			return 9
		}
		if i := strings.IndexByte(c.prefix[1], m.modes[0]); i >= strings.IndexByte(c.prefix[1], '@') {
			return i
		}
		return 0
	}
	l := make([]*member, 0, len(w.members))
	for _, m := range w.members {
		l = append(l, m)
	}
	slices.SortFunc(l, func(a, b *member) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(c.fold(a.nick), c.fold(b.nick))
	})
	for _, m := range l {
		n := m.nick
		if m.modes != "" {
			n = m.modes[:1] + n
		}
		names = append(names, Clean(n))
	}
	return w.Name, names, true
}

// Info is what the server knows about a user.
type Info struct {
	nick  string
	asked time.Time
	done  bool
	found bool // something has arrived
	gone  bool
	items [][2]string
}

const infoWait = 10 * time.Second

// About asks the server about a user. It returns false while another request
// is on its way.
func (c *Conn) About(nick string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.info != nil && !c.info.done {
		return false
	}
	c.info = &Info{nick: strings.TrimLeft(nick, c.prefix[1]), asked: time.Now()}
	c.first("WHOIS " + c.info.nick)
	return true
}

// Forget is called when the user has closed the box. An answer that is still
// on its way must not show up in the chat.
func (c *Conn) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.info != nil && c.info.done {
		c.info = nil
	}
}

var infoLabels = map[string]string{"301": "Away", "307": "Registered", "313": "Operator", "319": "Channels", "320": "Info", "330": "Account", "335": "Bot",
	"338": "Actual host", "378": "Connecting", "379": "Modes", "276": "Certificate", "671": "Secure", "312": "Server"}

// take keeps an answer to a request for the box.
func (i *Info) take(c *Conn, m message) bool {
	_, known := infoLabels[m.cmd]
	if !known && m.cmd != "311" && m.cmd != "317" && m.cmd != "318" && m.cmd != "401" || !c.same(m.arg(1), i.nick) {
		return false
	}
	put := func(k, v string) { i.items = append(i.items, [2]string{k, Clean(v)}) }
	switch m.cmd {
	case "401":
		i.gone = true
	case "318":
		if i.done {
			return false
		}
		i.done = true
	case "311":
		i.found = true
		i.nick = m.arg(1)
		put("User", m.arg(2)+"@"+m.arg(3))
		put("Real name", m.arg(5))
	case "312":
		put("Server", m.arg(2)+" - "+m.arg(3))
	case "317":
		put("Idle", idle(number(m.arg(2))))
		if t, ok := unix(m.arg(3)); ok {
			put("Signon", t.Format(dateForm))
		}
	case "330", "338":
		put(infoLabels[m.cmd], m.arg(2))
	default:
		put(infoLabels[m.cmd], strings.TrimSpace(strings.Join(m.args[min(2, len(m.args)):], " ")))
	}
	return true
}

func idle(n int) string {
	switch d := time.Duration(n) * time.Second; {
	case n >= 86400:
		return fmt.Sprintf("%dd %dh", n/86400, n/3600%24)
	case n >= 3600:
		return fmt.Sprintf("%dh %dm", n/3600, n/60%60)
	case n >= 60:
		return fmt.Sprintf("%dm %ds", n/60, n%60)
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}

// Info returns the lines of the box about a user.
func (c *Conn) Info() (nick string, lines [][2]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.info
	switch {
	case i == nil:
		return "", nil
	case i.gone:
		return i.nick, [][2]string{{"", i.nick + " is not on the server any more"}}
	case !i.found && !i.done:
		return i.nick, [][2]string{{"", "Asking " + c.host + "..."}}
	case !i.found:
		return i.nick, [][2]string{{"", "The server sent nothing about " + i.nick}}
	}
	lines = append([][2]string{{"Nick", i.nick}}, i.items...)
	if i.done && time.Since(i.asked) >= infoWait {
		lines = append(lines, [2]string{"", "No complete reply from server"})
	}
	return i.nick, lines
}
