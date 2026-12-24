package irc

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func unix(s string) (time.Time, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return time.Unix(n, 0).UTC(), err == nil && n > 0
}

const dateForm = "2006-01-02 15:04 UTC"

func (c *Conn) serverText(kind Kind, text string) {
	c.add(c.windows[0], Line{Kind: kind, Text: text})
}

// about is the window that a message of the server about a channel or a user
// goes to: the one the user is looking at for answers to commands.
func (c *Conn) about(channel string) *Window {
	if w := c.find(channel); w != nil {
		return w
	}
	return c.window()
}

func (c *Conn) handle(m message) {
	if c.info != nil && c.info.take(c, m) {
		return
	}
	status := c.windows[0]
	switch m.cmd {
	case "PING":
		c.first("PONG :" + m.arg(len(m.args)-1))
	case "ERROR":
		why := Clean(m.arg(0))
		if !c.ready {
			c.close(c.lost(why), "failed: server refused ("+why+")")
		} else {
			c.close(c.lost(why), "server closed ("+why+")")
		}
	case "PRIVMSG":
		c.privmsg(m)
	case "NOTICE":
		c.notice(m)
	case "JOIN":
		c.join(m)
	case "PART":
		c.part(m)
	case "KICK":
		c.kick(m)
	case "QUIT":
		text := m.from + " has quit"
		if m.arg(0) != "" {
			text += " [" + m.arg(0) + "]"
		}
		for _, w := range c.windows[1:] {
			_, in := w.members[c.fold(m.from)]
			delete(w.members, c.fold(m.from))
			if in && !c.quiet || !w.channel && c.same(w.Name, m.from) {
				c.event(w, "%s", text)
			}
		}
	case "NICK":
		c.renamed(m)
	case "MODE":
		c.mode(m)
	case "TOPIC":
		if w := c.find(m.arg(0)); w != nil {
			w.topic = Clean(m.arg(1))
			c.event(w, "%s changed the topic of %s to: %s", m.from, m.arg(0), m.arg(1))
		}
	case "INVITE":
		c.event(c.window(), "%s invites you to %s", m.from, m.arg(1))
	case "001":
		c.nick, c.ready = m.arg(0), true
		c.note, c.bad = "Registered as "+c.nick+" - /join #channel to start", false
		c.add(status, Line{Kind: Server, Text: m.arg(1)})
	case "005":
		c.support(m.args)
	case "432", "433", "436", "437":
		if c.ready {
			c.fail("%s", numeric(m))
			return
		}
		if len(c.spare) == 0 {
			c.close("IRC: NICKNAME IN USE - "+c.nick, "failed: nickname in use")
			return
		}
		old, base := c.nick, c.wish
		next := c.spare[0]
		c.spare = c.spare[1:]
		c.nick = base[:min(len(base), nickLen-len(next))] + next
		c.event(status, "Nickname %s is not available, trying %s", old, c.nick)
		c.first("NICK " + c.nick)
	case "372":
		c.serverText(Server, strings.TrimPrefix(m.arg(1), "- "))
	case "331":
		w := c.about(m.arg(1))
		if c.same(w.Name, m.arg(1)) {
			w.topic = ""
		}
		c.event(w, "No topic is set")
	case "332":
		w := c.about(m.arg(1))
		if c.same(w.Name, m.arg(1)) {
			w.topic = Clean(m.arg(2))
		}
		c.event(w, "Topic: %s", m.arg(2))
	case "333":
		who, _, _ := strings.Cut(m.arg(2), "!")
		if t, ok := unix(m.arg(3)); ok {
			c.event(c.about(m.arg(1)), "Topic set by %s on %s", who, t.Format(dateForm))
		}
	case "324":
		c.event(c.about(m.arg(1)), "Mode %s", strings.Join(m.args[min(1, len(m.args)):], " "))
	case "329":
		if t, ok := unix(m.arg(2)); ok {
			c.event(c.about(m.arg(1)), "Channel created %s", t.Format(dateForm))
		}
	case "221":
		c.event(c.window(), "Your modes are %s", m.arg(1))
	case "353":
		c.names(m)
	case "366":
		w := c.find(m.arg(1))
		if w == nil || !w.names {
			return
		}
		w.names = false
		if !c.asked[c.fold(w.Name)] {
			c.event(w, "%d users - F2 shows them", len(w.members))
		}
		delete(c.asked, c.fold(w.Name))
	case "321":
		c.listed["LIST"] = 0
	case "322":
		c.limited("LIST", fmt.Sprintf("%s (%s): %s", m.arg(1), m.arg(2), m.arg(3)))
	case "352":
		_, real, _ := strings.Cut(m.arg(7), " ")
		c.limited("WHO", fmt.Sprintf("%s (%s@%s): %s", m.arg(5), m.arg(2), m.arg(3), real))
	case "323", "315":
		key := map[string]string{"323": "LIST", "315": "WHO"}[m.cmd]
		if n := c.listed[key] - maxListed; n > 0 {
			c.event(c.window(), "%d more not shown (limit %d)", n, maxListed)
		}
		delete(c.listed, key)
		c.event(c.window(), "%s", numeric(m))
	case "311", "314":
		c.event(c.window(), "%s (%s@%s): %s", m.arg(1), m.arg(2), m.arg(3), m.arg(5))
	case "317":
		c.event(c.window(), "%s: idle %s", m.arg(1), time.Duration(number(m.arg(2)))*time.Second)
	case "301", "307", "312", "313", "318", "319", "320", "330", "335", "338", "341", "369", "378", "379", "671":
		c.event(c.window(), "%s", numeric(m))
	default:
		n, err := strconv.Atoi(m.cmd)
		switch {
		case err != nil:
		case n >= 400 && n < 600:
			c.fail("%s", numeric(m))
		default:
			c.serverText(Server, numeric(m))
		}
	}
}

