package bbs

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

const (
	hostKeyFile   = "ssh_host_key.pem"
	sshSessions   = 64
	sshIdle       = 30 * time.Minute
	clearScreen   = "\x1b[2J\x1b[H"
	plainText     = "\x1b[0m"
	chatWidth     = 79
	sshPageTopics = 10
)

// hostKey reads the key of the SSH server, and makes one the first time.
func hostKey() (ssh.Signer, error) {
	b, err := os.ReadFile(hostKeyFile)
	if err == nil {
		log.Printf("Loaded existing SSH host key from %s", hostKeyFile)
		return ssh.ParsePrivateKey(b)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	log.Print("Generating new SSH host key...")
	k, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		return nil, err
	}
	b = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	if err := os.WriteFile(hostKeyFile, b, 0o600); err != nil {
		return nil, err
	}
	log.Printf("Saved new SSH host key to %s", hostKeyFile)
	return ssh.ParsePrivateKey(b)
}

func (s *Server) openSSH(ports []int) (func(), error) {
	key, err := hostKey()
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", ports[0]))
	if err != nil {
		return nil, portError(ports[0], err)
	}
	log.Printf("SSH server listening on port %d", ports[0])
	v := s.Service("SSHD")
	return s.serve(v, l, 5, func(c net.Conn) { s.sshConn(v, c, key) }), nil
}

func (s *Server) sshConn(v *Service, c net.Conn, key ssh.Signer) {
	ip := hostOf(c.RemoteAddr())
	if v.Conns.Load() > sshSessions {
		log.Printf("SSH connection refused: %d concurrent connections in use", sshSessions)
		return
	}
	if s.stopping.Load() {
		return
	}
	conf := &ssh.ServerConfig{MaxAuthTries: 3, ServerVersion: "SSH-2.0-3270BBS",
		PasswordCallback: func(m ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if s.stopping.Load() {
				return nil, errors.New(s.stopText)
			}
			id, err := s.Login(m.User(), string(pw), ip, "SSH")
			if err != nil {
				v.Bad.Add(1)
				return nil, errors.New("invalid credentials")
			}
			return &ssh.Permissions{Extensions: map[string]string{"user_id": strconv.FormatInt(id, 10)}}, nil
		}}
	conf.AddHostKey(key)
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	conn, chans, reqs, err := ssh.NewServerConn(c, conf)
	if err != nil {
		return
	}
	defer conn.Close()
	c.SetDeadline(time.Time{})
	go ssh.DiscardRequests(reqs)
	id, _ := strconv.ParseInt(conn.Permissions.Extensions["user_id"], 10, 64)
	u, err := s.DB.UserByID(id)
	if err != nil {
		return
	}
	v.Good.Add(1)
	log.Printf("SSH connection established for user %s from %s", u.Name, ip)
	var wg sync.WaitGroup
	open := make(chan struct{}, 4)
	for n := range chans {
		if n.ChannelType() != "session" {
			n.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		select {
		case open <- struct{}{}:
		default:
			n.Reject(ssh.ResourceShortage, "too many sessions on this connection")
			continue
		}
		ch, reqs, err := n.Accept()
		if err != nil {
			return
		}
		wg.Go(func() {
			defer func() {
				if e := recover(); e != nil {
					log.Printf("panic in SSHD: %v", e)
				}
				ch.Close()
				<-open
			}()
			s.sshChannel(u, ip, c.RemoteAddr().String(), ch, reqs)
		})
	}
	wg.Wait()
}

func (s *Server) sshChannel(u *store.User, ip, from string, ch ssh.Channel, reqs <-chan *ssh.Request) {
	width, height := uint32(80), uint32(24)
	var h *shell
	done := make(chan struct{})
	started := false
	run := func(f func()) {
		started = true
		go func() {
			defer close(done)
			defer func() {
				if e := recover(); e != nil {
					log.Printf("panic in SSHD: %v", e)
				}
			}()
			f()
		}()
	}
	exit := func(code uint32) { ch.SendRequest("exit-status", false, ssh.Marshal(struct{ N uint32 }{code})) }
	for {
		select {
		case <-done:
			return
		case r, ok := <-reqs:
			if !ok {
				ch.Close()
				if started {
					<-done
				}
				return
			}
			good := false
			switch r.Type {
			case "pty-req":
				var x struct {
					Term         string
					W, H, PW, PH uint32
					Modes        string
				}
				if ssh.Unmarshal(r.Payload, &x) == nil {
					width, height, good = x.W, x.H, true
				}
			case "window-change":
				var x struct{ W, H, PW, PH uint32 }
				if ssh.Unmarshal(r.Payload, &x) == nil && h != nil {
					h.term.SetSize(size80(x.W), size24(x.H))
				}
			case "env":
				good = true
			case "shell":
				if good = !started; good {
					h = newShell(s, u, ip, from, ch, width, height)
					run(func() { h.run(); exit(0) })
				}
			case "exec":
				var x struct{ Command string }
				if good = !started && ssh.Unmarshal(r.Payload, &x) == nil; good {
					run(func() { exit(s.scp(u, ip, ch, x.Command)) })
				}
			case "subsystem":
				var x struct{ Name string }
				if good = !started && ssh.Unmarshal(r.Payload, &x) == nil && x.Name == "sftp"; good {
					run(func() { s.sftp(u, ip, ch); exit(0) })
				}
			}
			if r.WantReply {
				r.Reply(good, nil)
			}
		}
	}
}

func size80(n uint32) int { return min(max(int(n), 40), 250) }
func size24(n uint32) int { return min(max(int(n), 10), 100) }

// shell is a user at a line terminal.
type shell struct {
	srv      *Server
	user     *store.User
	ip, from string
	ch       ssh.Channel
	term     *term.Terminal
	keys     *keyReader
	started  time.Time
	last     atomic.Int64
}

func newShell(s *Server, u *store.User, ip, from string, ch ssh.Channel, w, h uint32) *shell {
	x := &shell{srv: s, user: u, ip: ip, from: from, ch: ch, started: time.Now()}
	x.last.Store(time.Now().Unix())
	x.keys = newKeyReader(ch, func() { x.last.Store(time.Now().Unix()) })
	x.term = term.NewTerminal(struct {
		io.Reader
		io.Writer
	}{x.keys, ch}, "")
	x.term.SetSize(size80(w), size24(h))
	return x
}

// keyReader passes the keys on, one reader at a time, and ends a session
// that is not used.
type keyReader struct {
	in   chan []byte
	rest []byte
}

func newKeyReader(r io.Reader, used func()) *keyReader {
	k := &keyReader{in: make(chan []byte)}
	go func() {
		defer close(k.in)
		for {
			b := make([]byte, 1024)
			n, err := r.Read(b)
			if n > 0 {
				used()
				select {
				case k.in <- b[:n]:
				case <-time.After(sshIdle):
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return k
}

func (k *keyReader) Read(b []byte) (int, error) {
	if len(k.rest) == 0 {
		select {
		case d, ok := <-k.in:
			if !ok {
				return 0, io.EOF
			}
			k.rest = d
		case <-time.After(sshIdle):
			return 0, io.EOF
		}
	}
	n := copy(b, k.rest)
	k.rest = k.rest[n:]
	return n, nil
}

// next waits for a key or the end of a period.
func (k *keyReader) next(d time.Duration) (key byte, ok, open bool) {
	if len(k.rest) == 0 {
		select {
		case b, more := <-k.in:
			if !more {
				return 0, false, false
			}
			k.rest = b
		case <-time.After(d):
			return 0, false, true
		}
	}
	key, k.rest = k.rest[0], k.rest[1:]
	return key, true, true
}

func (s *Server) shellOf(user int64) *shell {
	for _, h := range s.Shells() {
		if h.user.ID == user {
			return h
		}
	}
	return nil
}

// Shells lists the users on SSH.
func (s *Server) Shells() []*shell {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*shell
	for h := range s.shells {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b *shell) int { return a.started.Compare(b.started) })
	return out
}

func (h *shell) print(format string, a ...any) { fmt.Fprintf(h.term, format, a...) }

func color(code, text string) string { return "\x1b[" + code + "m" + text + plainText }

// ask prints a prompt and reads a line.
func (h *shell) ask(prompt string) (string, error) {
	h.term.SetPrompt(prompt)
	defer h.term.SetPrompt("")
	l, err := h.term.ReadLine()
	return strings.TrimSpace(l), err
}

func (h *shell) run() {
	s := h.srv
	s.mu.Lock()
	s.shells[h] = true
	s.mu.Unlock()
	s.DB.LogActivity(h.user.ID, "ssh", h.ip, 0)
	defer func() {
		s.mu.Lock()
		delete(s.shells, h)
		s.mu.Unlock()
		s.DB.LogActivity(h.user.ID, "ssh-logout", h.ip, 0)
	}()
	bar := strings.Repeat("=", 40)
	h.print("%s\x1b[1;34m%s\n    Welcome to %s SSH Interface    \n%s\n%s\nWelcome, %s!\nConnected from: %s\nLogin time: %s\n\n", clearScreen, bar, s.Cfg().BBSName, bar, plainText,
		h.user.Name, h.from, h.local(store.Now()).Format("2006-01-02 15:04:05"))
	time.Sleep(time.Second)
	for {
		h.print("%s%s\n%s\n1. Live Chat\n2. Browse Conferences\n3. Browse Topics (all)\n4. SDSF (System Activity)\n5. Clock\n6. Logout\n\nNOTES: copy text files in/out with scp or sftp to this server\n\n",
			clearScreen, "\x1b[1;32m=== SSH Main Menu ===", plainText)
		l, err := h.ask("")
		if err != nil {
			return
		}
		switch l {
		case "1":
			err = h.chat()
		case "2":
			err = h.conferences()
		case "3":
			err = h.topics(nil)
		case "4":
			err = h.sdsf()
		case "5":
			err = h.clock()
		case "6":
			h.print("Goodbye!\n")
			return
		default:
			_, err = h.ask("\nInvalid choice. Press Enter to continue...")
		}
		if err != nil {
			return
		}
	}
}

func (h *shell) local(t store.Time) time.Time { return t.In(h.user.Location()) }

// wrapped breaks text into lines of at most w characters and removes what
// could control the terminal.
func wrapped(text string, w int) []string {
	text = strings.Map(func(r rune) rune {
		if r != '\n' && (r < 32 || r >= 127 && r < 160) {
			return -1
		}
		return r
	}, store.StripTags(text))
	return fold(strings.Split(text, "\n"), w)
}

// userColor gives each name one of the bright colors.
func userColor(name string) string {
	n := 0
	for _, c := range strings.ToLower(strings.TrimSuffix(name, "@")) {
		n = n*31 + int(c)
	}
	shades := []string{"213", "81", "120", "221", "209", "147", "159", "183", "215", "114"}
	return "38;5;" + shades[n%len(shades)]
}

func (h *shell) chat() error {
	room := h.srv.Chat
	seat := room.enter(store.Global, h.user, h.user.Name+"@", nil)
	stop := make(chan struct{})
	var once sync.Once
	leave := func() { once.Do(func() { close(stop); room.leave(seat) }) }
	defer leave()
	h.chatScreen()
	h.term.SetPrompt("\x1b[1;32mType your message (or /quit to exit): " + plainText)
	defer h.term.SetPrompt("")
	h.term.Write(nil)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-seat.wake:
				h.chatScreen()
				if t := room.takeNotice(seat); t != "" {
					h.print("%s", color("31", t+"\n"))
				}
			}
		}
	}()
	for {
		l, err := h.term.ReadLine()
		if err != nil {
			return err
		}
		l = strings.TrimSpace(l)
		if t, ok := h.srv.aiCommand(l, h.user); ok {
			h.print("%s", color("36", t+"\n"))
			time.Sleep(2 * time.Second)
			l = ""
		}
		asks := false
		if _, ok := question(l); ok {
			if h.srv.ai.isBlocked(h.user.ID) {
				h.print("%s", color("31", noCredits+"\n"))
				time.Sleep(2 * time.Second)
				l = ""
			}
			asks = l != ""
		}
		switch {
		case l == "":
		case l == "/quit" || l == "/exit":
			return nil
		case l == "/help":
			h.print("%s", color("1;33", "Available commands:\n/help    - Show this help\n/quit    - Exit chat\n/users   - Show online users\n/refresh - Refresh chat display\n/sdsf    - Show system activity (read-only)\n"))
			if h.srv.ai.reason() == "" {
				h.print("%s", color("1;33", "@ai <question> - Ask AI-bot\n"))
			}
			time.Sleep(3 * time.Second)
		case l == "/users":
			h.print("%s", color("1;36", "Online users:\n"))
			n := 0
			for _, st := range h.srv.Online() {
				n++
				h.print("%d. %s (last seen: %s)\n", n, st.User().Name, h.local(store.Time(st.lastInput.Load())).Format("Jan 02 15:04"))
			}
			for _, o := range h.srv.Shells() {
				n++
				h.print("%d. %s@ (last seen: %s)\n", n, o.user.Name, h.local(store.Time(o.last.Load())).Format("Jan 02 15:04"))
			}
			time.Sleep(3 * time.Second)
		case l == "/refresh":
			h.print("%s", color("32", "Display refreshed.\n"))
		case l == "/sdsf":
			h.print("%s", h.activity())
			time.Sleep(4 * time.Second)
		case strings.HasPrefix(l, "/"):
			h.print("%s", color("31", fmt.Sprintf("Unknown command: %s. Type /help for available commands.\n", l)))
			time.Sleep(time.Second)
		default:
			whole := l
			for l != "" {
				part := tn3270.Cut(l, 240)
				l = strings.TrimPrefix(l, part)
				if _, err := room.say(h.srv.DB, store.Global, h.user, part); err != nil {
					h.print("%s", color("31", failed(err)+"\n"))
					time.Sleep(time.Second)
					asks = false
					break
				}
			}
			if asks {
				if t := h.srv.ask(whole, h.user, func(t string) { room.tell(seat, t) }); t != "" {
					room.tell(seat, t)
				}
			}
			continue // the room wakes everybody in it, this user too
		}
		h.chatScreen()
	}
}

func (h *shell) chatScreen() {
	var b strings.Builder
	b.WriteString(clearScreen + "\x1b[1;36m=== General Chat ===\n" + plainText + "Commands: /help /quit /users /refresh\n----\n")
	present := h.srv.Chat.present(store.Global)
	on := map[int64]bool{}
	for _, p := range present {
		if strings.HasSuffix(p.name, "@") {
			on[p.user.ID] = true
		}
	}
	var lines []string
	var talk []store.ChatLine
	for _, l := range h.srv.Chat.history(h.srv.DB, store.Global) {
		// The lines of one answer of @ai are a paragraph here.
		if n := len(talk); n > 0 && l.Author == botName && talk[n-1].Author == botName && !h.srv.ai.startsAnswer(l.ID) {
			talk[n-1].Content += " " + l.Content
			continue
		}
		talk = append(talk, l)
	}
	for _, l := range talk {
		name := l.Author
		if on[l.UserID] {
			name += "@"
		}
		text := wrapped(l.Content, chatWidth-18)
		for i, t := range text {
			head := strings.Repeat(" ", 17)
			if i == 0 {
				head = color(userColor(name), fmt.Sprintf("[%s] %-8s:", h.local(l.Created).Format("15:04"), name))
			}
			lines = append(lines, head+" "+t)
		}
	}
	for _, l := range lines[max(0, len(lines)-16):] {
		b.WriteString(l + "\n")
	}
	b.WriteString("----Online: ")
	for i, p := range present {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(color(userColor(p.name), p.name))
		if time.Since(p.typed) < typingFor {
			b.WriteString("..")
		}
	}
	b.WriteString("\n")
	io.WriteString(h.term, b.String())
}

func (h *shell) conferences() error {
	l, err := h.srv.DB.Conferences(h.user)
	if err != nil {
		h.print("%s\n", failed(err))
		return nil
	}
	for {
		h.print("%s\x1b[1;35m=== Conferences ===\n%s", clearScreen, plainText)
		for i, c := range l {
			h.print("  %s. %s %s\n", color("36", fmt.Sprintf("%2d", i+1)), color("37", fmt.Sprintf("%-20s", tn3270.Cut(c.Name, 20))), tn3270.Cut(c.Description, 50))
		}
		v, err := h.ask("\nEnter number to browse (or /back): ")
		if err != nil {
			return err
		}
		n, _ := strconv.Atoi(v)
		switch {
		case v == "/back" || v == "/quit" || v == "":
			return nil
		case n >= 1 && n <= len(l):
			if err := h.topics(&l[n-1]); err != nil {
				return err
			}
		}
	}
}

func (h *shell) topics(conf *store.Conference) error {
	page, msg := 0, ""
	for {
		id, head := int64(0), "Forum Topics"
		if conf != nil {
			id, head = conf.ID, "Topics in "+conf.Name
		}
		l, err := h.srv.DB.Topics(h.user, id, "")
		if err != nil {
			msg = failed(err)
		}
		first, last, count := pages(len(l), sshPageTopics, &page)
		h.print("%s\x1b[1;35m=== %s ===\n%sCommands: /view [id] /new /help /quit /next /prev\n----\n", clearScreen, head, plainText)
		if len(l) == 0 {
			h.print("No accessible topics found.\n")
		} else {
			h.print("%s\n%s\n", color("1;32", "ID   Title                       Author     Conference   Posts  Views  Created"), color("32", strings.Repeat("-", 79)))
			for _, t := range l[first:last] {
				h.print("%s %s %s %s %s %s %s\n", color("36", fmt.Sprintf("%-4d", t.ID)), color("37", fmt.Sprintf("%-27s", tn3270.Ellipsis(t.Title, 27))),
					color("31", fmt.Sprintf("%-10s", t.Author)), color("35", fmt.Sprintf("%-12s", tn3270.Ellipsis(t.ConfName, 12))),
					color("33", fmt.Sprintf("%-6d", t.Posts)), color("33", fmt.Sprintf("%-6d", t.Views)), color("34", h.local(t.Created).Format("01/02")))
			}
			switch {
			case page > 0 && page < count-1:
				h.print("\n(Use /prev and /next to navigate)\n")
			case page > 0:
				h.print("\n(Use /prev to go back)\n")
			case count > 1:
				h.print("\n(Use /next for more)\n")
			}
		}
		h.print("----\n")
		if msg != "" {
			h.print("%s\n", color("31", msg))
			msg = ""
		}
		v, err := h.ask(fmt.Sprintf("Page %d | Enter command: ", page+1))
		if err != nil {
			return err
		}
		verb, arg, _ := strings.Cut(v, " ")
		switch verb {
		case "", "/refresh":
		case "/quit", "/back":
			return nil
		case "/next":
			page++
		case "/prev":
			page--
		case "/help":
			msg = "/view ID  read a topic    /new  start a topic    /next /prev  page    /quit  menu"
		case "/new":
			if err := h.newTopic(conf); err != nil {
				return err
			}
		case "/view":
			n, _ := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(arg), "#"), 10, 64)
			t, err := h.srv.DB.Topic(h.user, n)
			if err != nil {
				msg = "Topic not found"
				break
			}
			if err := h.view(t); err != nil {
				return err
			}
		default:
			msg = fmt.Sprintf("Unknown command: %s. Type /help for available commands.", v)
		}
	}
}

