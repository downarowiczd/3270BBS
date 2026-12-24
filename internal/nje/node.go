package nje

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Line describes the connection to one other node.
type Line struct {
	Number        int
	Node          string
	Addr          string // empty: do not call, only accept calls
	Port          int
	Keepalive     int // seconds
	BufSize       int
	Password      string
	NatOut, NatIn string
}

// Limits and defaults of a line.
const (
	DefaultPort      = 175
	DefaultKeepalive = 10
	DefaultBufSize   = 8192
	MinBufSize       = 300
	MaxBufSize       = 32768
)

// Check completes a line with the defaults and tells what is wrong with it.
func (l *Line) Check(local string) error {
	l.Port = cmp.Or(l.Port, DefaultPort)
	l.Keepalive = cmp.Or(l.Keepalive, DefaultKeepalive)
	l.BufSize = cmp.Or(l.BufSize, DefaultBufSize)
	name, ok := NodeName(l.Node)
	switch {
	case !ok:
		return fmt.Errorf("node name %q must be 1-8 of A-Z 0-9 @#$", l.Node)
	case name == local:
		return fmt.Errorf("node %s is the local node", name)
	case l.Number < 0 || l.Number > 999:
		return fmt.Errorf("line %d out of range 0-999", l.Number)
	case strings.ContainsAny(l.Addr, " \t,#"):
		return fmt.Errorf("address %q contains blanks, commas or #", l.Addr)
	case l.Port < 1 || l.Port > 65535:
		return fmt.Errorf("port %d out of range 1-65535", l.Port)
	case l.Keepalive < 1 || l.Keepalive > 3600:
		return fmt.Errorf("keepalive %d out of range 1-3600", l.Keepalive)
	case l.BufSize < MinBufSize || l.BufSize > MaxBufSize:
		return fmt.Errorf("buffersize %d out of range %d-%d", l.BufSize, MinBufSize, MaxBufSize)
	case len(l.Password) > 8:
		return errors.New("password longer than 8 characters")
	case strings.ContainsAny(l.Password, " \t,") || strings.HasPrefix(l.Password, "#"):
		return errors.New("password may not contain blanks or commas or start with #")
	}
	for _, a := range []string{l.NatOut, l.NatIn} {
		if a != "" && net.ParseIP(a).To4() == nil {
			return fmt.Errorf("%q is not an IPv4 address", a)
		}
	}
	l.Node = name
	return nil
}

// Route sends what is for one node through the line to another.
type Route struct{ Dest, Via, Alt string }

func (r Route) String() string {
	s := r.Dest + "," + r.Via
	if r.Alt != "" {
		s += "," + r.Alt
	}
	return s
}

// ParseRoute reads dest,via[,alt].
func ParseRoute(s string) (Route, error) {
	p := strings.Split(s, ",")
	if len(p) < 2 || len(p) > 3 {
		return Route{}, errors.New("route must be <dest>,<via>[,<alt>]")
	}
	for i := range p {
		n, ok := NodeName(p[i])
		if !ok {
			return Route{}, fmt.Errorf("node name %q must be 1-8 of A-Z 0-9 @#$", n)
		}
		p[i] = n
	}
	r := Route{Dest: p[0], Via: p[1]}
	if len(p) == 3 {
		r.Alt = p[2]
	}
	return r, nil
}

// CheckRoute tells what is wrong with a route, given the nodes with a line.
func CheckRoute(r Route, local string, lines []string) error {
	switch {
	case r.Dest == local:
		return fmt.Errorf("route to %s: that is the local node", r.Dest)
	case r.Dest == r.Via || r.Dest == r.Alt:
		return fmt.Errorf("route to %s cannot go via itself", r.Dest)
	case !slices.Contains(lines, r.Via):
		return fmt.Errorf("route to %s: via %s is not a configured remote node", r.Dest, r.Via)
	case r.Alt != "" && !slices.Contains(lines, r.Alt):
		return fmt.Errorf("route to %s: alt %s is not a configured remote node", r.Dest, r.Alt)
	}
	return nil
}

