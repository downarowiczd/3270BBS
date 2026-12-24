package main

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/nje"
)

// Exit codes of the wizard. start_bbs.bash starts the BBS again after 42.
const (
	exitAborted    = 10
	exitNoTerminal = 11
	exitRestart    = 42
)

type fieldKind int

const (
	kindText   fieldKind = iota
	kindPort             // one port or nothing
	kindPorts            // up to eight ports
	kindNumber           // 0 or more, or nothing
	kindYesNo
)

// wizardField is a setting on a page of the wizard.
type wizardField struct {
	key, label string
	size       int // the longest value
	value      string
	kind       fieldKind
	hint, help string
}

type wizardPage struct {
	title  string
	fields []*wizardField
}

func wizardPages() []wizardPage {
	text := func(key, label string, size int, value, hint, help string) *wizardField {
		return &wizardField{key, label, size, value, kindText, hint, help}
	}
	port := func(key, label, value, help string) *wizardField {
		return &wizardField{key, label, 5, value, kindPort, "", help}
	}
	ports := func(key, label, value, help string) *wizardField {
		return &wizardField{key, label, 47, value, kindPorts, "1-65535", help}
	}
	number := func(key, label string, size int, value, hint, help string) *wizardField {
		return &wizardField{key, label, size, value, kindNumber, hint, help}
	}
	yesNo := func(key, label, value, help string) *wizardField {
		return &wizardField{key, label, 3, value, kindYesNo, "", help}
	}
	hinted := func(f *wizardField, hint string) *wizardField { f.hint = hint; return f }
	return []wizardPage{
		{"GENERAL SETTINGS", []*wizardField{
			text("bbs_name", "BBS Name (max 10)", 10, "Forum3270", "No spaces",
				"Short name for your BBS, shown in headers and titles. Max 10 characters, no spaces."),
			text("dns_name", "DNS Name / IP", 50, "localhost", "",
				"Public hostname or IP address users will connect to. Used for links and email routing."),
			text("MOTD", "Message of the Day", 50, "", "",
				"Welcome message shown to users after login. Can be changed anytime in 3270bbs.cnf."),
			yesNo("show_logon_stats", "Show Logon Stats", "yes",
				"Display system statistics (users online, total posts, uptime) on the login screen."),
		}},
		{"DATABASE", []*wizardField{
			text("db", "Database Engine", 10, "sqlite3", "sqlite3 or pg",
				"sqlite3 keeps everything in the local file 3270bbs.db and needs nothing else. pg uses a PostgreSQL server: fill in the keys below."),
			text("db_host", "PostgreSQL Host", 45, "", "",
				"Address of the PostgreSQL server. Only used when the engine is pg. Left blank it defaults to localhost."),
			hinted(port("db_port", "PostgreSQL Port", "",
				"Port of the PostgreSQL server. Only used when the engine is pg. Left blank it defaults to 5432."), "blank=5432"),
			text("db_name", "PostgreSQL DB Name", 40, "", "",
				"Name of the PostgreSQL database, as created by create_postgres_db.bash. Only used when the engine is pg."),
			text("db_user", "PostgreSQL User", 40, "", "",
				"PostgreSQL role the BBS connects as. Only used when the engine is pg."),
			text("db_password", "PostgreSQL Password", 40, "", "",
				"Password for that role. It is written to 3270bbs.cnf in clear text, so keep the file readable only by the account running the BBS."),
		}},
		{"NETWORK PORTS", []*wizardField{
			ports("port", "TN3270 Port", "3270",
				"TN3270 port(s). Standard is 3270. Several: comma separated, e.g. 3270,3271 (at most 8, no ranges)."),
			ports("tlsport", "TLS Port", "2023",
				"TLS TN3270 port(s), comma separated like the TN3270 Port. Needs the TLS certificate and key."),
			port("httpd_port", "HTTP Port", "9000", "Web interface HTTP port. Access the BBS via a browser at http://yourhost:port."),
			port("https_port", "HTTPS Port", "9443", "Web interface HTTPS port. Requires TLS certificate and key to be configured."),
			port("ftp_port", "FTP Port", "2100", "FTP server port for uploading/downloading user notes and files."),
			port("sshd_port", "SSH Port", "2222", "SSH server port. Provides an alternative terminal access method via SSH clients."),
			port("fingerd_port", "Finger Port", "79", "Finger daemon port. Allows remote user lookups via the finger protocol."),
			port("smtp_port", "SMTP Port", "2525", "SMTP server port for receiving inbound email. Use 2525 to avoid needing root privileges."),
		}},
		{"SERVICES", []*wizardField{
			yesNo("start_tls", "Start TLS Server", "no", "Enable encrypted TN3270 connections. Requires TLS certificate and key files."),
			yesNo("start_httpd", "Start HTTP Server", "yes", "Enable the web interface. Users can browse topics and messages via a web browser."),
			yesNo("start_web3270", "Start Web3270 Client", "no",
				"Browser-based 3270 terminal at /web3270, served by the HTTP server (needs Start HTTP Server)."),
			yesNo("pastebin_temp_httpd", "PASTEBIN Temp Web", "yes",
				"Let PASTEBIN start a web server for uploads only while the HTTP server is off."),
			yesNo("start_ftpd", "Start FTP Server", "yes", "Enable FTP access for uploading/downloading user notes and personal files."),
			yesNo("start_proxy3270", "Start Proxy3270", "yes",
				"Enable proxy to remote mainframes. Users can connect to other 3270 systems from the BBS."),
			yesNo("start_sshd", "Start SSH Server", "no", "Enable SSH access. Users can connect with any SSH client instead of a 3270 emulator."),
			yesNo("start_fingerd", "Start Finger Daemon", "no", "Enable the finger protocol daemon for remote user information lookups."),
			yesNo("start_smtpd", "Start SMTP Server", "no", "Enable inbound SMTP email. Users get addresses like user@yourdomain. Needs DNS MX record."),
		}},
		{"NJE NODE", []*wizardField{
			yesNo("start_nje", "Start NJE Node", "no", "Run an NJE node: messages, commands and VM NOTE mail with mainframes."),
			text("nje_local_node", "Local Node Name", 8, "", "1-8 A-Z 0-9 @#$", "This BBS's NJE node name, as the other nodes know it."),
			text("nje_listen_ip", "NJE Listen Address", 40, "0.0.0.0", "", "Address to listen on for NJE calls. 0.0.0.0 = all addresses of this host."),
			port("nje_port", "NJE Port", "175", "TCP port for NJE calls (175 is the NJE port)."),
			text("nje_remote_node", "Remote Node Name", 8, "", "required", "The node of the one NJE line set up here (more: Admin Tasks N)."),
			text("nje_remote_addr", "Remote Address", 50, "", "empty: it calls us",
				"Host name or IP of the remote node. Empty: wait for it to call this BBS."),
			port("nje_remote_port", "Remote Port", "175", "TCP port of the remote node."),
			text("nje_password", "Line Password", 8, "", "optional", "Node password of the line, if the remote node uses one (0-8 characters)."),
			text("nje_remote_natout", "Public Address (NAT)", 15, "", "if behind NAT",
				"This host's public IPv4 address, if it is behind NAT (cloud VM)."),
		}},
		{"TLS CERTIFICATES", []*wizardField{
			text("tlscert", "TLS Certificate File", 50, "", "Ctrl+F: Browse",
				"Path to your TLS/SSL certificate file (.crt or .pem). Required for TLS and HTTPS."),
			text("tlskey", "TLS Key File", 50, "", "Ctrl+F: Browse", "Path to your TLS/SSL private key file (.key or .pem). Keep this file secure."),
		}},
		{"EMAIL & NOTIFICATIONS", []*wizardField{
			text("SENDGRID_API_KEY", "SendGrid API Key", 100, "", "Required for email",
				"SendGrid API key for sending emails. Get one at sendgrid.com or edit it into 3270bbs.cnf later."),
			yesNo("verify_newuser_email", "Verify New User Email", "no",
				"Require new users to verify their email address before accessing the BBS. Needs SendGrid."),
			yesNo("notify_admin_new_accounts", "Notify Admin New Accts", "no",
				"Send an email to the admin whenever a new user registers. Needs SendGrid."),
			number("max_emails_per_day", "Max Send Emails/Day", 5, "4", "0=unlimited",
				"Maximum emails each user can send per day. Prevents spam. 0 means unlimited. Needs SendGrid."),
			text("smtp_domain", "SMTP Domain", 40, "", "", "Domain for inbound SMTP email (e.g. moshix.tech). Users get user@domain addresses."),
			yesNo("smtp_drop_dimarc", "Drop DMARC Emails", "yes", "Drop inbound emails addressed to 'dmarc' user. Reduces spam from DMARC report senders."),
			number("new_users_sendban", "New Account Send Ban", 4, "14", "days, 0=off",
				"Days a brand new account may not send email or PDFs. Applies to non-admin accounts only. 0 turns the restriction off."),
		}},
		{"APIs & ADVANCED", []*wizardField{
			text("newsapikey", "NewsAPI Key", 40, "", "", "API key from newsapi.org to fetch headlines. Shown to users via the NEWS command."),
			number("ftp_limit", "FTP Upload Limit (KB)", 5, "20", "1 or more",
				"Maximum file upload size in kilobytes for user FTP uploads (notes, files). Must be 1 or more; 0 is not unlimited, it falls back to 20."),
			text("required_conferences", "Required Conferences", 40, "General", "Comma-sep",
				"Conferences users cannot leave. SQLite starts with General, User Content, Help, 3270BBS; create_postgres_db.bash with General, 3270BBS, User content."),
			text("web3270_trusted_proxies", "Web3270 Trusted Proxies", 40, "", "CIDR list",
				"CIDRs whose X-Forwarded-For web3270 may believe for its per-IP cap. Needed behind a reverse proxy, or all clients share one address."),
			text("openai_api_key", "OpenAI API Key", 200, "", "",
				"Optional. Enables F2 AI correction, the editor's IMPROVE and @ai in chat. Text checked or asked is sent to OpenAI. Blank = off."),
		}},
	}
}

