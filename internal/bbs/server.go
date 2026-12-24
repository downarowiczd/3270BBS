// Package bbs is the bulletin board: its screens and the servers around them.
package bbs

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/federated"
	"github.com/downarowiczd/3270BBS/internal/market"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// Version is the release; Build is the date of the build.
const Version = "4.4.3"

// FullVersion is what -version prints. The rebuild continues the numbering of
// the last binary it was made from, 4.4.3.9.
const FullVersion = "4.4.3.10"

var Build = ""

// ExitREIPL is the exit code that asks start_bbs.bash for a restart.
const ExitREIPL = 42

// Server is one running BBS.
type Server struct {
	DB      *store.DB
	Started time.Time

	cfg atomic.Pointer[config.Config]

	mu       sync.Mutex
	stations map[*Station]bool
	shells   map[*shell]bool
	mails    mailLog
	peak     int
	motd     string

	Wall     *Firewall
	Log      *Syslog
	Chat     *ChatRoom
	services []*Service
	logins   *loginLog
	screens  *screenTimes
	perf     perf
	pastes   *pasteDesk
	web      *webState
	chess    *chessRoom
	outbound outbound // connections of users to other computers
	market   market.Service
	ai       *assistant
	nje      *njeDesk
	news     *federated.News // nil without the keys
	fed      *fedRoom        // nil without the keys

	pastesNew bool // the directory of the shared files was made just now

	exit     chan int
	stopping atomic.Bool
	stopText string // the notice, once stopping is set
	stopAt   time.Time
	views    sync.Map // public notes that others have read, by note number

	backupMu   sync.Mutex
	backupDone time.Time // the moment for which the last daily backup was tried
}

// Cfg returns the configuration in effect.
func (s *Server) Cfg() *config.Config { return s.cfg.Load() }

// Service is a server that the operator can start and stop.
type Service struct {
	Name, Kind string
	Ports      []int // in use now, or at the next start
	Config     []int // from the configuration file
	open       func(ports []int) (func(), error)
	paused     bool // TN3270D: the ports stay open, but nobody can log on

	mu    sync.Mutex
	close func()

	Good, Bad, Third atomic.Int64
	Conns            atomic.Int64
	Last             atomic.Int64
}

// Running reports whether the service is started.
func (v *Service) Running() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.close != nil && !v.paused
}

// State is what the operator's displays say about the service.
func (v *Service) State() string {
	if v.Running() {
		return "STARTED"
	}
	return "STOPPED"
}

// Admits reports whether users may log on by this service.
func (v *Service) Admits() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return !v.paused
}

// Start opens the port of the service.
func (v *Service) Start() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.close != nil {
		if v.paused {
			v.paused = false
			return nil
		}
		return errStarted
	}
	c, err := v.open(v.Ports)
	if err != nil {
		return err
	}
	v.close = c
	return nil
}

// Stop closes the port of the service. Open sessions go on.
func (v *Service) Stop() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.close == nil || v.paused {
		return errStopped
	}
	if v.Name == "TN3270D" {
		// The administrator keeps a way in: the ports stay open for those who
		// are logged on, and only new logons are refused.
		v.paused = true
		return nil
	}
	v.close()
	v.close = nil
	return nil
}

var errStarted, errStopped = errors.New("already started"), errors.New("not started")

// Move changes the ports of the service until the next restart of the BBS.
func (v *Service) Move(ports []int) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	old := v.Ports
	if v.close == nil {
		v.Ports = ports
		return nil
	}
	for _, port := range ports {
		if slices.Contains(old, port) {
			continue
		}
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			return portError(port, err)
		}
		l.Close()
	}
	v.close()
	c, err := v.open(ports)
	if err != nil {
		if c, err := v.open(old); err == nil {
			v.close = c
		} else {
			v.close = nil
		}
		return err
	}
	v.close, v.Ports = c, ports
	return nil
}

// portError puts the refusal of the operating system in the words of the
// operator's display.
func portError(port int, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("Port %d denied, needs port above 1023", port)
	}
	return fmt.Errorf("Port %d in use by another program", port)
}