// Config is everything a node needs to start.
type Config struct {
	Local    string
	Listen   string
	Port     int
	Lines    []Line
	Routes   []Route
	Default  string
	Inbox    string // empty: files are not received
	InboxMax int    // MB
	MaxFile  int    // MB
}

// Events are called by the node; they must not block for long.
type Events struct {
	Log     func(l Line, text string) // l.Node is empty for the node itself
	State   func(l Line, state State)
	Message func(from string, m *NMR, own bool) // a message for a user here
	Answer  func(m *NMR) []string               // to a command for this node
	Arrived func(a *Arrival)
	Free    func() (int64, error) // bytes free on the disk of the inbox
}

// State is the state of a line.
type State int

// The states of a line.
const (
	Down State = iota
	Connecting
	Accepting
	Up
	Draining
)

func (s State) String() string {
	return [...]string{"DOWN", "CONNECTING", "ACCEPTING", "UP", "DRAINING"}[s]
}

type line struct {
	cfg      Line
	state    State
	since    time.Time
	up       time.Time
	sess     *session
	stopped  bool // by an administrator
	role     string
	agreed   int
	total    Counters
	connects int
	failures int
	online   time.Duration
	lastErr  string
	errAt    time.Time

	plain    bool // buffers without DLE STX
	learned  bool
	tryOther bool

	inbound chan *session
	poke    chan string // "connect", "gone", "bounce"
	cancel  context.CancelFunc
	lastLog time.Time
}

// Node is a running NJE node.
type Node struct {
	cfg   Config
	inbox string
	ev    Events
	start time.Time

	mu     sync.Mutex
	local  string
	lines  map[string]*line
	order  []string
	routes []Route
	def    string
	jobs   []*Job
	rates  map[string]*rate

	idMu   sync.Mutex
	lastID int

	ln   net.Listener
	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
}

type rate struct {
	since  time.Time
	n      int
	logged bool
}

// Start opens the listening port and begins to call the other nodes.
func Start(cfg Config, ev Events) (*Node, error) {
	n := &Node{
		cfg: cfg, inbox: cfg.Inbox, ev: ev, start: time.Now(), local: cfg.Local,
		lines: map[string]*line{}, routes: slices.Clone(cfg.Routes), def: cfg.Default, rates: map[string]*rate{},
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(cfg.Listen, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, err
	}
	n.ln = ln
	n.ctx, n.stop = context.WithCancel(context.Background())
	if n.inbox != "" {
		n.recover()
	}
	learned := n.readFraming()
	for _, c := range cfg.Lines {
		l := &line{cfg: c, since: time.Now()}
		if stx, ok := learned[c.Node]; ok {
			l.learned, l.plain = true, !stx
		}
		n.begin(l)
	}
	n.wg.Add(1)
	go n.listen()
	return n, nil
}

func (n *Node) begin(l *line) {
	l.inbound, l.poke = make(chan *session, 1), make(chan string, 4)
	n.mu.Lock()
	n.lines[l.cfg.Node] = l
	n.order = append(n.order, l.cfg.Node)
	slices.SortStableFunc(n.order, func(a, b string) int { return n.lines[a].cfg.Number - n.lines[b].cfg.Number })
	n.mu.Unlock()
	n.wg.Add(1)
	go n.serve(l)
}

// Stop closes every line without signing off, so that the other nodes accept
// this node again as soon as it is started.
func (n *Node) Stop() {
	n.stop()
	n.ln.Close()
	n.mu.Lock()
	for _, l := range n.lines {
		if l.sess != nil {
			l.sess.conn.Close()
		}
	}
	left := len(n.jobs)
	n.mu.Unlock()
	n.wg.Wait()
	if left > 0 && n.inbox != "" {
		n.logf("%d file(s) not yet delivered: kept in %s, sent again at the next start", left, filepath.Join(n.inbox, forwardDir))
	}
}

// Local is the name of this node.
func (n *Node) Local() string { return n.local }

// Started is the time at which the node was started.
func (n *Node) Started() time.Time { return n.start }

// Inbox is the directory for received files, empty when none are received.
func (n *Node) Inbox() string { return n.inbox }

func (n *Node) logf(format string, a ...any) { n.logLine(Line{}, fmt.Sprintf(format, a...)) }

func (n *Node) logLine(l Line, text string) {
	if n.ev.Log != nil {
		n.ev.Log(l, text)
	}
}

func (n *Node) maxFile() int { return n.cfg.MaxFile << 20 }

const minFree = 200 << 20

// accept tells whether there is room for a file.
func (n *Node) accept() error {
	if n.inbox == "" {
		return errors.New("files are not accepted")
	}
	if n.ev.Free != nil {
		if free, err := n.ev.Free(); err == nil && free < minFree {
			return fmt.Errorf("less than %d MB free on the disk of nje_inbox", minFree>>20)
		}
	}
	if _, used := Usage(n.inbox); used >= int64(n.cfg.InboxMax)<<20 {
		return fmt.Errorf("nje_inbox full (%d of %d MB)", used>>20, n.cfg.InboxMax)
	}
	return nil
}

func (n *Node) setState(l *line, s State) {
	n.mu.Lock()
	changed := l.state != s
	if changed {
		l.state, l.since = s, time.Now()
	}
	n.mu.Unlock()
	if changed && n.ev.State != nil {
		n.ev.State(l.cfg, s)
	}
}

// short is the text of a network error.
func short(err error) string {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "reset by peer"
	case errors.Is(err, net.ErrClosed):
		return "closed"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		err = op.Err // without the addresses
	}
	var t net.Error
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		return "lookup failed: " + dns.Err
	case errors.As(err, &t) && t.Timeout():
		return "timeout"
	}
	return err.Error()
}

