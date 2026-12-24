package bbs

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/nje"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	njeLogLines   = 200 // of one user
	njePerMinute  = 10  // messages, commands and mails of one user
	njeLinesLimit = 300 // in ten minutes
	njePieces     = 4   // of one message
	njeWaiting    = 200 // message lines on a line that make it busy
)

// njeEntry is a line of the NJE log of a user.
type njeEntry struct {
	at    time.Time
	color Color // green: sent, white: answers, red: messages of users
	text  string
	node  bool // for the window of F4: traffic of the node and NOTEs
}

type njeUse struct {
	at    time.Time
	lines int
}

// njeDesk is the NJE node with what the users have sent and received.
type njeDesk struct {
	mu     sync.Mutex
	node   *nje.Node
	cfg    config.NJE
	failed string // why the last start failed
	auto   bool   // the default route is the first line, as none was set
	logs   map[int64][]njeEntry
	common []njeEntry // node traffic that everybody may see
	seen   map[int64]time.Time
	use    map[int64][]njeUse
	notes  map[string][]time.Time // NOTEs delivered as mail, by user and by line
}

func newNJEDesk() *njeDesk {
	return &njeDesk{logs: map[int64][]njeEntry{}, seen: map[int64]time.Time{}, use: map[int64][]njeUse{}, notes: map[string][]time.Time{}}
}

// openNJE starts the node with the settings that the file has now, so that
// edited lines take effect.
func (s *Server) openNJE(ports []int) (func(), error) {
	d := s.nje
	n, err := s.startNJE(ports)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failed = ""
	if err != nil {
		d.failed = err.Error()
		return nil, err
	}
	d.node = n
	return func() {
		d.mu.Lock()
		d.node = nil
		d.mu.Unlock()
		n.Stop()
	}, nil
}

func (s *Server) startNJE(ports []int) (*nje.Node, error) {
	c, err := config.Load(s.Cfg().Path)
	if err != nil {
		return nil, err
	}
	n := c.NJE
	if n.Local == "" {
		return nil, errors.New("no nje_local_node in the configuration file")
	}
	if n.Inbox == "" || n.Refused != "" {
		log.Printf("NJE: nje_inbox refused, files are not received: %s", n.Refused)
	}
	listen, err := n.ListenAddr()
	if err != nil {
		return nil, err
	}
	if err := s.DB.SystemUser(store.NJEUser); err != nil {
		log.Printf("NJE: account nje: %v", err)
	}
	auto := n.Default == "" && len(n.Lines) > 0
	if auto {
		n.Default = n.Lines[0].Node
	}
	s.nje.mu.Lock()
	s.nje.cfg, s.nje.auto = n, auto
	s.nje.mu.Unlock()
	port := n.Port
	if len(ports) > 0 && ports[0] > 0 {
		port = ports[0]
	}
	node, err := nje.Start(nje.Config{Local: n.Local, Listen: listen, Port: port, Lines: n.Lines, Routes: n.Routes, Default: n.Default,
		Inbox: n.Inbox, InboxMax: n.InboxMax, MaxFile: n.MaxFile},
		nje.Events{Log: njeSyslog, State: s.njeState, Message: s.njeMessage, Answer: s.njeAnswer, Arrived: s.njeArrived,
			Free: func() (int64, error) { return freeBytes(n.Inbox) }})
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) {
			err = fmt.Errorf("port %d: %w", port, op.Err)
		}
		return nil, err
	}
	log.Printf("NJE: node %s listening on port %d, %d line(s)", n.Local, port, len(n.Lines))
	return node, nil
}

func njeSyslog(l nje.Line, text string) {
	for t := range strings.Lines(text) {
		if t = strings.TrimRight(t, "\n"); l.Node == "" {
			log.Printf("NJE: %s", t)
		} else {
			log.Printf("NJE [L%d %s] %s", l.Number, l.Node, t)
		}
	}
}

func (s *Server) njeState(l nje.Line, st nje.State) {
	if st != nje.Up && st != nje.Down {
		return
	}
	d := s.nje
	d.mu.Lock()
	d.common = append(d.common, njeEntry{at: time.Now(), color: blue, node: true, text: fmt.Sprintf("Line %d %s is %s", l.Number, l.Node, st)})
	d.common = d.common[max(0, len(d.common)-njeLogLines):]
	d.mu.Unlock()
}

// Node returns the running node, or nil.
func (d *njeDesk) Node() *nje.Node {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.node
}