// Stop everything at the end of the program, the paused ports as well.
func (v *Service) shut() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.close != nil {
		v.close()
		v.close = nil
	}
}

func (v *Service) used() { v.Last.Store(time.Now().Unix()) }

// New prepares a BBS on an open database.
func New(c *config.Config, db *store.DB, l *Syslog) *Server {
	s := &Server{DB: db, Started: time.Now(), stations: map[*Station]bool{}, shells: map[*shell]bool{}, motd: c.MOTD, Log: l,
		Wall: loadFirewall("3270bbs.banned.ip"), chess: newChessRoom(), Chat: newChatRoom(), logins: &loginLog{}, screens: newScreenTimes(), nje: newNJEDesk(), exit: make(chan int, 1)}
	s.cfg.Store(c)
	s.pastes, s.web = newPasteDesk(s), newWebState()
	none := func([]int) (func(), error) { return func() {}, nil }
	s.services = []*Service{
		{Name: "FTPD", Kind: "FTP SRV", Ports: []int{c.FTPPort}, open: s.openFTP},
		{Name: "TN3270D", Kind: "NET SRV", Ports: c.Ports, open: s.openTN3270},
		{Name: "TN3270TS", Kind: "TLS SRV", Ports: c.TLSPorts, open: s.openTLS},
		{Name: "HTTPD", Kind: "WEB SRV", Ports: []int{c.HTTPPort, c.HTTPSPort}, open: s.openHTTP},
		{Name: "PROX3270", Kind: "PRX SRV", open: none},
		{Name: "SSHD", Kind: "SSH SRV", Ports: []int{c.SSHPort}, open: s.openSSH},
		{Name: "FINGERD", Kind: "FIN SRV", Ports: []int{c.FingerPort}, open: s.openFinger},
		{Name: "SMTPD", Kind: "MXE SRV", Ports: []int{c.SMTPPort}, open: s.openSMTP},
		{Name: "WEB3270", Kind: "W3E SRV", open: none},
		{Name: "NJE", Kind: "NJE NODE", Ports: []int{c.NJE.Port}, open: s.openNJE},
	}
	for _, v := range s.services {
		v.Config = v.Ports
	}
	store.GameKarma = gameKarma
	return s
}

// Service finds a service by name.
func (s *Server) Service(name string) *Service {
	for _, v := range s.services {
		if strings.EqualFold(v.Name, name) {
			return v
		}
	}
	return nil
}

// Run starts the configured services and returns the exit code when the
// operator shuts the BBS down.
func (s *Server) Run() (int, error) {
	c := s.Cfg()
	s.openPastes()
	for _, name := range c.RequiredConferences {
		s.requireConference(name)
	}
	s.startAI()
	if err := s.Service("TN3270D").Start(); err != nil {
		return 1, err
	}
	for name, on := range map[string]bool{"TN3270TS": c.StartTLS, "HTTPD": c.StartHTTP, "FTPD": c.StartFTP, "PROX3270": c.StartProxy,
		"SSHD": c.StartSSH, "FINGERD": c.StartFinger, "SMTPD": c.StartSMTP, "WEB3270": c.StartWeb3270 && c.StartHTTP, "NJE": c.NJE.Start} {
		if !on {
			continue
		}
		if err := s.Service(name).Start(); err != nil {
			log.Printf("%s not started: %v", name, err)
		}
	}
	s.openFederation()
	go s.housekeeping()
	go func() {
		start := time.Now()
		n, err := s.DB.UpdateAllKarma()
		if err != nil {
			log.Printf("Karma recalculation: %v", err)
		}
		log.Printf("Karma recalculated: %d users in %s", n, time.Since(start).Round(time.Millisecond))
	}()
	log.Printf("READY FOR CONNECTIONS - PRESS CTRL-C TO SHUT DOWN")
	go s.perf.run(s)
	code := <-s.exit
	for _, v := range s.services {
		v.shut()
	}
	for _, st := range s.Stations() {
		st.Hangup()
	}
	return code, nil
}