// wizard asks for the settings of a new BBS on a terminal.
type wizard struct {
	keys       *keyReader
	out        io.Writer
	size       func() (cols, rows int)
	pages      []wizardPage
	page, at   int // the page and the field on it
	top        int // the first field shown
	status     string
	warning    bool // status is one that may be ignored
	mayIgnore  bool // the next F10 writes in spite of the warning
	file       string
	dir        string // where the file browser starts
	existingDB string // a database file that is there already
}

func (w *wizard) fields() []*wizardField { return w.pages[w.page].fields }
func (w *wizard) field() *wizardField    { return w.fields()[w.at] }

func (w *wizard) find(key string) *wizardField {
	for _, p := range w.pages {
		for _, f := range p.fields {
			if f.key == key {
				return f
			}
		}
	}
	panic("no field " + key)
}

func (w *wizard) value(key string) string { return strings.TrimSpace(w.find(key).value) }
func (w *wizard) yes(key string) bool     { return w.value(key) == "yes" }

func (w *wizard) usesPG() bool {
	return slices.Contains([]string{"pg", "postgres", "postgresql"}, strings.ToLower(w.value("db")))
}

// skipped says whether a field cannot be reached, because of another field.
func (w *wizard) skipped(f *wizardField) bool {
	switch {
	case strings.HasPrefix(f.key, "db_"):
		return !w.usesPG()
	case strings.HasPrefix(f.key, "nje_"):
		return !w.yes("start_nje")
	}
	return false
}