func (n *Node) failed(l *line, err error, connecting bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	t := short(err)
	if connecting {
		t = "connect: " + t
		l.failures++
	}
	l.lastErr, l.errAt = t, time.Now()
}

// serve runs one line until the line is deleted or the node stops.
func (n *Node) serve(l *line) {
	defer n.wg.Done()
	const first, longest = 5 * time.Second, 5 * time.Minute
	delay := first
	wait := time.Duration(rand.Int64N(int64(500 * time.Millisecond)))
	for {
		n.mu.Lock()
		cfg, stopped := l.cfg, l.stopped
		n.mu.Unlock()
		var timer <-chan time.Time
		if cfg.Addr != "" && !stopped {
			timer = time.After(wait)
		}
		var s *session
		primary := false
		select {
		case <-n.ctx.Done():
			return
		case p := <-l.poke:
			switch p {
			case "gone":
				select {
				case s := <-l.inbound:
					s.conn.Close()
				default:
				}
				return
			case "connect":
				delay, wait = first, 0
			}
			continue
		case s = <-l.inbound:
		case <-timer:
			n.setState(l, Connecting)
			var err error
			s, err = n.dial(l, cfg)
			primary = s != nil
			if s == nil {
				select {
				case s = <-l.inbound: // the other node was faster
				default:
				}
			}
			if s == nil {
				n.setState(l, Down)
				if n.ctx.Err() != nil {
					return
				}
				wait = delay + time.Duration(rand.Int64N(int64(delay)/2))
				var nak nakError
				if errors.As(err, &nak) && (nak == nakCollision || nak == nakTemporary) {
					wait = 2*time.Second + time.Duration(rand.Int64N(int64(4*time.Second)))
				} else {
					delay = min(delay*2, longest)
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					n.failed(l, err, true)
					n.logLine(cfg, fmt.Sprintf("connect: %s, retry %.0fs", short(err), wait.Seconds()))
				}
				continue
			}
		}
		up := n.talk(l, s, primary)
		if up > time.Minute {
			delay = first
		}
		wait = delay + time.Duration(rand.Int64N(int64(delay)/2))
		if up == 0 {
			delay = min(delay*2, longest)
		}
	}
}

