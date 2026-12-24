package store

import (
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"
)

// author is the SQL for a user name as others see it.
const author = "CASE WHEN COALESCE(u.is_closed, 0) = 1 THEN 'closed' ELSE u.username END"

// Conference is a subject area.
type Conference struct {
	ID          int64
	Name        string
	Description string
	AdminOnly   Bool
	ModOnly     Bool
	Banned      string
	Topics      int64
	Latest      string
	LatestTime  Time
	Subscribed  Bool
}

// Allows reports whether the user may read and write in the conference.
func (c *Conference) Allows(u *User) bool {
	if u.Admin.On() {
		return true
	}
	if c.AdminOnly.On() || c.ModOnly.On() && !u.Mod.On() {
		return false
	}
	for name := range strings.SplitSeq(c.Banned, ",") {
		if name = strings.TrimSpace(name); name != "" && strings.EqualFold(name, u.Name) {
			return false
		}
	}
	return true
}

// AllConferences lists every conference by name, for user's subscriptions.
func (d *DB) AllConferences(user int64) ([]Conference, error) {
	return list[Conference](d, `SELECT c.conference_id, c.conference_name, COALESCE(c.description, ''), COALESCE(c.admin_only, 0),
		COALESCE(c.moderator_only, 0), COALESCE(c.banned, ''),
		(SELECT COUNT(*) FROM topics t WHERE t.conference_id = c.conference_id),
		COALESCE((SELECT t.title FROM topics t WHERE t.conference_id = c.conference_id ORDER BY t.created_at DESC, t.topic_id DESC LIMIT 1), ''),
		(SELECT MAX(p.created_at) FROM posts p JOIN topics t ON t.topic_id = p.topic_id WHERE t.conference_id = c.conference_id),
		(SELECT COUNT(*) FROM conference_subscriptions s WHERE s.conference_id = c.conference_id AND s.user_id = ?)
		FROM conferences c ORDER BY LOWER(c.conference_name)`, user)
}

// Conferences lists the conferences the user may read.
func (d *DB) Conferences(u *User) ([]Conference, error) {
	l, err := d.AllConferences(u.ID)
	return slices.DeleteFunc(l, func(c Conference) bool { return !c.Allows(u) }), err
}

// Conference returns a conference if the user may read it.
func (d *DB) Conference(u *User, id int64) (*Conference, error) {
	l, err := d.Conferences(u)
	if err != nil {
		return nil, err
	}
	for i := range l {
		if l[i].ID == id {
			return &l[i], nil
		}
	}
	return nil, ErrNotFound
}

// SaveConference creates a conference, or changes the one with c.ID.
func (d *DB) SaveConference(c Conference) error {
	if d.count("SELECT COUNT(*) FROM conferences WHERE LOWER(conference_name) = LOWER(?) AND conference_id <> ?", c.Name, c.ID) > 0 {
		return errors.New("A conference with that name already exists")
	}
	if c.ID == 0 {
		_, err := d.insert("INSERT INTO conferences (conference_name, description, admin_only, moderator_only, banned) VALUES (?, ?, ?, ?, ?)",
			c.Name, c.Description, c.AdminOnly, c.ModOnly, c.Banned)
		return err
	}
	_, err := d.exec("UPDATE conferences SET conference_name = ?, description = ?, admin_only = ?, moderator_only = ?, banned = ?, updated_at = ? WHERE conference_id = ?",
		c.Name, c.Description, c.AdminOnly, c.ModOnly, c.Banned, Now(), c.ID)
	return err
}

// DeleteConference removes an empty conference or, if move is not 0, moves
// its topics there first.
func (d *DB) DeleteConference(id, move int64) error {
	return d.tx(func(t *sql.Tx) error {
		if move != 0 {
			if _, err := d.execOn(t, "UPDATE topics SET conference_id = ? WHERE conference_id = ?", move, id); err != nil {
				return err
			}
		}
		if _, err := d.execOn(t, "DELETE FROM conference_subscriptions WHERE conference_id = ?", id); err != nil {
			return err
		}
		_, err := d.execOn(t, "DELETE FROM conferences WHERE conference_id = ?", id)
		return err
	})
}

// Subscribe adds or removes a subscription.
func (d *DB) Subscribe(user, conf int64, on bool) error {
	_, err := d.exec("DELETE FROM conference_subscriptions WHERE user_id = ? AND conference_id = ?", user, conf)
	if err == nil && on {
		_, err = d.exec("INSERT INTO conference_subscriptions (user_id, conference_id) VALUES (?, ?)", user, conf)
	}
	return err
}