// needsMail says whether a field has no use without a key for SendGrid.
func (w *wizard) needsMail(f *wizardField) bool {
	return w.value("SENDGRID_API_KEY") == "" &&
		slices.Contains([]string{"verify_newuser_email", "notify_admin_new_accounts", "max_emails_per_day"}, f.key)
}

func (w *wizard) step(by int) {
	page, at := w.page, w.at
	for {
		at += by
		if at < 0 || at >= len(w.pages[page].fields) {
			if page += by; page < 0 || page >= len(w.pages) {
				return
			}
			at = 0
			if by < 0 {
				at = len(w.pages[page].fields) - 1
			}
		}
		if !w.skipped(w.pages[page].fields[at]) {
			break
		}
	}
	w.page, w.at = page, at
}

func (w *wizard) turn(by int) {
	if p := w.page + by; p >= 0 && p < len(w.pages) {
		w.page, w.at, w.top = p, 0, 0
	}
}

// edit types a key into the field: there is no cursor to move in it.
func (w *wizard) edit(k string) {
	f := w.field()
	if w.needsMail(f) {
		return
	}
	switch {
	case f.kind == kindYesNo:
		if k != " " {
			return
		}
		f.value = map[string]string{"yes": "no", "no": "yes"}[f.value]
		if strings.HasPrefix(f.key, "start_") && w.yes("start_web3270") && !w.yes("start_httpd") {
			w.warn("Web3270 needs Start HTTP Server (the line above)")
		}
	case k == keyBackspace:
		if f.value != "" {
			_, n := utf8.DecodeLastRuneInString(f.value)
			f.value = f.value[:len(f.value)-n]
		}
	case utf8.RuneCountInString(k) == 1 && k >= " " && utf8.RuneCountInString(f.value) < f.size:
		f.value += k
	}
}

