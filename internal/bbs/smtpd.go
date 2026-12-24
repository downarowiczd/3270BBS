package bbs

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/mail"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	smtpLine        = 2048
	smtpMessage     = 10 << 20
	smtpRecipients  = 20
	smtpConnections = 10
	smtpPerHour     = 60 // messages of one address
	smtpErrors      = 8
	smtpIdle        = 2 * time.Minute
)

// mailLog keeps what the SMTP performance monitor shows.
type mailLog struct {
	mu     sync.Mutex
	events []mailEvent
	recent map[string][]time.Time // the messages of each address
	open   map[net.Conn]time.Time
	counts map[string]int // by kind, since the start
}

type mailEvent struct {
	at               time.Time
	ip, action, text string
	kind             string
	who              string
}

func (m *mailLog) add(kind, ip, who, action, text string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.counts == nil {
		m.counts = map[string]int{}
	}
	m.counts[kind]++
	m.events = append(m.events, mailEvent{time.Now(), ip, action, text, kind, who})
	if n := len(m.events) - 2000; n > 0 {
		m.events = slices.Delete(m.events, 0, n)
	}
}

// allow limits the messages that one address may send.
func (m *mailLog) allow(ip string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.recent == nil {
		m.recent = map[string][]time.Time{}
	}
	hour := time.Now().Add(-time.Hour)
	for k, l := range m.recent {
		if l = slices.DeleteFunc(l, func(t time.Time) bool { return t.Before(hour) }); len(l) == 0 {
			delete(m.recent, k)
		} else {
			m.recent[k] = l
		}
	}
	if len(m.recent[ip]) >= smtpPerHour {
		return false
	}
	m.recent[ip] = append(m.recent[ip], time.Now())
	return true
}

// enter registers a connection. When all places are taken, the oldest
// connection is closed.
func (m *mailLog) enter(c net.Conn) (dropped string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.open == nil {
		m.open = map[net.Conn]time.Time{}
	}
	if len(m.open) >= smtpConnections {
		var oldest net.Conn
		for k, t := range m.open {
			if oldest == nil || t.Before(m.open[oldest]) {
				oldest = k
			}
		}
		dropped = hostOf(oldest.RemoteAddr())
		oldest.Close()
		delete(m.open, oldest)
	}
	m.open[c] = time.Now()
	return dropped
}

func (m *mailLog) leave(c net.Conn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.open, c)
}

func (s *Server) openSMTP(ports []int) (func(), error) {
	domain := s.Cfg().SMTPDomain
	switch {
	case domain == "":
		return nil, errors.New("SMTP server not started - no smtp_domain configured")
	case !strings.Contains(strings.Trim(domain, "."), "."):
		return nil, errors.New("SMTP server not started - smtp_domain must be an FQDN, not a TLD")
	}
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", ports[0]))
	if err != nil {
		return nil, portError(ports[0], err)
	}
	log.Printf("SMTP server listening on port %d for %s", ports[0], domain)
	v := s.Service("SMTPD")
	return s.serve(v, l, 3, func(c net.Conn) {
		m := &smtpSession{srv: s, svc: v, conn: c, ip: hostOf(c.RemoteAddr()), domain: domain}
		if spamhausListed(m.ip) {
			log.Printf("SMTP blocked Spamhaus-listed IP: %s", m.ip)
			s.mails.add("spamhaus", m.ip, "", "SPAMHAUS", "blocked")
			m.say("554 5.7.1 Service unavailable; client host [" + m.ip + "] blocked using zen.spamhaus.org")
			return
		}
		if ip := s.mails.enter(c); ip != "" {
			s.mails.add("forced", ip, "", "PROTECT", "forced close")
		}
		defer s.mails.leave(c)
		m.run()
	}), nil
}

// lookupHost asks the name server; tests put something else here.
var lookupHost = net.DefaultResolver.LookupHost

// spamhausListed tells if an address is on the block lists of Spamhaus. It is
// not when the name server gives no answer.
func spamhausListed(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	if a = a.Unmap(); !a.Is4() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	b := a.As4()
	l, err := lookupHost(ctx, fmt.Sprintf("%d.%d.%d.%d.zen.spamhaus.org", b[3], b[2], b[1], b[0]))
	if err != nil {
		return false
	}
	for _, x := range l {
		// 127.255.255.x says that Spamhaus refuses to answer this name server.
		if r, err := netip.ParseAddr(x); err == nil && r.Is4() {
			if c := r.As4(); c[0] == 127 && c[1] == 0 && c[2] == 0 && c[3] >= 2 && c[3] <= 11 {
				return true
			}
		}
	}
	return false
}

// smtpSession receives mail for the users of the BBS. It relays nothing.
type smtpSession struct {
	srv        *Server
	svc        *Service
	conn       net.Conn
	ip, domain string
	r          *bufio.Reader

	greeted bool
	from    *string
	to      []string
}

func (m *smtpSession) say(line string) {
	m.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	io.WriteString(m.conn, line+"\r\n")
}

var errLongLine = errors.New("line too long")

func (m *smtpSession) line() (string, error) {
	m.conn.SetReadDeadline(time.Now().Add(smtpIdle))
	b, err := m.r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errLongLine
	}
	return strings.TrimRight(string(b), "\r\n"), err
}

func (m *smtpSession) run() {
	m.r = bufio.NewReaderSize(m.conn, smtpLine)
	m.say("220 " + m.domain + " ESMTP Service Ready")
	for bad := 0; bad < smtpErrors; {
		l, err := m.line()
		if err != nil {
			var idle net.Error
			switch {
			case errors.Is(err, errLongLine):
				m.say("552 Line too long")
			case errors.As(err, &idle) && idle.Timeout():
				m.srv.mails.add("idle", m.ip, "", "IDLE DISCONNECT", "idle disconnect")
			}
			return
		}
		verb, arg, _ := strings.Cut(l, " ")
		ok := true
		switch strings.ToUpper(verb) {
		case "HELO":
			m.greeted = true
			m.say("250 " + m.domain)
		case "EHLO":
			m.greeted = true
			m.say(fmt.Sprintf("250-%s\r\n250-8BITMIME\r\n250 SIZE %d", m.domain, smtpMessage))
		case "MAIL":
			ok = m.mailFrom(arg)
		case "RCPT":
			ok = m.rcptTo(arg)
		case "DATA":
			if m.from == nil || len(m.to) == 0 {
				ok = false
				m.say("503 Bad sequence of commands")
				break
			}
			if !m.data() {
				return
			}
		case "RSET":
			m.from, m.to = nil, nil
			m.say("250 OK")
		case "NOOP":
			m.say("250 OK")
		case "QUIT":
			m.say("221 Bye")
			return
		default:
			ok = false
			m.say("502 Command not implemented")
		}
		if !ok {
			bad++
		}
	}
}

// path reads "FROM:<address> parameters".
func smtpPath(arg, word string) (string, bool) {
	if len(arg) < len(word) || !strings.EqualFold(arg[:len(word)], word) {
		return "", false
	}
	p := strings.TrimSpace(arg[len(word):])
	if a, rest, ok := strings.Cut(p, ">"); ok && strings.HasPrefix(a, "<") {
		if rest != "" && rest[0] != ' ' {
			return "", false
		}
		p = a[1:]
	} else {
		p, _, _ = strings.Cut(p, " ")
	}
	return p, len(p) <= 254 && !strings.ContainsAny(p, "<>\"\\ ")
}

func (m *smtpSession) mailFrom(arg string) bool {
	from, ok := smtpPath(arg, "FROM:")
	switch {
	case !m.greeted || m.from != nil:
		m.say("503 Bad sequence of commands")
		return false
	case !ok || from != "" && !strings.Contains(from, "@"):
		m.say("501 Syntax error")
		return false
	}
	m.from = &from
	m.say("250 OK")
	return true
}

func (m *smtpSession) rcptTo(arg string) bool {
	to, ok := smtpPath(arg, "TO:")
	name, domain, at := strings.Cut(to, "@")
	switch {
	case m.from == nil:
		m.say("503 Bad sequence of commands")
	case !ok || !at || name == "":
		m.say("501 Syntax error")
	case !strings.EqualFold(domain, m.domain):
		m.srv.mails.add("rejected", m.ip, to, "RELAY", "relay to "+tn3270.Cut(to, 40))
		m.svc.Bad.Add(1)
		m.say("550 Relay not permitted")
	case len(m.to) >= smtpRecipients:
		m.say("452 4.5.3 Too many recipients")
	default:
		if !slices.ContainsFunc(m.to, func(x string) bool { return strings.EqualFold(x, name) }) {
			m.to = append(m.to, name)
		}
		m.say("250 OK")
		return true
	}
	return false
}