func (h *shell) view(t *store.Topic) error {
	h.srv.DB.Viewed(t.ID)
	l, err := h.srv.DB.Posts(t.ID)
	if err != nil {
		h.print("%s\n", failed(err))
		return nil
	}
	bar, read := strings.Repeat("=", 80), int64(0)
	h.print("%s\x1b[1;35mTopic: %s\n%sBy: %s | Conference: %s | Created: %s | Posts: %d | Views: %d\n%s\n\n", clearScreen, t.Title, plainText, t.Author, color("35", t.ConfName),
		h.local(t.Created).Format("2006-01-02 15:04"), t.Posts, t.Views+1, bar)
	for i, p := range l {
		h.print("%s\n", color("1;32", fmt.Sprintf("#%d by %s on %s:", i+1, p.Author, h.local(p.Created).Format("2006-01-02 15:04"))))
		for _, x := range wrapped(p.Content, 77) {
			h.print("  %s\n", x)
		}
		h.print("\n")
		read = p.ID
		if i%3 == 2 && i < len(l)-1 {
			v, err := h.ask(color("1;33", "--- More posts below. Press Enter to continue or 'q' to stop ---"))
			if err != nil {
				return err
			}
			if strings.EqualFold(v, "q") {
				break
			}
		}
	}
	if err := h.srv.DB.MarkTopicRead(h.user.ID, t.ID, read); err != nil {
		log.Printf("ERROR marking topic %d as read: %v", t.ID, err)
	}
	h.print("%s\nCommands: /reply /back /help\n", bar)
	for {
		v, err := h.ask("")
		if err != nil {
			return err
		}
		switch v {
		case "":
		case "/back", "/quit":
			return nil
		case "/help":
			h.print("%s", color("1;33", "Available commands:\n/back  - Return to topics list\n/reply - Reply to this topic\n/help  - Show this help\n"))
		case "/reply":
			text, err := h.text("Enter your reply")
			if err != nil {
				return err
			}
			if text == "" {
				h.print("Reply cancelled\n")
				break
			}
			if _, err := h.srv.reply(h.user, t, text); err != nil {
				h.print("%s\n", refused(err))
				break
			}
			h.print("%s\n", color("32", "Reply posted successfully!"))
		default:
			if strings.HasPrefix(v, "/") {
				h.print("%s\n", color("31", "Unknown command: "+v))
			} else {
				h.print("%s\n", color("31", "Invalid input. Use /help for available commands."))
			}
		}
	}
}