// Shutdown warns the users and ends the BBS after the delay. The administrator
// who asked for it, by, is not warned. It returns false if the end of the BBS is
// already pending.
func (s *Server) Shutdown(code int, delay time.Duration, text string, by *store.User) bool {
	s.mu.Lock()
	if s.stopping.Load() {
		s.mu.Unlock()
		return false
	}
	s.stopText, s.stopAt = text, time.Now().Add(delay)
	s.stopping.Store(true)
	s.mu.Unlock()
	log.Print(text)
	for _, st := range s.Stations() {
		if u := st.User(); u != nil && u.ID != by.ID {
			st.warn(text)
		}
	}
	for _, h := range s.Shells() {
		h.raw("\n" + color("1;31", "*** "+text+" ***") + "\n")
	}
	time.AfterFunc(delay, func() { s.Stop(code) })
	return true
}

// Stop ends the BBS at once.
func (s *Server) Stop(code int) {
	select {
	case s.exit <- code:
	default:
	}
}

// ending is true in the last seconds, when nobody gets a logon screen.
func (s *Server) ending() bool { return s.stopping.Load() && time.Until(s.stopAt) < 5*time.Second }

// notice is the screen that tells of the end of the BBS.
func (st *Station) notice(text string) *tn3270.Panel {
	p := st.panel()
	for i, l := range fold([]string{text}, 70) {
		p.Center(p.Rows/2-1+i, blue, l)
	}
	p.Text(-1, 1, blue, "F3=Return")
	p.Alarm = true
	return p
}

// warn puts the notice over whatever the user is doing, until F3.
func (st *Station) warn(text string) {
	if st.away.Load() {
		// The terminal belongs to another host, which can only be interrupted.
		p := st.notice(text)
		p.Text(-1, 1, blue, tn3270.Fit("", 20))
		st.term.Interject(p)
		return
	}
	st.do(func() {
		st.asleep.Store(false)
		st.overlay = &overlay{
			draw: func() *tn3270.Panel { return st.notice(text) },
			key:  func(r Response) bool { return r.Key == tn3270.F3 },
		}
		st.repaint()
	})
}

// refuse shows the notice in place of what the user has asked for.
func (s *Session) refuse() {
	for s.Show(s.notice(s.srv.stopText)).Key != tn3270.F3 {
	}
}

func (s *Server) requireConference(name string) {
	admin, err := s.DB.UserByName("admin")
	if err != nil {
		return
	}
	l, err := s.DB.AllConferences(admin.ID)
	if err != nil || slices.ContainsFunc(l, func(c store.Conference) bool { return strings.EqualFold(c.Name, name) }) {
		return
	}
	if err := s.DB.SaveConference(store.Conference{Name: name}); err != nil {
		log.Printf("conference %s: %v", name, err)
	}
}

func (s *Server) housekeeping() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for n := 0; ; n++ {
		s.pastes.sweep()
		s.sendReminders()
		s.backupIfDue(time.Now())
		if n%2160 == 0 { // every 6 hours
			if k, err := s.DB.TrimActivity(store.Now() - 90*86400); err == nil && k > 0 {
				log.Printf("%d old activity records deleted", k)
			}
			s.expirePastes()
		}
		<-t.C
	}
}

// Stations lists the connected terminals.
func (s *Server) Stations() []*Station {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Station, 0, len(s.stations))
	for st := range s.stations {
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b *Station) int { return a.Started.Compare(b.Started) })
	return out
}

// Online lists the terminals with a user, one for each user.
func (s *Server) Online() []*Station {
	seen := map[int64]bool{}
	var out []*Station
	for _, st := range s.Stations() {
		if u := st.User(); u != nil && !seen[u.ID] {
			seen[u.ID] = true
			out = append(out, st)
		}
	}
	return out
}

// StationOf finds the terminal of a user.
func (s *Server) StationOf(user int64) *Station {
	for _, st := range s.Stations() {
		if u := st.User(); u != nil && u.ID == user {
			return st
		}
	}
	return nil
}

// isLocal reports whether an address belongs to this host.
func isLocal(ip string) bool {
	a := net.ParseIP(ip)
	if a == nil || a.IsLoopback() {
		return a != nil
	}
	addrs, _ := net.InterfaceAddrs()
	for _, n := range addrs {
		if n, ok := n.(*net.IPNet); ok && n.IP.Equal(a) {
			return true
		}
	}
	return false
}

