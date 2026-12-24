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
	peak     int
	motd     string

	Wall     *Firewall
	Log      *Syslog
	Chat     *ChatRoom
	services []*Service
	logins   *loginLog
	perf     perf

	exit     chan int
	stopping atomic.Bool
	views    sync.Map // public notes that others have read, by note number
}

// Cfg returns the configuration in effect.
func (s *Server) Cfg() *config.Config { return s.cfg.Load() }

// Service is a server that the operator can start and stop.
type Service struct {
	Name, Kind string
	Port       int
	Fixed      bool // cannot be stopped from the console
	open       func(port int) (func(), error)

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
	return v.close != nil
}

// Start opens the port of the service.
func (v *Service) Start() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.close != nil {
		return errors.New("already started")
	}
	c, err := v.open(v.Port)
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
	if v.close == nil {
		return errors.New("not started")
	}
	v.close()
	v.close = nil
	return nil
}

func (v *Service) used() { v.Last.Store(time.Now().Unix()) }

// New prepares a BBS on an open database.
func New(c *config.Config, db *store.DB, l *Syslog) *Server {
	s := &Server{DB: db, Started: time.Now(), stations: map[*Station]bool{}, motd: c.MOTD, Log: l,
		Wall: loadFirewall("3270bbs.banned.ip"), Chat: newChatRoom(), logins: &loginLog{}, exit: make(chan int, 1)}
	s.cfg.Store(c)
	port := func(l []int) int {
		if len(l) > 0 {
			return l[0]
		}
		return 0
	}
	s.services = []*Service{
		{Name: "FTPD", Kind: "FTP SRV", Port: c.FTPPort, open: s.openFTP},
		{Name: "TN3270D", Kind: "NET SRV", Port: port(c.Ports), Fixed: true, open: s.openTN3270},
		{Name: "TN3270TS", Kind: "TLS SRV", Port: port(c.TLSPorts), open: s.openTLS},
		{Name: "HTTPD", Kind: "WEB SRV", Port: c.HTTPPort, open: s.openHTTP},
		{Name: "PROX3270", Kind: "PRX SRV", open: func(int) (func(), error) { return func() {}, nil }},
		{Name: "SSHD", Kind: "SSH SRV", Port: c.SSHPort, open: s.openSSH},
		{Name: "FINGERD", Kind: "FIN SRV", Port: c.FingerPort, open: s.openFinger},
		{Name: "SMTPD", Kind: "MXE SRV", Port: c.SMTPPort, open: s.openSMTP},
		{Name: "WEB3270", Kind: "W3E SRV", open: func(int) (func(), error) { return func() {}, nil }},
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
	for _, name := range c.RequiredConferences {
		s.requireConference(name)
	}
	if err := s.Service("TN3270D").Start(); err != nil {
		return 1, err
	}
	for name, on := range map[string]bool{"TN3270TS": c.StartTLS, "HTTPD": c.StartHTTP, "FTPD": c.StartFTP, "PROX3270": c.StartProxy,
		"SSHD": c.StartSSH, "FINGERD": c.StartFinger, "SMTPD": c.StartSMTP, "WEB3270": c.StartWeb3270 && c.StartHTTP} {
		if !on {
			continue
		}
		if err := s.Service(name).Start(); err != nil {
			log.Printf("%s not started: %v", name, err)
		}
	}
	go s.housekeeping()
	log.Printf("Ready for connections")
	code := <-s.exit
	for _, v := range s.services {
		v.Stop()
	}
	for _, st := range s.Stations() {
		st.Hangup()
	}
	return code, nil
}

// Shutdown warns the users and ends the BBS after the delay.
func (s *Server) Shutdown(code int, delay time.Duration, text string) {
	if s.stopping.Swap(true) {
		return
	}
	log.Print(text)
	go func() {
		s.Broadcast(text)
		time.Sleep(delay)
		s.exit <- code
	}()
}

// Broadcast shows a line of text on every terminal.
func (s *Server) Broadcast(text string) {
	for _, st := range s.Stations() {
		if st.User() != nil {
			st.Notify(text)
		}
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
		s.perf.sample(s)
		if n%360 == 0 {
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

func (s *Server) openTN3270(int) (func(), error) {
	v := s.Service("TN3270D")
	ports := []int{v.Port}
	if c := s.Cfg().Ports; len(c) > 1 && c[0] == v.Port {
		ports = c
	}
	return s.openAll(v, ports, nil, "NoTLS")
}

func (s *Server) openTLS(int) (func(), error) {
	c := s.Cfg()
	if c.TLSCert == "" || c.TLSKey == "" {
		return nil, errors.New("no TLS certificate configured")
	}
	cert, err := tls.LoadX509KeyPair(c.TLSCert, c.TLSKey)
	if err != nil {
		return nil, err
	}
	v := s.Service("TN3270TS")
	ports := []int{v.Port}
	if len(c.TLSPorts) > 1 && c.TLSPorts[0] == v.Port {
		ports = c.TLSPorts
	}
	return s.openAll(v, ports, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10}, "TLS")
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
			return nil, err
		}
		if t != nil {
			l = tls.NewListener(l, t)
		}
		log.Printf("TN3270 listening on port %d (%s)", port, via)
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
		st.srv.logins.out(st)
		st.srv.Chat.leaveAll(st)
		log.Printf("LOGOFF %s from %s after %s", u.Name, st.IP, lasting(time.Since(st.Started)))
	}
}

// Path returns a file in the working directory.
func readFile(name string) (string, bool) {
	b, err := os.ReadFile(name)
	return strings.ReplaceAll(string(b), "\r\n", "\n"), err == nil
}