// text reads several lines, up to a line with a single period.
func (h *shell) text(what string) (string, error) {
	h.print("%s\n", color("1;36", what+". End with a period alone on a line, or /cancel:"))
	var l []string
	for n := 0; ; {
		h.term.SetPrompt("")
		v, err := h.term.ReadLine()
		if err != nil {
			return "", err
		}
		switch strings.TrimSpace(v) {
		case ".":
			return strings.TrimSpace(strings.Join(l, "\n")), nil
		case "/cancel":
			return "", nil
		}
		if n += len(v) + 1; n > 20000 {
			h.print("%s\n", color("31", "The text is full."))
			return strings.TrimSpace(strings.Join(l, "\n")), nil
		}
		l = append(l, strings.TrimRight(v, " "))
	}
}

func (h *shell) newTopic(conf *store.Conference) error {
	if conf == nil {
		l, err := h.srv.DB.Conferences(h.user)
		if err != nil || len(l) == 0 {
			h.print("No accessible conferences found\n")
			return nil
		}
		for i, c := range l {
			h.print("  %2d. %s\n", i+1, c.Name)
		}
		v, err := h.ask("Conference number (Enter cancels): ")
		if err != nil {
			return err
		}
		n, _ := strconv.Atoi(v)
		if n < 1 || n > len(l) {
			return nil
		}
		conf = &l[n-1]
	}
	name, err := h.ask("Topic title: ")
	if err != nil || name == "" {
		return err
	}
	text, err := h.text("Enter the first post")
	if err != nil || text == "" {
		return err
	}
	name = tn3270.Cut(name, 45)
	if _, err := h.srv.newTopic(h.user, conf.ID, name, text); err != nil {
		h.print("%s\n", color("31", failed(err)))
	} else {
		log.Printf("SSH new topic %s: %s", h.user.Name, name)
		h.print("%s\n", color("32", "Topic '"+name+"' created successfully!"))
	}
	_, err = h.ask("Press Enter to continue...")
	return err
}

