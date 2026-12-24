package store

import (
	"errors"
	"slices"
)

// ErrLocked reports that a topic takes no more replies.
var ErrLocked = errors.New("This topic is locked")

// Locked reports whether a topic is locked.
func (d *DB) Locked(topic int64) bool {
	return d.count("SELECT COUNT(*) FROM topic_flags WHERE topic_id = ? AND locked = 1", topic) > 0
}

// FlagTopic pins a topic to the top of its conference and locks it, or not.
func (d *DB) FlagTopic(id int64, pinned, locked bool) error {
	_, err := d.exec(`INSERT INTO topic_flags (topic_id, pinned, locked) VALUES (?, ?, ?)
		ON CONFLICT (topic_id) DO UPDATE SET pinned = excluded.pinned, locked = excluded.locked`, id, B(pinned), B(locked))
	return err
}

// Report is what a user has told the moderators about a post.
type Report struct {
	PostID   int64
	TopicID  int64
	Conf     int64
	Title    string
	AuthorID int64
	Author   string
	Content  string
	ByID     int64
	By       string
	Reason   string
	Created  Time
}

// ReportPost tells the moderators about a post. A user can do that once for
// each post.
func (d *DB) ReportPost(user, post int64, reason string) error {
	n, err := d.exec("INSERT INTO post_reports (post_id, user_id, reason, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", post, user, reason, Now())
	if err == nil && n == 0 {
		err = errors.New("You have already reported this post")
	}
	return err
}

// Reports lists the open reports about posts that a moderator may read, the
// oldest first.
func (d *DB) Reports(mod *User) ([]Report, error) {
	allowed, err := d.Conferences(mod)
	if err != nil {
		return nil, err
	}
	l, err := list[Report](d, `SELECT p.post_id, t.topic_id, `+conferenceOf+`, t.title, p.user_id, `+author+`, p.content, b.user_id, b.username, r.reason, r.created_at
		FROM post_reports r JOIN posts p ON p.post_id = r.post_id JOIN topics t ON t.topic_id = p.topic_id
		JOIN users u ON u.user_id = p.user_id JOIN users b ON b.user_id = r.user_id
		WHERE r.closed_at IS NULL ORDER BY r.created_at, r.post_id, r.user_id`)
	return slices.DeleteFunc(l, func(r Report) bool {
		return !slices.ContainsFunc(allowed, func(c Conference) bool { return c.ID == r.Conf })
	}), err
}

// CloseReports settles all reports about a post.
func (d *DB) CloseReports(post, by int64) error {
	_, err := d.exec("UPDATE post_reports SET closed_by = ?, closed_at = ? WHERE post_id = ? AND closed_at IS NULL", by, Now(), post)
	return err
}
