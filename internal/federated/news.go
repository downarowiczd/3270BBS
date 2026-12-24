// Package federated has the functions that several 3270BBS systems share by
// means of PostgreSQL servers: the newsgroups and the federated chat.
package federated

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL driver
)

// Server says how to reach a shared database.
type Server struct {
	Host, Port, User, Password, Name string
}

// Complete reports whether every key is set.
func (s Server) Complete() bool {
	return s.Host != "" && s.Port != "" && s.User != "" && s.Password != "" && s.Name != ""
}

// open makes a pool. The driver connects again by itself after an outage.
func (s Server) open(conns int) (*sql.DB, error) {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(s.User, s.Password), Host: net.JoinHostPort(s.Host, s.Port), Path: "/" + s.Name,
		RawQuery: "sslmode=disable&connect_timeout=3&statement_timeout=10000"}
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}

func ping(db *sql.DB) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return db.PingContext(ctx)
}

// Schema makes the tables of a new newsgroups database.
//
//go:embed newsgroups.sql
var Schema string

// Author is a user of one of the systems.
type Author struct{ User, BBS string }

func (a Author) String() string { return a.User + "@" + a.BBS }

// Group is a newsgroup.
type Group struct {
	ID          int64
	Name        string
	Description string
	By          Author
	Created     time.Time
	Subjects    int
	Subscribers int
	LastSubject sql.NullTime
	Activity    sql.NullTime // the last post
}

// Subject is a discussion in a newsgroup.
type Subject struct {
	ID, Group             int64
	Title                 string
	By                    Author
	Created               time.Time
	Posts                 int
	LastPost              sql.NullTime
	lastBBS, lastUser     sql.NullString
	Views, Likes, Dislike int
}

// LastBy is the author of the last post.
func (s *Subject) LastBy() Author { return Author{s.lastUser.String, s.lastBBS.String} }

// Post is one contribution.
type Post struct {
	ID, Subject int64
	By          Author
	Text        string
	At          time.Time
}

// News is the connection to the newsgroups, for one system.
type News struct {
	db  *sql.DB
	bbs string
}

const maxBBSName = 10

// OpenNews connects to the newsgroups under the name of this system.
func OpenNews(s Server, bbs string) (*News, error) {
	db, err := s.open(10)
	if err != nil {
		return nil, err
	}
	if r := []rune(bbs); len(r) > maxBBSName {
		bbs = string(r[:maxBBSName])
	}
	return &News{db: db, bbs: bbs}, nil
}

// Ping tells whether the server answers.
func (n *News) Ping() error { return ping(n.db) }

// BBS is the name under which this system posts.
func (n *News) BBS() string { return n.bbs }

// Close ends the connections.
func (n *News) Close() { n.db.Close() }

const now = "NOW() AT TIME ZONE 'utc'"

func list[T any](db *sql.DB, scan func(*sql.Rows, *T) error, q string, args ...any) ([]T, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var v T
		if err := scan(rows, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (n *News) tx(f func(*sql.Tx) error) error {
	t, err := n.db.Begin()
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err := f(t); err != nil {
		return err
	}
	return t.Commit()
}

const groupSQL = `SELECT n.id, n.name, n.description, n.created_by_bbs, n.created_by_user, n.created_at, n.subject_count, n.subscriber_count, n.last_subject_at,
	(SELECT MAX(COALESCE(s.last_post_at, s.created_at)) FROM subjects s WHERE s.newsgroup_id = n.id) FROM newsgroups n `

func scanGroup(r *sql.Rows, g *Group) error {
	return r.Scan(&g.ID, &g.Name, &g.Description, &g.By.BBS, &g.By.User, &g.Created, &g.Subjects, &g.Subscribers, &g.LastSubject, &g.Activity)
}

// Groups lists the newsgroups by name.
func (n *News) Groups() ([]Group, error) {
	return list(n.db, scanGroup, groupSQL+"ORDER BY n.name")
}

// ErrGone means that another system has deleted what was asked for.
var ErrGone = errors.New("not found")

func first[T any](l []T, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, ErrGone
	}
	return &l[0], nil
}

// Group returns a newsgroup.
func (n *News) Group(id int64) (*Group, error) {
	return first(list(n.db, scanGroup, groupSQL+"WHERE n.id = $1", id))
}

func checkGroup(name string) error {
	if len(name) < 3 || len(name) > 30 {
		return errors.New("Name must be 3-30 characters")
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return errors.New("Name: only letters, digits, dots and hyphens")
		}
	}
	return nil
}

