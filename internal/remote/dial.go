// Package remote connects users of the BBS to other computers: it decides
// which addresses they may reach, and speaks TELNET and SSH as a terminal
// that works line by line.
package remote

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A connection from the BBS comes from inside the operator's network. Users
// must not get behind the firewall that way, so only public addresses are
// allowed. The BBS computer itself is allowed for administrators.
type reach int

const (
	public reach = iota
	self
	closed
)

var closedNets = prefixes("0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24",
	"203.0.113.0/24", "240.0.0.0/4", "::/96", "100::/64", "2001::/23", "2001:db8::/32", "3fff::/20", "5f00::/16", "64:ff9b:1::/48", "fec0::/10")

var nat64, sixToFour = netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("2002::/16")

func prefixes(s ...string) []netip.Prefix {
	var l []netip.Prefix
	for _, x := range s {
		l = append(l, netip.MustParsePrefix(x))
	}
	return l
}

func classify(a netip.Addr, own []netip.Addr) reach {
	a = a.Unmap().WithZone("")
	for _, o := range own {
		if a == o {
			return self
		}
	}
	if a.IsLoopback() {
		return self
	}
	b := a.As16()
	inner := netip.Addr{}
	switch {
	case nat64.Contains(a):
		inner = netip.AddrFrom4([4]byte(b[12:16]))
	case sixToFour.Contains(a):
		inner = netip.AddrFrom4([4]byte(b[2:6]))
	}
	if inner.IsValid() {
		if classify(inner, own) == public {
			return public
		}
		return closed
	}
	if !a.IsValid() || a.IsUnspecified() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast() {
		return closed
	}
	for _, n := range closedNets {
		if n.Contains(a) {
			return closed
		}
	}
	return public
}

// ownAddrs lists the addresses of this computer.
func ownAddrs() []netip.Addr {
	var l []netip.Addr
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if x, ok := netip.AddrFromSlice(n.IP); ok {
				l = append(l, x.Unmap())
			}
		}
	}
	return l
}

// ErrNotAllowed is returned for a host inside a private network.
var ErrNotAllowed = errors.New("DESTINATION NOT ALLOWED")

const dialTime = 10 * time.Second

// Dial connects to a host. Its addresses are looked up once and checked, so
// that a name cannot point elsewhere the second time.
func Dial(ctx context.Context, host string, port int, admin bool) (net.Conn, netip.Addr, error) {
	ctx, stop := context.WithTimeout(ctx, 2*dialTime)
	defer stop()
	var addrs []netip.Addr
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else if addrs, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
		return nil, netip.Addr{}, err
	}
	own := ownAddrs()
	err := ErrNotAllowed
	for _, a := range addrs {
		a = a.Unmap()
		if c := classify(a, own); c == closed || c == self && !admin {
			continue
		}
		d := net.Dialer{Timeout: dialTime}
		c, e := d.DialContext(ctx, "tcp", netip.AddrPortFrom(a, uint16(port)).String())
		if e == nil {
			return c, a, nil
		}
		err = e
	}
	return nil, netip.Addr{}, err
}

// Reason names an error in a few words.
func Reason(err error) string {
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return "HOST NOT FOUND"
	case errors.As(err, &dns) && dns.IsTimeout:
		return "DNS TIMEOUT"
	case errors.As(err, &dns):
		return "DNS LOOKUP FAILED"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "CONNECTION REFUSED"
	case errors.Is(err, syscall.ENETUNREACH):
		return "NETWORK UNREACHABLE"
	case errors.Is(err, syscall.EHOSTUNREACH):
		return "HOST UNREACHABLE"
	case errors.Is(err, os.ErrDeadlineExceeded), errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return "CONNECTION TIMED OUT"
	}
	return "CONNECTION FAILED"
}

var hostName = regexp.MustCompile(`^(?i:[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)*(?i:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)\.?$`)

// ValidHost checks a host name or address that a user has typed.
func ValidHost(s string) bool {
	if _, err := netip.ParseAddr(s); err == nil {
		return true
	}
	return len(s) <= 253 && hostName.MatchString(s)
}

// Port reads a port number.
func Port(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0 && n < 65536 && !strings.HasPrefix(s, "+")
}

// Target writes a host with its port.
func Target(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }
