package config

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/nje"
)

// NJE holds the settings of the NJE node.
type NJE struct {
	Start      bool
	Local      string
	Listen     string
	Port       int
	AdminsOnly bool   // nje_commands=admin
	Inbox      string // empty when the directory was refused
	Refused    string // why
	InboxMax   int    // MB
	MaxFile    int    // MB
	Lines      []nje.Line
	Routes     []nje.Route
	Default    string // the line of nje_default_route
}

func defaultNJE() NJE {
	return NJE{Listen: "0.0.0.0", Port: nje.DefaultPort, Inbox: "nje_inbox", InboxMax: 256, MaxFile: 32}
}

type njeBlock struct {
	nje.Line
	bad string // the first value that cannot be used
}

func isIPv4(s string) bool { a, err := netip.ParseAddr(s); return err == nil && a.Is4() }

// parseNJE reads the nje_ keys.
func (c *Config) parseNJE(pairs []pair) {
	base := filepath.Base(c.Path)
	warn := func(format string, a ...any) {
		w := []rune(base + ": " + fmt.Sprintf(format, a...))
		c.Warnings = append(c.Warnings, string(w[:min(len(w), 100)]))
	}
	n := defaultNJE()
	var blocks []*njeBlock
	var cur *njeBlock
	for _, p := range pairs {
		if !strings.HasPrefix(p.key, "nje_") && p.key != "start_nje" {
			continue
		}
		v := Value(p.raw)
		number := func(low, high int, kind string) (int, bool) {
			i, err := strconv.Atoi(v)
			if err != nil || i < low || i > high {
				warn("bad %s for %s: %s", kind, p.key, v)
				return 0, false
			}
			return i, true
		}
		switch p.key {
		case "start_nje":
			if b, ok := Bool(v); ok {
				n.Start = b
			} else {
				warn("bad yes/no for %s: %s", p.key, v)
			}
			continue
		case "nje_local_node":
			if name, ok := nje.NodeName(v); ok {
				n.Local = name
			} else if v != "" {
				warn("bad node name 1-8 chars for %s: %s", p.key, v)
			}
			continue
		case "nje_listen_ip":
			if v != "" {
				n.Listen = v
			}
			continue
		case "nje_port":
			if i, ok := number(1, 65535, "port 1-65535"); ok {
				n.Port = i
			}
			continue
		case "nje_commands":
			switch strings.ToLower(v) {
			case "all", "":
				n.AdminsOnly = false
			case "admin":
				n.AdminsOnly = true
			default:
				warn("bad all/admin for %s: %s", p.key, v)
			}
			continue
		case "nje_inbox":
			if v != "" {
				n.Inbox = v
			}
			continue
		case "nje_inbox_max":
			if i, ok := number(1, 1<<20, "MB"); ok {
				n.InboxMax = i
			}
			continue
		case "nje_max_file":
			if i, ok := number(1, 64, "MB 1-64"); ok {
				n.MaxFile = i
			}
			continue
		case "nje_route":
			if r, err := nje.ParseRoute(v); err != nil {
				warn("bad dest,via[,alt] for %s: %s", p.key, v)
			} else {
				n.Routes = append(n.Routes, r)
			}
			continue
		case "nje_default_route":
			if name, ok := nje.NodeName(v); ok {
				n.Default = name
			} else if v != "" {
				warn("bad node name 1-8 chars for %s: %s", p.key, v)
			}
			continue
		case "nje_line":
			cur = &njeBlock{Line: nje.Line{Number: -1}}
			if i, ok := number(0, 999, "line 0-999"); ok {
				cur.Number = i
			} else {
				cur.bad = "line number"
			}
			blocks = append(blocks, cur)
			continue
		}
		if cur == nil {
			warn("%s outside a nje_line block, ignored", p.key)
			continue
		}
		fail := func() {
			if cur.bad == "" {
				cur.bad = p.key
			}
		}
		amount := func(d *int, low, high int, kind string) {
			if v == "" {
				return
			}
			if i, ok := number(low, high, kind); ok {
				*d = i
			} else {
				fail()
			}
		}
		switch p.key {
		case "nje_remote_node":
			if name, ok := nje.NodeName(v); ok {
				cur.Node = name
			} else if v != "" {
				warn("bad node name 1-8 chars for %s: %s", p.key, v)
				fail()
			}
		case "nje_remote_addr":
			cur.Addr = v
		case "nje_remote_port":
			amount(&cur.Port, 1, 65535, "port 1-65535")
		case "nje_keepalive":
			amount(&cur.Keepalive, 1, 3600, "seconds 1-3600")
		case "nje_buffersize":
			amount(&cur.BufSize, nje.MinBufSize, nje.MaxBufSize, "300-32768")
		case "nje_password":
			if cur.Password = v; len(v) > 8 {
				warn("bad password 0-8 chars for %s", p.key)
				fail()
			}
		case "nje_remote_natout", "nje_remote_natin":
			if v != "" && !isIPv4(v) {
				warn("bad IPv4 address for %s: %s", p.key, v)
				fail()
			}
			if p.key == "nje_remote_natout" {
				cur.NatOut = v
			} else {
				cur.NatIn = v
			}
		}
	}
	var names []string
	numbers := map[int]bool{}
	for _, b := range blocks {
		at := fmt.Sprintf("nje_line=%d", b.Number)
		switch {
		case b.bad != "":
			warn("%s: bad %s, block ignored", at, b.bad)
		case numbers[b.Number]:
			warn("%s defined twice, block ignored", at)
		case b.Node == "":
			warn("%s has no nje_remote_node, block ignored", at)
		case b.Node == n.Local:
			warn("%s: node %s is nje_local_node, ignored", at, b.Node)
		case slices.Contains(names, b.Node):
			warn("%s: node %s defined twice, ignored", at, b.Node)
		default:
			if err := b.Check(n.Local); err != nil {
				warn("%s: %v, block ignored", at, err)
				continue
			}
			numbers[b.Number] = true
			names = append(names, b.Node)
			n.Lines = append(n.Lines, b.Line)
		}
	}
	var routes []nje.Route
	for _, r := range n.Routes {
		err := nje.CheckRoute(r, n.Local, names)
		if err == nil && slices.ContainsFunc(routes, func(o nje.Route) bool { return o.Dest == r.Dest }) {
			err = fmt.Errorf("route to %s defined twice", r.Dest)
		}
		if err != nil {
			warn("nje_route=%s: %v, ignored", r, err)
			continue
		}
		routes = append(routes, r)
	}
	n.Routes = routes
	if n.Default != "" && !slices.Contains(names, n.Default) {
		warn("nje_default_route=%s is not a defined line, ignored", n.Default)
		n.Default = ""
	}
	if n.Start && n.Local == "" {
		warn("start_nje=yes but no nje_local_node, NJE not started")
		n.Start = false
	}
	dir := filepath.Dir(c.Path)
	if !filepath.IsAbs(n.Inbox) {
		n.Inbox = filepath.Join(dir, n.Inbox)
	}
	if n.Start {
		if n.Refused = refuseInbox(n.Inbox, dir, filepath.Dir(c.SQLiteDB)); n.Refused != "" {
			warn("nje_inbox refused: %s", n.Refused)
			n.Inbox = ""
		}
	}
	c.NJE = n
}