// numeric is the text of a reply of the server without the nick of the user.
func numeric(m message) string { return strings.Join(m.args[min(1, len(m.args)):], " ") }

// limited shows the first lines of a long list only.
func (c *Conn) limited(key, text string) {
	if c.listed[key]++; c.listed[key] <= maxListed {
		c.add(c.window(), Line{Kind: Server, Text: text})
	}
}

func (c *Conn) support(args []string) {
	for _, a := range args {
		k, v, _ := strings.Cut(a, "=")
		switch k {
		case "PREFIX":
			if modes, signs, ok := strings.Cut(strings.TrimPrefix(v, "("), ")"); ok && len(modes) == len(signs) {
				c.prefix = [2]string{modes, signs}
			}
		case "CHANTYPES":
			if v != "" {
				c.types = v
			}
		case "CHANMODES":
			for i, p := range strings.SplitN(v, ",", 4) {
				c.modes[i] = p
			}
		}
	}
}

func (c *Conn) names(m message) {
	w := c.find(m.arg(2))
	if w == nil || !w.joined {
		c.add(c.window(), Line{Kind: Server, Text: "Names " + m.arg(2) + ": " + m.arg(3)})
		return
	}
	if !w.names {
		w.names = true
		w.members = map[string]*member{}
	}
	for _, n := range strings.Fields(m.arg(3)) {
		nick := strings.TrimLeft(n, c.prefix[1])
		signs := n[:len(n)-len(nick)]
		nick, _, _ = strings.Cut(nick, "!")
		w.members[c.fold(nick)] = &member{nick: nick, modes: signs}
	}
}

func (c *Conn) join(m message) {
	ch := m.arg(0)
	if len(ch) > 200 {
		c.event(c.windows[0], "Joined a channel with an overlong name (ignored)")
		c.send("PART " + ch)
		return
	}
	if c.me(m.from) {
		w := c.open(ch)
		if w == c.windows[0] {
			c.event(w, "Joined %s (no free window - /close one)", ch)
			return
		}
		w.joined, w.names, w.topic = true, false, ""
		w.members = map[string]*member{}
		c.show(w)
		c.event(w, "You have joined %s", ch)
		return
	}
	if w := c.find(ch); w != nil {
		w.members[c.fold(m.from)] = &member{nick: m.from}
		if !c.quiet {
			c.event(w, "%s has joined %s", m.from, ch)
		}
	}
}

func reason(s string) string {
	if s == "" {
		return ""
	}
	return " [" + s + "]"
}

func (c *Conn) part(m message) {
	w := c.find(m.arg(0))
	if c.me(m.from) {
		if w != nil {
			c.drop(w)
		}
		c.event(c.windows[0], "You have left %s", m.arg(0))
		return
	}
	if w != nil {
		delete(w.members, c.fold(m.from))
		if !c.quiet {
			c.event(w, "%s has left %s%s", m.from, m.arg(0), reason(m.arg(1)))
		}
	}
}

func (c *Conn) kick(m message) {
	w := c.find(m.arg(0))
	if w == nil {
		return
	}
	if c.me(m.arg(1)) {
		w.joined = false
		w.members = map[string]*member{}
		c.event(w, "You were kicked from %s by %s [%s]", m.arg(0), m.from, m.arg(2))
		return
	}
	delete(w.members, c.fold(m.arg(1)))
	c.event(w, "%s was kicked from %s by %s [%s]", m.arg(1), m.arg(0), m.from, m.arg(2))
}

