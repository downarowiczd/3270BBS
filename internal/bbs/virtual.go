package bbs

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// virtual handles the two keys that work on every screen after logon. It runs
// in the goroutine of the terminal.
func (st *Station) virtual(key tn3270.AID) {
	if key == tn3270.F24 {
		i := st.Active() % Slots
		if st.Sessions()[i] != nil {
			st.switchTo(i)
			return
		}
		st.startNext(i)
		return
	}
	msg := ""
	o := &overlay{draw: func() *tn3270.Panel { return st.virtualPanel(msg) }}
	o.key = func(r Response) bool {
		msg = ""
		switch r.Key {
		case tn3270.F23, tn3270.KeyClear, tn3270.PA1, tn3270.PA2:
			return false
		case tn3270.F24:
			st.overlay = nil
			st.virtual(tn3270.F24)
			return true
		case tn3270.F9:
			i := r.Row - 7
			if i < 0 || i >= Slots {
				msg = "Put the cursor on a session row to close it"
				return false
			}
			s := st.Sessions()[i]
			switch {
			case s == nil:
				msg = fmt.Sprintf("Session %d is not in use", i+1)
			case i+1 == st.Active():
				msg = "The active session cannot be closed; use Logoff"
			default:
				close(s.cancelled)
				s.pending = nil
				msg = fmt.Sprintf("Session %d closed", i+1)
				st.mu.Lock()
				st.slots[i] = nil
				st.mu.Unlock()
			}
			return false
		case tn3270.KeyEnter:
			v := field(r, "slot")
			if v == "" {
				return true
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > Slots {
				msg = "Type 1, 2 or 3"
				return false
			}
			if st.Sessions()[n-1] == nil {
				st.startNext(n - 1)
			} else {
				st.mu.Lock()
				st.active = n - 1
				st.mu.Unlock()
			}
		}
		return true
	}
	st.overlay = o
	st.repaint()
}

func (st *Station) startNext(i int) {
	st.start(i, func(s *Session) {
		s.greeting = fmt.Sprintf("Virtual Session Nr. %d started. F23=Session list  F24=Next session", i+1)
		s.mainMenu()
	})
}

func (st *Station) virtualPanel(msg string) *tn3270.Panel {
	p := st.panel()
	p.Text(0, 33, white, "Virtual Sessions")
	p.Text(0, 71, blue, st.now().Format("15:04:05"))
	started := st.Started
	loc := time.UTC
	if u := st.User(); u != nil {
		loc = u.Location()
	}
	p.Text(2, 1, green, "Logon time . . . . :").Text(2, 22, white, started.In(loc).Format("2006-01-02 15:04:05 MST"))
	p.Text(3, 1, green, "Logged on for  . . :").Text(3, 22, white, lasting(time.Since(started)))
	p.Text(4, 1, green, "Online users . . . :").Text(4, 22, white, strconv.Itoa(len(st.srv.Online())))
	for _, h := range []struct {
		col  int
		text string
	}{{1, "SLOT"}, {7, "STATUS"}, {19, "SCREEN"}, {37, "STARTED"}, {56, "TIME IN SESSION"}} {
		p.Text(6, h.col, turquoise, h.text)
	}
	for i, s := range st.Sessions() {
		c, f := white, []string{"Empty", "Not in use", "-", "-"}
		if s != nil {
			c, f = turquoise, []string{"Background", screenName(s.At()), s.started.In(loc).Format("2006-01-02 15:04"), lasting(time.Since(s.started))}
			if i+1 == st.Active() {
				c, f[0] = yellow, "Active"
			}
		}
		p.Text(7+i, 2, c, strconv.Itoa(i+1)).Text(7+i, 7, c, f[0]).Text(7+i, 19, c, tn3270.Cut(f[1], 17)).
			Text(7+i, 37, c, f[2]).Text(7+i, 56, c, f[3])
	}
	p.Text(11, 1, green, "Session ===>")
	input(p, "slot", 11, 15, 1, "", red)
	p.Text(13, 1, white, "Type 1-3 to switch, blank Enter returns to "+screenName(st.current().At()))
	if msg != "" {
		p.Text(-2, 1, red, msg)
	}
	keys(p, blue, "Enter=Switch/Return  F3=Return  F9=Close  F23=Refresh  F24=Next session")
	return p.CursorTo("slot")
}

// lasting formats a duration in words of one or two units.
func lasting(d time.Duration) string {
	m := int(d.Minutes())
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d sec", int(d.Seconds()))
	case m < 60:
		return fmt.Sprintf("%d min", m)
	case m < 1440:
		return fmt.Sprintf("%dh %02dm", m/60, m%60)
	}
	return fmt.Sprintf("%dd %dh", m/1440, m%1440/60)
}

// screenName turns the name a screen is recorded under into words.
func screenName(at string) string {
	if n := screenNames[at]; n != "" {
		return n
	}
	w := strings.Fields(strings.ReplaceAll(at, "_", " "))
	for i := range w {
		w[i] = strings.ToUpper(w[i][:1]) + w[i][1:]
	}
	return strings.Join(w, " ")
}
