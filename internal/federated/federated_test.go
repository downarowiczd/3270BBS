package federated

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestVisits(t *testing.T) {
	var v Visits
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	v.VisitGroup("mvs.talk", at)
	if !Seen(v.Groups, "mvs.talk", at.Add(300*time.Millisecond)) || Seen(v.Groups, "mvs.talk", at.Add(2*time.Second)) || Seen(v.Groups, "other", at) {
		t.Error("visits of a newsgroup")
	}
	for i := range int64(maxVisits + 20) {
		v.VisitSubject(i, at.Add(time.Duration(i)*time.Second))
	}
	if len(v.Subjects) != maxVisits || v.Subjects["19"] != "" || v.Subjects["20"] == "" {
		t.Errorf("%d visits kept", len(v.Subjects))
	}
}

func TestShort(t *testing.T) {
	for in, want := range map[string]string{"Forum3270:bob": "Fo:bob", "X:bob": "X:bob", "bob": "bob"} {
		if got := Short(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// TestNews needs an empty database. It is named by the environment variable
// NEWS_TEST_DB as host, port, user, password and name with blanks between.
func TestNews(t *testing.T) {
	var s Server
	if n, _ := fmt.Sscan(os.Getenv("NEWS_TEST_DB"), &s.Host, &s.Port, &s.User, &s.Password, &s.Name); n < 5 {
		t.Skip("NEWS_TEST_DB is not set")
	}
	n, err := OpenNews(s, "A long BBS name")
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = n.db.Exec(Schema)
	check(err)
	check(n.SaveGroup(Group{Name: "mvs.talk", Description: "MVS"}, "ann"))
	if n.SaveGroup(Group{Name: "mvs.talk"}, "bob") == nil || n.SaveGroup(Group{Name: "a b c"}, "bob") == nil {
		t.Error("a bad newsgroup was accepted")
	}
	l, err := n.Groups()
	check(err)
	g := l[0]
	check(n.Subscribe(g.ID, "bob", true))
	check(n.Subscribe(g.ID, "bob", true))
	id, err := n.NewSubject(g.ID, "ann", "Hello", "The first post")
	check(err)
	check(n.Reply(id, "bob", "The second post"))
	if n.Reply(id, "bob", "short") == nil {
		t.Error("a short post was accepted")
	}
	check(n.React(id, "bob", false))
	check(n.React(id, "bob", true))
	if n.React(id, "bob", true) == nil {
		t.Error("liked twice")
	}
	x, err := n.Subject(id)
	check(err)
	if x.Posts != 2 || x.Likes != 1 || x.Dislike != 0 || x.LastBy() != (Author{"bob", "A long BBS"}) {
		t.Errorf("%+v", x)
	}
	p, err := n.Posts(id)
	check(err)
	check(n.EditPost(p[1].ID, "Changed the text"))
	check(n.DeletePost(p[0].ID))
	if n.DeletePost(p[0].ID) != ErrGone {
		t.Error("a post was deleted twice")
	}
	if g, err := n.Group(g.ID); err != nil || g.Subjects != 1 || g.Subscribers != 1 || !g.Activity.Valid || n.PostCount(g.ID) != 1 {
		t.Errorf("%+v %v", g, err)
	}
	_, err = n.db.Exec("INSERT INTO banned_instances VALUES ($1, 'A long BBS')", g.ID)
	check(err)
	if n.Reply(id, "bob", "The third post") == nil {
		t.Error("a banned system could post")
	}
	check(n.DeleteSubject(id))
	check(n.DeleteGroup(g.ID))
	if _, err := n.Group(g.ID); err != ErrGone {
		t.Error(err)
	}
}
