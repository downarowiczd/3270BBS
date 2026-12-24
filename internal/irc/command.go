package irc

import (
	"slices"
	"strings"
)

// Help lists the commands and the keys.
var Help = [][2]string{
	{"/join", "#chan [key]  join a channel (/j)"}, {"/part", "[#chan] [reason]  leave a channel (/leave)"}, {"/msg", "nick|#chan text  send a message (/m)"},
	{"/query", "nick [text]  open a private window (/q)"}, {"/me", "text  send an action, shown as *nick text"}, {"/nick", "newnick  change your nick"},
	{"/quit", "[reason]  disconnect and return to READY (/exit /bye)"}, {"/topic", "[#chan] [text]  show or set the topic (/t)"},
	{"/names", "[#chan]  members: the F2 panel, or a list"}, {"/list", "[mask]  list channels (at most 200 shown)"},
	{"/whois", "nick  information about a user (/wi)"}, {"/who", "mask  list matching users (at most 200 shown)"},
	{"/mode", "[target] modes [args]  show or change modes"}, {"/kick", "nick [reason]  remove a user from the channel (/k)"},
	{"/invite", "nick [#chan]  invite a user to a channel"}, {"/away", "[text]  mark yourself away; /back returns"},
	{"/notice", "nick|#chan text  send a notice"}, {"/ctcp", "nick command [args]  send a CTCP request"}, {"/quote", "line  send a raw protocol line (/raw)"},
	{"/clear", "empty the current window"}, {"/win", "n|list  go to window n or list windows (/w)"}, {"/close", "close the current window, leaving a channel (/wc)"},
	{"/ignore", "[nick]  hide a user; no nick lists them"}, {"/unignore", "nick  stop ignoring a user"}, {"/help", "[command]  this panel, or one command's usage (/h)"},
	{"//text", "send text that starts with a slash"}, {"F1", "this help"}, {"F2", "participants of the current channel"},
	{"F5", "AboutUser: cursor on a name in the chat or in the participants"}, {"", "list (F2), F5 shows what the server knows about that user"},
	{"F3", "quit IRC and return to READY"}, {"F7/F8", "scroll the window back and forward"}, {"F10/F11", "previous / next window"},
	{"F12", "turns the join, part and quit messages of other users off"}, {"", "(JoinAlrt-) and on again (JoinAlrt+)"},
	{"F23/F24", "virtual sessions; IRC stays connected"},
}

var short = map[string]string{"j": "join", "leave": "part", "m": "msg", "q": "query", "exit": "quit", "bye": "quit", "t": "topic", "wi": "whois", "k": "kick",
	"raw": "quote", "w": "win", "wc": "close", "h": "help"}

// Ask is what a command wants the screen to do.
type Ask int

const (
	Nothing Ask = iota
	ShowHelp
	ShowNames
)

// Enter sends a line, or runs a command that begins with a slash.
func (c *Conn) Enter(line string) Ask {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.notify()
	line = strings.TrimSpace(line)
	c.note, c.bad = "", false
	switch {
	case line == "":
		return Nothing
	case strings.HasPrefix(line, "//"):
		c.say(line[1:])
		return Nothing
	case line[0] != '/':
		c.say(line)
		return Nothing
	}
	return c.command(line)
}

func usage(name string) string {
	for _, h := range Help {
		if h[0] == "/"+name {
			return h[0] + " " + h[1]
		}
	}
	return ""
}

func (c *Conn) online() bool {
	if !c.ready {
		c.fail("Not connected yet - wait for the server")
	}
	return c.ready
}

// say sends a text to the partners in the current window.
func (c *Conn) say(text string) {
	w := c.window()
	switch {
	case w == c.windows[0]:
		c.fail("This is the status window - /join #channel or /query nick first")
	case !c.online():
	case w.channel && !w.joined:
		c.fail("You are not in %s - /join %s to rejoin", w.Name, w.Name)
	default:
		c.tell(w, w.Name, text)
	}
}

// tell sends a private or public message. Long ones take several lines.
func (c *Conn) tell(w *Window, to, text string) {
	for text != "" {
		part := text
		if len(part) > 400 {
			part = strings.ToValidUTF8(part[:400], "")
		}
		text = text[len(part):]
		c.send("PRIVMSG " + to + " :" + part)
		if w != nil {
			c.add(w, Line{Kind: Said, From: c.nick, Text: part, Own: true})
		}
	}
}