// data reads and delivers a message. Unknown users are not reported to the
// sender, so that names cannot be guessed.
func (m *smtpSession) data() bool {
	if !m.srv.mails.allow(m.ip) {
		m.srv.mails.add("rate", m.ip, "", "RATE LIM", "rate limit")
		m.svc.Bad.Add(1)
		m.say("450 4.7.1 Rate limit exceeded. Try again later.")
		return false
	}
	m.say("354 Start mail input; end with <CRLF>.<CRLF>")
	var b strings.Builder
	big, start := false, time.Now()
	for {
		m.conn.SetReadDeadline(time.Now().Add(smtpIdle))
		part, err := m.r.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) || time.Since(start) > 10*time.Minute {
			return false
		}
		if string(part) == ".\r\n" || string(part) == ".\n" {
			break
		}
		if part[0] == '.' {
			part = part[1:]
		}
		if big = big || b.Len()+len(part) > smtpMessage; !big {
			b.Write(part)
		}
		for errors.Is(err, bufio.ErrBufferFull) { // the rest of a long line
			if part, err = m.r.ReadSlice('\n'); err != nil && !errors.Is(err, bufio.ErrBufferFull) {
				return false
			}
			if big = big || b.Len()+len(part) > smtpMessage; !big {
				b.Write(part)
			}
		}
	}
	from, to := *m.from, m.to
	m.from, m.to = nil, nil
	if big {
		m.svc.Bad.Add(1)
		m.srv.mails.add("rejected", m.ip, "", "REJECT", "message too large")
		m.say("552 5.3.4 Message too large")
		return true
	}
	x, err := readMail(b.String())
	if err != nil {
		m.svc.Bad.Add(1)
		m.srv.mails.add("rejected", m.ip, "", "REJECT", "not a mail message")
		m.say("554 5.6.0 Message could not be read")
		return true
	}
	if x.from == "" {
		x.from = from
	}
	for _, name := range to {
		m.deliver(name, x)
	}
	m.say("250 2.0.0 OK: Message accepted")
	return true
}

func (m *smtpSession) deliver(name string, x *internetMail) {
	s := m.srv
	if strings.EqualFold(name, "dimarc") && s.Cfg().SMTPDropDimarc {
		log.Printf("SMTP: drop dimarc from sender %s", tn3270.Cut(x.from, 60))
		return
	}
	line := tn3270.Cut(x.from, 30) + "->" + tn3270.Cut(name, 20)
	u, err := s.DB.UserByName(name)
	if err != nil || u.Closed.On() || u.System() {
		m.svc.Bad.Add(1)
		s.mails.add("nouser", m.ip, name, "NOUSER", line+" (not found)")
		return
	}
	done, err := s.DB.ReceiveMail(u, x.from, x.subject, x.cc, x.text)
	switch {
	case err != nil:
		m.svc.Bad.Add(1)
		log.Printf("SMTP: %s: %v", line, err)
		s.mails.add("failed", m.ip, name, "FAILED", line)
	case !done:
		s.mails.add("blocked", m.ip, name, "BLOCKED", line)
	default:
		m.svc.Good.Add(1)
		s.mails.add("ok", m.ip, name, "OK", line)
		s.poke(u.ID, "New mail from "+tn3270.Cut(x.from, 40))
		s.forward(u, x)
	}
}

// forward sends mail from outside on to the address in the .FORWARD note.
func (s *Server) forward(u *store.User, x *internetMail) {
	n, err := s.DB.NoteBySubject(u.ID, ".FORWARD")
	if err != nil || !s.mailEnabled() {
		return
	}
	to, err := mail.ParseAddress(strings.TrimSpace(n.Content))
	if err != nil {
		log.Printf("FORWARD %s: the note does not hold an address", u.Name)
		return
	}
	if _, d, _ := strings.Cut(to.Address, "@"); strings.EqualFold(d, s.Cfg().SMTPDomain) {
		return // it would come back
	}
	head := fmt.Sprintf("Original Sender: %s (external email)\nDelivered via: %s\n\n", x.from, s.Cfg().BBSName)
	go func() {
		err := s.sendOut(letter{To: []string{to.Address}, Subject: "[Fwd] " + x.subject, FromName: s.Cfg().BBSName,
			Text: head + cmp.Or(x.plain, x.text), HTML: x.page, Files: x.files})
		if err != nil {
			log.Printf("FORWARD %s: %v", u.Name, err)
			return
		}
		s.mails.add("sent", "", u.Name, "FORWARD", u.Name+"->"+tn3270.Cut(to.Address, 40))
	}()
}

// top3 lists the most frequent values of the last 12 hours.
func top3(l []mailEvent, kinds []string, of func(mailEvent) string) []string {
	n := map[string]int{}
	for _, e := range l {
		if v := of(e); v != "" && slices.Contains(kinds, e.kind) {
			n[v]++
		}
	}
	var out []string
	for v := range n {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(n[b]-n[a], strings.Compare(a, b)) })
	out = out[:min(3, len(out))]
	for i, v := range out {
		out[i] = fmt.Sprintf("%-18s %5d", tn3270.Cut(v, 18), n[v])
	}
	return out
}