func hostOf(a net.Addr) string {
	h, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return h
}

// serve accepts connections until the returned function is called. Banned
// addresses and those with too many connections are turned away.
func (s *Server) serve(v *Service, l net.Listener, perHost int, handle func(net.Conn)) func() {
	var mu sync.Mutex
	open := map[string]int{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				log.Printf("%s: accept: %v", v.Name, err)
				time.Sleep(100 * time.Millisecond)
				continue
			}
			ip := hostOf(c.RemoteAddr())
			if s.Wall.Banned(ip) {
				s.Wall.Failed(ip, v.Name, "Dropped by Firewall", true)
				c.Close()
				continue
			}
			limit := perHost
			if isLocal(ip) {
				limit = max(80, perHost)
			}
			mu.Lock()
			full := open[ip] >= limit
			if !full {
				open[ip]++
			}
			mu.Unlock()
			if full {
				c.Close()
				continue
			}
			v.Conns.Add(1)
			v.used()
			go func() {
				defer func() {
					if e := recover(); e != nil {
						log.Printf("panic in %s: %v", v.Name, e)
					}
					c.Close()
					v.Conns.Add(-1)
					mu.Lock()
					if open[ip]--; open[ip] == 0 {
						delete(open, ip)
					}
					mu.Unlock()
				}()
				handle(c)
			}()
		}
	}()
	return func() { l.Close() }
}

func (s *Server) openTN3270(ports []int) (func(), error) {
	return s.openAll(s.Service("TN3270D"), ports, nil, "NoTLS")
}

func (s *Server) openTLS(ports []int) (func(), error) {
	t, err := s.certificate()
	if err != nil {
		return nil, err
	}
	return s.openAll(s.Service("TN3270TS"), ports, t, "TLS")
}

// certificate reads the TLS certificate, which may have been renewed.
func (s *Server) certificate() (*tls.Config, error) {
	c := s.Cfg()
	if c.TLSCert == "" || c.TLSKey == "" {
		return nil, errors.New("no TLS certificate configured")
	}
	cert, err := tls.LoadX509KeyPair(c.TLSCert, c.TLSKey)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, nil
}

func (s *Server) openAll(v *Service, ports []int, t *tls.Config, via string) (func(), error) {
	var closers []func()
	stop := func() {
		for _, c := range closers {
			c()
		}
	}
	for _, port := range ports {
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			stop()
			return nil, portError(port, err)
		}
		if t != nil {
			l = tls.NewListener(l, t)
		}
		log.Printf("TN3270 LISTENING ON PORT %d (%s)", port, via)
		closers = append(closers, s.serve(v, l, 7, func(c net.Conn) { s.terminal(v, c, via, port) }))
	}
	return stop, nil
}

// terminal serves one display station.
func (s *Server) terminal(v *Service, c net.Conn, via string, port int) {
	if t, ok := c.(interface{ NetConn() net.Conn }); ok {
		if tc, ok := t.NetConn().(*net.TCPConn); ok {
			tc.SetKeepAlivePeriod(time.Minute)
		}
	}
	term, err := tn3270.Accept(c)
	if err != nil {
		v.Bad.Add(1)
		if errors.Is(err, tn3270.ErrTooSmall) {
			fmt.Fprint(c, "\r\nThis system needs a terminal with 24 rows of 80 columns.\r\n")
		}
		return
	}
	v.Good.Add(1)
	st := newStation(s, term, via, port)
	st.svc = v
	s.mu.Lock()
	s.stations[st] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.stations, st)
		s.mu.Unlock()
		st.gone()
	}()
	st.start(0, func(ss *Session) { ss.logonLoop() })
	st.run()
}

// gone ends the records about a station whose line has dropped.
func (st *Station) gone() {
	if u := st.User(); u != nil {
		st.srv.Chat.leaveAll(st)
		st.loggedOff(u)
	}
}

// Path returns a file in the working directory.
func readFile(name string) (string, bool) {
	b, err := os.ReadFile(name)
	return strings.ReplaceAll(string(b), "\r\n", "\n"), err == nil
}
