// Package config reads 3270bbs.cnf. The rules are those of the
// administrator's guide: an unusable value never stops the BBS, it keeps the
// built-in default and produces a warning.
package config

import (
	"bufio"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/federated"
)

// MaxPorts is the number of ports one port list may name.
const MaxPorts = 8

// Remote is one entry of the Doors list.
type Remote struct {
	Name, Description, Addr, Port string
}

// Config holds the settings of one 3270bbs.cnf.
type Config struct {
	Path string

	BBSName        string
	MOTD           string
	DNSName        string
	ShowLogonStats bool

	Ports      []int
	TLSPorts   []int
	HTTPPort   int
	HTTPSPort  int
	FTPPort    int
	SSHPort    int
	FingerPort int
	SMTPPort   int

	StartTLS, StartHTTP, StartFTP, StartProxy, StartSSH bool
	StartFinger, StartSMTP, StartWeb3270                bool
	PasteTempHTTP                                       bool // a web server for PASTEBIN while HTTPD is stopped
	TrustedProxies                                      []netip.Prefix

	TLSCert, TLSKey string

	DBType                             string // "sqlite3" or "pg"
	SQLiteDB                           string
	DBHost, DBUser, DBPassword, DBName string
	DBPort                             int

	SendGridKey         string
	VerifyNewUserEmail  bool
	NotifyAdminAccounts bool
	MaxEmailsPerDay     int
	NewUsersSendBan     int
	SMTPDomain          string
	SMTPDropDimarc      bool

	RequiredConferences []string
	NewsAPIKey          string
	OpenAIKey           string
	FTPLimit            int

	BackupTime string // of the daily backup, like 03:30; empty for none
	BackupDir  string
	BackupKeep int // number of copies, 0 for all

	NJE NJE

	News, GlobalChat federated.Server // shared with other systems

	Remotes  []Remote
	Warnings []string
}

// Default returns the values that apply when a key is absent.
func Default() *Config {
	return &Config{
		BBSName: "Forum3270",
		Ports:   []int{3270}, HTTPPort: 9000, HTTPSPort: 9443, FTPPort: 2100,
		SSHPort: 2222, FingerPort: 79, SMTPPort: 2525,
		StartHTTP: true, StartFTP: true, StartProxy: true, PasteTempHTTP: true,
		DBType:          "sqlite3",
		NewUsersSendBan: 14, SMTPDropDimarc: true, FTPLimit: 20, NJE: defaultNJE(),
		BackupDir: "backups", BackupKeep: 7,
		GlobalChat: federated.Server{Name: federated.ChatDatabase},
	}
}

// The database when the file names none, and its name in old releases.
const (
	SQLiteFile    = "3270bbs.db"
	OldSQLiteFile = "tsu.db"
)

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Value applies the quoting and comment rules to the right side of a line.
func Value(v string) string {
	v = strings.TrimSpace(v)
	if rest, ok := strings.CutPrefix(v, `"`); ok {
		if i := strings.IndexByte(rest, '"'); i >= 0 {
			return rest[:i]
		}
		return v
	}
	return stripComment(v)
}

