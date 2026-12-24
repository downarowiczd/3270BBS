package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/store"
)

const (
	tDown  = "\x1b[B"
	tPgDn  = "\x1b[6~"
	tF10   = "\x1b[21~"
	tErase = "\x7f"
)

// setupWith runs the wizard with the keys that are typed.
func setupWith(t *testing.T, dir, typed string) (code int, said, screen string) {
	t.Helper()
	var out strings.Builder
	w := &wizard{keys: readKeys(strings.NewReader(typed)), out: &out, pages: wizardPages(), dir: dir,
		file: filepath.Join(dir, "3270bbs.cnf"), size: func() (int, int) { return 80, 24 }}
	code, said = w.run()
	return code, said, out.String()
}

func TestWizard(t *testing.T) {
	dir := t.TempDir()
	typed := strings.Repeat(tErase, 9) + "Test" + tDown + tDown + "Hello # you" + // general
		tPgDn + tPgDn + ",3271" + // ports
		tPgDn + tPgDn + " " + tDown + "mybbs" + strings.Repeat(tDown, 3) + "far" + tDown + "far.example" + // NJE
		tF10 + tF10
	code, said, _ := setupWith(t, dir, typed)
	if code != exitRestart {
		t.Fatal(code, said)
	}
	c, err := config.Load(filepath.Join(dir, "3270bbs.cnf"))
	if err != nil {
		t.Fatal(err)
	}
	if c.BBSName != "Test" || c.MOTD != "Hello # you" || len(c.Ports) != 2 || !c.NJE.Start || len(c.Warnings) > 0 {
		t.Errorf("%+v", c)
	}
	if l := c.NJE.Lines; len(l) != 1 || l[0].Node != "FAR" || l[0].Addr != "far.example" {
		t.Errorf("NJE lines: %+v", l)
	}
	db, err := store.Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, after, _ := strings.Cut(said, "with the password ")
	password, _, _ := strings.Cut(after, " ")
	if _, err := db.Authenticate("admin", password); err != nil || len(password) < 8 {
		t.Errorf("admin cannot log on with %q: %v", password, err)
	}
	if need, err := needsSetup(filepath.Join(dir, "3270bbs.cnf")); need || err != nil {
		t.Error("the setup would run again", err)
	}
}

func TestWizardAborted(t *testing.T) {
	for name, typed := range map[string]string{"settings": "\x03", "database": tF10 + "\x03", "lost terminal": tF10} {
		dir := t.TempDir()
		if code, said, _ := setupWith(t, dir, typed); code != exitAborted || !strings.HasPrefix(said, "Setup aborted") {
			t.Error(name, code, said)
		}
		if l, _ := os.ReadDir(dir); len(l) != 0 {
			t.Errorf("%s: %v is left", name, l)
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "3270bbs.cnf")
	os.WriteFile(file, []byte("bbs_name=x\n"), 0o600)
	if code, _, screen := setupWith(t, dir, "\x03"); code != exitAborted || !strings.Contains(screen, "3270bbs.db is missing") {
		t.Error("the database is not asked for", code)
	}
	if missing(file) {
		t.Error("the configuration that was there is gone")
	}
}

func TestWizardMessages(t *testing.T) {
	for _, x := range [][2]string{
		{strings.Repeat(tErase, 9), "BBS Name is required"},
		{tErase + " x", "BBS Name must not contain spaces"},
		{tDown + tDown + `"`, "Message of the Day must not contain a double quote"},
		{tPgDn + "x", "Database Engine must be sqlite3 or pg"},
		{tPgDn + tPgDn + ",,1", "TN3270 Port: empty entry between commas"},
		{tPgDn + tPgDn + ",1-5", "TN3270 Port: no ranges, list each: 1-5"},
		{tPgDn + tPgDn + ",3270", "TN3270 Port: port 3270 is listed twice"},
		{tPgDn + tPgDn + ",1,2,3,4,5,6,7,8", "TN3270 Port: at most 8 ports allowed"},
		{tPgDn + tPgDn + ",2023", "TLS Port: 2023 is also a TN3270 port"},
		{tPgDn + tPgDn + tDown + tDown + "9", "HTTP Port must be a number between 1 and 65535"},
		{strings.Repeat(tPgDn, 3) + tDown + tDown + " " + "\x1b[A ", "Web3270 needs Start HTTP Server - press F10 again"},
		{strings.Repeat(tPgDn, 4) + " ", "Local Node Name: 1-8 characters"},
		{strings.Repeat(tPgDn, 7) + tDown + tErase + tErase + "0", "FTP Upload Limit (KB) must be 1 or more"},
		{strings.Repeat(tPgDn, 7) + tDown + tDown + "#", "Required Conferences must not contain '#'"},
		{strings.Repeat(tPgDn, 7) + tDown + tDown + tDown + "10.0.0.0/8, x", "Not a CIDR or IP address: x"},
	} {
		if _, _, screen := setupWith(t, t.TempDir(), x[0]+tF10+"\x03"); !strings.Contains(screen, x[1]) {
			t.Errorf("no message %q", x[1])
		}
	}
}

func TestKeyReader(t *testing.T) {
	r, wr := io.Pipe()
	k := readKeys(r)
	go func() {
		for _, s := range []string{"a\x1b[", "21~é", "\x1b", "\r\n\t\x1b[Z\x1b[99~z\x06"} {
			wr.Write([]byte(s))
		}
		wr.Close()
	}()
	// The lone ESC and the CR after it arrive together or apart; both are ESC and ENTER.
	for _, want := range []string{"a", keyF10, "é", keyEscape, keyEnter, keyTab, keyBackTab, keyOther, "z", keyBrowse} {
		if got, err := k.next(); err != nil || got != want {
			t.Errorf("%q %v, want %q", got, err, want)
		}
	}
	if _, err := k.next(); err == nil {
		t.Error("the end of the input is not an error")
	}
}

func TestBrowse(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "certs"), 0o700)
	for _, f := range []string{"b.pem", "A.CRT", "x.key", ".c.pem"} {
		os.WriteFile(filepath.Join(dir, "certs", f), nil, 0o600)
	}
	if got := strings.Join(browseList(filepath.Join(dir, "certs"), ".crt"), " "); got != "../ A.CRT b.pem" {
		t.Error(got)
	}
	_, _, screen := setupWith(t, dir, strings.Repeat(tPgDn, 5)+"\x06"+tDown+"\r"+tDown+tDown+"\r\x03")
	if !strings.Contains(screen, "File Browser (.crt, .pem)") || !strings.Contains(screen[strings.LastIndex(screen, "TLS Certificate File"):], ".pem") {
		t.Error("the file is not taken over")
	}
}
