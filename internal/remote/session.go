package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Session is a connection to another computer that is used line by line.
type Session struct {
	mu     sync.Mutex
	buf    *Buffer
	rows   int
	out    chan []byte
	wake   chan struct{}
	done   chan struct{}
	once   sync.Once
	closer []io.Closer
	why    string // the connection has ended
	auto   bool   // send the setup command at the first shell prompt after the login
	sent   int    // lines
	hide   bool   // a question whose answer must not be shown
	answer chan string
	target string
	User   string // of SSH
	Log    func(outcome string)
}

// Setup makes a Unix shell fit for a terminal like this one.
func (s *Session) setup() string { return fmt.Sprintf("export TERM=dumb; stty cols %d", s.buf.width) }

const cols = 79

func newSession(target string, rows int) *Session {
	return &Session{buf: NewBuffer(cols), rows: rows, target: target, out: make(chan []byte, 64), wake: make(chan struct{}, 1), done: make(chan struct{}), Log: func(string) {}}
}

// Wake tells that there is something new to show.
func (s *Session) Wake() <-chan struct{} { return s.wake }

func (s *Session) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Close ends the connection.
func (s *Session) Close(why string) {
	s.once.Do(func() {
		s.mu.Lock()
		s.why = why
		l := s.closer
		s.closer = nil
		close(s.done)
		s.mu.Unlock()
		for i := len(l) - 1; i >= 0; i-- {
			l[i].Close()
		}
		s.notify()
	})
}

// Closed returns the reason after the connection has ended.
func (s *Session) Closed() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.why, s.why != ""
}

func (s *Session) closing(c io.Closer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.why != "" {
		c.Close()
		return false
	}
	s.closer = append(s.closer, c)
	return true
}

func (s *Session) ended() string { return "CONNECTION TO " + s.target + " CLOSED" }

// guard keeps an error in the code of a session away from the BBS.
func (s *Session) guard(f func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.Log(fmt.Sprintf("failed: %v", r))
				s.Close("INTERNAL ERROR - CONNECTION CLOSED")
			}
		}()
		f()
	}()
}

// View returns the last n lines of output, and if the input must be hidden.
func (s *Session) View(n int) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hidden := s.hide
	if s.answer == nil {
		hidden = passwordPrompt(s.buf.Line())
	}
	return s.buf.Tail(n), hidden
}

func passwordPrompt(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	if !strings.HasSuffix(s, ":") {
		return false
	}
	return strings.Contains(s, "password") || strings.Contains(s, "passphrase") || strings.Contains(s, "passcode") || strings.HasSuffix(s, "pin:")
}

func shellPrompt(s string) bool {
	s = strings.TrimRight(s, " ")
	return s != "" && strings.ContainsRune("#$%>", rune(s[len(s)-1]))
}

// write shows text that comes from the BBS.
func (s *Session) write(format string, args ...any) {
	s.mu.Lock()
	fmt.Fprintf(s.buf, format, args...)
	s.mu.Unlock()
	s.notify()
}

// output takes what the other computer has sent.
func (s *Session) output(p []byte) {
	s.mu.Lock()
	s.buf.Write(p)
	ready := s.auto && s.sent >= 2 && shellPrompt(s.buf.Line())
	s.mu.Unlock()
	s.notify()
	if ready {
		// More may follow; the prompt is the last thing that comes.
		time.AfterFunc(500*time.Millisecond, func() {
			s.mu.Lock()
			ready := s.auto && shellPrompt(s.buf.Line())
			if ready {
				s.auto = false
			}
			s.mu.Unlock()
			if ready {
				s.Setup()
			}
		})
	}
}

// Setup sends the command that prepares the shell on the other computer.
func (s *Session) Setup() { s.queue([]byte(s.setup() + "\r")) }

// Interrupt sends Ctrl+C.
func (s *Session) Interrupt() {
	s.mu.Lock()
	asking := s.answer != nil
	s.mu.Unlock()
	if asking {
		s.Close("CANCELLED")
		return
	}
	s.queue([]byte{3})
}

func (s *Session) queue(p []byte) {
	select {
	case s.out <- p:
	default:
		s.write("\n*** REMOTE IS NOT READING - INPUT DROPPED ***\n")
	}
}

// Send sends a line that the user has typed.
func (s *Session) Send(line string) {
	s.mu.Lock()
	ch := s.answer
	hide := s.hide
	s.answer, s.hide = nil, false
	s.sent++
	s.mu.Unlock()
	if ch == nil {
		s.queue([]byte(line + "\r"))
		return
	}
	if hide {
		s.write("\n")
	} else {
		s.write("%s\n", line)
	}
	ch <- line
}

// ask puts a question to the user.
func (s *Session) ask(question string, hide bool, limit time.Duration) (string, error) {
	ch := make(chan string, 1)
	s.mu.Lock()
	s.answer, s.hide = ch, hide
	fmt.Fprint(s.buf, question)
	s.mu.Unlock()
	s.notify()
	select {
	case t := <-ch:
		return t, nil
	case <-s.done:
		return "", net.ErrClosed
	case <-time.After(limit):
		return "", context.DeadlineExceeded
	}
}

func (s *Session) writer(w io.Writer, encode func([]byte) []byte, deadline func()) {
	for {
		select {
		case p := <-s.out:
			deadline()
			if _, err := w.Write(encode(p)); err != nil {
				s.Close(s.ended())
				return
			}
		case <-s.done:
			return
		}
	}
}

