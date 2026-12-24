package bbs

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/downarowiczd/3270BBS/internal/nje"
)

func TestNJECommands(t *testing.T) {
	for in, want := range map[string][2]string{
		"CPQ NAMES": {"CPQ NAMES"}, "CP Q N": {"CPQ NAMES"}, "QUERY NAMES": {"CPQ NAMES"}, "D TS,L": {"CPQ NAMES"}, "$D A": {"CPQ NAMES"}, "DISPLAY T": {"CPQ TIME"},
		"CPQ USER BOB1": {"CPQ USER name", "BOB1"}, "Q SYS": {"Q SYS"}, "Q SYS ROUTES": {"Q ROUTES"}, "D NJE": {"Q LINKS"}, "D NJE,ZVM": {"Q node", "ZVM"},
		"Q ZVM": {"Q node", "ZVM"}, "D NJE,ROUTES": {"D ROUTES"}, "HELP": {"HELP"}, "D CMDS": {"D COMMANDS"}, "FORCE BOB1": {}, "": {},
	} {
		if cmd, arg := njeMatch(in); cmd != want[0] || arg != want[1] {
			t.Errorf("%q: %q %q, want %q", in, cmd, arg, want)
		}
	}
}

func TestNOTE(t *testing.T) {
	l := noteLines("ANN", "BBS1", njeAddress{"BOB", "ZVM"}, []njeAddress{{"CARL", "MVS"}, {"DORA", "MVS"}}, "|Hi", strings.Repeat("word ", 40), time.Unix(0, 0).UTC())
	want := []string{"Date: 1 January 1970, 00:00:00 +0000", "From: ANN at BBS1", "To:   BOB at ZVM", "cc:   CARL at MVS, DORA at MVS"}
	if !slices.Equal(l[:4], want) {
		t.Errorf("%q", l[:4])
	}
	for _, r := range noteRecords(l) {
		if len(r) != 80 {
			t.Errorf("a record of %d bytes", len(r))
		}
	}
	if got := noteSubject(l, "ANN@BBS1"); got != "|Hi" {
		t.Errorf("subject %q", got)
	}
	if !isNJENote(&nje.Arrival{Lines: l}) || isNJENote(&nje.Arrival{Lines: []string{"//JOB1 JOB"}}) {
		t.Error("NOTE not told from a data set")
	}
	if got := noteSubject([]string{"From: X at Y", "", "Subject: no"}, "X@Y"); got != "NOTE from X@Y" {
		t.Errorf("subject %q", got)
	}
}

func TestPieces(t *testing.T) {
	text := strings.TrimSpace(strings.Repeat("some words ", 30))
	l := pieces(text, 124)
	if strings.Join(l, " ") != text || len(l) != 3 {
		t.Errorf("%q", l)
	}
	if l := pieces(strings.Repeat("x", 250), 124); len(l) != 3 || len(l[0]) != 124 {
		t.Errorf("%q", l)
	}
}