// settings are those the node was started with.
func (d *njeDesk) settings() config.NJE {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

func (d *njeDesk) add(user int64, color Color, node bool, format string, a ...any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := append(d.logs[user], njeEntry{at: time.Now(), color: color, node: node, text: fmt.Sprintf(format, a...)})
	d.logs[user] = l[max(0, len(l)-njeLogLines):]
}

// entries returns the log of a user: the messages, or the window of F4.
func (d *njeDesk) entries(user int64, node bool) []njeEntry {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []njeEntry
	for _, e := range d.logs[user] {
		if e.node == node {
			out = append(out, e)
		}
	}
	if node {
		out = append(out, d.common...)
		slices.SortStableFunc(out, func(a, b njeEntry) int { return a.at.Compare(b.at) })
	}
	return out
}

// allow counts what a user sends and refuses what is too much.
func (d *njeDesk) allow(user int64, lines int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	l := slices.DeleteFunc(d.use[user], func(u njeUse) bool { return now.Sub(u.at) > 10*time.Minute })
	minute, sum := 0, lines
	for _, u := range l {
		sum += u.lines
		if now.Sub(u.at) < time.Minute {
			minute++
		}
	}
	d.use[user] = l
	if minute >= njePerMinute {
		return fmt.Errorf("Limit of %d messages a minute reached, wait a moment", njePerMinute)
	}
	if sum > njeLinesLimit {
		return fmt.Errorf("Limit of %d lines in 10 minutes reached, try again later", njeLinesLimit)
	}
	d.use[user] = append(l, njeUse{now, lines})
	return nil
}

var errNJEOff = errors.New("NJE is not running")

// njeCheck finds out whether something can be sent to a node.
func (s *Server) njeCheck(node string) (*nje.Node, error) {
	n := s.nje.Node()
	if n == nil {
		return nil, errNJEOff
	}
	if node == n.Local() {
		return n, nil
	}
	if _, err := n.Route(node); err != nil {
		return nil, fmt.Errorf("node %s is not defined", node)
	}
	if w := n.Waiting(node); w >= njeWaiting {
		return nil, fmt.Errorf("the link to %s is busy (%d message lines waiting), try again later", node, w)
	}
	return n, nil
}

// clean leaves the characters that EBCDIC terminals show.
func njeClean(t string) string {
	return strings.TrimRight(strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r < ' ' || r >= 0x7F && r < 0xA0 || r > 0xFF:
			return -1
		}
		return r
	}, t), " ")
}

// pieces splits a text at blanks into parts of at most n characters.
func pieces(t string, n int) []string {
	var out []string
	r := []rune(t)
	for len(r) > n {
		cut := n
		for i := n; i > n-20; i-- {
			if r[i] == ' ' {
				cut = i
				break
			}
		}
		out = append(out, strings.TrimSpace(string(r[:cut])))
		r = []rune(strings.TrimSpace(string(r[cut:])))
	}
	if len(r) > 0 {
		out = append(out, string(r))
	}
	return out
}

// njeSend sends a message to a user of a node.
func (s *Server) njeSend(u *store.User, node, to, text string) error {
	node, _ = nje.NodeName(node)
	to = strings.ToUpper(to)
	n, err := s.njeCheck(node)
	if err != nil {
		return err
	}
	if _, ok := nje.NodeName(to); !ok {
		return fmt.Errorf("invalid user %q (1-8 of A-Z 0-9 @ # $)", to)
	}
	l := pieces(strings.TrimSpace(njeClean(text)), nje.MessagePiece)
	if len(l) == 0 {
		return errors.New("empty message")
	}
	l = l[:min(len(l), njePieces)]
	if err := s.nje.allow(u.ID, len(l)); err != nil {
		return err
	}
	from := strings.ToUpper(u.Name)
	for _, t := range l {
		if node == n.Local() {
			s.nje.add(u.ID, green, false, "-> %s/%s: %s", node, to, t)
			if why := s.njeDeliver(to, from, node, t); why != "" {
				s.nje.add(u.ID, white, false, "%s: user %s %s", node, to, why)
				break
			}
			continue
		}
		if err := n.Post(nje.NewMessage(n.Local(), from, node, to, t), nil); err != nil {
			return err
		}
		s.nje.add(u.ID, green, false, "-> %s/%s: %s", node, to, t)
	}
	log.Printf("NJE message from %s to %s/%s: %s", u.Name, node, to, plural(len(l), "line"))
	return nil
}