func (n *Node) dial(l *line, cfg Line) (*session, error) {
	ctx, cancel := context.WithTimeout(n.ctx, 20*time.Second)
	defer cancel()
	n.mu.Lock()
	l.cancel = cancel
	framed := n.framed(l)
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		l.cancel = nil
		n.mu.Unlock()
	}()
	d := net.Dialer{}
	if cfg.NatIn != "" {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(cfg.NatIn)}
	}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(cfg.Addr, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(handshakeWait))
	ours := conn.LocalAddr().(*net.TCPAddr).IP
	if cfg.NatOut != "" {
		ours = net.ParseIP(cfg.NatOut)
	}
	open := control{Type: "OPEN", RHost: n.local, RIP: ours, OHost: cfg.Node, OIP: conn.RemoteAddr().(*net.TCPAddr).IP}
	if _, err = conn.Write(open.encode()); err == nil {
		var c *control
		if c, err = readControl(conn); err != nil {
			err = fmt.Errorf("reading OPEN reply: %w", err)
		} else if c.Type == "NAK" {
			err = nakError(c.Reason)
			n.mu.Lock()
			l.total.NAKs++
			n.mu.Unlock()
		} else if c.Type != "ACK" {
			err = fmt.Errorf("unexpected control record %s", c.Type)
		}
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return newSession(n, l, cfg, conn, framed), nil
}

// talk signs on and runs the session. It returns how long the line was up.
func (n *Node) talk(l *line, s *session, primary bool) time.Duration {
	leave := context.AfterFunc(n.ctx, func() { s.conn.Close() })
	defer leave()
	err := s.signOn(primary)
	if err != nil {
		s.conn.Close()
		s.abandon(err)
		n.setState(l, Down)
		if n.ctx.Err() != nil {
			return 0
		}
		n.failed(l, err, true)
		n.logLine(s.cfg, "signon failed: "+short(err))
		if s.sentI && !s.gotJ && !errors.Is(err, errPassword) {
			n.framingFailed(l, s)
		}
		return 0
	}
	n.framingWorks(l, s)
	start := time.Now()
	n.mu.Lock()
	l.sess, l.connects, l.up = s, l.connects+1, start
	n.mu.Unlock()
	n.setState(l, Up)
	err = s.run()
	d := time.Since(start)
	n.mu.Lock()
	l.sess, l.online = nil, l.online+d
	draining := l.state == Draining
	if draining {
		l.stopped = true
	}
	n.mu.Unlock()
	n.setState(l, Down)
	if n.ctx.Err() == nil {
		switch {
		case errors.Is(err, errDrained), errors.Is(err, errDropped), errors.Is(err, errLeaving):
		default:
			n.failed(l, err, false)
		}
		n.logLine(s.cfg, "link down: "+short(err))
	}
	return d
}

func (n *Node) wakeAll() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, l := range n.lines {
		if l.sess != nil {
			l.sess.wake()
		}
	}
}

func (n *Node) listen() {
	defer n.wg.Done()
	slots := make(chan struct{}, 32)
	for {
		conn, err := n.ln.Accept()
		if err != nil {
			if n.ctx.Err() != nil {
				return
			}
			n.logf("accept: %v", err)
			time.Sleep(time.Second)
			continue
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				n.answerCall(conn)
			}()
		default:
			conn.Close()
		}
	}
}

// answerCall decides on the OPEN of another node.
func (n *Node) answerCall(conn net.Conn) {
	conn.SetDeadline(time.Now().Add(handshakeWait))
	open, err := readControl(conn)
	if err != nil || open.Type != "OPEN" {
		conn.Close()
		return
	}
	n.mu.Lock()
	l := n.lines[open.RHost]
	reason, why := byte(0), ""
	var old *session
	switch {
	case l == nil || open.OHost != n.local:
		reason, why = nakNoLink, fmt.Sprintf("unknown link %.8s -> %.8s", open.RHost, open.OHost)
	case l.stopped:
		reason, why = nakNoLink, "call refused: line stopped (NAK 01)"
	case l.sess != nil:
		// A node that calls again has lost the connection that is still
		// open here, unless something arrived on it a moment ago.
		reason, why = nakActive, "call refused: link already active"
		if time.Since(l.total.LastBlock) > 5*time.Second {
			old = l.sess
			reason, why = nakTemporary, "reconnect: old session dropped"
		}
	case l.state == Accepting:
		reason, why = nakTemporary, "signon already in progress"
	case l.state == Connecting:
		if n.local < l.cfg.Node {
			reason, why = nakCollision, "connect collision, keeping our own connection"
		} else if l.cancel != nil {
			l.cancel()
		}
	}
	var s *session
	if reason == 0 {
		s = newSession(n, l, l.cfg, conn, n.framed(l))
	}
	cfg := Line{}
	if l != nil {
		cfg = l.cfg
	}
	n.mu.Unlock()
	if why != "" {
		n.logLine(cfg, why)
	}
	if old != nil {
		old.conn.Close()
	}
	reply := control{Type: "ACK", RHost: open.OHost, RIP: open.OIP, OHost: open.RHost, OIP: open.RIP, Reason: reason}
	if reason != 0 {
		reply.Type = "NAK"
	}
	if _, err := conn.Write(reply.encode()); err != nil || reason != 0 {
		conn.Close()
		return
	}
	conn.SetDeadline(time.Time{})
	n.setState(l, Accepting)
	select {
	case l.inbound <- s:
	default:
		conn.Close()
	}
}