// refuseInbox tells why a directory may not hold received files: they would
// lie between files that have a meaning for this system.
func refuseInbox(inbox string, own ...string) string {
	real := func(p string) string {
		p, err := filepath.Abs(p)
		if err != nil {
			return ""
		}
		if q, err := filepath.EvalSymlinks(p); err == nil {
			return q
		}
		return filepath.Clean(p)
	}
	in := real(inbox)
	wd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	for _, d := range append(own, wd, home, os.TempDir()) {
		if d != "" && real(d) == in {
			return inbox + " is used for other files"
		}
	}
	if filepath.Dir(in) == in {
		return "the root directory"
	}
	for _, d := range []string{"/etc", "/bin", "/sbin", "/lib", "/usr", "/boot", "/dev", "/proc", "/sys", "/var"} {
		if in == d {
			return inbox + " belongs to the operating system"
		}
		if d != "/var" && d != "/usr" && strings.HasPrefix(in, d+"/") {
			return inbox + " belongs to the operating system"
		}
	}
	if st, err := os.Stat(in); err == nil && !st.IsDir() {
		return inbox + " is not a directory"
	}
	for _, f := range []string{"3270bbs.cnf", "3270bbs.db", "3270BBS"} {
		if _, err := os.Stat(filepath.Join(in, f)); err == nil {
			return inbox + " holds the files of this system"
		}
	}
	return ""
}