func stripComment(v string) string {
	for i := range v {
		if v[i] == '#' && (i == 0 || v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

// Bool interprets a yes/no value. The second result is false for anything else.
func Bool(v string) (value, ok bool) {
	switch strings.ToLower(v) {
	case "yes", "true", "1", "on":
		return true, true
	case "no", "false", "0", "off":
		return false, true
	}
	return false, false
}

type pair struct{ key, raw string }

func readPairs(path string) ([]pair, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []pair
	s := bufio.NewScanner(f)
	s.Buffer(nil, 1<<20)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, pair{strings.ToLower(strings.TrimSpace(k)), v})
	}
	return out, s.Err()
}

// Load reads the file. It fails only when the file cannot be read.
func Load(path string) (*Config, error) {
	pairs, err := readPairs(path)
	if err != nil {
		return nil, err
	}
	c := Default()
	c.Path = path
	base := filepath.Base(path)
	warn := func(format string, a ...any) {
		w := []rune(base + ": " + fmt.Sprintf(format, a...))
		c.Warnings = append(c.Warnings, string(w[:min(len(w), 62)]))
	}

	str := map[string]*string{
		"motd": &c.MOTD, "dns_name": &c.DNSName, "tlscert": &c.TLSCert, "tlskey": &c.TLSKey,
		"db_host": &c.DBHost, "db_user": &c.DBUser, "db_password": &c.DBPassword, "db_name": &c.DBName,
		"sendgrid_api_key": &c.SendGridKey, "smtp_domain": &c.SMTPDomain, "newsapikey": &c.NewsAPIKey,
		"openai_api_key":       &c.OpenAIKey,
		"newsgroup_db_address": &c.News.Host, "newsgroup_db_port": &c.News.Port, "newsgroup_db_user": &c.News.User,
		"newsgroup_db_password": &c.News.Password, "newsgroup_db_name": &c.News.Name,
		"globalchat_db_address": &c.GlobalChat.Host, "globalchat_db_port": &c.GlobalChat.Port, "globalchat_db_user": &c.GlobalChat.User,
		"globalchat_db_password": &c.GlobalChat.Password,
	}
	yes := map[string]*bool{
		"start_tls": &c.StartTLS, "start_httpd": &c.StartHTTP, "start_ftpd": &c.StartFTP,
		"start_proxy3270": &c.StartProxy, "start_sshd": &c.StartSSH, "start_fingerd": &c.StartFinger,
		"start_smtpd": &c.StartSMTP, "pastebin_temp_httpd": &c.PasteTempHTTP, "start_web3270": &c.StartWeb3270,
		"verify_newuser_email": &c.VerifyNewUserEmail, "notify_admin_new_accounts": &c.NotifyAdminAccounts,
		"smtp_drop_dimarc": &c.SMTPDropDimarc,
	}
	port := map[string]*int{
		"httpd_port": &c.HTTPPort, "https_port": &c.HTTPSPort, "ftp_port": &c.FTPPort,
		"sshd_port": &c.SSHPort, "fingerd_port": &c.FingerPort, "smtp_port": &c.SMTPPort, "db_port": &c.DBPort,
	}
	num := map[string]*int{"max_emails_per_day": &c.MaxEmailsPerDay, "ftp_limit": &c.FTPLimit, "backup_keep": &c.BackupKeep}

	statsSeen := false
	for _, p := range pairs {
		v := Value(p.raw)
		if d, ok := str[p.key]; ok {
			*d = v
			continue
		}
		if d, ok := yes[p.key]; ok {
			if b, good := Bool(v); good {
				*d = b
			} else {
				warn("bad yes/no for %s: %s", p.key, v)
			}
			continue
		}
		if d, ok := port[p.key]; ok {
			if v == "" {
				continue
			}
			n, err := strconv.Atoi(v)
			switch {
			case err != nil:
				warn("bad number for %s: %s", p.key, v)
			case n < 1 || n > 65535:
				warn("bad port 1-65535 for %s: %s", p.key, v)
			default:
				*d = n
			}
			continue
		}
		if d, ok := num[p.key]; ok {
			if n, err := strconv.Atoi(v); err != nil || n < 0 {
				warn("bad number for %s: %s", p.key, v)
			} else {
				*d = n
			}
			continue
		}
		switch p.key {
		case "bbs_name":
			if r := []rune(v); len(r) > 10 {
				v = string(r[:10])
				warn("bbs_name >10 chars, using: %s", v)
			}
			c.BBSName = v
		case "port":
			if l := parsePorts("port", v, warn); len(l) > 0 {
				c.Ports = l
			}
		case "tlsport":
			c.TLSPorts = parsePorts("tlsport", v, warn)
		case "new_users_sendban":
			if n, err := strconv.Atoi(v); err != nil {
				warn("bad number for %s: %s", p.key, v)
			} else {
				c.NewUsersSendBan = max(n, 0)
			}
		case "db":
			switch strings.ToLower(v) {
			case "":
			case "pg", "postgres", "postgresql":
				c.DBType = "pg"
			case "sqlite", "sqlite3":
				c.DBType = "sqlite3"
			default:
				warn("bad db type, using %s: %s", c.DBType, v)
			}
		case "sqlite_db":
			if v != "" {
				c.SQLiteDB = v
			}
		case "backup_time":
			if v == "" {
				c.BackupTime = ""
			} else if _, err := time.Parse("15:04", v); err != nil {
				warn("bad time for %s: %s", p.key, v)
			} else {
				c.BackupTime = v
			}
		case "backup_dir":
			if v != "" {
				c.BackupDir = v
			}
		case "show_logon_stats":
			if !statsSeen {
				c.ShowLogonStats, _ = Bool(v)
				statsSeen = true
			}
		case "web3270_trusted_proxies":
			for f := range strings.SplitSeq(v, ",") {
				if f = strings.TrimSpace(f); f == "" {
					continue
				}
				if a, err := netip.ParseAddr(f); err == nil {
					c.TrustedProxies = append(c.TrustedProxies, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
				} else if n, err := netip.ParsePrefix(f); err == nil {
					c.TrustedProxies = append(c.TrustedProxies, n.Masked())
				} else {
					warn("ignoring unparseable trusted proxy %q", f)
				}
			}
		case "required_conferences":
			c.RequiredConferences = append(c.RequiredConferences, parseList(p.raw)...)
		}
	}
	c.TLSPorts = slices.DeleteFunc(c.TLSPorts, func(p int) bool {
		if slices.Contains(c.Ports, p) {
			warn("tlsport %d is also in port, ignored", p)
			return true
		}
		return false
	})
	if c.FTPLimit == 0 {
		c.FTPLimit = 20
	}
	if c.DBType == "pg" {
		if c.DBHost == "" {
			c.DBHost = "localhost"
		}
		if c.DBPort == 0 {
			c.DBPort = 5432
		}
	}
	if c.SQLiteDB == "" {
		c.SQLiteDB = SQLiteFile
		if dir := filepath.Dir(path); !exists(filepath.Join(dir, SQLiteFile)) && exists(filepath.Join(dir, OldSQLiteFile)) {
			c.SQLiteDB = OldSQLiteFile
		}
	}
	if !filepath.IsAbs(c.SQLiteDB) {
		c.SQLiteDB = filepath.Join(filepath.Dir(path), c.SQLiteDB)
	}
	if !filepath.IsAbs(c.BackupDir) {
		c.BackupDir = filepath.Join(filepath.Dir(path), c.BackupDir)
	}
	if c.VerifyNewUserEmail && c.SendGridKey == "" {
		c.Warnings = append(c.Warnings, "Cannot verify new users: no SendGrid key in "+base)
	}
	c.Remotes = parseRemotes(pairs)
	c.parseNJE(pairs)
	return c, nil
}

func parseList(raw string) []string {
	var out []string
	for item := range strings.SplitSeq(stripComment(strings.TrimSpace(raw)), ",") {
		if item = strings.TrimSpace(strings.Trim(strings.TrimSpace(item), `"`)); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func parsePorts(key, v string, warn func(string, ...any)) []int {
	if v == "" {
		return nil
	}
	var out []int
	empty := false
	for item := range strings.SplitSeq(v, ",") {
		item = strings.TrimSpace(item)
		n, err := strconv.Atoi(item)
		switch {
		case item == "":
			empty = true
		case strings.Contains(item[1:], "-"):
			warn("bad port (no ranges) for %s: %s", key, item)
		case err != nil:
			warn("bad number for %s: %s", key, item)
		case n < 1 || n > 65535:
			// tlsport=0 is the usual way to write "no TLS".
			if n != 0 || key != "tlsport" {
				warn("bad port 1-65535 for %s: %s", key, item)
			}
		case slices.Contains(out, n):
			warn("bad duplicate port for %s: %s", key, item)
		case len(out) == MaxPorts:
			warn("over %d ports for %s, rest ignored", MaxPorts, key)
			return out
		default:
			out = append(out, n)
		}
	}
	if empty {
		warn("bad port list for %s: %s", key, v)
	}
	return out
}

// parseRemotes collects the remoteN blocks in file order. A block without an
// address or a port is left out.
func parseRemotes(pairs []pair) []Remote {
	type entry struct {
		key string
		Remote
	}
	var list []entry
	for _, p := range pairs {
		if !strings.HasPrefix(p.key, "remote") {
			continue
		}
		v := Value(p.raw)
		id, sub, has := strings.Cut(p.key, "_")
		if !has {
			list = append(list, entry{key: id, Remote: Remote{Name: v}})
			continue
		}
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].key != id {
				continue
			}
			switch sub {
			case "addr":
				list[i].Addr = v
			case "port":
				list[i].Port = v
			case "description":
				list[i].Description = v
			}
			break
		}
	}
	var out []Remote
	for _, e := range list {
		if e.Name != "" && e.Addr != "" && e.Port != "" {
			out = append(out, e.Remote)
		}
	}
	return out
}

// Reload reads the file again. When that fails, the receiver is returned with
// the error, so that callers can carry on with the last good values.
func (c *Config) Reload() (*Config, error) {
	n, err := Load(c.Path)
	if err != nil {
		return c, err
	}
	return n, nil
}
