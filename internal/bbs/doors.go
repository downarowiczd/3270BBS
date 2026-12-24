package bbs

import (
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// doors connects the user to another host.
func (s *Session) doors() {
	msg := ""
	for !s.leave {
		s.at("doors")
		// The list is read each time, so that hosts can be added without an IPL.
		hosts := s.srv.Cfg().Remotes
		if c, err := config.Load(s.srv.Cfg().Path); err == nil {
			hosts = c.Remotes
		}
		v := s.srv.Service("PROX3270")
		switch {
		case !v.Running():
			s.menu.msg = "The proxy service is not running"
			return
		case len(hosts) == 0:
			s.menu.msg = "No remote hosts configured in 3270bbs.cnf"
			return
		}
		p := s.panel()
		hosts = hosts[:min(len(hosts), p.Rows-9)]
		p.Text(0, 23, white, "Remote Host Selection")
		p.Text(1, 1, white, "Option ===>")
		input(p, "cmd", 1, 13, 2, "", red)
		p.Text(3, 1, green, "Select a remote host to connect to:")
		for i, h := range hosts {
			p.Text(5+i, 2, white, fmt.Sprintf("%2d", i+1)).Text(5+i, 5, turquoise, tn3270.Cut(h.Name, 15)).Text(5+i, 21, green, tn3270.Cut(h.Description, 57))
		}
		p.Text(-3, 1, red, msg)
		p.Text(-4, 4, white, "Press PA3 key from remote host to return here. Wait about 6 seconds.", reverse)
		p.Text(-1, 2, blue, "F3=Return")
		r := s.Show(p.CursorTo("cmd"))
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
			continue
		case tn3270.F3:
			return
		}
		cmd := field(r, "cmd")
		if cmd == "" {
			continue
		}
		n, _ := strconv.Atoi(cmd)
		if n < 1 || n > len(hosts) {
			msg = "Invalid option. Please try again."
			continue
		}
		msg = s.door(v, hosts[n-1])
	}
}

func (s *Session) door(v *Service, h config.Remote) string {
	addr := net.JoinHostPort(h.Addr, h.Port)
	log.Printf("PROX3270 %s to %s (%s)", s.User().Name, h.Name, addr)
	v.Good.Add(1)
	v.Conns.Add(1)
	v.Last.Store(time.Now().Unix())
	defer v.Conns.Add(-1)
	err := s.Takeover(func(t *tn3270.Term) error {
		return t.Proxy(addr, func() { s.lastInput.Store(time.Now().Unix()) })
	})
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		v.Bad.Add(1)
		log.Printf("PROX3270 %s: %v", h.Name, err)
		return "Could not connect to " + h.Name
	}
	return ""
}