// njeCommand sends a command to a node. It goes in upper case, as RSCS
// rejects others.
func (s *Server) njeCommand(u *store.User, node, text string) error {
	node, _ = nje.NodeName(node)
	n, err := s.njeCheck(node)
	if err != nil {
		return err
	}
	text = strings.TrimSpace(strings.ToUpper(njeClean(text)))
	switch {
	case text == "":
		return errors.New("empty command")
	case len([]rune(text)) > nje.MaxCommand:
		return fmt.Errorf("command must be 1-%d characters", nje.MaxCommand)
	}
	if err := s.nje.allow(u.ID, 1); err != nil {
		return err
	}
	m := nje.NewCommand(n.Local(), strings.ToUpper(u.Name), node, text)
	if node != n.Local() {
		if err := n.Post(m, nil); err != nil {
			return err
		}
	}
	s.nje.add(u.ID, green, false, "CMD %s: %s", node, text)
	if node == n.Local() {
		for _, t := range s.njeAnswer(m) {
			s.nje.add(u.ID, white, false, "%s", t)
		}
	}
	log.Printf("NJE command from %s to %s: %s", u.Name, node, text)
	return nil
}

// njeUser finds an open account by its name on the network, which is in
// upper case.
func (s *Server) njeUser(name string) *store.User {
	u, err := s.DB.UserByName(name)
	if err != nil || u.Closed.On() || u.System() {
		return nil
	}
	return u
}

func (s *Server) loggedOn(id int64) bool {
	return s.StationOf(id) != nil || slices.ContainsFunc(s.Shells(), func(h *shell) bool { return h.user.ID == id })
}

// njeDeliver puts a message into the log of a user, or tells why not.
func (s *Server) njeDeliver(to, from, node, text string) string {
	u := s.njeUser(to)
	switch {
	case u == nil:
		return "not known"
	case !s.loggedOn(u.ID):
		return "not logged on"
	}
	s.nje.add(u.ID, red, false, "<- %s/%s: %s", node, from, text)
	return ""
}

// njeMessage handles a message or an answer from another node.
func (s *Server) njeMessage(link string, m *nje.NMR, own bool) {
	text := njeClean(m.Text)
	if m.ToUser == "" {
		log.Printf("NJE [%s] from %s: %s", link, m.From, text)
		return
	}
	if m.Reply() || m.FromUser == "" {
		if u := s.njeUser(m.ToUser); u != nil {
			if !strings.HasPrefix(text, m.From) {
				text = m.From + ": " + text
			}
			s.nje.add(u.ID, white, false, "%s", text)
		}
		return
	}
	why := s.njeDeliver(m.ToUser, m.FromUser, m.From, text)
	if n := s.nje.Node(); why != "" && n != nil && !own {
		n.Post(nje.NewReply(n.Local(), m.From, m.FromUser, fmt.Sprintf("%s: user %s %s", n.Local(), m.ToUser, why)), nil)
	}
}

// njeArrived handles a file for a user here: a NOTE becomes mail.
func (s *Server) njeArrived(a *nje.Arrival) {
	f := a.File
	kind := "binary"
	if a.Text {
		kind = "text"
	}
	log.Printf("NJE file via %s for %s: %s %s from %s@%s, %s", a.Line, f.ToUser, plural(len(a.Records), "record"), kind, f.FromUser, f.From, a.DSName)
	u := s.njeUser(f.ToUser)
	if u == nil {
		return
	}
	if a.Text && isNJENote(a) {
		s.njeNoteIn(a, u)
		return
	}
	s.nje.add(u.ID, white, false, "file %s from %s/%s received (%s, %s)", a.DSName, f.From, f.FromUser, plural(len(a.Records), "record"), kind)
}

// njeCounts are what SDSF shows for the node: messages in and out and files.
func (s *Server) njeCounts() (msgs, out, files int64) {
	if n := s.nje.Node(); n != nil {
		for _, l := range n.Lines() {
			msgs += l.Total.MsgsIn + l.Total.CmdsIn + l.Total.AnswersIn
			out += l.Total.MsgsOut + l.Total.CmdsOut + l.Total.AnswersOut
			files += l.Total.FilesIn + l.Total.FilesOut
		}
	}
	return
}