// SaveGroup creates a newsgroup, or changes the one with g.ID.
func (n *News) SaveGroup(g Group, by string) error {
	if err := checkGroup(g.Name); err != nil {
		return err
	}
	var same int
	if err := n.db.QueryRow("SELECT COUNT(*) FROM newsgroups WHERE name = $1 AND id <> $2", g.Name, g.ID).Scan(&same); err != nil {
		return err
	}
	if same > 0 {
		return errors.New("newsgroup already exists")
	}
	var err error
	if g.ID != 0 {
		_, err = n.db.Exec("UPDATE newsgroups SET name = $1, description = $2 WHERE id = $3", g.Name, g.Description, g.ID)
	} else {
		_, err = n.db.Exec("INSERT INTO newsgroups (name, description, created_by_bbs, created_by_user, created_at) VALUES ($1, $2, $3, $4, "+now+")", g.Name, g.Description, n.bbs, by)
	}
	return err
}

// DeleteGroup removes a newsgroup with all its subjects.
func (n *News) DeleteGroup(id int64) error {
	_, err := n.db.Exec("DELETE FROM newsgroups WHERE id = $1", id)
	return err
}

// Subscribe adds or removes a subscriber.
func (n *News) Subscribe(group int64, user string, on bool) error {
	return n.tx(func(t *sql.Tx) error {
		var r sql.Result
		var err error
		step := 1
		if on {
			r, err = t.Exec("INSERT INTO subscribers (newsgroup_id, bbs_name, username, subscribed_at) SELECT $1::bigint, $2::varchar, $3::varchar, "+now+
				" WHERE NOT EXISTS (SELECT 1 FROM subscribers WHERE newsgroup_id = $1::bigint AND bbs_name = $2::varchar AND username = $3::varchar)", group, n.bbs, user)
		} else {
			step = -1
			r, err = t.Exec("DELETE FROM subscribers WHERE newsgroup_id = $1 AND bbs_name = $2 AND username = $3", group, n.bbs, user)
		}
		if err != nil {
			return err
		}
		if k, _ := r.RowsAffected(); k > 0 {
			_, err = t.Exec("UPDATE newsgroups SET subscriber_count = GREATEST(subscriber_count + $1, 0) WHERE id = $2", step, group)
		}
		return err
	})
}

// Subscribers lists the users of this system who have subscribed.
func (n *News) Subscribers(group int64) ([]string, error) {
	return list(n.db, func(r *sql.Rows, s *string) error { return r.Scan(s) }, "SELECT username FROM subscribers WHERE newsgroup_id = $1 AND bbs_name = $2", group, n.bbs)
}

const subjectSQL = `SELECT id, newsgroup_id, title, created_by_bbs, created_by_user, created_at, post_count, last_post_at, last_post_by_bbs, last_post_by_user,
	view_count, like_count, dislike_count FROM subjects `

func scanSubject(r *sql.Rows, s *Subject) error {
	return r.Scan(&s.ID, &s.Group, &s.Title, &s.By.BBS, &s.By.User, &s.Created, &s.Posts, &s.LastPost, &s.lastBBS, &s.lastUser, &s.Views, &s.Likes, &s.Dislike)
}

// Subjects lists the subjects of a newsgroup, the most recently active first.
func (n *News) Subjects(group int64) ([]Subject, error) {
	return list(n.db, scanSubject, subjectSQL+"WHERE newsgroup_id = $1 ORDER BY last_post_at DESC NULLS LAST, created_at DESC", group)
}

// NewSubjects lists the subjects that were opened after a moment.
func (n *News) NewSubjects(group int64, since time.Time) ([]Subject, error) {
	return list(n.db, scanSubject, subjectSQL+"WHERE newsgroup_id = $1 AND created_at > $2 ORDER BY created_at", group, since.UTC())
}

// Subject returns a subject.
func (n *News) Subject(id int64) (*Subject, error) {
	return first(list(n.db, scanSubject, subjectSQL+"WHERE id = $1", id))
}

