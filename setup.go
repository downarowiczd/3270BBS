package main

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/store"
)

var stdin = bufio.NewReader(os.Stdin)

func interactive() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// ask returns the answer to a question, or the default without a terminal.
func ask(question, def string) string {
	if !interactive() {
		return def
	}
	fmt.Printf("%s [%s]: ", question, def)
	s, err := stdin.ReadString('\n')
	if s = strings.TrimSpace(s); err != nil || s == "" {
		return def
	}
	return s
}

// readPassword reads a line without showing it on a terminal.
func readPassword(prompt string) (string, error) {
	fmt.Print(prompt)
	if interactive() {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		return string(b), err
	}
	s, err := stdin.ReadString('\n')
	if s != "" {
		err = nil
	}
	return strings.TrimRight(s, "\r\n"), err
}

// setup is the first start: it writes the configuration file and creates the
// database when they do not exist.
func setup(path string) error {
	if missing(path) {
		fmt.Println("There is no " + path + " yet. Press ENTER to take the value in brackets.")
		yes := func(q, def string) string {
			if v, ok := config.Bool(ask(q+" (yes/no)", def)); ok && v {
				return "yes"
			}
			return "no"
		}
		var b strings.Builder
		line := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
		line("# Configuration of 3270BBS. ConfigurationFile_HowTo.md explains every key.")
		line("bbs_name=%q", ask("Name of the BBS, up to 10 characters", "Forum3270"))
		line("dns_name=%s", ask("Host name of this system", "localhost"))
		line("MOTD=%q", ask("Message of the day", "Welcome to the BBS"))
		line("show_logon_stats=yes\n\n# Database\ndb=sqlite3\nsqlite_db=3270bbs.db\n\n# TN3270")
		line("port=%s", ask("Port for TN3270", "3270"))
		line("start_tls=no\n# tlsport=2023\n# tlscert=fullchain.pem\n# tlskey=privkey.pem\n\n# Other services")
		line("start_httpd=%s", yes("Start the web server", "yes"))
		line("httpd_port=%s", ask("Port of the web server", "9000"))
		line("start_web3270=%s", yes("Start the 3270 terminal for web browsers", "yes"))
		line("start_ftpd=%s\nftp_port=2100", yes("Start the FTP server", "no"))
		line("start_sshd=%s\nsshd_port=2222", yes("Start the SSH server", "no"))
		line("start_fingerd=no\nfingerd_port=79\nstart_smtpd=no\nsmtp_port=2525\nstart_proxy3270=yes")
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			return err
		}
	}
	c, err := config.Load(path)
	if err != nil {
		return fmt.Errorf("please fix the configuration error in %s: %w", path, err)
	}
	if c.DBType != "sqlite3" || !missing(c.SQLiteDB) {
		return nil
	}
	if err := store.CreateSQLite(c.SQLiteDB); err != nil {
		return err
	}
	pw := initialPassword()
	db, err := store.Open(c)
	if err != nil {
		return err
	}
	defer db.Close()
	u, err := db.UserByName("admin")
	if err != nil {
		return err
	}
	if err := db.SetPassword(u.ID, pw); err != nil {
		return err
	}
	fmt.Printf("\nThe database %s has been created.\nLog on as admin with the password %s and change it on the profile screen.\n\n", c.SQLiteDB, pw)
	return nil
}

// initialPassword asks for the password of the operator or makes one up.
func initialPassword() string {
	for interactive() {
		pw, err := readPassword("Password for the user admin (ENTER for a random one): ")
		if err != nil || pw == "" {
			break
		}
		if err := store.CheckPassword(pw); err != nil {
			fmt.Println(err)
			continue
		}
		return pw
	}
	return strings.ToLower(rand.Text()[:8])
}