// The commands that other nodes, and users here, may send to this node.
var njeCommands = []struct {
	cmd, also, shows string
	forms            string // other spellings after normalizing
}{
	{"CPQ NAMES", "CPQ N, CPQ NAME, D A, D TS[,L]", "users logged on", "Q NAMES|Q N|Q NAME|D A|D TS|D TS L"},
	{"CPQ USERS", "", "count of users logged on", "Q USERS"},
	{"CPQ USER name", "", "is a user logged on", "Q USER X"},
	{"CPQ TIME", "D T, D TIME", "date and time", "Q TIME|D T|D TIME"},
	{"Q SYS", "Q SYSTEM", "this node", "Q SYS|Q SYSTEM"},
	{"Q LINKS", "Q LINK, D NJE", "all links", "Q LINKS|Q LINK|D NJE"},
	{"Q node", "D NJE,node", "one link", "Q X|D NJE X"},
	{"Q ROUTES", "Q ROUTE, Q SYS ROUTES", "routes", "Q ROUTES|Q ROUTE|Q SYS ROUTES"},
	{"D ROUTES", "D NJE,ROUTES, SHOW ROUTES", "routes", "D ROUTES|D NJE ROUTES|SHOW ROUTES"},
	{"Q QUEUES", "Q QUEUE, D Q", "spool and queue counts", "Q QUEUES|Q QUEUE|D Q"},
	{"D VERSION", "D VER, CPQ CPLEVEL", "3270BBS version", "D VERSION|D VER|Q CPLEVEL"},
	{"CPQ LOGMSG", "", "the logon message", "Q LOGMSG"},
	{"D CHATUSERS", "", "users in the public chat", "D CHATUSERS"},
	{"D LOAD", "", "CPU, TCBs and memory", "D LOAD"},
	{"D LOGONS", "", "logons, last 24 hours", "D LOGONS"},
	{"D LAST", "", "newest topic, one-liner", "D LAST"},
	{"D IPLINFO", "", "when the BBS started", "D IPLINFO"},
	{"D SDSF", "", "the SDSF ACTIVITY screen", "D SDSF"},
	{"D COMMANDS", "D CMDS", "this table", "D COMMANDS|D CMDS"},
	{"HELP", "", "short command list", "HELP"},
}

// njeMatch finds the command and its operand. A name of the table wins over a
// node or user of that name.
func njeMatch(text string) (cmd, operand string) {
	w := strings.Fields(text)
	if len(w) > 1 && w[0] == "CP" {
		w = w[1:]
	}
	if len(w) > 0 {
		first, rest, _ := strings.Cut(w[0], ",")
		switch first {
		case "CPQ", "QUERY", "Q":
			w[0] = "Q"
		case "DISPLAY", "$D", "D":
			w[0] = "D"
			if rest != "" {
				w = slices.Insert(w, 1, rest)
			}
			w = append(w[:1:1], strings.FieldsFunc(strings.Join(w[1:], " "), func(r rune) bool { return r == ' ' || r == ',' })...)
		}
	}
	text = strings.Join(w, " ")
	for _, c := range njeCommands {
		if slices.Contains(strings.Split(c.forms, "|"), text) {
			return c.cmd, ""
		}
	}
	for _, c := range njeCommands {
		for f := range strings.SplitSeq(c.forms, "|") {
			if head, ok := strings.CutSuffix(f, " X"); ok {
				if v, ok := strings.CutPrefix(text, head+" "); ok && !strings.Contains(v, " ") {
					return c.cmd, v
				}
			}
		}
	}
	return "", ""
}