func (w *wizard) warn(s string) { w.status, w.warning = s, true }

// settings runs the pages. It returns false when the user gives up.
func (w *wizard) settings() (bool, error) {
	for {
		w.draw()
		k, err := w.keys.next()
		if err != nil {
			return false, err
		}
		may := w.mayIgnore
		w.status, w.warning, w.mayIgnore = "", false, false
		switch k {
		case keyAbort:
			return false, nil
		case keyF10:
			if err := w.check(); err != nil {
				w.status = err.Error()
				continue
			}
			if w.yes("start_web3270") && !w.yes("start_httpd") && !may {
				w.warn("Web3270 needs Start HTTP Server - press F10 again to save anyway")
				w.mayIgnore = true
				continue
			}
			if err := writeNew(w.file, w.text()); err != nil {
				w.status = "Error writing " + filepath.Base(w.file) + ": " + err.Error()
				continue
			}
			return true, nil
		case keyTab, keyDown, keyEnter:
			w.step(1)
		case keyBackTab, keyUp:
			w.step(-1)
		case keyPageDown:
			w.turn(1)
		case keyPageUp:
			w.turn(-1)
		case keyBrowse:
			if ext := map[string]string{"tlscert": ".crt", "tlskey": ".key"}[w.field().key]; ext != "" {
				file, err := w.browse(ext)
				if err != nil {
					return false, err
				}
				if file != "" {
					w.field().value = file
				}
			}
		default:
			w.edit(k)
		}
	}
}

// writeNew writes a file that only its owner may read. It never replaces one.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path)
	}
	return err
}

func portNumber(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil && n >= 1 && n <= 65535
}

// portList reads the ports of a field.
func portList(s string) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	var out []int
	for _, x := range strings.Split(s, ",") {
		x = strings.TrimSpace(x)
		n, ok := portNumber(x)
		switch {
		case x == "":
			return nil, errors.New("empty entry between commas")
		case !ok && strings.Contains(x, "-"):
			return nil, errors.New("no ranges, list each: " + x)
		case !ok:
			return nil, errors.New("not a port 1-65535: " + x)
		case slices.Contains(out, n):
			return nil, fmt.Errorf("port %d is listed twice", n)
		}
		if out = append(out, n); len(out) > 8 {
			return nil, errors.New("at most 8 ports allowed")
		}
	}
	return out, nil
}

