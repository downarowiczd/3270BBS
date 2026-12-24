package bbs

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// Firewall remembers failed and successful logons, bans addresses and locks
// accounts and addresses after too many wrong passwords.
type Firewall struct {
	mu     sync.Mutex
	path   string
	bans   map[string]Ban
	failed []Attempt
	passed []Attempt
	users  map[string]*lock
	hosts  map[string]*lock
}

// Ban is a banned address.
type Ban struct {
	IP        string
	Permanent bool
	Since     time.Time
}

// Attempt is a logon from one address by one service. Count adds up the
// attempts with the same text.
type Attempt struct {
	IP, Service, Text string
	Time              time.Time
	Count             int
	Dropped           bool
}

type lock struct {
	fails int
	until time.Time
}

// Limits of the lockout.
const (
	userTries = 3
	hostTries = 15
	userLock  = 5 * time.Minute
	hostLock  = 30 * time.Minute
)

func loadFirewall(path string) *Firewall {
	f := &Firewall{path: path, bans: map[string]Ban{}, users: map[string]*lock{}, hosts: map[string]*lock{}}
	r, err := os.Open(path)
	if err != nil {
		return f
	}
	defer r.Close()
	for sc := bufio.NewScanner(r); sc.Scan(); {
		l, _, _ := strings.Cut(sc.Text(), "#")
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if net.ParseIP(l) == nil {
			log.Printf("%s: %q is not an IP address, skipped", path, l)
			continue
		}
		f.bans[l] = Ban{IP: l, Permanent: true, Since: time.Now()}
	}
	return f
}

// Banned reports whether an address is refused.
func (f *Firewall) Banned(ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.bans[ip]
	return ok
}

// Bans lists the banned addresses, the latest first.
func (f *Firewall) Bans() []Ban {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Ban
	for _, b := range f.bans {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b Ban) int {
		if c := b.Since.Compare(a.Since); c != 0 {
			return c
		}
		return strings.Compare(a.IP, b.IP)
	})
	return out
}

// Ban refuses an address from now on; the message is empty if that worked.
func (f *Firewall) Ban(ip, own string, permanent bool) string {
	switch {
	case net.ParseIP(ip) == nil:
		return "Cannot ban invalid address " + ip
	case ip == own:
		return "Cannot ban your own IP " + ip
	case isLocal(ip):
		return "Cannot ban local address " + ip + " (web3270/local access)"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.bans[ip]; ok {
		switch {
		case b.Permanent && permanent:
			return ip + " is already permanently banned"
		case b.Permanent:
			return ip + " stays permanently banned; BT ignored"
		case !permanent:
			return ip + " is already temporarily banned"
		}
	}
	f.bans[ip] = Ban{IP: ip, Permanent: permanent, Since: time.Now()}
	f.save()
	return ""
}

// Unban lifts a ban.
func (f *Firewall) Unban(ip string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.bans, ip)
	f.save()
}

func (f *Firewall) save() {
	var l []string
	for ip, b := range f.bans {
		if b.Permanent {
			l = append(l, ip)
		}
	}
	slices.Sort(l)
	text := "# addresses banned from every service, one on a line\n" + strings.Join(append(l, ""), "\n")
	if err := os.WriteFile(f.path, []byte(text), 0o600); err != nil {
		log.Printf("%s: %v", f.path, err)
	}
}

func add(l []Attempt, a Attempt) []Attempt {
	for i := range l {
		if l[i].IP == a.IP && l[i].Service == a.Service && l[i].Text == a.Text {
			a.Count = l[i].Count + 1
			l = slices.Delete(l, i, i+1)
			break
		}
	}
	if l = append(l, a); len(l) > 2000 {
		l = l[1:]
	}
	return l
}

// Failed records a refused connection or a wrong password.
func (f *Firewall) Failed(ip, service, reason string, dropped bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = add(f.failed, Attempt{IP: ip, Service: service, Text: reason, Time: time.Now(), Count: 1, Dropped: dropped})
}

// Attempts lists the failed or the successful logons.
func (f *Firewall) Attempts(failed bool) []Attempt {
	f.mu.Lock()
	defer f.mu.Unlock()
	if failed {
		return slices.Clone(f.failed)
	}
	return slices.Clone(f.passed)
}

// Locked tells how long a user name or an address must still wait.
func (f *Firewall) Locked(user, ip string) (time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range []*lock{f.users[strings.ToLower(user)], f.hosts[ip]} {
		if l != nil {
			if d := time.Until(l.until); d > 0 {
				return d, true
			}
		}
	}
	return 0, false
}

// Wrong counts a wrong password. Every service calls it.
func (f *Firewall) Wrong(user, ip, service string) {
	f.Failed(ip, service, "Auth failed ("+cutText(user, 12)+")", false)
	f.mu.Lock()
	defer f.mu.Unlock()
	count := func(m map[string]*lock, key string, tries int, d time.Duration) {
		l := m[key]
		if l == nil || !l.until.IsZero() && time.Now().After(l.until) {
			l = &lock{}
			m[key] = l
		}
		if l.fails++; l.fails >= tries {
			l.until = time.Now().Add(d)
			log.Printf("LOCKOUT %s for %v", key, d)
		}
	}
	count(f.users, strings.ToLower(user), userTries, userLock)
	count(f.hosts, ip, hostTries, hostLock)
	if len(f.users) > 10000 {
		clear(f.users)
	}
}

// Right records a logon and forgets the failures before it.
func (f *Firewall) Right(user, ip, service string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.users, strings.ToLower(user))
	delete(f.hosts, ip)
	f.passed = add(f.passed, Attempt{IP: ip, Service: service, Text: user, Time: time.Now(), Count: 1})
}

// Failures returns the number of wrong passwords of a user.
func (f *Firewall) Failures(user string) (n int, locked bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.users[strings.ToLower(user)]; l != nil {
		return l.fails, time.Now().Before(l.until)
	}
	return 0, false
}

// Reset clears the lockout of a user or an address.
func (f *Firewall) Reset(user, ip string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, key := f.users, strings.ToLower(user)
	if ip != "" {
		m, key = f.hosts, ip
	}
	_, ok := m[key]
	delete(m, key)
	return ok
}

func cutText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Login checks a password for any of the services and keeps the records.
func (s *Server) Login(name, pw, ip, service string) (userID int64, err error) {
	if d, locked := s.Wall.Locked(name, ip); locked {
		return 0, fmt.Errorf("Too many failed logons. Try again in %s", lasting(d+time.Minute))
	}
	u, err := s.DB.Authenticate(name, pw)
	if err != nil {
		s.Wall.Wrong(name, ip, service)
		log.Printf("LOGON FAILED %q from %s (%s)", cutText(name, 20), ip, service)
		return 0, fmt.Errorf("Invalid username or password. Please try again.")
	}
	s.Wall.Right(u.Name, ip, service)
	return u.ID, nil
}