func (c *Conn) command(line string) Ask {
	name, rest, _ := strings.Cut(line[1:], " ")
	name, rest = strings.ToLower(name), strings.TrimSpace(rest)
	if s := short[name]; s != "" {
		name = s
	}
	w := c.window()
	f := strings.Fields(rest)
	arg := func(i int) string {
		if i < len(f) {
			return f[i]
		}
		return ""
	}
	// after is the rest of the line behind the first n words.
	after := func(n int) string {
		t := rest
		for ; n > 0; n-- {
			_, t, _ = strings.Cut(t, " ")
			t = strings.TrimSpace(t)
		}
		return t
	}
	if name != "me" && name != "msg" {
		c.add(w, Line{Kind: Echo, Text: line})
	}
	wrong := func() Ask { c.fail("Usage: %s", usage(name)); return Nothing }
	known := usage(name) != "" || name == "back" || name == "dcc"
	switch name {
	case "help":
		if rest == "" {
			return ShowHelp
		}
		n := strings.ToLower(strings.TrimPrefix(rest, "/"))
		if s := short[n]; s != "" {
			n = s
		}
		if u := usage(n); u != "" {
			c.note = u
		} else {
			c.fail("No help for %s", rest)
		}
		return Nothing
	case "quit":
		c.quit(rest)
		return Nothing
	case "clear":
		w.lines = nil
		return Nothing
	case "win":
		c.switchTo(rest)
		return Nothing
	case "close":
		c.closeWindow(w)
		return Nothing
	case "ignore", "unignore":
		c.ignore(name, rest)
		return Nothing
	case "names":
		if rest == "" {
			if !w.channel {
				c.fail("Not a channel window - /names #chan")
				return Nothing
			}
			return ShowNames
		}
	case "dcc":
		c.fail("DCC is not supported")
		return Nothing
	}
	if !known {
		c.fail("Unknown command /%s - F1 or /help", name)
		return Nothing
	}
	if !c.online() {
		return Nothing
	}
	switch name {
	case "join":
		ch := arg(0)
		if ch == "" {
			return wrong()
		}
		if ch != "0" && !c.isChannel(ch) {
			ch = "#" + ch
		}
		if old := c.find(ch); old != nil && old.joined {
			c.show(old)
			return Nothing
		} else if old == nil && len(c.windows) >= maxWindows {
			c.fail("Too many windows (%d) - /close one first", maxWindows)
			return Nothing
		}
		c.send(strings.TrimSpace("JOIN " + ch + " " + arg(1)))
	case "part":
		ch, why := w.Name, rest
		if c.isChannel(arg(0)) {
			ch, why = arg(0), after(1)
		} else if !w.channel {
			return wrong()
		}
		if x := c.find(ch); x != nil && !x.joined {
			c.drop(x)
			return Nothing
		}
		if why == "" {
			why = leaving
		}
		c.send("PART " + ch + " :" + why)
	case "msg", "notice":
		text := after(1)
		if text == "" {
			return wrong()
		}
		if name == "notice" {
			c.send("NOTICE " + arg(0) + " :" + text)
			return Nothing
		}
		x := c.find(arg(0))
		if x == nil {
			c.add(w, Line{Kind: Echo, Text: "*" + arg(0) + "* " + text})
		}
		c.tell(x, arg(0), text)
	case "query":
		if arg(0) == "" || c.isChannel(arg(0)) {
			return wrong()
		}
		x := c.open(arg(0))
		if x == c.windows[0] {
			c.fail("Too many windows (%d) - /close one first", maxWindows)
			return Nothing
		}
		c.show(x)
		if t := after(1); t != "" {
			c.tell(x, x.Name, t)
		}
	case "me":
		switch {
		case rest == "":
			return wrong()
		case w == c.windows[0]:
			c.fail("This is the status window - /join #channel or /query nick first")
		default:
			c.send("PRIVMSG " + w.Name + " :\x01ACTION " + rest + "\x01")
			c.add(w, Line{Kind: Action, From: c.nick, Text: rest, Own: true})
		}
	case "nick":
		if !ValidNick(rest) {
			c.fail("Invalid nick - letters, digits, -%s, at most %d", nickSigns, nickLen)
			return Nothing
		}
		c.send("NICK " + rest)
	case "topic":
		ch, text := w.Name, rest
		if c.isChannel(arg(0)) {
			ch, text = arg(0), after(1)
		} else if !w.channel {
			return wrong()
		}
		if text != "" {
			ch += " :" + text
		}
		c.send("TOPIC " + ch)
	case "names":
		c.asked[c.fold(arg(0))] = true
		c.send("NAMES " + arg(0))
	case "list":
		c.send(strings.TrimSpace("LIST " + rest))
	case "whois":
		if rest == "" {
			return wrong()
		}
		c.send("WHOIS " + arg(0))
	case "who":
		if rest == "" {
			return wrong()
		}
		c.listed["WHO"] = 0
		c.send("WHO " + arg(0))
	case "mode":
		switch {
		case rest == "" && w.channel:
			rest = w.Name
		case rest == "":
			return wrong()
		case strings.ContainsAny(rest[:1], "+-") && w.channel:
			rest = w.Name + " " + rest
		case strings.ContainsAny(rest[:1], "+-"):
			rest = c.nick + " " + rest
		}
		c.send("MODE " + rest)
	case "kick":
		if rest == "" || !w.channel {
			return wrong()
		}
		l := "KICK " + w.Name + " " + arg(0)
		if t := after(1); t != "" {
			l += " :" + t
		}
		c.send(l)
	case "invite":
		ch := arg(1)
		if ch == "" {
			ch = w.Name
		}
		if arg(0) == "" || !c.isChannel(ch) {
			return wrong()
		}
		c.send("INVITE " + arg(0) + " " + ch)
	case "away":
		if rest == "" {
			rest = "Away"
		}
		c.send("AWAY :" + rest)
	case "back":
		c.send("AWAY")
	case "ctcp":
		if len(f) < 2 {
			return wrong()
		}
		c.send("PRIVMSG " + arg(0) + " :\x01" + strings.TrimSpace(strings.ToUpper(arg(1))+" "+after(2)) + "\x01")
	case "quote":
		if rest == "" {
			return wrong()
		}
		if strings.EqualFold(arg(0), "QUIT") {
			c.quit(strings.TrimPrefix(after(1), ":"))
			return Nothing
		}
		c.send(rest)
	}
	return Nothing
}