// Telnet connects with the TELNET protocol.
func Telnet(ctx context.Context, host string, port, rows int, admin bool) (*Session, error) {
	conn, addr, err := Dial(ctx, host, port, admin)
	if err != nil {
		return nil, err
	}
	s := newSession(host, rows)
	s.auto = true
	s.closing(conn)
	s.write("CONNECTED TO %s (%s) PORT %d\n", host, addr, port)
	t := &telnet{rows: rows}
	s.guard(func() {
		s.writer(conn, func(p []byte) []byte {
			p = bytes.ReplaceAll(p, []byte{iac}, []byte{iac, iac})
			return bytes.ReplaceAll(p, []byte{'\r'}, []byte("\r\n"))
		}, func() { conn.SetWriteDeadline(time.Now().Add(30 * time.Second)) })
	})
	s.guard(func() {
		p := make([]byte, 4096)
		for {
			n, err := conn.Read(p)
			text, reply := t.feed(p[:n])
			if len(reply) > 0 {
				conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
				conn.Write(reply)
			}
			if len(text) > 0 {
				s.output(text)
			}
			if err != nil {
				s.Close(s.ended())
				return
			}
		}
	})
	return s, nil
}

const loginTime = 2 * time.Minute

// SSH connects with the SSH protocol. The questions for the user name and
// the password appear on the terminal.
func SSH(ctx context.Context, user, host string, port, rows int, admin bool) (*Session, error) {
	conn, addr, err := Dial(ctx, host, port, admin)
	if err != nil {
		return nil, err
	}
	s := newSession(host, rows)
	s.User = user
	s.closing(conn)
	s.write("CONNECTED TO %s (%s) PORT %d\n", host, addr, port)
	s.guard(func() { s.ssh(conn, host, port) })
	return s, nil
}

// ValidUser checks the user name for SSH.
func ValidUser(name string) bool {
	return name != "" && len(name) <= 64 && !strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune(`!@:/\"'`, r) })
}

func (s *Session) ssh(conn net.Conn, host string, port int) {
	fail := func(why, outcome string) {
		s.Log("failed: " + outcome)
		s.Close(why)
	}
	if s.User == "" {
		name, err := s.ask("login as: ", false, loginTime)
		if name = strings.TrimSpace(name); err != nil {
			fail("SSH: LOGIN TIMED OUT", "login timed out")
			return
		} else if !ValidUser(name) {
			fail("SSH: INVALID USER NAME", "invalid user name")
			return
		}
		s.mu.Lock()
		s.User = name
		s.mu.Unlock()
	}
	late, shook := false, false
	ask := func(q string, hide bool) (string, error) {
		conn.SetDeadline(time.Time{})
		a, err := s.ask(q, hide, loginTime)
		late = errors.Is(err, context.DeadlineExceeded)
		conn.SetDeadline(time.Now().Add(30 * time.Second))
		return a, err
	}
	conf := &ssh.ClientConfig{
		User:          s.User,
		ClientVersion: "SSH-2.0-3270BBS",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			shook = true
			s.write("HOST KEY %s %s\n", key.Type(), ssh.FingerprintSHA256(key))
			return nil
		},
		Auth: []ssh.AuthMethod{
			ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
				return ask(s.User+"@"+host+"'s password: ", true)
			}), 3),
			ssh.RetryableAuthMethod(ssh.KeyboardInteractive(func(_, note string, questions []string, echo []bool) ([]string, error) {
				if note != "" {
					s.write("%s\n", note)
				}
				var l []string
				for i, q := range questions {
					a, err := ask(q, !echo[i])
					if err != nil {
						return nil, err
					}
					l = append(l, a)
				}
				return l, nil
			}), 3),
		},
	}
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, Target(host, port), conf)
	if err != nil {
		target := strings.TrimPrefix(Target(host, port), " ")
		switch {
		case late:
			fail("SSH: LOGIN TIMED OUT", "login timed out")
		case shook && strings.Contains(err.Error(), "unable to authenticate"):
			fail("SSH: AUTHENTICATION FAILED FOR "+s.User+"@"+host, "authentication failed")
		case Reason(err) == "CONNECTION TIMED OUT":
			fail("SSH: CANNOT CONNECT TO "+target+" - SSH HANDSHAKE TIMED OUT", "handshake timed out")
		default:
			fail("SSH: CANNOT CONNECT TO "+target+" - SSH HANDSHAKE FAILED", "ssh handshake failed")
		}
		return
	}
	conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	s.closing(client)
	target := "SSH: CANNOT CONNECT TO " + Target(host, port) + " - "
	x, err := client.NewSession()
	if err != nil {
		fail(target+"SESSION REFUSED", "no session")
		return
	}
	in, _ := x.StdinPipe()
	x.Stdout, x.Stderr = writerFunc(s.output), writerFunc(s.output)
	if x.RequestPty("dumb", s.rows, cols, ssh.TerminalModes{}) != nil {
		fail(target+"PTY REFUSED", "pty refused")
		return
	}
	if x.Shell() != nil {
		fail(target+"SHELL REFUSED", "shell refused")
		return
	}
	s.Log("connected")
	s.guard(func() { s.writer(in, func(p []byte) []byte { return p }, func() {}) })
	x.Wait()
	// The last output may still be on its way to the screen.
	time.Sleep(50 * time.Millisecond)
	s.Close(s.ended())
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }
