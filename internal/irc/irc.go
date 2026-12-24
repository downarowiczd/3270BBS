// Package irc is a client for Internet Relay Chat that keeps its windows in
// memory. The screens belong to the BBS.
package irc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxWindows  = 10
	maxLines    = 300
	maxListed   = 200
	maxIgnored  = 20
	Client      = "3270BBS IRC client"
	leaving     = "Leaving (3270BBS)"
	registering = 60 * time.Second
	pingAfter   = 2 * time.Minute
	pingWait    = time.Minute
)

// Kind tells how a line is shown.
type Kind int

const (
	Said   Kind = iota
	Action      // /me
	Notice
	ServerNotice
	Event  // joins, topics ...
	Server // other messages of the server
	Echo   // a command that the user has typed
	Error
)

// Line is one message in a window.
type Line struct {
	Kind    Kind
	From    string
	Text    string
	Own     bool
	Mention bool
}

type member struct {
	nick, modes string // modes are signs like @ and +
}

// Window is the status window, a channel or a private conversation.
type Window struct {
	Name    string
	channel bool
	joined  bool
	topic   string
	lines   []Line
	added   int // lines in all, to keep a scrolled view in place
	unread  int
	mention bool
	members map[string]*member
	names   bool // a list of names is arriving
}

// Conn is a connection to a network.
type Conn struct {
	mu       sync.Mutex
	conn     net.Conn
	host     string
	port     int
	nick     string
	wish     string // the nick that the user has asked for
	user     string
	spare    []string // nicks to try when the first one is taken
	windows  []*Window
	cur      int
	ready    bool
	note     string // for the row below the input
	bad      bool
	quiet    bool // no joins, parts and quits
	ignored  []string
	prefix   [2]string // modes and their signs: ov @+
	types    string    // what a channel begins with
	modes    [4]string // the kinds of channel modes
	listed   map[string]int
	asked    map[string]bool // channels whose names the user wants to see
	over     string
	outcome  string
	out      chan string
	urgent   chan string
	wake     chan struct{}
	done     chan struct{}
	heard    time.Time
	pinged   bool
	info     *Info
	lastCTCP time.Time
	quitting bool
}

// Dialer opens the connection.
type Dialer func(ctx context.Context) (net.Conn, string, error)

// New prepares a connection that Run makes.
func New(host string, port int, nick, user string) *Conn {
	c := &Conn{host: host, port: port, nick: nick, wish: nick, user: user, spare: []string{"_", "__", "1", "2", "3"}, prefix: [2]string{"ov", "@+"}, types: "#&",
		modes: [4]string{"beI", "k", "l", "imnpst"}, listed: map[string]int{}, asked: map[string]bool{},
		out: make(chan string, 64), urgent: make(chan string, 16), wake: make(chan struct{}, 1), done: make(chan struct{}), heard: time.Now()}
	c.windows = []*Window{{Name: "status"}}
	return c
}

// Wake tells that there is something new to show.
func (c *Conn) Wake() <-chan struct{} { return c.wake }

func (c *Conn) notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Closed returns the message at the end, and what goes into the log.
func (c *Conn) Closed() (string, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.over, c.outcome, c.over != ""
}

// Close ends the connection at once.
func (c *Conn) Close(message, outcome string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.close(message, outcome)
}

func (c *Conn) close(message, outcome string) {
	if c.over != "" {
		return
	}
	c.over, c.outcome = message, outcome
	close(c.done)
	if c.conn != nil {
		c.conn.Close()
	}
	c.notify()
}

func (c *Conn) lost(why string) string {
	s := "IRC: CONNECTION TO " + c.host + " CLOSED"
	if why != "" {
		s += " - " + why
	}
	return s
}

// Quit says goodbye to the server and closes the connection.
func (c *Conn) Quit(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quit(reason)
}