// route returns the line for a node. What arrived over a line never goes back
// over it.
func (n *Node) route(dest, arrived string) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.routeLocked(dest, arrived)
}

func (n *Node) routeLocked(dest, arrived string) (string, error) {
	via := ""
	if n.lines[dest] != nil {
		via = dest
	} else if i := slices.IndexFunc(n.routes, func(r Route) bool { return r.Dest == dest }); i >= 0 {
		r := n.routes[i]
		via = r.Via
		if alt := n.lines[r.Alt]; alt != nil && (n.lines[via] == nil || n.lines[via].state != Up) && alt.state == Up {
			via = r.Alt
		}
	} else if n.def != "" {
		via = n.def
	} else {
		return "", fmt.Errorf("no link or route to %s", dest)
	}
	if n.lines[via] == nil {
		return "", fmt.Errorf("route to %s uses an undefined link", dest)
	}
	if via == arrived {
		return "", fmt.Errorf("route to %s leads back to %s (not forwarded)", dest, arrived)
	}
	return via, nil
}

// Route tells through which line a node is reached.
func (n *Node) Route(dest string) (string, error) { return n.route(dest, "") }

// Post puts a message, command or answer on its way to another node.
func (n *Node) Post(m *NMR, done func(error)) error { return n.post(m, "", done) }

func (n *Node) post(m *NMR, arrived string, done func(error)) error {
	n.mu.Lock()
	via, err := n.routeLocked(m.To, arrived)
	var s *session
	var st State
	if err == nil {
		s, st = n.lines[via].sess, n.lines[via].state
	}
	n.mu.Unlock()
	if err != nil {
		return err
	}
	if s == nil {
		return fmt.Errorf("link to %s is %s", via, st)
	}
	return s.queueNMR(m, done)
}

// Waiting is the number of message lines that wait on the line to a node.
func (n *Node) Waiting(dest string) int {
	n.mu.Lock()
	via, err := n.routeLocked(dest, "")
	var s *session
	if err == nil {
		s = n.lines[via].sess
	}
	n.mu.Unlock()
	if s == nil {
		return 0
	}
	return s.waiting()
}

// allow limits what one source may cause to n events a minute.
func (n *Node) allow(what, from string, limit int) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.rates) > 5000 {
		clear(n.rates)
	}
	key := what + " " + from
	r := n.rates[key]
	if r == nil || time.Since(r.since) > time.Minute {
		r = &rate{since: time.Now()}
		n.rates[key] = r
	}
	r.n++
	if r.n > limit && !r.logged {
		r.logged = true
		go n.logf("%s flood from %s", what, from)
	}
	return r.n <= limit
}

// received handles a message record from another node.
func (n *Node) received(s *session, m *NMR) {
	from := s.cfg.Node
	if m.To != n.local {
		if m.From == n.local {
			n.logf("NMR for %s from our own node came back over %s: routing loop, dropped", m.To, from)
			return
		}
		// Messages have no hop count: one that circles between nodes would
		// return again and again, so the same record passes only a few times.
		if !n.allow("NMR", from, 3000) || !n.allow("loop", string(m.raw), 50) {
			return
		}
		if err := n.post(m, from, nil); err != nil {
			n.logf("NMR from %s for %s dropped: %v", m.From, m.To, err)
			if m.Command {
				n.Post(NewReply(n.local, m.From, m.FromUser, fmt.Sprintf("%s: %v", n.local, err)), nil)
			}
		}
		return
	}
	if !m.Command {
		if n.ev.Message != nil && n.allow("message", from, 3000) {
			n.ev.Message(from, m, m.From == n.local)
		}
		return
	}
	if !n.allow("command", m.From+"/"+m.FromUser, 60) {
		return
	}
	go func() {
		for _, t := range n.answer(m) {
			if n.Post(NewReply(n.local, m.From, m.FromUser, t), nil) != nil {
				return
			}
		}
	}()
}

func (n *Node) answer(m *NMR) []string {
	if m.formatted() {
		return []string{n.local + ": formatted commands are not supported"}
	}
	if n.ev.Answer == nil {
		return []string{n.local + ": unsupported command: " + m.Text}
	}
	return n.ev.Answer(m)
}

// arrived handles a complete file.
func (n *Node) arrived(s *session, f *File) error {
	if f.To != n.local && f.To != "" {
		if f.Hops >= maxHops {
			return fmt.Errorf("more than %d hops (routing loop?)", maxHops)
		}
		f.Hops++
		if _, err := n.route(f.To, s.cfg.Node); err != nil {
			return err
		}
		name := cmp.Or(f.Job, f.DSName, "file")
		s.logf("forwarding file %s from %s/%s to %s/%s (hop %d)", name, f.From, f.FromUser, f.To, f.ToUser, f.Hops)
		_, err := n.enqueue(name, f, s.cfg.Node, nil)
		return err
	}
	a, err := n.store(s.cfg.Node, f)
	if err != nil {
		return err
	}
	s.logf("from %s/%s: file %s for %s (%d records)", f.From, f.FromUser, cmp.Or(a.DSName, f.Job), f.ToUser, len(a.Records))
	if n.ev.Arrived != nil {
		n.ev.Arrived(a)
	}
	return nil
}

// Status is what there is to know about a line.
type Status struct {
	Line
	State              State
	Since              time.Time
	Up                 time.Time // when the session began
	Role               string
	Agreed             int
	Total              Counters
	Connects, Failures int
	Online             time.Duration
	LastErr            string
	ErrAt              time.Time
	Stopped            bool
	Queued, Held       int
	Active             int // transfers
	Framing            string
}

// Lines returns the state of every line, by line number.
func (n *Node) Lines() []Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []Status
	for _, name := range n.order {
		l := n.lines[name]
		s := Status{
			Line: l.cfg, State: l.state, Since: l.since, Role: l.role, Agreed: l.agreed, Total: l.total,
			Connects: l.connects, Failures: l.failures, Online: l.online, LastErr: l.lastErr, ErrAt: l.errAt,
			Stopped: l.stopped, Framing: n.framingText(l),
		}
		if l.sess != nil {
			s.Up = l.up
			s.Online += time.Since(l.up)
		}
		for _, j := range n.jobs {
			if v, err := n.routeLocked(j.Dest, j.Arrived); err != nil || v != name {
				continue
			}
			s.Queued++
			if j.Held != "" {
				s.Held++
			}
			if j.sending {
				s.Active++
			}
		}
		out = append(out, s)
	}
	return out
}

func (n *Node) find(node string) (*line, error) {
	l := n.lines[strings.ToUpper(node)]
	if l == nil {
		return nil, fmt.Errorf("no line to %s", strings.ToUpper(node))
	}
	return l, nil
}

func (l *line) tell(what string) {
	select {
	case l.poke <- what:
	default:
	}
}

func (s *session) control(what string) {
	select {
	case s.ctl <- what:
	default:
	}
}

