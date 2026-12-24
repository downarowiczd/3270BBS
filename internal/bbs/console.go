package bbs

import (
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// consoleArea is the output of a console command in the command area. Lines that
// belong to the header are repeated in every frame.
type consoleArea struct {
	command string
	header  []string // the first one holds the word FRAME
	lines   []string
	frame   int
}

func stamp(t time.Time) string { return t.Format("15.04.05 06.002") }

// consoleLine turns a line of the log into one of the operator console.
func consoleLine(l string) string {
	if len(l) > 17 {
		l = l[17:]
	}
	if t, ok := strings.CutPrefix(l, "TSU CONSOLE -"); ok {
		return "  -" + t
	}
	p := "IEE192W"
	switch {
	case strings.Contains(l, "HTTP"):
		p = "HTTPSRVI"
	case strings.Contains(l, "FTP"):
		p = "FTPDSRVI"
	case strings.HasPrefix(l, "TSU"):
		p = "TSUSRVI"
	}
	return "  - " + p + " " + l
}

// console is the MVS operator console.
func (s *Session) console() {
	s.at("console")
	area, area2, msg := 12, false, ""
	var d *consoleArea
	say := func(f string, a ...any) { log.Printf("TSU CONSOLE "+f, a...) }
	for {
		p := s.panel()
		top := area + p.Rows - 24
		if area2 {
			top = p.Rows - 4
		}
		top = min(max(top, 0), p.Rows-4)
		size := p.Rows - 4 - top
		l := s.srv.Log.Lines()
		l = l[max(0, len(l)-top):]
		for i, t := range l {
			p.Text(i, 1, blue, tn3270.Cut(consoleLine(t), 78))
		}
		frames := 1
		if d != nil && size > 0 {
			body := max(1, size-len(d.header))
			if len(d.header) == 0 && len(d.lines) > size {
				body = max(1, size-1)
			}
			frames = max(1, (len(d.lines)+body-1)/body)
			d.frame = min(d.frame, frames-1)
			row := top
			for i, h := range d.header {
				if i == 0 {
					f := "LAST"
					if d.frame < frames-1 {
						f = fmt.Sprintf("%-4d", d.frame+1)
					}
					h = strings.Replace(h, "FRAME LAST", "FRAME "+f, 1)
				}
				p.Text(row, 1, blue, h)
				row++
			}
			for _, t := range d.lines[d.frame*body : min(len(d.lines), (d.frame+1)*body)] {
				p.Text(row, 1, blue, t)
				row++
			}
			if len(d.header) == 0 && d.frame < frames-1 {
				p.Text(row, 1, blue, fmt.Sprintf(" FRAME %d OF %d - K D,F FOR NEXT FRAME", d.frame+1, frames))
			}
		}
		p.Text(-4, 1, blue, "  IEE152I     ENTER     CANCEL     D C,K")
		p.Field("cmd", p.Rows-3, 4, 74, "", green)
		p.Text(-2, 1, red, msg)
		p.Text(-1, 3, white, "IEE163I MODE= RD")
		r, tick := s.ShowFor(p.CursorTo("cmd"), 3*time.Second, nil)
		if tick {
			continue
		}
		msg = ""
		if r.Key == tn3270.F3 {
			return
		}
		c := strings.ToUpper(strings.Join(strings.Fields(field(r, "cmd")), " "))
		if r.Key != tn3270.KeyEnter || c == "" {
			continue
		}
		if c == "EXIT" || c == "END" || c == "LOGOFF" {
			return
		}
		log.Printf("TSU CONSOLE -           %s", c)
		verb, arg, _ := strings.Cut(c, " ")
		admin := s.User().Admin.On()
		switch {
		case c == "K" || c == "CANCEL":
			d = nil
		case c == "K D,F" && d != nil:
			d.frame = (d.frame + 1) % frames
		case c == "K D,U" && d != nil:
			d = s.consoleDisplay(d.command, func(string, ...any) {})
		case strings.HasPrefix(c, "K A,"):
			if arg == "A,NONE" {
				area2 = true
			} else if n, err := strconv.Atoi(arg[2:]); err == nil && n >= 0 && n <= 39 {
				area, area2 = min(n, 19), false
			} else {
				msg = "K A,nn needs a row from 0 to 39"
			}
		case admin && slices.Contains([]string{"S", "START", "P", "STOP"}, verb) && arg != "":
			if !slices.Contains([]string{"FTPD", "HTTPD", "PROX3270", "TN3270D", "TN3270TS"}, arg) {
				say("IEE163I INVALID SERVICE: %s", arg)
				break
			}
			start, state := verb[0] == 'S' && verb != "STOP", "STOPPED"
			if start {
				state = "STARTED"
			}
			if err := s.srv.control(s.srv.Service(arg), start, s.User().Name); err != nil {
				say("IEE163I %s: %v", arg, err)
			} else {
				say("IEE163I %s SERVER %s", arg, state)
			}
		case admin && c == "$PJES2,TERM":
			if s.srv.stopping.Load() {
				say("IEE163I %s", pending)
				break
			}
			say("$HASP607 JES2 NOT DORMANT -- MEMBER DRAINING, RC=04")
			say("$HASP099 ALL AVAILABLE FUNCTIONS COMPLETE")
			say("$HASP085 JES2 TERMINATION COMPLETE IN 30 SECONDS")
			s.srv.Shutdown(0, 30*time.Second, "The system is being shut down for maintenance in 30 seconds.", s.User())
		default:
			x := s.consoleDisplay(c, say)
			if x == nil {
				say("IEE305I %-5s COMMAND INVALID", tn3270.Cut(verb, 8))
				break
			}
			if x.header != nil || x.lines != nil {
				d = x
			}
		}
	}
}

// consoleDisplay carries out a display command. It returns nil for a command
// it does not know, and an empty display if the answer went to the log only.
func (s *Session) consoleDisplay(c string, say func(string, ...any)) *consoleArea {
	now := time.Now()
	d := &consoleArea{command: c}
	two := func(w int, l []string) {
		for i := 0; i < len(l); i += 2 {
			t := tn3270.Fit(l[i], w)
			if i+1 < len(l) {
				t += l[i+1]
			}
			d.lines = append(d.lines, strings.TrimRight(t, " "))
		}
	}
	listing := false
	switch c {
	case "D A,L", "D A", "DISPLAY A", "DISPLAY A,L":
		var jobs, users []string
		for _, v := range s.srv.services {
			if v.Running() {
				jobs = append(jobs, fmt.Sprintf(" %-8s %-8s IEFPROC  NSW  S", v.Name, v.Name))
			}
		}
		on := s.srv.Online()
		for _, st := range on {
			via := map[string]string{"TLS": "3270S", "SSH": "SSH"}[st.Via]
			if via == "" {
				via = "3270"
			}
			users = append(users, fmt.Sprintf(" %-12s OWT  %s", strings.ToUpper(st.User().Name), via))
		}
		d.header = []string{"  IEE104I " + stamp(now) + " ACTIVITY     FRAME LAST         F      E     1A",
			"  JOBS     M/S    TS USERS    SYSAS    INITS   ACTIVE/MAX VTAM   OAS",
			fmt.Sprintf(" 00000    %05d    %05d      00000    00000    00000/00000       00000", len(jobs), len(on))}
		two(39, jobs)
		two(39, users)
		listing = true
	case "D SVC", "DISPLAY SVC":
		d.header = []string{"  IEE104I " + stamp(now) + " SERVICES     FRAME LAST         F      E     1A",
			"   SVC      STATE CONN     SVC      STATE CONN     SVC      STATE CONN"}
		line := ""
		for i, v := range s.srv.services {
			state := "STOP"
			if v.Running() {
				state = "RUN"
			}
			line += fmt.Sprintf("  %-8s %-4s %05d   ", v.Name, state, v.Conns.Load())
			if i%3 == 2 {
				d.lines = append(d.lines, " "+strings.TrimRight(line, " "))
				line = ""
			}
		}
		listing = true
	case "D TS,L", "D TS", "DISPLAY TS":
		for _, st := range s.srv.Online() {
			where := ""
			if x := st.current(); x != nil {
				where = activity(x.At())
			}
			d.lines = append(d.lines, fmt.Sprintf(" %-8s %-10s %s", strings.ToUpper(st.User().Name), where, st.Started.Format("15:04:05")))
		}
		d.lines = append([]string{"  IEE104I " + stamp(now) + " TS USERS     ACTIVITY     LAST LOGIN"}, d.lines...)
	case "D U,ALL", "D U", "DISPLAY USERS":
		on := s.srv.Online()
		d.lines = []string{"IEE114I USERID    JOBNAME  JOBID    STEP     PROC     REAL", fmt.Sprintf("        ACTIVE USERS: %d", len(on))}
		for i, st := range on {
			d.lines = append(d.lines, fmt.Sprintf("        %-8s TSU      STC%05d STEP1    IEFPROC  00000K", strings.ToUpper(st.User().Name), i+1))
		}
	case "D T", "D TIME", "DISPLAY TIME":
		say("IEE136I LOCAL: TIME=%s DATE=%s  GMT: TIME=%s DATE=%s", now.Format("15.04.05"), now.Format("06.002"), now.UTC().Format("15.04.05"), now.UTC().Format("06.002"))
	case "D M", "DISPLAY M":
		r := s.srv.perf.read()
		say("IEE174I %s DISPLAY M", now.Format("15.04.05"))
		say("STORAGE IN USE: %.1f MB  RANGE: %.1f - %.1f MB", r.m[memory].now, r.m[memory].low, r.m[memory].high)
		say("PROCESSOR: %.1f PERCENT ONLINE", r.m[cpuLoad].now)
	case "D IPLINFO", "DISPLAY IPLINFO":
		host, _ := os.Hostname()
		say("IEE101I IPL START TIME: %s DATE: %s", s.srv.Started.Format("15.04.05"), s.srv.Started.Format("06.002"))
		say("IEE102I HOSTNAME: %s", host)
	case "D NETSTAT", "DISPLAY NETSTAT":
		host, _ := os.Hostname()
		say("IEE136I NETSTAT - HOST: %s", host)
		for _, v := range s.srv.services {
			if v.Running() && len(v.Ports) > 0 {
				ports := v.Ports
				if _, err := s.srv.certificate(); v.Name == "HTTPD" && err != nil {
					ports = ports[:1]
				}
				say("%-8s PORT %-24s CONNECTIONS %d", v.Name, portList(ports), v.Conns.Load())
			}
		}
	case "D C,K", "D C", "DISPLAY CONSOLES":
		say("IEE163I CONSOLES")
		d.lines = []string{"IEE163I CONSOLES", "        ID=01,NAME=CONSOLE,AUTH=MASTER,ROUTCDE=ALL,AREA=A", "        HARDCOPY NAME=HARDCOPY"}
	case "$DA":
		on := s.srv.Online()
		if len(on) == 0 {
			say("$HASP612 NO ACTIVE JOBS")
		}
		for i, st := range on {
			say("$HASP890 JOB(%s) TSU%05d EXECUTING", strings.ToUpper(st.User().Name), i+1)
		}
	case "HELP", "?":
		say("IEE163I AVAILABLE COMMANDS:")
		d.lines = []string{"IEE163I AVAILABLE COMMANDS:", "        D A,L     - DISPLAY ACTIVITY      K D,F     - NEXT FRAME", "        D TS,L    - DISPLAY TS USERS      K D,U     - UPDATE DISPLAY",
			"        D T       - DISPLAY TIME          D SVC     - DISPLAY SERVICES", "        D U,ALL   - DISPLAY USERS         D C,K     - DISPLAY CONSOLES",
			"        D M       - DISPLAY STORAGE       D IPLINFO - DISPLAY IPL TIME", "        D NETSTAT - DISPLAY NETWORK       $DA       - ACTIVE JOBS",
			"        K         - CLEAR THE AREA        K A,NN    - MOVE THE AREA"}
	default:
		return nil
	}
	if listing {
		for _, l := range append(slices.Clone(d.header), d.lines...) {
			log.Print(l)
		}
	}
	return d
}