// check finds the first thing that is wrong with the settings.
func (w *wizard) check() error {
	name := w.value("bbs_name")
	switch {
	case name == "":
		return errors.New("BBS Name is required")
	case utf8.RuneCountInString(name) > 10:
		return errors.New("BBS Name must be 10 characters or fewer")
	case strings.Contains(name, " "):
		return errors.New("BBS Name must not contain spaces")
	case w.value("dns_name") == "":
		return errors.New("DNS Name is required")
	case !w.usesPG() && strings.ToLower(w.value("db")) != "sqlite3":
		return errors.New("Database Engine must be sqlite3 or pg")
	}
	var plain []int
	for _, p := range w.pages {
		for _, f := range p.fields {
			v := strings.TrimSpace(f.value)
			n, err := strconv.Atoi(v)
			switch {
			case strings.HasPrefix(f.key, "nje_"):
			case strings.Contains(v, `"`):
				return fmt.Errorf("%s must not contain a double quote", f.label)
			case f.kind == kindPorts:
				list, err := portList(v)
				if err != nil {
					return fmt.Errorf("%s: %w", f.label, err)
				}
				for _, n := range list {
					if slices.Contains(plain, n) {
						return fmt.Errorf("%s: %d is also a TN3270 port", f.label, n)
					}
				}
				plain = append(plain, list...)
			case v == "":
			case f.kind == kindPort:
				if _, ok := portNumber(v); !ok {
					return fmt.Errorf("%s must be a number between 1 and 65535", f.label)
				}
			case f.key == "ftp_limit" && (err != nil || n < 1):
				return fmt.Errorf("%s must be 1 or more", f.label)
			case f.kind == kindNumber && (err != nil || n < 0):
				return fmt.Errorf("%s must be a non-negative number", f.label)
			case f.key == "required_conferences" && strings.Contains(v, "#"):
				return errors.New("Required Conferences must not contain '#'")
			case f.key == "web3270_trusted_proxies":
				for x := range strings.SplitSeq(v, ",") {
					x = strings.TrimSpace(x)
					_, err1 := netip.ParsePrefix(x)
					_, err2 := netip.ParseAddr(x)
					if x != "" && err1 != nil && err2 != nil {
						return errors.New("Not a CIDR or IP address: " + x)
					}
				}
			}
		}
	}
	if w.yes("start_nje") {
		return w.checkNJE()
	}
	return nil
}

func (w *wizard) line() nje.Line {
	port, _ := portNumber(w.value("nje_remote_port"))
	return nje.Line{Node: strings.ToUpper(w.value("nje_remote_node")), Addr: w.value("nje_remote_addr"), Port: port,
		Password: strings.ToUpper(w.value("nje_password")), NatOut: w.value("nje_remote_natout")}
}

func (w *wizard) checkNJE() error {
	local, ok := nje.NodeName(w.value("nje_local_node"))
	remote, ok2 := nje.NodeName(w.value("nje_remote_node"))
	_, ok3 := portNumber(w.value("nje_port"))
	_, ok4 := portNumber(w.value("nje_remote_port"))
	nat := w.value("nje_remote_natout")
	a, err := netip.ParseAddr(nat)
	switch {
	case !ok:
		return errors.New("Local Node Name: 1-8 characters of A-Z 0-9 @ # $")
	case w.value("nje_listen_ip") == "":
		return errors.New("NJE Listen Address is required (0.0.0.0 = all)")
	case strings.ContainsAny(w.value("nje_listen_ip"), "\"# \t"):
		return errors.New("NJE Listen Address must not contain blanks, quotes or #")
	case !ok3:
		return errors.New("NJE Port must be a number between 1 and 65535")
	case !ok2:
		return errors.New("Remote Node Name: 1-8 characters of A-Z 0-9 @ # $")
	case local == remote:
		return errors.New("Remote Node Name must differ from Local Node Name")
	case !ok4:
		return errors.New("Remote Port must be a number between 1 and 65535")
	case nat != "" && (err != nil || !a.Is4()):
		return errors.New("Public Address (NAT) must be an IPv4 address")
	}
	l := w.line()
	if err := l.Check(local); err != nil {
		return fmt.Errorf("NJE line: %w", err)
	}
	return nil
}

const wizardHead = `# %s — 3270BBS Configuration
# Generated by setup wizard
#
# Syntax:
#   Keys are case-insensitive: start_sshd and START_SSHD are one key.
#   On/off values accept yes/no, true/false, 1/0 and on/off.
#   A '#' starts a comment only at the start of a line or after a
#   space, so pass#word keeps its '#'. Quote a value to keep it
#   exactly as written: key="pass # word".
#   An unreadable value is reported on the console and the LOG
#   screen, and the built-in default is used instead.
`