// ListenAddr checks nje_listen_ip: a name is accepted only when it stands for
// an address of this host.
func (n *NJE) ListenAddr() (string, error) {
	if ip := net.ParseIP(n.Listen); ip != nil && ip.IsUnspecified() {
		return n.Listen, nil
	}
	ips := []net.IP{net.ParseIP(n.Listen)}
	if ips[0] == nil {
		var err error
		if ips, err = net.LookupIP(n.Listen); err != nil {
			return "", fmt.Errorf("nje_listen_ip %s: %w", n.Listen, err)
		}
	}
	own, _ := net.InterfaceAddrs()
	for _, ip := range ips {
		for _, a := range own {
			if p, ok := a.(*net.IPNet); ok && p.IP.Equal(ip) {
				return ip.String(), nil
			}
		}
	}
	return "", fmt.Errorf("nje_listen_ip %s is not an address of this host", n.Listen)
}

// njeFile edits the nje_ keys of a configuration file and leaves everything
// else as it is.
type njeFile struct {
	path  string
	lines []string
	mode  os.FileMode
}

func openNJEFile(path string) (*njeFile, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return &njeFile{path: path, lines: strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"), mode: st.Mode().Perm()}, nil
}

func (f *njeFile) key(i int) (string, string) {
	l := strings.TrimSpace(f.lines[i])
	k, v, ok := strings.Cut(l, "=")
	if !ok || strings.HasPrefix(l, "#") {
		return "", ""
	}
	return strings.ToLower(strings.TrimSpace(k)), Value(v)
}

// block finds the lines from nje_line to the last key of the block.
func (f *njeFile) block(node string) (from, to int, ok bool) {
	from = -1
	match := false
	for i := range f.lines {
		k, v := f.key(i)
		switch {
		case k == "nje_line":
			if match {
				return from, to, true
			}
			from, to = i, i
		case from >= 0 && slices.Contains(njeLineKeys, k):
			to = i
			if k == "nje_remote_node" && strings.EqualFold(v, node) {
				match = true
			}
		}
	}
	return from, to, match
}

var njeLineKeys = []string{"nje_remote_node", "nje_remote_addr", "nje_remote_port", "nje_keepalive", "nje_buffersize",
	"nje_password", "nje_remote_natout", "nje_remote_natin"}

// lastNJE is the place after the last nje_ key.
func (f *njeFile) lastNJE(before bool) int {
	at := len(f.lines)
	for i := range f.lines {
		k, _ := f.key(i)
		if before && k == "nje_line" { // global keys go before the first block
			return i
		}
		if k == "start_nje" || strings.HasPrefix(k, "nje_") {
			at = i + 1
		}
	}
	return at
}

func quoted(v string) (string, error) {
	switch {
	case strings.ContainsAny(v, "\r\n"):
		return "", fmt.Errorf("a line break cannot be written")
	case strings.Contains(v, `"`):
		return "", fmt.Errorf("the value cannot be written to the file (quotes)")
	case strings.Contains(v, "#") || v != strings.TrimSpace(v):
		return `"` + v + `"`, nil
	}
	return v, nil
}

func (f *njeFile) set(i int, key, v string) error {
	q, err := quoted(v)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	l := f.lines[i]
	k, old, _ := strings.Cut(l, "=")
	comment := ""
	if Value(old) != strings.TrimSpace(old) && !strings.HasPrefix(strings.TrimSpace(old), `"`) {
		if j := strings.Index(old, "#"); j >= 0 {
			comment = " " + old[j:]
		}
	}
	f.lines[i] = k + "=" + q + comment
	return nil
}

func (f *njeFile) setLine(l nje.Line) error {
	want := map[string]string{"nje_remote_node": l.Node, "nje_remote_addr": l.Addr, "nje_remote_port": strconv.Itoa(l.Port),
		"nje_keepalive": strconv.Itoa(l.Keepalive), "nje_buffersize": strconv.Itoa(l.BufSize), "nje_password": l.Password,
		"nje_remote_natout": l.NatOut, "nje_remote_natin": l.NatIn}
	usual := map[string]string{"nje_remote_port": strconv.Itoa(nje.DefaultPort), "nje_keepalive": strconv.Itoa(nje.DefaultKeepalive),
		"nje_buffersize": strconv.Itoa(nje.DefaultBufSize)}
	from, to, ok := f.block(l.Node)
	if !ok {
		at := f.lastNJE(false)
		add := []string{"", fmt.Sprintf("nje_line=%d", l.Number)}
		for _, k := range njeLineKeys {
			v := want[k]
			if v == usual[k] {
				continue
			}
			q, err := quoted(v)
			if err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			add = append(add, k+"="+q)
		}
		f.lines = slices.Insert(f.lines, at, add...)
		return nil
	}
	if err := f.set(from, "nje_line", strconv.Itoa(l.Number)); err != nil {
		return err
	}
	have := map[string]bool{}
	for i := from + 1; i <= to; i++ {
		k, v := f.key(i)
		w, known := want[k]
		if !known {
			continue
		}
		have[k] = true
		if v != w {
			if err := f.set(i, k, w); err != nil {
				return err
			}
		}
	}
	for _, k := range njeLineKeys {
		if have[k] || want[k] == "" || want[k] == usual[k] {
			continue
		}
		q, err := quoted(want[k])
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		to++
		f.lines = slices.Insert(f.lines, to, k+"="+q)
	}
	return nil
}

func (f *njeFile) deleteLine(node string) {
	if from, to, ok := f.block(node); ok {
		var keep []string
		for i := from; i <= to; i++ { // comments and foreign keys stay
			if k, _ := f.key(i); k != "nje_line" && !slices.Contains(njeLineKeys, k) && strings.TrimSpace(f.lines[i]) != "" {
				keep = append(keep, f.lines[i])
			}
		}
		f.lines = slices.Replace(f.lines, from, to+1, keep...)
	}
}

// setKey replaces the lines with a key for which match holds; an empty value
// removes them.
func (f *njeFile) setKey(key, v string, match func(string) bool) error {
	done := false
	for i := 0; i < len(f.lines); i++ {
		if k, old := f.key(i); k != key || !match(old) {
			continue
		}
		if v == "" || done {
			f.lines = slices.Delete(f.lines, i, i+1)
			i--
			continue
		}
		if err := f.set(i, key, v); err != nil {
			return err
		}
		done = true
	}
	if v != "" && !done {
		f.lines = slices.Insert(f.lines, f.lastNJE(true), key+"="+v)
	}
	return nil
}

func (f *njeFile) save() error {
	t, err := os.CreateTemp(filepath.Dir(f.path), filepath.Base(f.path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = t.WriteString(strings.Join(f.lines, "\n") + "\n")
	if e := t.Chmod(f.mode); err == nil {
		err = e
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	// The file must still say what it said, apart from the change.
	if _, err := Load(t.Name()); err != nil {
		return err
	}
	return os.Rename(t.Name(), f.path)
}

func editNJE(path string, change func(*njeFile) error) error {
	f, err := openNJEFile(path)
	if err == nil {
		err = change(f)
	}
	if err == nil {
		err = f.save()
	}
	if err != nil {
		return fmt.Errorf("not saved: %w", err)
	}
	return nil
}

// SaveNJELine writes a line into the configuration file.
func SaveNJELine(path string, l nje.Line) error {
	return editNJE(path, func(f *njeFile) error { return f.setLine(l) })
}

// DeleteNJELine removes a line from the configuration file.
func DeleteNJELine(path, node string) error {
	return editNJE(path, func(f *njeFile) error { f.deleteLine(node); return nil })
}

// SaveNJERoute writes a route; one without Via is removed.
func SaveNJERoute(path string, r nje.Route) error {
	v := ""
	if r.Via != "" {
		v = r.String()
	}
	return editNJE(path, func(f *njeFile) error {
		return f.setKey("nje_route", v, func(old string) bool {
			dest, _, _ := strings.Cut(old, ",")
			return strings.EqualFold(strings.TrimSpace(dest), r.Dest)
		})
	})
}

// SaveNJEDefault writes or removes the default route.
func SaveNJEDefault(path, via string) error {
	return editNJE(path, func(f *njeFile) error {
		return f.setKey("nje_default_route", via, func(string) bool { return true })
	})
}