// Connect clears a stop and calls the node, if it has an address.
func (n *Node) Connect(node string) (string, error) {
	n.mu.Lock()
	l, err := n.find(node)
	if err != nil {
		n.mu.Unlock()
		return "", err
	}
	cfg, state := l.cfg, l.state
	l.stopped = false
	if state == Draining && l.sess != nil {
		l.sess.control("undrain")
		n.mu.Unlock()
		n.setState(l, Up)
		return "drain cancelled, link stays up", nil
	}
	n.mu.Unlock()
	if state != Down {
		return "", fmt.Errorf("%s is already %s", cfg.Node, state)
	}
	l.tell("connect")
	if cfg.Addr == "" {
		return "started: accepting calls again", nil
	}
	return "connecting to " + net.JoinHostPort(cfg.Addr, strconv.Itoa(cfg.Port)), nil
}

func (l *line) hangUp() {
	if l.cancel != nil {
		l.cancel()
	}
	if l.sess != nil {
		l.sess.control("signoff")
	}
}

// StopLine drops the connection and refuses calls until Connect.
func (n *Node) StopLine(node string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	l, err := n.find(node)
	if err == nil {
		l.stopped = true
		l.hangUp()
	}
	return err
}

// Drain signs off when the current transfers are complete.
func (n *Node) Drain(node string) error {
	n.mu.Lock()
	l, err := n.find(node)
	if err == nil && l.sess == nil {
		err = fmt.Errorf("%s is not connected (%s)", l.cfg.Node, l.state)
	}
	if err != nil {
		n.mu.Unlock()
		return err
	}
	l.sess.control("drain")
	n.mu.Unlock()
	n.setState(l, Draining)
	return nil
}

// Kill breaks the connection at once; the line reconnects as usual.
func (n *Node) Kill(node string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	l, err := n.find(node)
	if err != nil {
		return err
	}
	if l.sess == nil {
		return fmt.Errorf("%s is not connected", l.cfg.Node)
	}
	l.sess.conn.Close()
	return nil
}

// Define adds a line and starts it, unless it is to be stopped at first.
func (n *Node) Define(c Line, stopped bool) error {
	if err := c.Check(n.local); err != nil {
		return err
	}
	n.mu.Lock()
	for _, l := range n.lines {
		if l.cfg.Node == c.Node {
			n.mu.Unlock()
			return fmt.Errorf("link %s already exists (use CHANGE)", c.Node)
		}
		if l.cfg.Number == c.Number {
			n.mu.Unlock()
			return fmt.Errorf("line %d is already used by %s", c.Number, l.cfg.Node)
		}
	}
	n.mu.Unlock()
	n.begin(&line{cfg: c, since: time.Now(), stopped: stopped})
	return nil
}

// Change gives a line new values, used from its next connection.
func (n *Node) Change(c Line) error {
	if err := c.Check(n.local); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	l, err := n.find(c.Node)
	if err != nil {
		return err
	}
	for _, o := range n.lines {
		if o != l && o.cfg.Number == c.Number {
			return fmt.Errorf("line %d is already used by %s", c.Number, o.cfg.Node)
		}
	}
	l.cfg = c
	slices.SortStableFunc(n.order, func(a, b string) int { return n.lines[a].cfg.Number - n.lines[b].cfg.Number })
	if l.sess == nil {
		l.tell("connect")
	}
	return nil
}

// Remove drops a line and discards the files that wait for it.
func (n *Node) Remove(node string) (Line, int, error) {
	n.mu.Lock()
	l, err := n.find(node)
	if err != nil {
		n.mu.Unlock()
		return Line{}, 0, err
	}
	var used []string
	for _, r := range n.routes {
		if r.Via == l.cfg.Node || r.Alt == l.cfg.Node {
			used = append(used, "route to "+r.Dest)
		}
	}
	if n.def == l.cfg.Node {
		used = append(used, "the default route")
	}
	if len(used) > 0 {
		n.mu.Unlock()
		return Line{}, 0, fmt.Errorf("link %s is used by %s: delete or change that first", l.cfg.Node, strings.Join(used, ", "))
	}
	var lost []*Job
	for _, j := range n.jobs {
		if v, err := n.routeLocked(j.Dest, j.Arrived); err == nil && v == l.cfg.Node {
			lost = append(lost, j)
		}
	}
	delete(n.lines, l.cfg.Node)
	n.order = slices.DeleteFunc(n.order, func(s string) bool { return s == l.cfg.Node })
	l.stopped = true
	l.hangUp()
	n.mu.Unlock()
	l.tell("gone")
	for _, j := range lost {
		n.mu.Lock()
		j.deleted = true
		n.mu.Unlock()
		n.forget(j)
		if j.done != nil {
			j.done(ErrDeleted)
		}
	}
	return l.cfg, len(lost), nil
}

