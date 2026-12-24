package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/downarowiczd/3270BBS/internal/nje"
)

const njeFileText = `bbs_name=Test
start_nje=yes   # the node
nje_local_node=moshix
nje_port=1750
nje_line=1
nje_remote_node=HOUCICS
nje_remote_addr=host.example.com   # Houston
nje_remote_port=4002
# a comment
nje_line=2
nje_remote_node=GONJE
nje_line=3
nje_remote_node=MOSHIX
nje_line=4
nje_remote_node=GONJE
nje_line=5
nje_keepalive=5000
nje_remote_node=BAD
nje_route=FAR,HOUCICS,GONJE
nje_route=FAR,GONJE
nje_route=X,NOWHERE
port=3270
`

func loadNJE(t *testing.T, path string) *Config {
	t.Helper()
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNJE(t *testing.T) {
	path := filepath.Join(t.TempDir(), "3270bbs.cnf")
	if err := os.WriteFile(path, []byte(njeFileText), 0o600); err != nil {
		t.Fatal(err)
	}
	c := loadNJE(t, path)
	n := c.NJE
	if !n.Start || n.Local != "MOSHIX" || n.Port != 1750 || len(n.Lines) != 2 || n.Lines[0].Port != 4002 || n.Lines[1].Port != 175 {
		t.Errorf("%+v", n)
	}
	if len(n.Routes) != 1 || n.Routes[0].String() != "FAR,HOUCICS,GONJE" {
		t.Errorf("routes %v", n.Routes)
	}
	if len(c.Warnings) != 6 {
		t.Errorf("%d warnings:\n%s", len(c.Warnings), strings.Join(c.Warnings, "\n"))
	}
	if n.Inbox == "" || refuseInbox(filepath.Dir(path), filepath.Dir(path)) == "" || refuseInbox("/etc/x") == "" {
		t.Error("nje_inbox")
	}

	l := n.Lines[0]
	l.Port, l.Keepalive = 4003, 20
	if err := SaveNJELine(path, l); err != nil {
		t.Fatal(err)
	}
	if err := SaveNJELine(path, nje.Line{Number: 7, Node: "NEW", Port: 175, Keepalive: 10, BufSize: 8192, Password: "a#b"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveNJERoute(path, nje.Route{Dest: "FAR", Via: "NEW"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveNJEDefault(path, "HOUCICS"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteNJELine(path, "GONJE"); err != nil {
		t.Fatal(err)
	}
	n = loadNJE(t, path).NJE
	b, _ := os.ReadFile(path)
	if len(n.Lines) != 3 || n.Lines[0] != l || n.Lines[2].Password != "a#b" || n.Default != "HOUCICS" || len(n.Routes) != 1 || n.Routes[0].Via != "NEW" {
		t.Errorf("%+v\n%s", n, b)
	}
	for _, keep := range []string{"# the node", "# Houston", "# a comment", "port=3270", "nje_keepalive=20"} {
		if !strings.Contains(string(b), keep) {
			t.Errorf("%q is lost:\n%s", keep, b)
		}
	}
	if err := SaveNJERoute(path, nje.Route{Dest: "FAR"}); err != nil || len(loadNJE(t, path).NJE.Routes) != 0 {
		t.Error("route not removed", err)
	}
}
