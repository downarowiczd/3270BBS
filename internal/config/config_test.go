package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func load(t *testing.T, text string) *Config {
	t.Helper()
	f := filepath.Join(t.TempDir(), "3270bbs.cnf")
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(f)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSyntax(t *testing.T) {
	c := load(t, `
# comment
  START_sshd = Yes  # note
start_fingerd=maybe
db_password=pa#ss
MOTD="a # b" # dropped
bbs_name=ABCDEFGHIJKL
port=3270,3271,3270,70000,
tlsport=3271,2023
httpd_port=90x0
required_conferences="General","User content"
required_conferences="Off # Topic"
`)
	if !c.StartSSH || c.StartFinger || c.DBPassword != "pa#ss" || c.MOTD != "a # b" || c.BBSName != "ABCDEFGHIJ" {
		t.Errorf("unexpected values: %+v", c)
	}
	if !reflect.DeepEqual(c.Ports, []int{3270, 3271}) || !reflect.DeepEqual(c.TLSPorts, []int{2023}) || c.HTTPPort != 9000 {
		t.Errorf("ports %v %v %d", c.Ports, c.TLSPorts, c.HTTPPort)
	}
	if want := []string{"General", "User content", "Off"}; !reflect.DeepEqual(c.RequiredConferences, want) {
		t.Errorf("conferences %q", c.RequiredConferences)
	}
	if got := strings.Join(c.Warnings, "\n"); strings.Count(got, "\n") != 6 {
		t.Errorf("warnings:\n%s", got)
	}
}

func TestRemotes(t *testing.T) {
	c := load(t, `
remote3=C
remote3_addr="c.example" # x
remote3_port=1111 # main
remote1=A
remote1_port=1
remote11=K
remote11_description="K host"
remote11_addr=k.example
remote11_port=23
`)
	want := []Remote{{"C", "", "c.example", "1111"}, {"K", "K host", "k.example", "23"}}
	if !reflect.DeepEqual(c.Remotes, want) {
		t.Errorf("got %+v", c.Remotes)
	}
}

func TestBackupKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "3270bbs.cnf")
	for text, want := range map[string]string{
		"":                          " backups 7",
		"backup_time=03:30 # night": "03:30 backups 7",
		"backup_time=3am":           " backups 7",
		"backup_time=23:00\nbackup_keep=0\nbackup_dir=copies": "23:00 copies 0",
	} {
		if err := os.WriteFile(path, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(c.BackupTime, " ", filepath.Base(c.BackupDir), " ", c.BackupKeep); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
		if filepath.Dir(c.BackupDir) != filepath.Dir(path) {
			t.Errorf("backups go to %s", c.BackupDir)
		}
	}
}