func (s *Session) smtpMonitor() {
	every, top, help := s.refresh(), 0, false
	m := &s.srv.mails
	v := s.srv.Service("SMTPD")
	for {
		p := s.panel()
		m.mu.Lock()
		all := slices.Clone(m.events)
		n := func(kinds ...string) (t int) {
			for _, k := range kinds {
				t += m.counts[k]
			}
			return
		}
		open := len(m.open)
		state, sc := v.State(), green
		if state != "STARTED" {
			sc = red
		}
		all = slices.DeleteFunc(all, func(e mailEvent) bool { return time.Since(e.at) > 12*time.Hour })
		in := 0
		for _, e := range all {
			if slices.Contains([]string{"ok", "nouser", "failed", "blocked"}, e.kind) {
				in++
			}
		}
		p.Text(0, 1, white, "SMTP Performance Monitor").Text(0, 39, turquoise, "Status:").Text(0, 47, sc, state).Text(0, 63, turquoise, "Open:").Text(0, 69, yellow, fmt.Sprint(open))
		for i, x := range []struct {
			label string
			n     string
		}{{"In 12h:", fmt.Sprint(in)}, {"OK:", fmt.Sprint(n("ok"))}, {"Fail:", fmt.Sprint(n("failed", "rejected", "nouser"))}, {"Degraded:", "0"},
			{"DgThrot:", "0"}, {"DgRate:", fmt.Sprint(n("rate"))}, {"AvgDg:", "0m"}, {"RejUsers:", fmt.Sprint(n("nouser"))},
			{"ForcClose:", fmt.Sprint(n("forced"))}, {"IdleDrop:", fmt.Sprint(n("idle"))}, {"IPBlock:", fmt.Sprint(n("blocked", "spamhaus"))}, {"FWDrop:", fmt.Sprint(n("firewall"))}} {
			row, c := 1+i/4, []int{1, 21, 41, 61}[i%4]
			p.Text(row, c, green, x.label).Text(row, []int{14, 34, 54, 72}[i%4], white, x.n)
		}
		m.mu.Unlock()
		ip := func(e mailEvent) string { return e.ip }
		who := func(e mailEvent) string { return e.who }
		for i, x := range []struct {
			head string
			l    []string
		}{{"Top Sender IPs", top3(all, []string{"ok"}, ip)}, {"Top Rejected IPs", top3(all, []string{"rejected", "nouser", "rate", "forced"}, ip)},
			{"Top Spamhaus IPs", top3(all, []string{"spamhaus"}, ip)}, {"Top Recipients", top3(all, []string{"ok"}, who)}, {"Top Outgoing", top3(all, []string{"sent"}, who)},
			{"Top Rej Users", top3(all, []string{"nouser"}, who)}} {
			row, c := 4+i/3*4, 1+i%3*27
			p.Text(row, c, blue, x.head)
			for j, t := range x.l {
				p.Text(row+1+j, c, yellow, t)
			}
		}
		slices.Reverse(all)
		size := p.Rows - 14
		top = min(max(top, 0), max(0, len(all)-size))
		for i := 0; i < size && top+i < len(all); i++ {
			e := all[top+i]
			c := green
			if e.kind != "ok" && e.kind != "sent" {
				c = red
			}
			p.Text(12+i, 1, c, tn3270.Cut(fmt.Sprintf("%s %-15s %-15s %s", s.local(store.Time(e.at.Unix())).Format("15:04:05"), e.ip, e.action, e.text), 78))
		}
		keys(p, blue, "F1=Help F3=Return F7=Up F8=Down F9=Slower F10=Faster")
		if help {
			popup(p, 3, 16, 50, turquoise,
				"             SMTP Monitor Help", "",
				"This screen shows the server that receives",
				"mail from the Internet.",
				"",
				"In 12h     messages of the last 12 hours",
				"OK/Fail    accepted and refused messages",
				"DgRate     refused by the rate limit",
				"RejUsers   recipients that do not exist",
				"ForcClose  closed to make place for others",
				"IdleDrop   closed because nothing came",
				"IPBlock    senders blocked by the recipient",
				"",
				"F7/F8 scroll the log, F9/F10 change the",
				"refresh time. Press any key to continue.")
		}
		p.CursorTo("")
		wait := every
		if help {
			wait = 0
		}
		r, tick := s.ShowFor(p, wait, nil)
		if tick {
			continue
		}
		if help {
			help = false
			continue
		}
		switch r.Key {
		case tn3270.F1:
			help = true
		case tn3270.F3:
			return
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			top += size
		case tn3270.F9:
			every = min(every+500*time.Millisecond, 5*time.Second)
		case tn3270.F10:
			every = max(every-500*time.Millisecond, time.Second)
		}
		if s.leave {
			return
		}
	}
}