// Viewed counts a reader.
func (n *News) Viewed(subject int64) {
	n.db.Exec("UPDATE subjects SET view_count = view_count + 1 WHERE id = $1", subject)
}

func (n *News) banned(t *sql.Tx, group int64) error {
	var k int
	if err := t.QueryRow("SELECT COUNT(*) FROM banned_instances WHERE newsgroup_id = $1 AND bbs_name = $2", group, n.bbs).Scan(&k); err != nil {
		return err
	}
	if k > 0 {
		return errors.New("your BBS is banned from this newsgroup")
	}
	return nil
}

func checkTitle(title string) error {
	if len([]rune(title)) < 3 {
		return errors.New("subject title must be at least 3 characters")
	}
	return nil
}

// NewSubject opens a subject with its first post.
func (n *News) NewSubject(group int64, user, title, text string) (int64, error) {
	if err := checkTitle(title); err != nil {
		return 0, err
	}
	if len([]rune(text)) < 5 {
		return 0, errors.New("need 5+ chars")
	}
	var id int64
	err := n.tx(func(t *sql.Tx) error {
		if err := n.banned(t, group); err != nil {
			return err
		}
		if err := t.QueryRow(`INSERT INTO subjects (newsgroup_id, title, created_by_bbs, created_by_user, created_at, post_count,
			last_post_at, last_post_by_bbs, last_post_by_user) VALUES ($1, $2, $3, $4, `+now+", 1, "+now+", $3, $4) RETURNING id", group, title, n.bbs, user).Scan(&id); err != nil {
			return err
		}
		if _, err := t.Exec("INSERT INTO posts (subject_id, bbs_name, username, content, posted_at) VALUES ($1, $2, $3, $4, "+now+")", id, n.bbs, user, text); err != nil {
			return err
		}
		_, err := t.Exec("UPDATE newsgroups SET subject_count = subject_count + 1, last_subject_at = "+now+" WHERE id = $1", group)
		return err
	})
	return id, err
}

// Retitle changes the title of a subject.
func (n *News) Retitle(subject int64, title string) error {
	if err := checkTitle(title); err != nil {
		return err
	}
	_, err := n.db.Exec("UPDATE subjects SET title = $1 WHERE id = $2", title, subject)
	return err
}

// DeleteSubject removes a subject with its posts.
func (n *News) DeleteSubject(id int64) error {
	return n.tx(func(t *sql.Tx) error {
		var group int64
		if err := t.QueryRow("DELETE FROM subjects WHERE id = $1 RETURNING newsgroup_id", id).Scan(&group); err != nil {
			return gone(err)
		}
		_, err := t.Exec("UPDATE newsgroups SET subject_count = GREATEST(subject_count - 1, 0) WHERE id = $1", group)
		return err
	})
}

func gone(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrGone
	}
	return err
}

const postSQL = "SELECT id, subject_id, bbs_name, username, content, posted_at FROM posts "

func scanPost(r *sql.Rows, p *Post) error {
	return r.Scan(&p.ID, &p.Subject, &p.By.BBS, &p.By.User, &p.Text, &p.At)
}

// Posts lists the posts of a subject, the oldest first.
func (n *News) Posts(subject int64) ([]Post, error) {
	return list(n.db, scanPost, postSQL+"WHERE subject_id = $1 ORDER BY posted_at, id", subject)
}

// Post returns a post.
func (n *News) Post(id int64) (*Post, error) {
	return first(list(n.db, scanPost, postSQL+"WHERE id = $1", id))
}

func checkPost(text string) error {
	if len([]rune(text)) < 10 {
		return errors.New("need 10+ chars")
	}
	return nil
}

// Reply adds a post to a subject.
func (n *News) Reply(subject int64, user, text string) error {
	if err := checkPost(text); err != nil {
		return err
	}
	return n.tx(func(t *sql.Tx) error {
		var group int64
		err := t.QueryRow("UPDATE subjects SET post_count = post_count + 1, last_post_at = "+now+", last_post_by_bbs = $2, last_post_by_user = $3 WHERE id = $1 RETURNING newsgroup_id",
			subject, n.bbs, user).Scan(&group)
		if err != nil {
			return gone(err)
		}
		if err := n.banned(t, group); err != nil {
			return err
		}
		_, err = t.Exec("INSERT INTO posts (subject_id, bbs_name, username, content, posted_at) VALUES ($1, $2, $3, $4, "+now+")", subject, n.bbs, user, text)
		return err
	})
}