// Topic is a line of a topic list.
type Topic struct {
	ID       int64
	Conf     int64
	ConfName string
	Title    string
	Color    string
	UserID   int64
	Author   string
	Karma    int64
	Posts    int64
	Views    int64
	Likes    int64
	Created  Time
	LastPost Time
	Pinned   Bool // stays on top of its conference
	Locked   Bool // takes no more replies
}

// A topic without a conference belongs to General.
const topicSQL = `SELECT t.topic_id, COALESCE(c.conference_id, 0), COALESCE(c.conference_name, 'General'), t.title, COALESCE(t.color, ''),
	t.user_id, ` + author + `, COALESCE(u.karma, 0), (SELECT COUNT(*) FROM posts p WHERE p.topic_id = t.topic_id), COALESCE(t.view_count, 0),
	(SELECT COUNT(*) FROM likes l JOIN posts p ON p.post_id = l.post_id WHERE p.topic_id = t.topic_id AND l.is_like = 1), t.created_at,
	(SELECT MAX(p.created_at) FROM posts p WHERE p.topic_id = t.topic_id), COALESCE(f.pinned, 0), COALESCE(f.locked, 0)
	FROM topics t JOIN users u ON u.user_id = t.user_id LEFT JOIN topic_flags f ON f.topic_id = t.topic_id
	LEFT JOIN conferences c ON c.conference_id = COALESCE(t.conference_id, (SELECT MIN(conference_id) FROM conferences WHERE conference_name = 'General')) `

// Topics lists the topics the user may read, newest first. Conf 0 stands for
// all conferences. The pinned topics of a single conference come before the
// others. Titles are searched first, the posts only if none matches.
func (d *DB) Topics(u *User, conf int64, search string) ([]Topic, error) {
	allowed, err := d.Conferences(u)
	if err != nil {
		return nil, err
	}
	ok := map[int64]bool{}
	for _, c := range allowed {
		ok[c.ID] = true
	}
	where, args := "WHERE 1 = 1", []any{}
	if conf != 0 {
		where, args = "WHERE c.conference_id = ?", []any{conf}
	}
	order := " ORDER BY t.created_at DESC, t.topic_id DESC"
	if conf != 0 {
		order = " ORDER BY COALESCE(f.pinned, 0) DESC, t.created_at DESC, t.topic_id DESC"
	}
	get := func(cond string, extra ...any) ([]Topic, error) {
		l, err := list[Topic](d, topicSQL+where+cond+order, append(slices.Clone(args), extra...)...)
		return slices.DeleteFunc(l, func(t Topic) bool { return !ok[t.Conf] }), err
	}
	if search == "" {
		return get("")
	}
	l, err := get(" AND LOWER(t.title) LIKE ? ESCAPE '!'", like(search))
	if err != nil || len(l) > 0 {
		return l, err
	}
	return get(" AND EXISTS (SELECT 1 FROM posts p WHERE p.topic_id = t.topic_id AND LOWER(p.content) LIKE ? ESCAPE '!')", like(search))
}

// Topic returns a topic if the user may read it.
func (d *DB) Topic(u *User, id int64) (*Topic, error) {
	t, err := one[Topic](d, topicSQL+"WHERE t.topic_id = ?", id)
	if err != nil {
		return nil, err
	}
	if _, err := d.Conference(u, t.Conf); err != nil {
		return nil, err
	}
	return &t, nil
}

// Viewed counts a view of a topic.
func (d *DB) Viewed(id int64) {
	d.exec("UPDATE topics SET view_count = COALESCE(view_count, 0) + 1 WHERE topic_id = ?", id)
}

// Post is one contribution to a topic.
type Post struct {
	ID      int64
	Topic   int64
	UserID  int64
	Author  string
	Karma   int64
	Content string
	Created Time
	Edited  Time
}

const postSQL = `SELECT p.post_id, p.topic_id, p.user_id, ` + author + `, COALESCE(u.karma, 0), p.content, p.created_at, p.edited_at
	FROM posts p JOIN users u ON u.user_id = p.user_id `

// Posts lists the posts of a topic, oldest first.
func (d *DB) Posts(topic int64) ([]Post, error) {
	return list[Post](d, postSQL+"WHERE p.topic_id = ? ORDER BY p.post_id", topic)
}

// Reactions counts the likes and dislikes of each post of a topic.
func (d *DB) Reactions(topic int64) map[int64][2]int {
	type row struct {
		Post, Likes, Dislikes int64
	}
	l, _ := list[row](d, `SELECT l.post_id, SUM(CASE WHEN l.is_like = 1 THEN 1 ELSE 0 END), SUM(CASE WHEN l.is_like = 1 THEN 0 ELSE 1 END)
		FROM likes l JOIN posts p ON p.post_id = l.post_id WHERE p.topic_id = ? GROUP BY l.post_id`, topic)
	out := map[int64][2]int{}
	for _, r := range l {
		out[r.Post] = [2]int{int(r.Likes), int(r.Dislikes)}
	}
	return out
}

// Post returns one post, without checking who may read it.
func (d *DB) Post(id int64) (*Post, error) {
	p, err := one[Post](d, postSQL+"WHERE p.post_id = ?", id)
	return &p, err
}

// AllPosts lists every post on the system, newest first.
func (d *DB) AllPosts(search string) ([]Post, error) {
	return list[Post](d, postSQL+"WHERE LOWER(p.content) LIKE ? ESCAPE '!' ORDER BY p.post_id DESC", like(search))
}

// NthLatestPost finds the nth most recent post the user may read.
func (d *DB) NthLatestPost(u *User, n int) (*Post, error) {
	confs, err := d.Conferences(u)
	if err != nil || len(confs) == 0 || n < 1 {
		return nil, errors.Join(ErrNotFound, err)
	}
	args := []any{}
	for _, c := range confs {
		args = append(args, c.ID)
	}
	args = append(args, n-1)
	p, err := one[Post](d, postSQL+"JOIN topics t ON t.topic_id = p.topic_id WHERE COALESCE(u.is_closed, 0) = 0 AND t.conference_id IN (?"+
		strings.Repeat(", ?", len(confs)-1)+") ORDER BY p.created_at DESC, p.post_id DESC LIMIT 1 OFFSET ?", args...)
	return &p, err
}

// CreateTopic starts a topic with its first post.
func (d *DB) CreateTopic(user, conf int64, title, content string) (id int64, err error) {
	err = d.tx(func(t *sql.Tx) error {
		now := Now()
		id, err = d.insertOn(t, "INSERT INTO topics (conference_id, user_id, title, created_at) VALUES (?, ?, ?, ?)", conf, user, title, now)
		if err == nil {
			_, err = d.insertOn(t, "INSERT INTO posts (topic_id, user_id, content, created_at) VALUES (?, ?, ?, ?)", id, user, content, now)
		}
		return err
	})
	return id, err
}

// Reply adds a post to a topic.
func (d *DB) Reply(user, topic int64, content string) (int64, error) {
	return d.insert("INSERT INTO posts (topic_id, user_id, content, created_at) VALUES (?, ?, ?, ?)", topic, user, content, Now())
}

// EditWindow is how long, in seconds, an author may change a post.
const EditWindow = 3 * 3600

// Editable reports whether the user may still change the post.
func (p *Post) Editable(user int64) bool {
	return p.UserID == user && p.Edited == 0 && Now()-p.Created < EditWindow
}

// EditOwnPost makes the one change an author is allowed.
func (d *DB) EditOwnPost(user, id int64, content string) error {
	p, err := d.Post(id)
	if err != nil {
		return err
	}
	if !p.Editable(user) {
		return errors.New("This post can no longer be edited")
	}
	if d.Locked(p.Topic) {
		return ErrLocked
	}
	if w := Words(content); w == 0 || 2*w < Words(p.Content) {
		return errors.New("Edited post cannot have less than half the words of your original post")
	}
	n, err := d.exec("UPDATE posts SET content = ?, edited_at = ? WHERE post_id = ? AND edited_at IS NULL", content, Now(), id)
	if err == nil && n == 0 {
		err = errors.New("This post can no longer be edited")
	}
	return err
}

// ModEditPost replaces the text of any post without marking it.
func (d *DB) ModEditPost(id int64, content string) error {
	_, err := d.exec("UPDATE posts SET content = ? WHERE post_id = ?", content, id)
	return err
}

// EditTopic changes title, conference and first post together.
func (d *DB) EditTopic(id, conf int64, title, content string) error {
	return d.tx(func(t *sql.Tx) error {
		if _, err := d.execOn(t, "UPDATE topics SET title = ?, conference_id = ? WHERE topic_id = ?", title, conf, id); err != nil {
			return err
		}
		_, err := d.execOn(t, "UPDATE posts SET content = ? WHERE post_id = (SELECT MIN(post_id) FROM posts WHERE topic_id = ?)", content, id)
		return err
	})
}

// ColorTopic sets the color letter of a title.
func (d *DB) ColorTopic(id int64, color string) error {
	_, err := d.exec("UPDATE topics SET color = ? WHERE topic_id = ?", color, id)
	return err
}

// DeleteTopic removes a topic with everything in it.
func (d *DB) DeleteTopic(id int64) error {
	return d.tx(func(t *sql.Tx) error {
		for _, q := range []string{
			"DELETE FROM likes WHERE post_id IN (SELECT post_id FROM posts WHERE topic_id = ?)",
			"DELETE FROM posts WHERE topic_id = ?",
			"DELETE FROM topic_notification_optouts WHERE topic_id = ?",
			"DELETE FROM topics WHERE topic_id = ?",
		} {
			if _, err := d.execOn(t, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeletePost removes a reply. The first post of a topic is refused.
func (d *DB) DeletePost(id int64) error {
	p, err := d.Post(id)
	if err != nil {
		return err
	}
	if d.count("SELECT MIN(post_id) FROM posts WHERE topic_id = ?", p.Topic) == int(id) {
		return errors.New("this is the topic's first post; delete the topic instead")
	}
	return d.tx(func(t *sql.Tx) error {
		if _, err := d.execOn(t, "DELETE FROM likes WHERE post_id = ?", id); err != nil {
			return err
		}
		_, err := d.execOn(t, "DELETE FROM posts WHERE post_id = ?", id)
		return err
	})
}

// LikeTopic records a like for the opening post. It reports false if the user
// has liked it before.
func (d *DB) LikeTopic(user, topic int64) (bool, error) {
	n, err := d.exec(`INSERT INTO likes (post_id, user_id, is_like, created_at) SELECT MIN(post_id), ?, 1, ? FROM posts WHERE topic_id = ?
		HAVING COUNT(*) > 0 ON CONFLICT DO NOTHING`, user, Now(), topic)
	return n > 0, err
}

// Participants lists the users to notify of a reply: everybody who has posted
// in the topic or watches it, except the writer and those who opted out.
func (d *DB) Participants(topic, except int64) ([]int64, error) {
	return list[int64](d, `SELECT u.user_id FROM users u WHERE u.user_id <> ? AND COALESCE(u.is_closed, 0) = 0
		AND (EXISTS (SELECT 1 FROM posts p WHERE p.topic_id = ? AND p.user_id = u.user_id) OR EXISTS (SELECT 1 FROM topic_watches w WHERE w.topic_id = ? AND w.user_id = u.user_id))
		AND NOT EXISTS (SELECT 1 FROM topic_notification_optouts o WHERE o.topic_id = ? AND o.user_id = u.user_id) ORDER BY u.user_id`, except, topic, topic, topic)
}

// OptedOut reports whether a user wants no notifications about a topic.
func (d *DB) OptedOut(user, topic int64) bool {
	return d.count("SELECT COUNT(*) FROM topic_notification_optouts WHERE user_id = ? AND topic_id = ?", user, topic) > 0
}

// OptOut stops the notifications about a topic, and watching it.
func (d *DB) OptOut(user, topic int64) error {
	if err := d.Watch(user, topic, false); err != nil {
		return err
	}
	_, err := d.exec("INSERT INTO topic_notification_optouts (user_id, topic_id) VALUES (?, ?) ON CONFLICT DO NOTHING", user, topic)
	return err
}

// News is a line of the New Activity window.
type News struct {
	Conference, Title, Author string
	Updated                   Time
}

// NewActivity lists what others wrote since the previous logon in the
// conferences the user subscribes to, in polls, on the wall and in the calendar.
func (d *DB) NewActivity(u *User) ([]News, error) {
	var out []News
	for _, q := range []string{
		`SELECT 'Polls', p.question, ` + author + `, p.created_at FROM polls p JOIN users u ON u.user_id = p.user_id
			WHERE p.created_at > ? AND p.user_id <> ?`,
		`SELECT 'One Liners', o.message, ` + author + `, o.created_at FROM oneliners o JOIN users u ON u.user_id = o.user_id
			WHERE o.created_at > ? AND o.user_id <> ?`,
		`SELECT 'Events', e.title, ` + author + `, e.created_at FROM events e JOIN users u ON u.user_id = e.user_id
			WHERE e.created_at > ? AND e.user_id <> ? AND e.private = 0`,
	} {
		l, err := list[News](d, q, u.LastLogin, u.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	confs, err := d.Conferences(u)
	if err != nil {
		return nil, err
	}
	for _, c := range confs {
		if !c.Subscribed.On() || c.LatestTime <= u.LastLogin {
			continue
		}
		l, err := list[News](d, `SELECT c.conference_name, t.title, `+author+`, p.created_at FROM topics t
			JOIN conferences c ON c.conference_id = t.conference_id
			JOIN posts p ON p.post_id = (SELECT MAX(post_id) FROM posts WHERE topic_id = t.topic_id) JOIN users u ON u.user_id = p.user_id
			WHERE t.conference_id = ? AND p.created_at > ? AND p.user_id <> ?`, c.ID, u.LastLogin, u.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out, nil
}

// Poll is a question with two to six items.
type Poll struct {
	ID       int64
	UserID   int64
	Author   string
	Karma    int64
	Question string
	Ranked   Bool
	Created  Time
	Activity Time
	Voters   int64
	Comments int64

	Items  []string
	Scores []int // votes or points per item
	Voted  bool
}

type pollRow struct {
	ID, UserID        int64
	Author            string
	Karma             int64
	Question          string
	Items             [6]string
	Count             int
	Ranked            Bool
	Created, Activity Time
	Voters, Comments  int64
}

const pollSQL = `SELECT p.poll_id, p.user_id, ` + author + `, COALESCE(u.karma, 0), p.question, p.item1, p.item2, COALESCE(p.item3, ''),
	COALESCE(p.item4, ''), COALESCE(p.item5, ''), COALESCE(p.item6, ''), COALESCE(p.item_count, 2), COALESCE(p.allow_rank, 0),
	p.created_at, COALESCE(p.last_vote_at, p.created_at),
	(SELECT COUNT(*) FROM poll_votes v WHERE v.poll_id = p.poll_id), (SELECT COUNT(*) FROM poll_comments c WHERE c.poll_id = p.poll_id)
	FROM polls p JOIN users u ON u.user_id = p.user_id `

func (r pollRow) poll() Poll {
	return Poll{ID: r.ID, UserID: r.UserID, Author: r.Author, Karma: r.Karma, Question: r.Question, Ranked: r.Ranked,
		Created: r.Created, Activity: r.Activity, Voters: r.Voters, Comments: r.Comments, Items: r.Items[:min(max(r.Count, 2), 6)]}
}

// Polls lists the polls, the most recently active first.
func (d *DB) Polls() ([]Poll, error) {
	rows, err := list[pollRow](d, pollSQL+"ORDER BY COALESCE(p.last_vote_at, p.created_at) DESC, p.poll_id DESC")
	out := make([]Poll, len(rows))
	for i, r := range rows {
		out[i] = r.poll()
	}
	return out, err
}

// Poll returns a poll with its results.
func (d *DB) Poll(id, user int64) (*Poll, error) {
	r, err := one[pollRow](d, pollSQL+"WHERE p.poll_id = ?", id)
	if err != nil {
		return nil, err
	}
	p := r.poll()
	p.Scores = make([]int, len(p.Items))
	votes, err := list[struct {
		User int64
		Rank [6]int
	}](d, "SELECT user_id, rank1, rank2, rank3, rank4, rank5, rank6 FROM poll_votes WHERE poll_id = ?", id)
	for _, v := range votes {
		p.Voted = p.Voted || v.User == user
		for place, item := range v.Rank[:len(p.Items)] {
			switch {
			case item < 1 || item > len(p.Items):
			case p.Ranked.On():
				p.Scores[item-1] += len(p.Items) - place
			default:
				p.Scores[item-1]++
			}
		}
	}
	return &p, err
}

// CreatePoll adds a poll with two to six items.
func (d *DB) CreatePoll(user int64, question string, items []string, ranked bool) (int64, error) {
	args := []any{user, question, len(items), B(ranked), Now()}
	for i := range 6 {
		item := ""
		if i < len(items) {
			item = items[i]
		}
		args = append(args, item)
	}
	return d.insert(`INSERT INTO polls (user_id, question, item_count, allow_rank, created_at, item1, item2, item3, item4, item5, item6)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
}

// Vote records the items, counted from 0, in order of preference. A second
// vote is refused.
func (d *DB) Vote(user, poll int64, order []int) error {
	args := []any{poll, user, Now()}
	for i := range 6 {
		rank := 0
		if i < len(order) {
			rank = order[i] + 1
		}
		args = append(args, rank)
	}
	n, err := d.exec(`INSERT INTO poll_votes (poll_id, user_id, voted_at, rank1, rank2, rank3, rank4, rank5, rank6)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, args...)
	if err == nil && n == 0 {
		return errors.New("You have already voted in this poll")
	}
	if err == nil {
		_, err = d.exec("UPDATE polls SET last_vote_at = ? WHERE poll_id = ?", Now(), poll)
	}
	return err
}

// DeletePoll removes a poll with its votes and comments.
func (d *DB) DeletePoll(id int64) error {
	return d.tx(func(t *sql.Tx) error {
		for _, q := range []string{"DELETE FROM poll_comment_likes WHERE comment_id IN (SELECT comment_id FROM poll_comments WHERE poll_id = ?)",
			"DELETE FROM poll_comments WHERE poll_id = ?", "DELETE FROM poll_votes WHERE poll_id = ?", "DELETE FROM polls WHERE poll_id = ?"} {
			if _, err := d.execOn(t, q, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// PollComment is one line below a poll.
type PollComment struct {
	ID      int64
	UserID  int64
	Author  string
	Content string
	Hidden  Bool
	Created Time
	Likes   int64
	Mine    Bool // the reader likes it
}

// PollComments lists the comments of a poll, oldest first.
func (d *DB) PollComments(poll, reader int64) ([]PollComment, error) {
	return list[PollComment](d, `SELECT c.comment_id, c.user_id, `+author+`, c.body, c.hidden, c.created_at, c.like_count,
		(SELECT COUNT(*) FROM poll_comment_likes l WHERE l.comment_id = c.comment_id AND l.user_id = ?)
		FROM poll_comments c JOIN users u ON u.user_id = c.user_id WHERE c.poll_id = ? ORDER BY c.comment_id`, reader, poll)
}

// CommentPoll adds a comment.
func (d *DB) CommentPoll(u *User, poll int64, text string) error {
	if d.count("SELECT COUNT(*) FROM poll_comments WHERE poll_id = ?", poll) >= 1000 {
		return errors.New("This poll has the maximum of 1000 comments")
	}
	_, err := d.insert("INSERT INTO poll_comments (poll_id, user_id, username, body, created_at) VALUES (?, ?, ?, ?, ?)", poll, u.ID, u.Name, text, Now())
	return err
}

// ToggleCommentLike likes a comment or takes the like back.
func (d *DB) ToggleCommentLike(user, comment int64) error {
	n, err := d.exec("DELETE FROM poll_comment_likes WHERE comment_id = ? AND user_id = ?", comment, user)
	if err == nil && n == 0 {
		_, err = d.exec("INSERT INTO poll_comment_likes (comment_id, user_id, liked_at) VALUES (?, ?, ?)", comment, user, Now())
	}
	if err == nil {
		_, err = d.exec("UPDATE poll_comments SET like_count = (SELECT COUNT(*) FROM poll_comment_likes WHERE comment_id = ?) WHERE comment_id = ?", comment, comment)
	}
	return err
}

// DeleteComment removes a poll comment.
func (d *DB) DeleteComment(id int64) error {
	if _, err := d.exec("DELETE FROM poll_comment_likes WHERE comment_id = ?", id); err != nil {
		return err
	}
	_, err := d.exec("DELETE FROM poll_comments WHERE comment_id = ?", id)
	return err
}

// HideComment hides a poll comment or shows it again.
func (d *DB) HideComment(by, id int64, hide bool) error {
	_, err := d.exec("UPDATE poll_comments SET hidden = ?, hidden_by = ?, hidden_at = ? WHERE comment_id = ?", B(hide), by, Now(), id)
	return err
}

// PollActivity counts the polls and tells when there was last a vote or a new
// poll, and in which.
func (d *DB) PollActivity() (n int, question string, last Time) {
	l, _ := one[struct {
		Question string
		Last     Time
	}](d, "SELECT question, COALESCE(last_vote_at, created_at) FROM polls ORDER BY 2 DESC, poll_id DESC LIMIT 1")
	return d.count("SELECT COUNT(*) FROM polls"), l.Question, l.Last
}