func (c *Conn) quit(reason string) {
	if c.over != "" || c.quitting {
		return
	}
	c.quitting = true
	if reason == "" {
		reason = leaving
	}
	if c.conn != nil {
		conn := c.conn
		c.conn = nil // Close leaves it open for the last line
		go func() {
			conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			io.WriteString(conn, wire("QUIT :"+reason))
			time.Sleep(time.Second)
			conn.Close()
		}()
	}
	c.close("IRC: DISCONNECTED FROM "+c.host, "disconnected: quit by user")
}

// wire makes a line for the network: no line ends inside, and not too long.
func wire(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
	for len(s) > 510 {
		s = strings.ToValidUTF8(s[:510], "")
	}
	return s + "\r\n"
}

func (c *Conn) send(line string) {
	select {
	case c.out <- line:
	default:
		c.fail("Send queue full - line dropped")
	}
}

func (c *Conn) first(line string) {
	select {
	case c.urgent <- line:
	default:
	}
}

// guard keeps an error in this code away from the BBS.
func (c *Conn) guard(f func()) {
	defer func() {
		if r := recover(); r != nil {
			// The lock may be held; the connection is gone either way.
			c.mu.TryLock()
			c.close("IRC: INTERNAL ERROR", fmt.Sprintf("failed: internal error: %v", r))
			c.mu.Unlock()
		}
	}()
	f()
}

// Run connects and reads until the connection is closed.
func (c *Conn) Run(dial Dialer, reason func(error) string) {
	c.guard(func() { c.run(dial, reason) })
}

func (c *Conn) run(dial Dialer, reason func(error) string) {
	c.mu.Lock()
	c.add(c.windows[0], Line{Kind: Event, Text: fmt.Sprintf("Connecting to %s port %d (plaintext) ...", c.host, c.port)})
	c.mu.Unlock()
	c.notify()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() {
		<-c.done
		stop()
	}()
	conn, addr, err := dial(ctx)
	if err != nil {
		c.Close(reason(err), "failed: "+strings.ToLower(reason(err)))
		return
	}
	c.mu.Lock()
	if c.over != "" {
		c.mu.Unlock()
		conn.Close()
		return
	}
	c.conn = conn
	c.add(c.windows[0], Line{Kind: Event, Text: fmt.Sprintf("Connected to %s (%s), registering as %s", c.host, addr, c.nick)})
	c.heard = time.Now()
	hello := []string{"NICK " + c.nick, "USER " + ident(c.user) + " 0 * :" + ident(c.user)}
	c.mu.Unlock()
	c.notify()
	for _, l := range hello {
		c.first(l)
	}
	go c.guard(func() { c.writer(conn) })
	go c.guard(c.watch)
	r := bufio.NewReaderSize(conn, 8192)
	for {
		line, err := r.ReadSlice('\n')
		if len(line) > 0 && !errors.Is(err, bufio.ErrBufferFull) {
			c.mu.Lock()
			c.heard, c.pinged = time.Now(), false
			c.handle(parse(decode(line)))
			c.mu.Unlock()
			c.notify()
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			for errors.Is(err, bufio.ErrBufferFull) { // no server sends lines this long
				_, err = r.ReadSlice('\n')
			}
		}
		if err == io.EOF {
			c.Close(c.lost(""), "server closed")
			return
		} else if err != nil {
			c.Close(c.lost("CONNECTION LOST"), "connection lost")
			return
		}
	}
}

func ident(name string) string {
	b := []byte{}
	for i := range len(name) {
		if x := name[i]; letter(x) || x >= '0' && x <= '9' {
			b = append(b, x)
		}
	}
	if len(b) == 0 {
		return "bbsuser"
	}
	return string(b[:min(len(b), 10)])
}

// writer sends lines, no faster than servers like: a few at once, then one
// every two seconds.
func (c *Conn) writer(conn net.Conn) {
	const burst, every = 5, 2 * time.Second
	var free time.Time // when all credit is back
	put := func(l string) bool {
		conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.WriteString(conn, wire(l)); err != nil {
			c.Close(c.lost("CONNECTION LOST"), "connection lost")
			return false
		}
		return true
	}
	for {
		select {
		case l := <-c.urgent:
			if !put(l) {
				return
			}
			continue
		default:
		}
		select {
		case l := <-c.urgent:
			if !put(l) {
				return
			}
		case l := <-c.out:
			if free.Before(time.Now()) {
				free = time.Now()
			}
			free = free.Add(every)
			for wait := time.Until(free) - burst*every; wait > 0; wait = time.Until(free) - burst*every {
				select {
				case u := <-c.urgent:
					if !put(u) {
						return
					}
				case <-time.After(wait):
				case <-c.done:
					return
				}
			}
			if !put(l) {
				return
			}
		case <-c.done:
			return
		}
	}
}