func (c *Conn) renamed(m message) {
	to := m.arg(0)
	own := c.me(m.from)
	if own {
		c.nick = to
		c.event(c.windows[0], "You are now known as %s", to)
	}
	for _, w := range c.windows[1:] {
		if x := w.members[c.fold(m.from)]; x != nil {
			delete(w.members, c.fold(m.from))
			x.nick = to
			w.members[c.fold(to)] = x
			if own {
				c.event(w, "You are now known as %s", to)
			} else {
				c.event(w, "%s is now known as %s", m.from, to)
			}
		}
		if !w.channel && !own && c.same(w.Name, m.from) && (c.find(to) == nil || c.same(to, m.from)) {
			w.Name = to
			c.event(w, "%s is now known as %s", m.from, to)
		}
	}
}

func (c *Conn) mode(m message) {
	text := strings.Join(m.args[min(1, len(m.args)):], " ")
	w := c.find(m.arg(0))
	if w == nil {
		c.event(c.windows[0], "Mode change [%s] for %s", text, m.arg(0))
		return
	}
	on, next := true, 2
	for _, f := range m.arg(1) {
		switch i := strings.IndexRune(c.prefix[0], f); {
		case f == '+' || f == '-':
			on = f == '+'
		case i >= 0:
			if x := w.members[c.fold(m.arg(next))]; x != nil {
				sign := c.prefix[1][i : i+1]
				x.modes = strings.ReplaceAll(x.modes, sign, "")
				if on {
					x.modes += sign
				}
				// The highest one comes first.
				s := ""
				for _, p := range c.prefix[1] {
					if strings.ContainsRune(x.modes, p) {
						s += string(p)
					}
				}
				x.modes = s
			}
			next++
		case strings.ContainsRune(c.modes[0]+c.modes[1], f) || on && strings.ContainsRune(c.modes[2], f):
			next++
		}
	}
	c.event(w, "mode/%s [%s] by %s", m.arg(0), text, m.from)
}

// ctcp takes apart a message between two bytes of value 1.
func ctcp(text string) (cmd, args string, ok bool) {
	if !strings.HasPrefix(text, "\x01") {
		return "", "", false
	}
	cmd, args, _ = strings.Cut(strings.Trim(text, "\x01"), " ")
	return strings.ToUpper(cmd), args, true
}

func (c *Conn) privmsg(m message) {
	to, text := m.arg(0), m.arg(1)
	if c.ignores(m.from) {
		return
	}
	kind := Said
	if cmd, args, ok := ctcp(text); ok {
		if cmd != "ACTION" {
			c.request(m.from, cmd, args)
			return
		}
		kind, text = Action, args
	}
	var w *Window
	if name := strings.TrimLeft(to, c.prefix[1]); c.isChannel(name) {
		if w = c.find(name); w == nil {
			return
		}
	} else if w = c.open(m.from); w == c.windows[0] {
		text = m.from + ": " + text
	}
	c.add(w, Line{Kind: kind, From: m.from, Text: text, Mention: mentions(text, c.nick)})
}

// request answers what other clients ask for, not more often than every two
// seconds.
func (c *Conn) request(from, cmd, args string) {
	if cmd == "DCC" {
		c.event(c.windows[0], "DCC request from %s ignored", from)
		return
	}
	c.event(c.windows[0], "CTCP %s request from %s", cmd, from)
	if time.Since(c.lastCTCP) < 2*time.Second {
		return
	}
	reply := ""
	switch cmd {
	case "VERSION":
		reply = "VERSION " + Client
	case "PING":
		reply = "PING " + args
	case "TIME":
		reply = "TIME " + time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 MST")
	default:
		return
	}
	c.lastCTCP = time.Now()
	c.send("NOTICE " + from + " :\x01" + reply + "\x01")
}

func (c *Conn) notice(m message) {
	to, text := m.arg(0), m.arg(1)
	if m.mask != "" && c.ignores(m.from) {
		return
	}
	if cmd, args, ok := ctcp(text); ok {
		c.event(c.window(), "CTCP %s reply from %s: %s", cmd, m.from, args)
		return
	}
	l := Line{Kind: Notice, From: m.from, Text: text}
	if m.mask == "" {
		l.Kind = ServerNotice
		if m.from == "" {
			l.From = c.host
		}
		c.add(c.windows[0], l)
		return
	}
	w := c.find(strings.TrimLeft(to, c.prefix[1]))
	if w == nil {
		if w = c.find(m.from); w == nil {
			w = c.window()
		}
	}
	c.add(w, l)
}
