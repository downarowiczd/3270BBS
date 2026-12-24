package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/downarowiczd/3270BBS/internal/config"
)

func open(t *testing.T) *DB {
	t.Helper()
	c := config.Default()
	c.SQLiteDB = filepath.Join(t.TempDir(), "t.db")
	if err := CreateSQLite(c.SQLiteDB); err != nil {
		t.Fatal(err)
	}
	d, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func add(t *testing.T, d *DB, name string) *User {
	t.Helper()
	id, err := d.CreateUser(NewUser{Name: name, Password: "secret1", Email: name + "@example.com", City: "Endicott", Units: "metric", TimeZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := d.UserByID(id)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func must[T any](t *testing.T) func(v T, err error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestAccounts(t *testing.T) {
	d := open(t)
	if _, err := d.Authenticate("ADMIN", "admin"); err != nil {
		t.Error("admin cannot log on:", err)
	}
	if _, err := d.Authenticate("noreply", "noreply"); err == nil {
		t.Error("system account logged on")
	}
	bob := add(t, d, "bcooper")
	if _, err := d.ResetPassword("bcooper", "bcooper@example.com", "endicot"); err != nil {
		t.Error("one typing error must be forgiven:", err)
	}
	if _, err := d.ResetPassword("bcooper", "bcooper@example.com", "Denver"); err == nil {
		t.Error("wrong city accepted")
	}
	if _, err := d.ResetPassword("admin", "admin@localhost.local", ""); err == nil {
		t.Error("admin password reset")
	}
	id := must[int64](t)(d.CreateTopic(bob.ID, 1, "Hello", "first post"))
	if err := d.CloseAccount(bob.ID); err != nil {
		t.Fatal(err)
	}
	admin := must[*User](t)(d.UserByName("admin"))
	if tp := must[*Topic](t)(d.Topic(admin, id)); tp.Author != "closed" {
		t.Errorf("author %q", tp.Author)
	}
	if !d.NameTaken("BCooper") {
		t.Error("name of a closed account is free")
	}
}

func TestForum(t *testing.T) {
	d := open(t)
	a, b := add(t, d, "jbrooks"), add(t, d, "mmartin")
	id := must[int64](t)(d.CreateTopic(a.ID, 1, "100% green", "one two three four"))
	r := must[int64](t)(d.Reply(b.ID, id, "a reply with <<red>>eight<</red>> words in it okay"))
	if l := must[[]Topic](t)(d.Topics(a, 0, "0%")); len(l) != 1 || l[0].Posts != 2 {
		t.Errorf("search by title: %+v", l)
	}
	if l := must[[]Topic](t)(d.Topics(a, 1, "EIGHT")); len(l) != 1 {
		t.Errorf("search in posts: %+v", l)
	}
	if ok := must[bool](t)(d.LikeTopic(b.ID, id)); !ok {
		t.Error("first like not counted")
	}
	if ok := must[bool](t)(d.LikeTopic(b.ID, id)); ok {
		t.Error("second like counted")
	}
	if err := d.EditOwnPost(b.ID, r, "too short"); err == nil {
		t.Error("post cut to less than half")
	}
	if err := d.EditOwnPost(b.ID, r, "a reply of at least five words"); err != nil {
		t.Error(err)
	}
	if err := d.EditOwnPost(b.ID, r, "a reply of at least five words again"); err == nil {
		t.Error("post edited twice")
	}
	if p := must[*Post](t)(d.NthLatestPost(a, 1)); p.ID != r {
		t.Errorf("latest post %d", p.ID)
	}
	if err := d.DeletePost(r - 1); err == nil || !strings.Contains(err.Error(), "first post") {
		t.Error("first post deleted")
	}
	if err := d.SaveConference(Conference{ID: 1, Name: "General", Banned: "x, MMARTIN"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Topic(b, id); !errors.Is(err, ErrNotFound) {
		t.Error("banned user reads topic")
	}
	// Points: topic 5, like 1.
	if err := d.UpdateKarma(a); err != nil || a.Karma != 6 {
		t.Errorf("karma %d, %v", a.Karma, err)
	}
}

func TestPoll(t *testing.T) {
	d := open(t)
	a, b := add(t, d, "jbrooks"), add(t, d, "mmartin")
	id := must[int64](t)(d.CreatePoll(a.ID, "Emulator?", []string{"x3270", "wc3270", "Vista", "Mocha"}, true))
	if err := errors.Join(d.Vote(a.ID, id, []int{0, 1}), d.Vote(b.ID, id, []int{1, 0, 3})); err != nil {
		t.Fatal(err)
	}
	if d.Vote(a.ID, id, []int{2, 1}) == nil {
		t.Error("voted twice")
	}
	p := must[*Poll](t)(d.Poll(id, a.ID))
	if p.Scores[0] != 7 || p.Scores[1] != 7 || p.Scores[2] != 0 || p.Scores[3] != 2 || !p.Voted {
		t.Errorf("scores %v", p.Scores)
	}
}

func TestDirectMessages(t *testing.T) {
	d := open(t)
	a, b := add(t, d, "jbrooks"), add(t, d, "mmartin")
	if err := d.Invite(a, b.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	c := must[*Conversation](t)(d.Between(b.ID, a.ID))
	if err := d.Accept(c); err != nil {
		t.Fatal(err)
	}
	l := must[[]Conversation](t)(d.Conversations(b.ID))
	if len(l) != 1 || l[0].Lines != 1 || !l[0].Unread {
		t.Errorf("%+v", l)
	}
	d.MarkRead(&l[0], b.ID, l[0].LastID)
	if c := must[*Conversation](t)(d.Between(b.ID, a.ID)); c.Unread {
		t.Error("still unread")
	}
}

func TestMail(t *testing.T) {
	d := open(t)
	a, b := add(t, d, "jbrooks"), add(t, d, "mmartin")
	err := d.SendMail(a, []*User{b}, "Lunch", "At noon?")
	ok, err2 := d.ReceiveMail(b, "ann@example.com", "News", "", "Hello")
	if err := errors.Join(err, err2); err != nil || !ok {
		t.Fatal(ok, err)
	}
	in := must[[]Message](t)(d.Messages(b.ID, false, ""))
	if len(in) != 2 || in[0].External() != "ann@example.com" || in[0].Subject() != "News" || in[0].Body() != "Hello" ||
		in[1].Subject() != "Lunch" || in[1].Body() != "At noon?" || d.Unread(b.ID) != 2 {
		t.Fatalf("%+v", in)
	}
	if err := d.DeleteMessage(b.ID, in[1].ID); err != nil {
		t.Fatal(err)
	}
	if l := must[[]Message](t)(d.Messages(a.ID, true, "")); len(l) != 1 {
		t.Error("deleted by the recipient, but gone for the sender")
	}
	err = d.Block(b.ID, "Ann@example.com", true)
	ok, err2 = d.ReceiveMail(b, "ann@example.com", "News", "", "Hello")
	if err := errors.Join(err, err2); err != nil || ok || d.Unread(b.ID) != 1 {
		t.Error("blocked sender got through", err)
	}
}

func TestTime(t *testing.T) {
	for _, s := range []string{"2026-12-24 12:36:35", "2026-12-24 12:36:35.029663767 +0000 UTC m=+200.285508408",
		"2026-12-24 14:36:35.5 +0200 EET m=+1", "2026-12-24T12:36:35Z"} {
		var v Time
		if err := v.Scan(s); err != nil || v != 1798115795 {
			t.Errorf("%s: %d %v", s, v, err)
		}
	}
}
