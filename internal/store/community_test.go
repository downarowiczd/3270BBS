package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/downarowiczd/3270BBS/internal/config"
)

func ids(l []UnreadTopic) (out []int64) {
	for _, t := range l {
		out = append(out, t.ID, t.New, t.First)
	}
	return out
}

func same(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNewPosts(t *testing.T) {
	d := open(t)
	ann, bob := add(t, d, "annsmith"), add(t, d, "bcooper")
	n, u := must[int64](t), must[[]UnreadTopic](t)
	one := n(d.CreateTopic(ann.ID, 1, "One", "first"))
	reply := n(d.Reply(ann.ID, one, "second"))
	two := n(d.CreateTopic(ann.ID, 2, "Two", "first"))
	first := reply - 1

	if l := u(d.NewPosts(ann)); len(l) != 0 {
		t.Errorf("own posts are new: %v", l)
	}
	if got := ids(u(d.NewPosts(bob))); !same(got, []int64{two, 1, reply + 1, one, 2, first}) {
		t.Errorf("without subscriptions: %v", got)
	}
	if err := d.Subscribe(bob.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := ids(u(d.NewPosts(bob))); !same(got, []int64{one, 2, first}) {
		t.Errorf("subscribed: %v", got)
	}
	if err := errors.Join(d.MarkTopicRead(bob.ID, one, reply), d.MarkTopicRead(bob.ID, one, first)); err != nil {
		t.Fatal(err)
	}
	if l := u(d.NewPosts(bob)); len(l) != 0 {
		t.Errorf("read, but new: %v", l)
	}
	if err := d.Watch(bob.ID, two, true); err != nil {
		t.Fatal(err)
	}
	if l := u(d.NewPosts(bob)); len(l) != 1 || l[0].ID != two || !l[0].Watched.On() || l[0].LastBy != "annsmith" {
		t.Errorf("watched: %v", l)
	}
	if err := d.MarkAllRead(bob.ID, n(d.LatestPost())); err != nil {
		t.Fatal(err)
	}
	last := n(d.Reply(ann.ID, one, "third"))
	if got := ids(u(d.NewPosts(bob))); !same(got, []int64{one, 1, last}) {
		t.Errorf("after all was read: %v", got)
	}
	if err := d.SaveConference(Conference{ID: 1, Name: "General", Banned: "bcooper"}); err != nil {
		t.Fatal(err)
	}
	if l := u(d.NewPosts(bob)); len(l) != 0 {
		t.Errorf("banned user sees %v", l)
	}
	if err := d.DeleteTopic(two); err != nil {
		t.Fatal(err)
	}
	if l := must[[]Topic](t)(d.Watched(bob)); len(l) != 0 {
		t.Errorf("deleted topic is watched: %v", l)
	}
}

func TestWatch(t *testing.T) {
	d := open(t)
	ann, bob, carl := add(t, d, "annsmith"), add(t, d, "bcooper"), add(t, d, "carlson")
	id := must[int64](t)(d.CreateTopic(ann.ID, 1, "One", "first"))
	tell := func() []int64 { t.Helper(); return must[[]int64](t)(d.Participants(id, carl.ID)) }
	if got := tell(); !same(got, []int64{ann.ID}) {
		t.Errorf("author: %v", got)
	}
	d.Watch(bob.ID, id, true)
	if got := tell(); !same(got, []int64{ann.ID, bob.ID}) {
		t.Errorf("watcher: %v", got)
	}
	d.OptOut(bob.ID, id)
	if got := tell(); !same(got, []int64{ann.ID}) || d.Watches(bob.ID, id) {
		t.Errorf("opted out: %v", got)
	}
	d.Watch(bob.ID, id, true)
	if got := tell(); !same(got, []int64{ann.ID, bob.ID}) {
		t.Errorf("watching again: %v", got)
	}
}

func TestPinsLocksReports(t *testing.T) {
	d := open(t)
	ann, bob := add(t, d, "annsmith"), add(t, d, "bcooper")
	admin := must[*User](t)(d.UserByName("admin"))
	old := must[int64](t)(d.CreateTopic(ann.ID, 1, "Old", "first"))
	must[int64](t)(d.CreateTopic(ann.ID, 1, "New", "first"))
	if err := d.FlagTopic(old, true, true); err != nil {
		t.Fatal(err)
	}
	if l := must[[]Topic](t)(d.Topics(ann, 1, "")); l[0].ID != old || !l[0].Pinned.On() || !l[0].Locked.On() {
		t.Errorf("pinned topic is not on top: %+v", l)
	}
	if l := must[[]Topic](t)(d.Topics(ann, 0, "")); l[0].ID == old {
		t.Error("pinned topic is on top of the list of all conferences")
	}
	post := must[[]Post](t)(d.Posts(old))[0]
	if err := d.EditOwnPost(ann.ID, post.ID, "another"); !errors.Is(err, ErrLocked) {
		t.Errorf("edited in a locked topic: %v", err)
	}
	if err := d.FlagTopic(old, true, false); err != nil || d.Locked(old) {
		t.Errorf("still locked: %v", err)
	}

	if err := d.ReportPost(bob.ID, post.ID, "spam"); err != nil {
		t.Fatal(err)
	}
	if d.ReportPost(bob.ID, post.ID, "spam") == nil {
		t.Error("reported twice")
	}
	if l := must[[]Report](t)(d.Reports(admin)); len(l) != 1 || l[0].By != "bcooper" || l[0].Author != "annsmith" || l[0].Reason != "spam" {
		t.Errorf("reports: %+v", l)
	}
	d.CloseReports(post.ID, admin.ID)
	if l := must[[]Report](t)(d.Reports(admin)); len(l) != 0 {
		t.Errorf("closed, but listed: %+v", l)
	}
}

func TestEvents(t *testing.T) {
	d := open(t)
	ann, bob := add(t, d, "annsmith"), add(t, d, "bcooper")
	now := Now()
	list := func(u *User) []CalendarEvent { t.Helper(); return must[[]CalendarEvent](t)(d.Events(u.ID, now, 0)) }
	meet := CalendarEvent{UserID: ann.ID, Title: "Meeting", Starts: now + 7200}
	meet.ID = must[int64](t)(d.SaveEvent(ann.ID, meet, 60))
	must[int64](t)(d.SaveEvent(ann.ID, CalendarEvent{UserID: ann.ID, Title: "Dentist", Starts: now + 3600, Private: 1}, -1))
	if l := list(ann); len(l) != 2 || l[0].Title != "Dentist" || l[0].Minutes != -1 || l[1].Minutes != 60 {
		t.Errorf("owner: %+v", l)
	}
	if l := list(bob); len(l) != 1 || l[0].ID != meet.ID || l[0].Minutes != -1 || l[0].Reminded != 1 {
		t.Errorf("others: %+v", l)
	}
	due := func() int { t.Helper(); return len(must[[]Due](t)(d.DueReminders())) }
	if err := d.Remind(bob.ID, &meet, 120); err != nil {
		t.Fatal(err)
	}
	if a, b := due(), due(); a != 1 || b != 0 {
		t.Errorf("reminders sent %d and %d", a, b)
	}
	// The event moves to a later day: bob is reminded once more.
	meet.Starts += 86400
	must[int64](t)(d.SaveEvent(ann.ID, meet, 60))
	if n := due(); n != 0 {
		t.Errorf("%d reminders too early", n)
	}
	meet.Starts -= 86400
	must[int64](t)(d.SaveEvent(ann.ID, meet, 60))
	if n := due(); n != 1 {
		t.Errorf("%d reminders after the event has moved", n)
	}
	// A moderator changes the event of ann, whose reminder stays.
	admin := must[*User](t)(d.UserByName("admin"))
	must[int64](t)(d.SaveEvent(admin.ID, meet, -1))
	if l := list(ann); l[1].Minutes != 60 {
		t.Errorf("reminder of the owner after a change by another: %d", l[1].Minutes)
	}
	// A private event reminds only its owner.
	meet.Private = 1
	must[int64](t)(d.SaveEvent(ann.ID, meet, 60))
	if l := list(ann); l[1].Reminded != 1 {
		t.Errorf("private event reminds %d", l[1].Reminded)
	}
	if _, err := d.CalendarEvent(bob.ID, meet.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("private event shown to others: %v", err)
	}
	if err := d.CloseAccount(ann.ID); err != nil {
		t.Fatal(err)
	}
	if n := d.count("SELECT COUNT(*) FROM events"); n != 0 {
		t.Errorf("%d private events of a closed account", n)
	}
}

func TestBackup(t *testing.T) {
	d := open(t)
	add(t, d, "annsmith")
	dir := filepath.Join(t.TempDir(), "backups")
	for _, n := range []string{"t-20200101-000000.db", "t-20200102-000000.db", "other-20200101-000000.db", "t-notes.db"} {
		os.MkdirAll(dir, 0o700)
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	name, err := d.Backup(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if i, err := os.Stat(name); err != nil || runtime.GOOS != "windows" && i.Mode().Perm()&0o077 != 0 {
		t.Errorf("others can read the copy: %v %v", i.Mode(), err)
	}
	l, _ := os.ReadDir(dir)
	var got []string
	for _, e := range l {
		got = append(got, e.Name())
	}
	if len(got) != 4 || got[0] != "other-20200101-000000.db" || got[1] != "t-20200102-000000.db" || got[2] != filepath.Base(name) || got[3] != "t-notes.db" {
		t.Errorf("files: %v", got)
	}
	c := config.Default()
	c.SQLiteDB = name
	x, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if _, err := x.Authenticate("annsmith", "secret1"); err != nil {
		t.Error("the copy lacks the user:", err)
	}
}