const wizardDB = `# The default engine is sqlite3: everything lives in the local file
# named by sqlite_db, and nothing else has to be installed. For
# PostgreSQL set
# the engine to pg (postgres and postgresql are accepted too),
# create the database first with create_postgres_db.bash, and fill
# in the five keys above. Leaving the host or the port empty means
# localhost and 5432. The password is stored here in clear text, so
# keep this file readable only by the account running the BBS.
`

const wizardShared = `
# GLOBAL CHAT (shared with other 3270BBS instances)
# Needs a second PostgreSQL server, separate from the one in the
# DATABASE section above. All four keys are needed; with any of
# them missing, chat simply stays local to this BBS.
# globalchat_db_address=
# globalchat_db_port=5432
# globalchat_db_user=
# globalchat_db_password=
# The poll rate key below is accepted but has no effect: the
# cadence is a fixed 3 seconds whatever it says.
# globalchat_pollrate=1

# NEWSGROUPS
# Usenet-style newsgroups, again on a PostgreSQL server of their
# own. All five keys are needed.
# newsgroup_db_address=
# newsgroup_db_port=5432
# newsgroup_db_user=
# newsgroup_db_password=
# newsgroup_db_name=newsgroups
`

const wizardNJE = `
# NJE NODE (start_nje above). Each nje_line=N starts a block for
# one remote node; the nje_remote_*, nje_keepalive, nje_buffersize
# and nje_password lines below it belong to that node. A node
# without an address only accepts calls.
# nje_local_node=MYBBS
# nje_listen_ip=0.0.0.0
# nje_port=175
# nje_commands=all
# nje_inbox=nje_inbox
# nje_max_file=32
# nje_inbox_max=256
# nje_route=FARNODE,HOST1
# nje_default_route=HOST1
# nje_line=1
# nje_remote_node=HOST1
# nje_remote_addr=192.168.1.10
# nje_remote_port=175
# nje_keepalive=10
# nje_buffersize=8192
# nje_password=
# nje_remote_natout=203.0.113.7    (our public IPv4, behind NAT)
# nje_remote_natin=192.168.1.51    (local IPv4 to dial from)
`

const wizardRemotes = `
# REMOTE MAINFRAME CONNECTIONS
remote1=MVS3.8
remote1_description="MVS 3.8 TK5 community mainframe"
remote1_addr=www.moshix.tech
remote1_port=2300
`

// text is the configuration file with the settings.
func (w *wizard) text() string {
	var b strings.Builder
	put := func(key, v string) {
		always := slices.Contains([]string{"MOTD", "SENDGRID_API_KEY", "required_conferences"}, key)
		switch {
		case v == "":
			fmt.Fprintf(&b, "# %s=\n", key)
		case always || strings.ContainsAny(v, " \t#"):
			fmt.Fprintf(&b, "%s=\"%s\"\n", key, v)
		default:
			fmt.Fprintf(&b, "%s=%s\n", key, v)
		}
	}
	fmt.Fprintf(&b, wizardHead, filepath.Base(w.file))
	for _, p := range w.pages {
		fmt.Fprintf(&b, "\n# %s\n", p.title)
		for _, f := range p.fields {
			v := strings.TrimSpace(f.value)
			switch {
			case strings.HasPrefix(f.key, "nje_"):
				continue
			case f.kind == kindPorts:
				v = strings.ReplaceAll(v, " ", "")
			case f.kind == kindYesNo && w.needsMail(f):
				v = "no"
			}
			put(f.key, v)
		}
		switch p.title {
		case "DATABASE":
			db := config.SQLiteFile
			if w.existingDB != "" {
				db = w.existingDB
			}
			if w.usesPG() {
				b.WriteString("# ")
			}
			put("sqlite_db", db)
			b.WriteString(wizardDB)
		case "NJE NODE":
			if !w.yes("start_nje") {
				break
			}
			local, _ := nje.NodeName(w.value("nje_local_node"))
			l := w.line()
			l.Check(local) // fills in the defaults
			put("nje_local_node", local)
			put("nje_listen_ip", w.value("nje_listen_ip"))
			put("nje_port", w.value("nje_port"))
			fmt.Fprintf(&b, "nje_line=1\nnje_remote_node=%s\n", l.Node)
			if l.Addr != "" {
				put("nje_remote_addr", l.Addr)
			}
			fmt.Fprintf(&b, "nje_remote_port=%d\nnje_keepalive=%d\nnje_buffersize=%d\n", l.Port, l.Keepalive, l.BufSize)
			if l.Password != "" {
				put("nje_password", l.Password)
			}
			if l.NatOut != "" {
				put("nje_remote_natout", l.NatOut)
			}
		}
	}
	b.WriteString(wizardShared)
	if !w.yes("start_nje") {
		b.WriteString(wizardNJE)
	}
	b.WriteString(wizardRemotes)
	return b.String()
}