// watch notices a server that does not answer.
func (c *Conn) watch() {
	start := time.Now()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-c.done:
			return
		}
		c.mu.Lock()
		quiet := time.Since(c.heard)
		switch {
		case !c.ready && time.Since(start) > registering:
			c.close("IRC: REGISTRATION TIMED OUT", "failed: registration timed out")
		case quiet > pingAfter+pingWait:
			c.close(c.lost("PING TIMEOUT"), "ping timeout")
		case quiet > pingAfter && !c.pinged:
			c.pinged = true
			c.first("PING :3270bbs")
		}
		if i := c.info; i != nil && !i.done && time.Since(i.asked) > infoWait {
			i.done = true
			c.notify()
		}
		c.mu.Unlock()
	}
}

func (c *Conn) add(w *Window, l Line) {
	l.Text, l.From = Clean(l.Text), Clean(l.From)
	w.lines = append(w.lines, l)
	w.added++
	if len(w.lines) > maxLines {
		w.lines = slices.Delete(w.lines, 0, len(w.lines)-maxLines)
	}
	if w != c.windows[c.cur] && l.Kind < ServerNotice {
		w.unread++
		w.mention = w.mention || l.Mention || !w.channel && w != c.windows[0]
	}
}

func (c *Conn) event(w *Window, format string, args ...any) {
	c.add(w, Line{Kind: Event, Text: fmt.Sprintf(format, args...)})
}

func (c *Conn) window() *Window { return c.windows[c.cur] }

// fail shows an error in the current window and below the input.
func (c *Conn) fail(format string, args ...any) {
	t := fmt.Sprintf(format, args...)
	c.add(c.window(), Line{Kind: Error, Text: t})
	c.note, c.bad = Clean(t), true
}

func (c *Conn) fold(s string) string {
	return strings.NewReplacer("[", "{", "]", "}", "\\", "|", "~", "^").Replace(strings.ToLower(s))
}

func (c *Conn) same(a, b string) bool { return c.fold(a) == c.fold(b) }
func (c *Conn) me(nick string) bool   { return c.same(nick, c.nick) }

func (c *Conn) isChannel(s string) bool { return s != "" && strings.IndexByte(c.types, s[0]) >= 0 }

func (c *Conn) find(name string) *Window {
	for _, w := range c.windows[1:] {
		if c.same(w.Name, name) {
			return w
		}
	}
	return nil
}

// open finds a window or makes it; it returns the status window when there
// are too many.
func (c *Conn) open(name string) *Window {
	if w := c.find(name); w != nil {
		return w
	}
	if len(c.windows) >= maxWindows {
		return c.windows[0]
	}
	w := &Window{Name: name, channel: c.isChannel(name), members: map[string]*member{}}
	c.windows = append(c.windows, w)
	return w
}

func (c *Conn) show(w *Window) {
	if i := slices.Index(c.windows, w); i >= 0 {
		c.cur = i
		w.unread, w.mention = 0, false
	}
}

func (c *Conn) drop(w *Window) {
	i := slices.Index(c.windows, w)
	if i < 1 {
		return
	}
	c.windows = slices.Delete(c.windows, i, i+1)
	if c.cur >= i {
		c.cur = max(c.cur-1, 0)
	}
	if c.cur >= len(c.windows) {
		c.cur = len(c.windows) - 1
	}
	c.show(c.windows[c.cur])
}

func (c *Conn) ignores(nick string) bool {
	return slices.ContainsFunc(c.ignored, func(n string) bool { return c.same(n, nick) })
}

func number(s string) int { n, _ := strconv.Atoi(s); return n }
