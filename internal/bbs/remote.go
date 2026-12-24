package bbs

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"

	"github.com/downarowiczd/3270BBS/internal/remote"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	remotePerUser = 3 // connections to other computers at the same time
	remoteLimit   = 32
)

// outbound counts the connections of the users to other computers.
type outbound struct {
	mu    sync.Mutex
	users map[int64]int
	total int
}

func (o *outbound) take(user int64) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.users[user] >= remotePerUser:
		return "TOO MANY OPEN CONNECTIONS - DISCONNECT ONE FIRST"
	case o.total >= remoteLimit:
		return "SYSTEM CONNECTION LIMIT REACHED - TRY LATER"
	}
	if o.users == nil {
		o.users = map[int64]int{}
	}
	o.users[user]++
	o.total++
	return ""
}

func (o *outbound) release(user int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.users[user]--; o.users[user] <= 0 {
		delete(o.users, user)
	}
	o.total--
}

// remoteLogin runs the TELNET and SSH commands. It returns the line that the
// command leaves behind.
func (s *Session) remoteLogin(proto, args string) string {
	f := strings.Fields(args)
	usage := map[string]string{"SSH": "USAGE: SSH [USER@]HOST [PORT]", "TELNET": "USAGE: TELNET HOST [PORT]"}[proto]
	if len(f) == 0 || len(f) > 2 {
		return usage
	}
	host, user, port := f[0], "", map[string]int{"SSH": 22, "TELNET": 23}[proto]
	if i := strings.LastIndexByte(host, '@'); i >= 0 && proto == "SSH" {
		user, host = host[:i], host[i+1:]
		if !remote.ValidUser(user) {
			return "SSH: INVALID USER NAME"
		}
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if !remote.ValidHost(host) {
		return proto + ": INVALID HOST NAME"
	}
	if len(f) == 2 {
		n, ok := remote.Port(f[1])
		if !ok {
			return proto + ": INVALID PORT " + f[1]
		}
		port = n
	}
	u := s.User()
	if why := s.srv.outbound.take(u.ID); why != "" {
		return proto + ": " + why
	}
	defer s.srv.outbound.release(u.ID)
	note := func(outcome string) { log.Printf("%s %s: %s %s", proto, u.Name, remote.Target(host, port), outcome) }
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	rows := s.panel().Rows - 2
	var c *remote.Session
	var err error
	if proto == "SSH" {
		c, err = remote.SSH(ctx, user, host, port, rows, u.Admin.On())
	} else {
		c, err = remote.Telnet(ctx, host, port, rows, u.Admin.On())
	}
	if err != nil {
		if errors.Is(err, remote.ErrNotAllowed) {
			note("refused: destination not allowed")
			return proto + ": DESTINATION NOT ALLOWED"
		}
		note("failed: " + strings.ToLower(remote.Reason(err)))
		return proto + ": CANNOT CONNECT TO " + remote.Target(host, port) + " - " + remote.Reason(err)
	}
	c.Log = note
	if proto == "TELNET" {
		note("connected")
	}
	defer c.Close("DISCONNECTED FROM " + host)
	return s.remoteScreen(c, proto, user, host, port)
}

func (s *Session) remoteScreen(c *remote.Session, proto, user, host string, port int) string {
	s.at(strings.ToLower(proto))
	defer s.at("tso")
	head := proto + " "
	if user != "" {
		head += user + "@"
	}
	head += remote.Target(host, port)
	stopped, hint := false, ""
	for {
		if why, over := c.Closed(); over {
			return why
		}
		p := s.panel()
		p.Attention = true
		if stopped {
			if hint == "" {
				hint = "DISC=Disconnect  TERM=Send TERM setup  Enter/PA3=Resume  PA2=Ctrl-C"
			}
			p.Text(0, 1, yellow, hint)
		} else {
			p.Text(0, 1, turquoise, tn3270.Ellipsis(head, 55)).Text(0, 58, turquoise, "PA2=Ctrl-C  PA3=Break")
		}
		lines, hidden := c.View(p.Rows - 2)
		for i, l := range lines {
			p.Text(1+i, 0, green, tn3270.Cut(l, p.Cols-1))
		}
		switch {
		case stopped:
			p.Text(-1, 0, white, "BREAK>")
			p.Field("line", -1, 7, p.Cols-8, "", white)
		case hidden:
			secret(p, "line", -1, 0, p.Cols-1)
		default:
			p.Field("line", -1, 0, p.Cols-1, "", green)
		}
		r, tick := s.ShowFor(p.CursorTo("line"), 0, c.Wake())
		if tick {
			continue
		}
		line := strings.TrimRight(r.Values["line"], " ")
		if hidden {
			line = r.Values["line"]
		}
		switch r.Key {
		case tn3270.PA2:
			c.Interrupt()
			stopped, hint = false, ""
		case tn3270.PA3:
			stopped, hint = !stopped, ""
		case tn3270.KeyEnter:
			if !stopped {
				c.Send(line)
				continue
			}
			switch strings.ToUpper(strings.TrimSpace(line)) {
			case "DISC":
				return "DISCONNECTED FROM " + host
			case "TERM":
				c.Setup()
				stopped, hint = false, ""
			case "":
				stopped, hint = false, ""
			default:
				hint = "Type DISC to disconnect, TERM for the TERM setup, Enter to resume"
			}
		}
	}
}