// njeAnswer answers a command. Nothing that another node sends is executed.
func (s *Server) njeAnswer(m *nje.NMR) []string {
	n := s.nje.Node()
	if n == nil {
		return nil
	}
	me := n.Local()
	if m.From != me {
		log.Printf("NJE [%s/%s] cmd: %s", m.From, m.FromUser, m.Text)
	}
	text := strings.ToUpper(strings.Join(strings.Fields(njeClean(m.Text)), " "))
	cmd, arg := njeMatch(text)
	line := func(format string, a ...any) []string { return []string{me + ": " + fmt.Sprintf(format, a...)} }
	var on []string
	for _, st := range s.Online() {
		on = append(on, strings.ToUpper(st.User().Name))
	}
	for _, h := range s.Shells() {
		if x := strings.ToUpper(h.user.Name); !slices.Contains(on, x) {
			on = append(on, x)
		}
	}
	slices.Sort(on)
	switch cmd {
	case "CPQ NAMES":
		var l []string
		for _, x := range on {
			term := "SSH"
			if u := s.njeUser(x); u != nil {
				if st := s.StationOf(u.ID); st != nil {
					term = st.term.Model()
				}
			}
			l = append(l, fmt.Sprintf("%-8s - %-4s", x, tn3270.Cut(term, 5)))
		}
		return append(inRows(l, 8), line("%d user(s) logged on", len(on))...)
	case "CPQ USERS":
		return line("%d USERS, 0 DIALED, 0 NET", len(on))
	case "CPQ USER name":
		if slices.Contains(on, arg) {
			return line("%s logged on", arg)
		}
		return line("%s not logged on", arg)
	case "CPQ TIME":
		return line("TIME IS %s", strings.ToUpper(time.Now().UTC().Format("15:04:05 MST Monday 01/02/06")))
	case "Q SYS":
		l := n.Lines()
		up := 0
		for _, x := range l {
			if x.State == nje.Up {
				up++
			}
		}
		return line("3270BBS %s NJE node, up %s, %d of %d links active, %d user(s) logged on", Version, ago(time.Since(n.Started())), up, len(l), len(on))
	case "Q LINKS":
		l := n.Lines()
		out := line("%d link(s) defined", len(l))
		for _, x := range l {
			out = append(out, "  "+njeLinkRow(x))
		}
		return out
	case "Q node":
		if arg == me {
			return line("%s is the local node", arg)
		}
		for _, x := range n.Lines() {
			if x.Node == arg {
				return line("line %s", strings.TrimSpace(njeLinkRow(x)))
			}
		}
		for _, r := range s.njeRoutes(n) {
			if r.Dest == arg {
				return line("%s has no line, route %s", arg, njeRouteRow(r))
			}
		}
		return line("node %s not defined", arg)
	case "Q ROUTES", "D ROUTES":
		l := s.njeRoutes(n)
		out := line("%d route(s)", len(l))
		for _, r := range l {
			out = append(out, "  "+njeRouteRow(r))
		}
		return out
	case "Q QUEUES":
		var out []string
		if n.Inbox() == "" {
			out = line("no NJE spool (nje_inbox refused or not configured)")
		} else {
			out = line("%d file(s) in the NJE spool", len(n.Received()))
		}
		q := n.Queue()
		queued, down, held := 0, 0, 0
		for _, j := range q {
			switch {
			case j.Held != "":
				held++
			case !j.Up:
				down++
			default:
				queued++
			}
		}
		return append(out, line("%d outbound: %d queued, %d line down, %d held", len(q), queued, down, held)...)
	case "D VERSION":
		return line("3270BBS version %s", FullVersion)
	case "CPQ LOGMSG":
		if t := njeClean(strings.ReplaceAll(s.MOTD(), "\n", " ")); t != "" {
			return pieces(me+": "+t, nje.MessagePiece)
		}
		return line("no log message")
	case "D CHATUSERS":
		var l []string
		for _, x := range s.Chat.present(store.Global) {
			if x := strings.ToUpper(x.name); !slices.Contains(l, x) {
				l = append(l, x)
			}
		}
		slices.Sort(l)
		return append(inRows(l, 8), line("%d user(s) in chat", len(l))...)
	case "D LOAD":
		r := s.perf.read()
		return line("TCB %.0f  MEM %.1fMB  CPU %.2f%%", r.m[tasks].now, r.m[memory].now, r.m[cpuLoad].now)
	case "D LOGONS":
		return line("%d logon(s) in the last 24 hours", s.DB.LogonsSince(0, store.Now()-86400))
	case "D LAST":
		return s.njeLast(me)
	case "D IPLINFO":
		return line("IPL %s, up %s", s.Started.UTC().Format("2006-01-02 15:04:05 UTC"), ago(time.Since(s.Started)))
	case "D SDSF":
		return s.njeSDSF(me)
	case "D COMMANDS":
		out := []string{me + ": " + fmt.Sprintf("%-13s %-32s %s", "COMMAND", "ALSO ACCEPTED", "SHOWS")}
		for _, c := range njeCommands {
			out = append(out, fmt.Sprintf("%-13s %-32s %s", c.cmd, c.also, c.shows))
		}
		return append(out, "Q=CPQ=QUERY=CP Q, D=DISPLAY=$D, comma = blank after D")
	case "HELP":
		out := line("3270BBS NJE node commands (D COMMANDS: all spellings)")
		for _, c := range njeCommands {
			if c.cmd != "HELP" && c.cmd != "D ROUTES" {
				out = append(out, fmt.Sprintf("%-13s %s", c.cmd, c.shows))
			}
		}
		return append(out, "MSG "+me+" user text  message a BBS user")
	}
	return line("unsupported command: %s", tn3270.Cut(text, 60))
}