// activity is a small SDSF.
func (h *shell) activity() string {
	s := h.srv
	r := s.perf.read()
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", color("1;37", "ACTIVITY"), color("32", fmt.Sprintf("TCB %.0f  MEM %.1fMB  CPU %.2f%%  TX/H %s  MAX %3d",
		r.m[tasks].now, r.m[memory].now, r.m[cpuLoad].now, short(s.perHour()), s.peak)))
	fmt.Fprintf(&b, "%s\n", color("34", hms(time.Since(s.Started))+" since IPL"))
	fmt.Fprintf(&b, "%s\n", color("1;36", "  USER     ACTIVITY     CPU%  LAST ACT    LOGON-ST   P-S  TO SC  LOG  TERM"))
	rule := color("36", strings.Repeat("-", 76))
	b.WriteString(rule + "\n")
	line := func(c, name, what, last string, on time.Time, model string) {
		posts, topics, n := s.counts(strings.TrimSuffix(name, "@"))
		b.WriteString(color(c, fmt.Sprintf("  %-8s %-14s %4s  %-11s %s  %4d %4d  1 %4d  %s", name, what, "0.0", last, on.In(h.user.Location()).Format("15:04:05"), posts, topics, n, model)) + "\n")
	}
	for _, st := range s.Online() {
		where := ""
		if c := st.current(); c != nil {
			where = activity(c.At())
		}
		line("37", st.User().Name, where, "-"+ago(st.lastAct()), st.Started, st.term.Model())
	}
	for _, o := range s.Shells() {
		line("37", o.user.Name+"@", "SSH", "-"+ago(time.Since(time.Unix(o.last.Load(), 0))), o.started, "")
	}
	for _, e := range s.left(time.Hour) {
		line("34", e.User, "DISC", "-"+ago(time.Since(e.Out)), e.In, "")
	}
	b.WriteString(rule + "\n")
	for _, v := range s.services {
		c := "36"
		if !v.Running() {
			c = "31"
		}
		b.WriteString("  " + color(c, fmt.Sprintf("%-10s %-10s", v.Name, v.State())) + "\n")
	}
	return b.String()
}