// Routes returns the routes and the default route.
func (n *Node) Routes() ([]Route, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.routes), n.def
}

// SetRoute adds or replaces a route.
func (n *Node) SetRoute(r Route) error {
	n.mu.Lock()
	err := CheckRoute(r, n.local, n.order)
	if err == nil {
		n.routes = append(slices.DeleteFunc(n.routes, func(o Route) bool { return o.Dest == r.Dest }), r)
	}
	n.mu.Unlock()
	n.wakeAll()
	return err
}

// DeleteRoute removes a route.
func (n *Node) DeleteRoute(dest string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	before := len(n.routes)
	n.routes = slices.DeleteFunc(n.routes, func(o Route) bool { return o.Dest == dest })
	if len(n.routes) == before {
		return fmt.Errorf("no route to %s", dest)
	}
	return nil
}

// SetDefault sets the default route; an empty name removes it.
func (n *Node) SetDefault(via string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if via != "" && n.lines[via] == nil {
		return fmt.Errorf("default route %s is not a configured remote node", via)
	}
	n.def = via
	return nil
}

// Buffers may or may not begin with DLE STX; the nodes differ. What a node
// accepts is learned from the signon and kept in a file.

const framingFile = "gonje.state"

func (n *Node) framed(l *line) bool { return l.plain == l.tryOther }

func (n *Node) framingText(l *line) string {
	t := "DLE STX"
	if !n.framed(l) {
		t = "none"
	}
	switch {
	case l.tryOther:
		return t + " (guessed, next attempt)"
	case l.learned:
		return t + " (learned)"
	}
	return t + " (default)"
}

func (n *Node) framingFailed(l *line, s *session) {
	n.mu.Lock()
	l.tryOther = !l.tryOther
	next := n.framingText(l)
	n.mu.Unlock()
	n.logLine(s.cfg, "framing: no answer to the signon, next: "+next)
}

func (n *Node) framingWorks(l *line, s *session) {
	n.mu.Lock()
	same := l.learned && l.plain == !s.framed
	l.learned, l.plain, l.tryOther = true, !s.framed, false
	n.mu.Unlock()
	if !same {
		n.saveFraming()
	}
}

// ResetFraming forgets what was learned about a node.
func (n *Node) ResetFraming(node string) error {
	n.mu.Lock()
	l, err := n.find(node)
	if err == nil {
		l.learned, l.plain, l.tryOther = false, false, false
	}
	n.mu.Unlock()
	if err == nil {
		n.saveFraming()
	}
	return err
}

func (n *Node) readFraming() map[string]bool {
	out := map[string]bool{}
	if n.inbox == "" {
		return out
	}
	b, _ := os.ReadFile(filepath.Join(n.inbox, framingFile))
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if k, v, ok := strings.Cut(f[0], ".dlestx="); ok {
			out[k] = v == "yes"
		}
	}
	return out
}

func (n *Node) saveFraming() {
	if n.inbox == "" {
		return
	}
	var b strings.Builder
	b.WriteString("# gonje.state: DLE STX framing learned per remote node (written by gonje)\n")
	n.mu.Lock()
	for _, name := range n.order {
		if l := n.lines[name]; l.learned {
			v := "yes"
			if l.plain {
				v = "no"
			}
			fmt.Fprintf(&b, "%s.dlestx=%s confirmed=%s\n", name, v, time.Now().UTC().Format(time.RFC3339))
		}
	}
	n.mu.Unlock()
	n.idMu.Lock()
	defer n.idMu.Unlock()
	if os.MkdirAll(n.inbox, 0o755) == nil {
		if err := writeFile(filepath.Join(n.inbox, framingFile), []byte(b.String())); err != nil {
			n.logf("%v", err)
		}
	}
}