// inRows puts n names on a line.
func inRows(l []string, n int) []string {
	var out []string
	for c := range slices.Chunk(l, n) {
		out = append(out, strings.TrimRight(strings.Join(c, " , "), " "))
	}
	return out
}

func njeLinkRow(x nje.Status) string {
	t := fmt.Sprintf("%3d %-8s %-10s", x.Number, x.Node, x.State)
	if x.State == nje.Up {
		t += " since " + x.Since.UTC().Format("15:04:05")
	}
	return strings.TrimRight(t, " ")
}

// njeRoute is a route with the line that is used now.
type njeRoute struct {
	nje.Route
	using     string // empty when no line is up
	fallback  bool   // the default route
	automatic bool   // the first line, as no default was set
}

func (s *Server) njeRoutes(n *nje.Node) []njeRoute {
	up := map[string]bool{}
	for _, l := range n.Lines() {
		up[l.Node] = l.State == nje.Up
	}
	routes, def := n.Routes()
	var out []njeRoute
	for _, r := range routes {
		x := njeRoute{Route: r}
		if up[r.Via] {
			x.using = r.Via
		} else if up[r.Alt] {
			x.using = r.Alt
		}
		out = append(out, x)
	}
	if def != "" {
		x := njeRoute{Route: nje.Route{Dest: "*", Via: def}, fallback: true, automatic: s.nje.automatic()}
		if up[def] {
			x.using = def
		}
		out = append(out, x)
	}
	return out
}

func (d *njeDesk) automatic() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.auto
}

func (d *njeDesk) setAutomatic(on bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.auto = on
}

func njeRouteRow(r njeRoute) string {
	t := fmt.Sprintf("%-8s via %-8s", r.Dest, r.Via)
	if r.Alt != "" {
		t += " alt " + r.Alt
	}
	if r.fallback {
		t += " (default route)"
	}
	if r.using == "" {
		t += " (no link up)"
	}
	return strings.TrimRight(t, " ")
}

func (s *Server) njeLast(me string) []string {
	var out []string
	newest := func(what, title, by string, at store.Time) {
		t := fmt.Sprintf("%s: newest %s %s by %s: %s", me, what, at.In(time.UTC).Format("01/02 15:04"), by, njeClean(strings.ReplaceAll(store.StripTags(title), "\n", " ")))
		out = append(out, tn3270.Cut(t, nje.MessagePiece))
	}
	if l, err := s.DB.Topics(&store.User{}, 0, ""); err != nil {
		out = append(out, me+": newest topic: not available")
	} else if len(l) == 0 {
		out = append(out, me+": newest topic: none")
	} else {
		n := slices.MaxFunc(l, func(a, b store.Topic) int { return cmp.Compare(a.Created, b.Created) })
		newest("topic", n.Title, n.Author, n.Created)
	}
	if l, err := s.DB.OneLiners(); err != nil {
		out = append(out, me+": newest one-liner: not available")
	} else if len(l) == 0 {
		out = append(out, me+": newest one-liner: none")
	} else {
		n := l[len(l)-1]
		newest("one-liner", n.Content, n.Author, n.Created)
	}
	return out
}

// njeSDSF writes the activity display as text.
func (s *Server) njeSDSF(me string) []string {
	r := s.perf.read()
	out := []string{me + ": ACTIVITY  " + hms(time.Since(s.Started)) + " since IPL",
		"S USER     ACTIVITY     CPU% LAST ACT    LOGON-ST   P-S  TO SC  LOG  TERM"}
	for _, j := range s.jobs() {
		out = append(out, strings.TrimRight(j.text(s, r), " "))
	}
	return out[:min(len(out), 60)]
}

func (s *Server) njeStarted() bool { return s.nje.Node() != nil }

// njeUsage is the line about the inbox on the display of the lines.
func (s *Server) njeUsage() string {
	c := s.nje.settings()
	if c.Inbox == "" {
		return "Inbox: files are not received (nje_inbox was refused)"
	}
	files, used := nje.Usage(c.Inbox)
	t := fmt.Sprintf("Inbox %d file(s), %d of %d MB", files, used>>20, c.InboxMax)
	if free, err := freeBytes(c.Inbox); err == nil {
		mb := free >> 20
		switch {
		case mb >= 10<<20:
			t += ", " + strconv.FormatInt(mb>>20, 10) + " TB free"
		case mb >= 10<<10:
			t += ", " + strconv.FormatInt(mb>>10, 10) + " GB free"
		default:
			t += ", " + strconv.FormatInt(mb, 10) + " MB free"
		}
	}
	return t
}