func (c *Conn) switchTo(to string) {
	if n := number(to); to != "" && !strings.EqualFold(to, "list") {
		if n < 1 || n > len(c.windows) {
			c.fail("No window %s - there are %d", to, len(c.windows))
			return
		}
		c.show(c.windows[n-1])
		return
	}
	w := c.window()
	for i, x := range c.windows {
		more := ""
		if x.unread > 0 {
			more = "  (" + plural(x.unread) + " new"
			if x.mention {
				more += ", mentioned you"
			}
			more += ")"
		}
		c.event(w, "%2d %s%s", i+1, x.Name, more)
	}
}

func (c *Conn) closeWindow(w *Window) {
	if w == c.windows[0] {
		c.fail("The status window cannot be closed - F3 quits")
		return
	}
	if w.joined && c.ready {
		c.send("PART " + w.Name + " :" + leaving)
	}
	c.drop(w)
}

func (c *Conn) ignore(name, nick string) {
	w := c.window()
	i := slices.IndexFunc(c.ignored, func(n string) bool { return c.same(n, nick) })
	switch {
	case name == "unignore" && nick == "":
		c.fail("Usage: %s", usage(name))
	case name == "unignore" && i < 0:
		c.fail("%s is not ignored", nick)
	case name == "unignore":
		c.ignored = slices.Delete(c.ignored, i, i+1)
		c.event(w, "No longer ignoring %s", nick)
	case nick == "" && len(c.ignored) == 0:
		c.event(w, "Ignore list is empty")
	case nick == "":
		c.event(w, "Ignoring %s", strings.Join(c.ignored, " "))
	case i < 0 && len(c.ignored) >= maxIgnored:
		c.fail("Ignore list full (%d)", maxIgnored)
	default:
		if i < 0 {
			c.ignored = append(c.ignored, nick)
		}
		c.event(w, "Ignoring %s", nick)
	}
}
