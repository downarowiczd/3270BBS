package bbs

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/store"
)

func TestMentions(t *testing.T) {
	for text, want := range map[string]string{
		"hello @bcooper, and @Bcooper!":                     "bcooper",
		"mail bob@bcooper.com or <<red>>@annsmith<<green>>": "annsmith",
		"> @bcooper wrote this\n(@carlson)":                 "carlson",
		"@ nobody, 3@home":                                  "",
	} {
		if got := strings.Join(mentions(text), " "); got != want {
			t.Errorf("%q mentions %q, want %q", text, got, want)
		}
	}
}

func TestReminder(t *testing.T) {
	vienna, err := time.LoadLocation("Europe/Vienna")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 12, 31, 20, 15, 0, 0, vienna)
	for arg, want := range map[string]string{
		"30 bread":                   "2026-12-31 20:45 bread",
		"2h  call Bob":               "2026-12-31 22:15 call Bob",
		"3d pay":                     "2027-01-03 20:15 pay",
		"21:00 news":                 "2026-12-31 21:00 news",
		"8:30 breakfast":             "2027-01-01 08:30 breakfast",
		"2027-07-01 18:30 a meeting": "2027-07-01 18:30 a meeting",
		"2027-07-01 a meeting":       "",
		"2026-07-01 18:30 past":      "",
		"soon do it":                 "",
		"30":                         "",
		"25:00 late":                 "",
	} {
		at, text, err := reminder(arg, now)
		got := ""
		if err == nil {
			got = at.Format("2006-01-02 15:04 ") + text
		}
		if got != want {
			t.Errorf("REMIND %s: %q, want %q (%v)", arg, got, want, err)
		}
	}
}

func TestLastDue(t *testing.T) {
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	for clock, want := range map[string]string{"02:30": "24 02:30", "03:00": "24 03:00", "03:30": "23 03:30"} {
		if at, ok := lastDue(clock, now); !ok || at.Format("02 15:04") != want {
			t.Errorf("%s: %v", clock, at)
		}
	}
	if _, ok := lastDue("", now); ok {
		t.Error("a backup without a time")
	}
}

// TestNotifications posts in a topic and looks into the mailboxes.
func TestNotifications(t *testing.T) {
	c := config.Default()
	c.SQLiteDB = filepath.Join(t.TempDir(), "t.db")
	if err := store.CreateSQLite(c.SQLiteDB); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{DB: db}
	users := map[string]*store.User{}
	for _, n := range []string{"annsmit", "bcooper", "carlson", "dwilson"} {
		id, err := db.CreateUser(store.NewUser{Name: n, Password: "secret1", Email: n + "@example.com", Units: "metric"})
		if err != nil {
			t.Fatal(err)
		}
		users[n], _ = db.UserByID(id)
	}
	if err := db.SaveConference(store.Conference{ID: 1, Name: "General", Banned: "dwilson"}); err != nil {
		t.Fatal(err)
	}
	id, err := s.newTopic(users["annsmit"], 1, "Plans", "What do you think, @bcooper and @dwilson?")
	if err != nil {
		t.Fatal(err)
	}
	topic, err := db.Topic(users["annsmit"], id)
	if err != nil {
		t.Fatal(err)
	}
	db.Watch(users["bcooper"].ID, id, true)
	if _, err := s.reply(users["carlson"], topic, "I agree with @annsmit and @noreply, @carlson"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"annsmit": {`You were mentioned in topic "Plans":`},
		"bcooper": {`New reply in topic "Plans":`, `You were mentioned in topic "Plans":`},
		"carlson": nil,
		"dwilson": nil,
	} {
		l, err := db.Messages(users[name].ID, false, "")
		var got []string
		for _, m := range l {
			head, _, _ := strings.Cut(m.Text, "\n")
			got = append(got, head)
			if m.NoticeTopic() != "Plans" {
				t.Errorf("F12 would not find the topic of %q", head)
			}
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s has %q, want %q (%v)", name, got, want, err)
		}
	}
	db.FlagTopic(id, false, true)
	if _, err := s.reply(users["carlson"], topic, "one more"); refused(err) != "This topic is locked" {
		t.Errorf("reply in a locked topic: %v", err)
	}
}
