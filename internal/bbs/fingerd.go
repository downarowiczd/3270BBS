package bbs

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
)

func (s *Server) openFinger(ports []int) (func(), error) {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", ports[0]))
	if err != nil {
		return nil, portError(ports[0], err)
	}
	log.Printf("Finger daemon listening on port %d", ports[0])
	v := s.Service("FINGERD")
	return s.serve(v, l, 3, func(c net.Conn) {
		c.SetDeadline(time.Now().Add(10 * time.Second))
		q, err := bufio.NewReader(io.LimitReader(c, 256)).ReadString('\n')
		if err != nil {
			v.Bad.Add(1)
			return
		}
		v.Good.Add(1)
		q = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(q), "/W"), "/w"))
		if strings.Contains(q, "@") {
			return // this host does not ask others
		}
		io.WriteString(c, strings.ReplaceAll(s.finger(q), "\n", "\r\n"))
	}), nil
}

// finger answers a query. The answer for a user without a FINGER note is the
// same as for a name that does not exist, so that names cannot be guessed.
func (s *Server) finger(name string) string {
	if u, err := s.DB.UserByName(name); name != "" && err == nil && !u.Closed.On() && !u.System() {
		if n, err := s.DB.NoteBySubject(u.ID, "FINGER"); err == nil {
			s.views.Store(n.ID, store.Now())
			return strings.TrimRight(store.StripTags(n.Content), "\n") + "\n\n" + s.whereabouts(u)
		}
	}
	bbs := s.Cfg().BBSName
	line := "+" + strings.Repeat("-", len(bbs)+2) + "+"
	up := time.Since(s.Started)
	return fmt.Sprintf("\n%s\n| %s |\n%s\n\nSystem Time:  %s\nUptime:       %dD %02dH:%02dM\nOnline Users: %d\n\n\n", line, bbs, line,
		time.Now().Format("02-Jan-2006 15:04:05 MST"), int(up.Hours())/24, int(up.Hours())%24, int(up.Minutes())%60, len(s.Online()))
}

// whereabouts is the line about a user who is online.
func (s *Server) whereabouts(u *store.User) string {
	where, since := "", time.Duration(0)
	if st := s.StationOf(u.ID); st != nil {
		if c := st.current(); c != nil {
			where = activity(c.At())
		}
		since = st.lastAct()
	} else if h := s.shellOf(u.ID); h != nil {
		where, since = "SSH", time.Since(time.Unix(h.last.Load(), 0))
	} else {
		return ""
	}
	when := "just now"
	if since >= time.Hour {
		when = plural(int(since.Hours()), "hour") + " ago"
	} else if since >= time.Minute {
		when = plural(int(since.Minutes()), "minute") + " ago"
	}
	return fmt.Sprintf("\nONLINE - %s (%s)\n", where, when)
}