// EditPost changes the text of a post.
func (n *News) EditPost(id int64, text string) error {
	if err := checkPost(text); err != nil {
		return err
	}
	_, err := n.db.Exec("UPDATE posts SET content = $1 WHERE id = $2", text, id)
	return err
}

// DeletePost removes a post.
func (n *News) DeletePost(id int64) error {
	return n.tx(func(t *sql.Tx) error {
		var subject int64
		if err := t.QueryRow("DELETE FROM posts WHERE id = $1 RETURNING subject_id", id).Scan(&subject); err != nil {
			return gone(err)
		}
		_, err := t.Exec("UPDATE subjects SET post_count = GREATEST(post_count - 1, 0) WHERE id = $1", subject)
		return err
	})
}

// React likes or dislikes a subject. A user has one opinion at a time.
func (n *News) React(subject int64, user string, like bool) error {
	kind, other, col, otherCol := "like", "dislike", "like_count", "dislike_count"
	if !like {
		kind, other, col, otherCol = other, kind, otherCol, col
	}
	return n.tx(func(t *sql.Tx) error {
		var had string
		err := t.QueryRow("SELECT reaction_type FROM reactions WHERE subject_id = $1 AND bbs_name = $2 AND username = $3", subject, n.bbs, user).Scan(&had)
		switch {
		case err == nil && had == kind:
			return fmt.Errorf("already %sd", kind)
		case err == nil:
			if _, err := t.Exec("DELETE FROM reactions WHERE subject_id = $1 AND bbs_name = $2 AND username = $3", subject, n.bbs, user); err != nil {
				return err
			}
			if _, err := t.Exec("UPDATE subjects SET "+otherCol+" = GREATEST("+otherCol+" - 1, 0) WHERE id = $1", subject); err != nil {
				return err
			}
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		if _, err := t.Exec("INSERT INTO reactions (subject_id, bbs_name, username, reaction_type, reacted_at) VALUES ($1, $2, $3, $4, "+now+")", subject, n.bbs, user, kind); err != nil {
			return err
		}
		_, err = t.Exec("UPDATE subjects SET "+col+" = "+col+" + 1 WHERE id = $1", subject)
		return err
	})
}

// PostCount counts the posts of a newsgroup.
func (n *News) PostCount(group int64) (k int) {
	n.db.QueryRow("SELECT COALESCE(SUM(post_count), 0) FROM subjects WHERE newsgroup_id = $1", group).Scan(&k)
	return k
}

// Visits is what a user has subscribed to and read, as the users table keeps
// it.
type Visits struct {
	Subscribed []string          `json:"subscribed"`
	Groups     map[string]string `json:"last_newsgroup_visit"`
	Subjects   map[string]string `json:"last_subject_visit"`
	Digest     string            `json:"last_email_digest_sent"`
}

const maxVisits = 500

// Seen reports whether the user has looked at something since it changed.
func Seen(m map[string]string, key string, changed time.Time) bool {
	t, err := time.Parse(time.RFC3339, m[key])
	return err == nil && !changed.Truncate(time.Second).After(t)
}

// VisitGroup notes that the user reads a newsgroup now.
func (v *Visits) VisitGroup(name string, at time.Time) {
	if v.Groups == nil {
		v.Groups = map[string]string{}
	}
	v.Groups[name] = at.UTC().Format(time.RFC3339)
}

// VisitSubject notes that the user reads a subject now, and forgets the oldest
// visits.
func (v *Visits) VisitSubject(id int64, at time.Time) {
	if v.Subjects == nil {
		v.Subjects = map[string]string{}
	}
	v.Subjects[strconv.FormatInt(id, 10)] = at.UTC().Format(time.RFC3339)
	for len(v.Subjects) > maxVisits {
		oldest := ""
		for k, t := range v.Subjects {
			if oldest == "" || t < v.Subjects[oldest] {
				oldest = k
			}
		}
		delete(v.Subjects, oldest)
	}
}