// The keys of the wizard. Every other key is the character typed.
const (
	keyAbort     = "abort"
	keyF10       = "f10"
	keyTab       = "tab"
	keyBackTab   = "backtab"
	keyEnter     = "enter"
	keyUp        = "up"
	keyDown      = "down"
	keyPageUp    = "pgup"
	keyPageDown  = "pgdn"
	keyBackspace = "bs"
	keyBrowse    = "browse"
	keyEscape    = "esc"
	keyOther     = "other"
)

var keySequences = map[string]string{
	"[A": keyUp, "OA": keyUp, "[B": keyDown, "OB": keyDown, "[Z": keyBackTab, "[5~": keyPageUp, "[6~": keyPageDown,
	"[18~": keyPageUp, "[19~": keyPageDown, "[21~": keyF10,
}

// keyReader turns what a terminal sends into keys.
type keyReader struct {
	in  <-chan []byte
	err error
	buf []byte
}

func readKeys(r io.Reader) *keyReader {
	c := make(chan []byte)
	k := &keyReader{in: c}
	go func() {
		defer close(c)
		for {
			b := make([]byte, 256)
			n, err := r.Read(b)
			if n > 0 {
				c <- b[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	return k
}

// more waits for input, for a while or, with 0, as long as it takes.
func (k *keyReader) more(wait time.Duration) bool {
	var late <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		late = t.C
	}
	select {
	case b, ok := <-k.in:
		if !ok {
			k.err = io.ErrUnexpectedEOF
		}
		k.buf = append(k.buf, b...)
		return ok
	case <-late:
		return false
	}
}

func (k *keyReader) next() (string, error) {
	const together = 100 * time.Millisecond // the bytes of one key follow each other closely
	for len(k.buf) == 0 {
		if !k.more(0) {
			return "", k.err
		}
	}
	take := func(n int) string {
		s := string(k.buf[:n])
		k.buf = k.buf[n:]
		return s
	}
	switch c := k.buf[0]; {
	case c == 0x1b:
		for {
			if n := escapeLen(k.buf); n > 0 {
				s := take(n)
				if n == 1 {
					return keyEscape, nil
				}
				if key := keySequences[s[1:]]; key != "" {
					return key, nil
				}
				return keyOther, nil
			}
			if !k.more(together) {
				if len(k.buf) == 1 {
					take(1)
					return keyEscape, nil
				}
				take(len(k.buf))
				return keyOther, nil
			}
		}
	case c == '\r':
		take(1)
		if len(k.buf) > 0 && k.buf[0] == '\n' {
			take(1)
		}
		return keyEnter, nil
	case c == 0x7f:
		take(1)
		return keyBackspace, nil
	case c < ' ':
		take(1)
		if key := map[byte]string{3: keyAbort, 6: keyBrowse, 8: keyBackspace, '\t': keyTab, '\n': keyEnter}[c]; key != "" {
			return key, nil
		}
		return keyOther, nil
	}
	for !utf8.FullRune(k.buf) && k.more(together) {
	}
	r, n := utf8.DecodeRune(k.buf)
	s := take(n)
	if r == utf8.RuneError || r >= 0x80 && r < 0xa0 {
		return keyOther, nil
	}
	return s, nil
}

// escapeLen is the length of the key sequence that b begins with, or 0 while
// it is not complete.
func escapeLen(b []byte) int {
	switch {
	case len(b) < 2:
		return 0
	case b[1] == 'O':
		if len(b) < 3 {
			return 0
		}
		return 3
	case b[1] != '[':
		return 1 // ESC, and then another key
	}
	for i := 2; i < len(b); i++ {
		if b[i] >= 0x40 && b[i] <= 0x7e {
			return i + 1
		}
	}
	return 0
}

// needsSetup says whether the configuration or the database is missing.
func needsSetup(path string) (bool, error) {
	if missing(path) {
		return true, nil
	}
	c, err := config.Load(path)
	if err != nil {
		return false, fmt.Errorf("please fix the configuration error in %s: %w", path, err)
	}
	return c.DBType == "sqlite3" && missing(c.SQLiteDB), nil
}

// openTerminal finds the terminal of the user, also when the output goes to a
// file: what is typed must not get into it.
func openTerminal() (in, out *os.File, err error) {
	if interactive() && term.IsTerminal(int(os.Stdout.Fd())) {
		return os.Stdin, os.Stdout, nil
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	return tty, tty, nil
}

// runSetup is the first start: it writes the configuration file and creates
// the database, whichever is missing. The result is an exit code.
func runSetup(path string) int {
	in, out, err := openTerminal()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Setup needs a terminal; standard output is not one and /dev/tty cannot be opened.\nPlease create %s and %s manually.\n",
			path, config.SQLiteFile)
		return exitNoTerminal
	}
	state, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error entering raw terminal mode:", err)
		return exitNoTerminal
	}
	w := &wizard{keys: readKeys(in), out: out, pages: wizardPages(), file: path, dir: ".", size: func() (int, int) {
		cols, rows, err := term.GetSize(int(out.Fd()))
		if err != nil {
			return 80, 24
		}
		return cols, rows
	}}
	code, said := w.run()
	fmt.Fprint(out, "\x1b[0m\x1b[?25h\r\n")
	term.Restore(int(in.Fd()), state)
	fmt.Fprintln(out, said)
	return code
}

// run asks for the settings and creates the database. It returns the exit
// code and what to say at the end.
func (w *wizard) run() (int, string) {
	fmt.Fprint(w.out, "\x1b[2J")
	name, wrote := filepath.Base(w.file), false
	if missing(w.file) {
		dir := filepath.Dir(w.file)
		for _, f := range []string{config.SQLiteFile, config.OldSQLiteFile} {
			if w.existingDB == "" && !missing(filepath.Join(dir, f)) {
				w.existingDB = f
			}
		}
		ok, err := w.settings()
		switch {
		case err != nil:
			return exitAborted, "Setup aborted: " + err.Error()
		case !ok:
			return exitAborted, "Setup aborted."
		}
		wrote = true
	}
	said := "Setup complete. Start 3270BBS again (start_bbs.bash restarts it automatically)."
	c, err := config.Load(w.file)
	if err != nil {
		return 1, fmt.Sprintf("%s: %v", name, err)
	}
	if c.DBType == "sqlite3" && missing(c.SQLiteDB) {
		if dir := filepath.Dir(c.SQLiteDB); missing(dir) {
			return 1, fmt.Sprintf("%s: sqlite_db=%s: directory %s does not exist", name, c.SQLiteDB, dir)
		}
		password := newPassword()
		done, err := w.database(c, password, wrote)
		db := filepath.Base(c.SQLiteDB)
		switch {
		case done:
		case !wrote:
			return exitAborted, fmt.Sprintf("Setup aborted. %s was left unchanged; %s was not created.", name, db)
		default:
			if err := os.Remove(w.file); err != nil {
				return exitAborted, fmt.Sprintf("Setup aborted. %s was not created, but the %s written by this run could not be removed: %v", db, name, err)
			}
			return exitAborted, fmt.Sprintf("Setup aborted. No files were created (%s was removed).", name)
		}
		if err != nil {
			return 1, "The database was not created: " + err.Error()
		}
		said += "\nLog on as admin with the password " + password + " and change it on the profile screen."
	} else {
		fmt.Fprint(w.out, "\x1b[2J\x1b[H")
	}
	return exitRestart, said
}