func (h *shell) raw(text string) { io.WriteString(h.ch, strings.ReplaceAll(text, "\n", "\r\n")) }

func (h *shell) sdsf() error {
	for {
		h.raw(clearScreen + h.activity() + "\n" + color("1;33", "Refreshing every 5 seconds - press Q to return to the main menu..."))
		k, ok, open := h.keys.next(5 * time.Second)
		if !open {
			return io.EOF
		}
		if ok && slices.Contains([]byte("qQ\r\x03\x1b"), k) {
			return nil
		}
	}
}

func (h *shell) clock() error {
	for {
		now := time.Now().In(h.user.Location())
		var b bytes.Buffer
		b.WriteString(clearScreen + color("1;36", strings.Repeat(" ", 33)+"Timezone: "+h.user.TimeZone()) + "\n\n")
		for r := range 9 {
			l := []rune(strings.Repeat(" ", 72))
			for i, c := range now.Format("150405") {
				col := []int{8, 17, 28, 37, 48, 57}[i] + 1
				copy(l[col:], []rune(digits[c-'0'][r]))
			}
			if slices.Contains([]int{2, 3, 6, 7}, r) {
				l[27], l[47] = ':', ':'
			}
			b.WriteString(color("1;33", string(l)) + "\n")
		}
		at := func(z string) string { l, _ := time.LoadLocation(z); return now.In(l).Format("15:04") }
		b.WriteString("\n" + color("32", strings.Repeat(" ", 28)+"NY: "+at("America/New_York")+"  London: "+at("Europe/London")) + "\n")
		b.WriteString(color("32", strings.Repeat(" ", 27)+"Rome: "+at("Europe/Rome")+"  Tokyo: "+at("Asia/Tokyo")) + "\n\n")
		b.WriteString(color("1;36", strings.Repeat(" ", 26)+now.Format("Monday, January 2, 2006")) + "\n\n" + color("1;33", "Press Enter to return to the main menu..."))
		h.raw(b.String())
		k, ok, open := h.keys.next(time.Until(now.Truncate(time.Second).Add(time.Second)))
		if !open {
			return io.EOF
		}
		if ok && slices.Contains([]byte("\rqQ\x03\x1b"), k) {
			return nil
		}
	}
}
