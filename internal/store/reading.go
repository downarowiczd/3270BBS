package store

import (
	"database/sql"
	"errors"
	"slices"
)

// conferenceOf is the SQL for the conference of topic t. A topic without one
// belongs to General.
const conferenceOf = "COALESCE(t.conference_id, (SELECT MIN(conference_id) FROM conferences WHERE conference_name = 'General'))"

// UnreadTopic is a topic with posts that a user has not read.
type UnreadTopic struct {
	ID       int64
	Conf     int64
	ConfName string
	Title    string
	New      int64 // number of unread posts
	First    int64 // the oldest unread post
	Last     int64 // the newest one
	LastBy   string
	LastTime Time
	Watched  Bool
}

// readBase returns the post up to which a user has read everything. The first
// time that is the last post before the previous logon or, for a user without
// one, before the last 30 days.
func (d *DB) readBase(u *User) (int64, error) {
	base, err := one[int64](d, "SELECT base_post FROM reading WHERE user_id = ?", u.ID)
	if !errors.Is(err, ErrNotFound) {
		return base, err
	}
	since := u.LastLogin
	if since == 0 {
		since = Now() - 30*86400
	}
	base, err = one[int64](d, "SELECT COALESCE(MAX(post_id), 0) FROM posts WHERE created_at <= ?", since)
	if err == nil {
		_, err = d.exec("INSERT INTO reading (user_id, base_post) VALUES (?, ?) ON CONFLICT DO NOTHING", u.ID, base)
	}
	return base, err
}

// NewPosts lists the topics with posts of others that the user has not read,
// the latest first: those of the subscribed conferences, or of all conferences
// if there is no subscription, and the watched topics.
func (d *DB) NewPosts(u *User) ([]UnreadTopic, error) {
	base, err := d.readBase(u)
	if err != nil {
		return nil, err
	}
	allowed, err := d.Conferences(u)
	if err != nil {
		return nil, err
	}
	ok, some := map[int64]bool{}, false
	for _, c := range allowed {
		ok[c.ID] = c.Subscribed.On()
		some = some || c.Subscribed.On()
	}
	l, err := list[UnreadTopic](d, `SELECT n.topic_id, n.conf, COALESCE(c.conference_name, 'General'), n.title, n.cnt, n.lo, n.hi, `+author+`, p.created_at,
		(SELECT COUNT(*) FROM topic_watches w WHERE w.topic_id = n.topic_id AND w.user_id = ?)
		FROM (SELECT t.topic_id, `+conferenceOf+` AS conf, t.title, COUNT(*) AS cnt, MIN(x.post_id) AS lo, MAX(x.post_id) AS hi
			FROM posts x JOIN topics t ON t.topic_id = x.topic_id
			LEFT JOIN topic_reads r ON r.topic_id = t.topic_id AND r.user_id = ?
			WHERE x.post_id > ? AND x.post_id > COALESCE(r.post_id, 0) AND x.user_id <> ?
			GROUP BY t.topic_id, t.conference_id, t.title) n
		JOIN posts p ON p.post_id = n.hi JOIN users u ON u.user_id = p.user_id
		LEFT JOIN conferences c ON c.conference_id = n.conf ORDER BY n.hi DESC`, u.ID, u.ID, base, u.ID)
	return slices.DeleteFunc(l, func(t UnreadTopic) bool {
		subscribed, may := ok[t.Conf]
		return !may || some && !subscribed && !t.Watched.On()
	}), err
}

// MarkTopicRead records that a user has read a topic up to a post.
func (d *DB) MarkTopicRead(user, topic, post int64) error {
	_, err := d.exec(`INSERT INTO topic_reads (user_id, topic_id, post_id) VALUES (?, ?, ?)
		ON CONFLICT (user_id, topic_id) DO UPDATE SET post_id = excluded.post_id WHERE excluded.post_id > topic_reads.post_id`, user, topic, post)
	return err
}

// MarkAllRead records that a user has read every post up to one.
func (d *DB) MarkAllRead(user, post int64) error {
	return d.tx(func(t *sql.Tx) error {
		if _, err := d.execOn(t, `INSERT INTO reading (user_id, base_post) VALUES (?, ?)
			ON CONFLICT (user_id) DO UPDATE SET base_post = excluded.base_post WHERE excluded.base_post > reading.base_post`, user, post); err != nil {
			return err
		}
		_, err := d.execOn(t, "DELETE FROM topic_reads WHERE user_id = ? AND post_id <= ?", user, post)
		return err
	})
}

// LatestPost is the number of the newest post.
func (d *DB) LatestPost() (int64, error) {
	return one[int64](d, "SELECT COALESCE(MAX(post_id), 0) FROM posts")
}

// Watches reports whether a user watches a topic.
func (d *DB) Watches(user, topic int64) bool {
	return d.count("SELECT COUNT(*) FROM topic_watches WHERE user_id = ? AND topic_id = ?", user, topic) > 0
}

// Watch starts or stops watching a topic. To start takes back an opt-out from
// its notifications. Those who have posted in a topic are notified of replies
// whether they watch it or not.
func (d *DB) Watch(user, topic int64, on bool) error {
	return d.tx(func(t *sql.Tx) error {
		if _, err := d.execOn(t, "DELETE FROM topic_watches WHERE user_id = ? AND topic_id = ?", user, topic); err != nil || !on {
			return err
		}
		if _, err := d.execOn(t, "DELETE FROM topic_notification_optouts WHERE user_id = ? AND topic_id = ?", user, topic); err != nil {
			return err
		}
		_, err := d.execOn(t, "INSERT INTO topic_watches (user_id, topic_id, created_at) VALUES (?, ?, ?)", user, topic, Now())
		return err
	})
}

// Watched lists the topics a user watches and may still read, the most
// recently active first.
func (d *DB) Watched(u *User) ([]Topic, error) {
	allowed, err := d.Conferences(u)
	if err != nil {
		return nil, err
	}
	l, err := list[Topic](d, topicSQL+`JOIN topic_watches w ON w.topic_id = t.topic_id AND w.user_id = ?
		ORDER BY (SELECT MAX(p.post_id) FROM posts p WHERE p.topic_id = t.topic_id) DESC`, u.ID)
	return slices.DeleteFunc(l, func(t Topic) bool {
		return !slices.ContainsFunc(allowed, func(c Conference) bool { return c.ID == t.Conf })
	}), err
}
