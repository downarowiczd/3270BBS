// Package store keeps everything the BBS remembers in SQLite or PostgreSQL.
package store

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL driver
	_ "modernc.org/sqlite"             // SQLite driver

	"github.com/downarowiczd/3270BBS/internal/config"
)

// ErrNotFound reports that an object does not exist, or that the user may not
// see it. The two cases are not told apart on purpose.
var ErrNotFound = errors.New("not found")

// Stats counts database transactions for DBMON.
type Stats struct{ Reads, Writes, Micros atomic.Int64 }

// DB is the database of one BBS.
type DB struct {
	sql   *sql.DB
	pg    bool
	path  string // of an SQLite database
	Stats Stats
}

// Engine names the database engine.
func (d *DB) Engine() string {
	if d.pg {
		return "PostgreSQL"
	}
	return "SQLite3"
}

// Open connects to the configured database, which must exist, and brings its
// tables up to date.
func Open(c *config.Config) (*DB, error) {
	d := &DB{pg: c.DBType == "pg", path: c.SQLiteDB}
	var err error
	if d.pg {
		u := url.URL{Scheme: "postgres", User: url.UserPassword(c.DBUser, c.DBPassword),
			Host: c.DBHost + ":" + strconv.Itoa(c.DBPort), Path: "/" + c.DBName, RawQuery: "sslmode=disable&connect_timeout=15"}
		d.sql, err = sql.Open("pgx", u.String())
	} else {
		if _, serr := os.Stat(c.SQLiteDB); serr != nil {
			return nil, fmt.Errorf("database '%s' not found - application cannot start without an existing database", c.SQLiteDB)
		}
		d.sql, err = openSQLite(c.SQLiteDB)
	}
	if err != nil {
		return nil, err
	}
	d.sql.SetMaxOpenConns(25)
	if err := d.sql.Ping(); err != nil {
		d.sql.Close()
		return nil, err
	}
	if err := d.migrate(); err != nil {
		d.sql.Close()
		return nil, err
	}
	return d, nil
}

func openSQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+
		"?_pragma=busy_timeout(10000)&_pragma=page_size(4096)&_pragma=journal_mode(WAL)"+
		"&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_txlock=immediate")
}

// openCopy opens a database file for reading only and leaves it as it is.
func openCopy(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro")
}

// CreateSQLite creates the database file with the default accounts.
func CreateSQLite(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	c := config.Default()
	c.SQLiteDB = path
	d, err := Open(c)
	if err != nil {
		os.Remove(path)
		return err
	}
	return d.Close()
}

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

// rebind turns question marks into the numbered parameters of PostgreSQL.
func (d *DB) rebind(q string) string {
	if !d.pg {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

type execer interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
}

func (d *DB) exec(q string, args ...any) (int64, error) { return d.execOn(d.sql, q, args...) }

func (d *DB) execOn(x execer, q string, args ...any) (int64, error) {
	defer d.timed(&d.Stats.Writes, time.Now())
	r, err := x.Exec(d.rebind(q), args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (d *DB) insert(q string, args ...any) (int64, error) { return d.insertOn(d.sql, q, args...) }

// insertOn runs an INSERT and returns the key of the new row.
func (d *DB) insertOn(x execer, q string, args ...any) (int64, error) {
	key := keys[strings.Fields(q)[2]]
	defer d.timed(&d.Stats.Writes, time.Now())
	rows, err := x.Query(d.rebind(q+" RETURNING "+key), args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var id int64
	if rows.Next() {
		err = rows.Scan(&id)
	}
	return id, errors.Join(err, rows.Err())
}

func (d *DB) timed(n *atomic.Int64, start time.Time) {
	n.Add(1)
	d.Stats.Micros.Add(time.Since(start).Microseconds())
}

// tx runs f in a transaction.
func (d *DB) tx(f func(*sql.Tx) error) error {
	t, err := d.sql.Begin()
	if err != nil {
		return err
	}
	if err := f(t); err != nil {
		t.Rollback()
		return err
	}
	return t.Commit()
}

// list reads rows into a slice. A struct receives the columns in the order of
// its fields, an array field several of them; any other type receives the only
// column.
func list[T any](d *DB, q string, args ...any) ([]T, error) {
	defer d.timed(&d.Stats.Reads, time.Now())
	rows, err := d.sql.Query(d.rebind(q), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var t T
		v := reflect.ValueOf(&t).Elem()
		dest := []any{&t}
		if v.Kind() == reflect.Struct {
			dest = dest[:0]
			for i := range v.NumField() {
				f := v.Field(i)
				if f.Kind() != reflect.Array {
					dest = append(dest, f.Addr().Interface())
					continue
				}
				for j := range f.Len() {
					dest = append(dest, f.Index(j).Addr().Interface())
				}
			}
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// one is list for a query that yields at most one row.
func one[T any](d *DB, q string, args ...any) (T, error) {
	l, err := list[T](d, q, args...)
	if err == nil && len(l) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		var zero T
		return zero, err
	}
	return l[0], nil
}

func (d *DB) count(q string, args ...any) int {
	n, _ := one[int64](d, q, args...)
	return int(n)
}

// Time is a moment in seconds since 1970. Zero means never. The database holds
// it as a UTC timestamp.
type Time int64

const timeFormat = "2006-01-02 15:04:05"

// Now is the current time.
func Now() Time { return Time(time.Now().Unix()) }

// In converts to a time in the given zone.
func (t Time) In(loc *time.Location) time.Time { return time.Unix(int64(t), 0).In(loc) }

// Value implements driver.Valuer.
func (t Time) Value() (driver.Value, error) {
	if t == 0 {
		return nil, nil
	}
	return t.In(time.UTC).Format(timeFormat), nil
}

// Scan implements sql.Scanner. Besides plain timestamps it reads the longer
// form of time.Time.String, which older releases of the BBS have written.
func (t *Time) Scan(v any) error {
	switch v := v.(type) {
	case nil:
		*t = 0
	case time.Time:
		*t = Time(v.Unix())
		if v.IsZero() {
			*t = 0
		}
	case int64:
		*t = Time(v)
	case []byte:
		return t.Scan(string(v))
	case string:
		v, _, _ = strings.Cut(v, " m=")
		*t = 0
		for _, f := range []string{timeFormat, "2006-01-02 15:04:05 -0700 MST", "2006-01-02 15:04:05 -0700 -0700",
			"2006-01-02 15:04:05-07:00", time.RFC3339} {
			if p, err := time.Parse(f, v); err == nil {
				*t = Time(p.Unix())
				return nil
			}
		}
		if v != "" {
			return fmt.Errorf("unknown timestamp %q", v)
		}
	default:
		return fmt.Errorf("unknown timestamp %v", v)
	}
	return nil
}

// like builds a pattern that finds s anywhere, for LIKE ? ESCAPE '!'.
func like(s string) string {
	return "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(s)) + "%"
}

// Bool is a yes/no column, kept as 0 or 1 in both engines.
type Bool int

// B converts a bool for storage.
func B(v bool) Bool {
	if v {
		return 1
	}
	return 0
}

// On reports whether the value is yes.
func (b Bool) On() bool { return b != 0 }

// columns that tables of older releases may lack.
var newColumns = []struct{ table, column, def string }{
	{"users", "karma", "INTEGER DEFAULT 0"},
	{"users", "stocks", "TEXT DEFAULT ''"},
	{"users", "calendar_preferences", "TEXT DEFAULT '{}'"},
	{"users", "codepage", "TEXT DEFAULT 'CP437'"},
	{"users", "confirm_delete", "INTEGER DEFAULT 1"},
	{"users", "registered_at", "TIMESTAMP"},
	{"users", "user_preferences", "TEXT DEFAULT '{}'"},
	{"users", "is_closed", "INTEGER DEFAULT 0"},
	{"users", "closed_at", "TIMESTAMP"},
	{"topics", "view_count", "INTEGER DEFAULT 0"},
	{"topics", "color", "TEXT DEFAULT ''"},
	{"topics", "conference_id", "INTEGER"},
	{"posts", "edited_at", "TIMESTAMP"},
	{"messages", "replied", "INTEGER DEFAULT 0"},
	{"activity", "virtual_session", "INTEGER DEFAULT 1"},
	{"chat", "room_id", "TEXT DEFAULT 'global'"},
	{"chat", "source", "TEXT DEFAULT '3270'"},
	{"polls", "item5", "TEXT DEFAULT ''"},
	{"polls", "item6", "TEXT DEFAULT ''"},
	{"poll_votes", "rank5", "INTEGER NOT NULL DEFAULT 0"},
	{"poll_votes", "rank6", "INTEGER NOT NULL DEFAULT 0"},
}

func (d *DB) migrate() error {
	s := schema
	if d.pg {
		s = strings.ReplaceAll(s, "INTEGER PRIMARY KEY AUTOINCREMENT", "SERIAL PRIMARY KEY")
	}
	tables, indexes, _ := strings.Cut(s, "-- indexes")
	run := func(s string) error {
		for stmt := range strings.SplitSeq(s, ";") {
			if strings.TrimSpace(stmt) == "" {
				continue
			}
			if _, err := d.sql.Exec(stmt); err != nil {
				return fmt.Errorf("creating tables: %w", err)
			}
		}
		return nil
	}
	if err := run(tables); err != nil {
		return err
	}
	for _, c := range newColumns {
		if d.hasColumn(c.table, c.column) {
			continue
		}
		if _, err := d.sql.Exec("ALTER TABLE " + c.table + " ADD COLUMN " + c.column + " " + c.def); err != nil {
			return fmt.Errorf("adding %s.%s: %w", c.table, c.column, err)
		}
	}
	if err := run(indexes); err != nil {
		return err
	}
	return d.seed()
}

func (d *DB) hasColumn(table, column string) bool {
	if d.pg {
		return d.count("SELECT COUNT(*) FROM information_schema.columns WHERE table_name = ? AND column_name = ?", table, column) > 0
	}
	return d.count("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, column) > 0
}

// SystemUser makes the account of a system user if it is missing.
func (d *DB) SystemUser(name string) error {
	if d.NameTaken(name) {
		return nil
	}
	// "!" is no password hash, so nobody can log on with these names.
	_, err := d.exec("INSERT INTO users (username, password_hash, email) VALUES (?, '!', ?)", name, name+"@localhost.local")
	return err
}

func (d *DB) seed() error {
	if d.count("SELECT COUNT(*) FROM users") == 0 {
		id, err := d.CreateUser(NewUser{Name: "admin", Password: "admin", Email: "admin@example.com", Units: "imperial"})
		if err != nil {
			return err
		}
		if _, err := d.exec("UPDATE users SET is_admin = 1, registered_at = NULL WHERE user_id = ?", id); err != nil {
			return err
		}
	}
	for _, name := range systemUsers {
		if err := d.SystemUser(name); err != nil {
			return err
		}
	}
	if d.count("SELECT COUNT(*) FROM conferences") == 0 {
		for _, c := range [][2]string{
			{"General", "General discussion topics"},
			{"User Content", "User-generated content and discussions"},
			{"Help", "Help and support for BBS users"},
			{"3270BBS", "Discussion about 3270 BBS software"},
		} {
			if _, err := d.exec("INSERT INTO conferences (conference_name, description) VALUES (?, ?)", c[0], c[1]); err != nil {
				return err
			}
		}
	}
	return nil
}

// keys names the primary key of each table that insert is used with.
var keys = map[string]string{"users": "user_id", "conferences": "conference_id", "topics": "topic_id", "posts": "post_id",
	"messages": "message_id", "notes": "note_id", "oneliners": "oneliner_id", "chat": "message_id", "polls": "poll_id",
	"poll_comments": "comment_id", "market": "item_id", "pastedfiles": "paste_id", "events": "event_id"}

// The tables are those of the original program, so that an existing
// 3270bbs.db can be used and can be given back. Those after chat_meta are not
// in the original, which leaves them alone; nothing may be added to the others.
const schema = `
CREATE TABLE IF NOT EXISTS users (
  user_id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  email TEXT NOT NULL,
  is_admin INTEGER DEFAULT 0,
  is_moderator INTEGER DEFAULT 0,
  karma INTEGER DEFAULT 0,
  last_login TIMESTAMP NULL,
  city TEXT,
  country TEXT,
  units TEXT DEFAULT 'imperial' CHECK (units IN ('metric', 'imperial')),
  stocks TEXT DEFAULT '',
  calendar_preferences TEXT DEFAULT '{}',
  codepage TEXT DEFAULT 'CP437' CHECK (codepage IN ('CP437', 'CP310', '')),
  confirm_delete INTEGER DEFAULT 1,
  registered_at TIMESTAMP,
  newsgroup_data TEXT DEFAULT '{}',
  newsgroup_email_delivery TEXT DEFAULT 'no' CHECK (newsgroup_email_delivery IN ('yes', 'no')),
  newsgroup_email_mode TEXT DEFAULT 'daily' CHECK (newsgroup_email_mode IN ('all', 'daily')),
  user_preferences TEXT DEFAULT '{}',
  is_closed INTEGER DEFAULT 0,
  closed_at TIMESTAMP
);
CREATE TABLE IF NOT EXISTS conferences (
  conference_id INTEGER PRIMARY KEY AUTOINCREMENT,
  conference_name TEXT NOT NULL UNIQUE,
  description TEXT DEFAULT '',
  admin_only INTEGER DEFAULT 0,
  moderator_only INTEGER DEFAULT 0,
  banned TEXT DEFAULT '',
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS topics (
  topic_id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  user_id INTEGER NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  view_count INTEGER DEFAULT 0,
  color TEXT DEFAULT '',
  conference_id INTEGER,
  FOREIGN KEY (user_id) REFERENCES users(user_id),
  FOREIGN KEY (conference_id) REFERENCES conferences(conference_id)
);
CREATE TABLE IF NOT EXISTS posts (
  post_id INTEGER PRIMARY KEY AUTOINCREMENT,
  topic_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  content TEXT NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  edited_at TIMESTAMP,
  FOREIGN KEY (topic_id) REFERENCES topics(topic_id),
  FOREIGN KEY (user_id) REFERENCES users(user_id)
);
CREATE TABLE IF NOT EXISTS likes (
  like_id INTEGER PRIMARY KEY AUTOINCREMENT,
  post_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  is_like INTEGER NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (post_id) REFERENCES posts(post_id),
  FOREIGN KEY (user_id) REFERENCES users(user_id),
  UNIQUE(post_id, user_id)
);
CREATE TABLE IF NOT EXISTS messages (
  message_id INTEGER PRIMARY KEY AUTOINCREMENT,
  sender_id INTEGER NOT NULL,
  recipient_id INTEGER NOT NULL,
  message TEXT NOT NULL,
  sent_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  read INTEGER DEFAULT 0,
  replied INTEGER DEFAULT 0,
  sender_deleted INTEGER DEFAULT 0,
  recipient_deleted INTEGER DEFAULT 0,
  FOREIGN KEY (sender_id) REFERENCES users(user_id),
  FOREIGN KEY (recipient_id) REFERENCES users(user_id)
);
CREATE TABLE IF NOT EXISTS activity (
  activity_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  activity_type TEXT NOT NULL,
  timestamp TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  ip_address TEXT,
  virtual_session INTEGER DEFAULT 1,
  FOREIGN KEY (user_id) REFERENCES users(user_id)
);
CREATE TABLE IF NOT EXISTS market (
  item_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  title TEXT NOT NULL,
  description TEXT NOT NULL,
  price TEXT NOT NULL,
  item_type TEXT NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (user_id) REFERENCES users(user_id)
);
CREATE TABLE IF NOT EXISTS chat (
  message_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  message TEXT NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  room_id TEXT DEFAULT 'global',
  source TEXT DEFAULT '3270',
  FOREIGN KEY (user_id) REFERENCES users(user_id)
);
CREATE TABLE IF NOT EXISTS user_activity (
  user_id INTEGER PRIMARY KEY,
  last_activity TIMESTAMP NOT NULL,
  activity_type TEXT NOT NULL,
  virtual_session INTEGER DEFAULT 1,
  FOREIGN KEY (user_id) REFERENCES users (user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS notes (
  note_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  subject TEXT NOT NULL,
  content TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (user_id) REFERENCES users (user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS topic_notification_optouts (
  optout_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  topic_id INTEGER NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (user_id) REFERENCES users (user_id) ON DELETE CASCADE,
  FOREIGN KEY (topic_id) REFERENCES topics (topic_id) ON DELETE CASCADE,
  UNIQUE(user_id, topic_id)
);
CREATE TABLE IF NOT EXISTS blocked_senders (
  block_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  sender_email TEXT NOT NULL,
  blocked_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  blocked_count INTEGER DEFAULT 0 NOT NULL,
  last_blocked_at TIMESTAMP NULL,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE,
  UNIQUE(user_id, sender_email)
);
CREATE TABLE IF NOT EXISTS conference_subscriptions (
  subscription_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  conference_id INTEGER NOT NULL,
  subscribed_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  notification_enabled INTEGER DEFAULT 1,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE,
  FOREIGN KEY (conference_id) REFERENCES conferences(conference_id) ON DELETE CASCADE,
  UNIQUE(user_id, conference_id)
);
CREATE TABLE IF NOT EXISTS oneliners (
  oneliner_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  message TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  ext1 TEXT DEFAULT '',
  ext2 TEXT DEFAULT '',
  ext3 INTEGER DEFAULT 0,
  ext4 TEXT DEFAULT '{}',
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS pastedfiles (
  paste_id INTEGER PRIMARY KEY,
  user_id INTEGER NOT NULL,
  username TEXT NOT NULL,
  filename TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  content_type TEXT NOT NULL,
  size INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  link TEXT NOT NULL,
  keep_forever INTEGER DEFAULT 0,
  uploader_ip TEXT DEFAULT '',
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  ext1_json TEXT DEFAULT NULL,
  ext2_json TEXT DEFAULT NULL,
  ext3_json TEXT DEFAULT NULL,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS polls (
  poll_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  question TEXT NOT NULL,
  item1 TEXT NOT NULL,
  item2 TEXT NOT NULL,
  item3 TEXT DEFAULT '',
  item4 TEXT DEFAULT '',
  item5 TEXT DEFAULT '',
  item6 TEXT DEFAULT '',
  item_count INTEGER NOT NULL DEFAULT 2,
  allow_rank INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  last_vote_at TIMESTAMP DEFAULT NULL,
  spare1 TEXT DEFAULT '',
  spare2 TEXT DEFAULT '',
  spare3 TEXT DEFAULT '',
  spare4 TEXT DEFAULT '',
  spare5 TEXT DEFAULT '',
  spare6 TEXT DEFAULT '',
  spare7 INTEGER DEFAULT 0,
  spare8 INTEGER DEFAULT 0,
  spare9 TEXT DEFAULT '',
  spare10 TEXT DEFAULT '',
  spare11 INTEGER DEFAULT 0,
  spare12 INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS poll_votes (
  vote_id INTEGER PRIMARY KEY AUTOINCREMENT,
  poll_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  rank1 INTEGER NOT NULL DEFAULT 0,
  rank2 INTEGER NOT NULL DEFAULT 0,
  rank3 INTEGER NOT NULL DEFAULT 0,
  rank4 INTEGER NOT NULL DEFAULT 0,
  rank5 INTEGER NOT NULL DEFAULT 0,
  rank6 INTEGER NOT NULL DEFAULT 0,
  voted_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (poll_id) REFERENCES polls(poll_id) ON DELETE CASCADE,
  UNIQUE(poll_id, user_id)
);
CREATE TABLE IF NOT EXISTS poll_comments (
  comment_id INTEGER PRIMARY KEY AUTOINCREMENT,
  poll_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  username TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  edited_at TIMESTAMP DEFAULT NULL,
  like_count INTEGER NOT NULL DEFAULT 0,
  hidden INTEGER NOT NULL DEFAULT 0,
  hidden_by INTEGER DEFAULT NULL,
  hidden_at TIMESTAMP DEFAULT NULL,
  spare1 TEXT DEFAULT '',
  spare2 TEXT DEFAULT '',
  spare3 TEXT DEFAULT '',
  spare4 TEXT DEFAULT '',
  spare5 TEXT DEFAULT '',
  spare6 INTEGER DEFAULT 0,
  spare7 INTEGER DEFAULT 0,
  spare8 INTEGER DEFAULT 0,
  spare9 INTEGER DEFAULT 0,
  spare10 INTEGER DEFAULT 0,
  FOREIGN KEY (poll_id) REFERENCES polls(poll_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS poll_comment_likes (
  comment_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  liked_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
  spare1 TEXT DEFAULT '',
  spare2 TEXT DEFAULT '',
  spare3 TEXT DEFAULT '',
  spare4 TEXT DEFAULT '',
  spare5 TEXT DEFAULT '',
  spare6 INTEGER DEFAULT 0,
  spare7 INTEGER DEFAULT 0,
  spare8 INTEGER DEFAULT 0,
  spare9 INTEGER DEFAULT 0,
  spare10 INTEGER DEFAULT 0,
  PRIMARY KEY (comment_id, user_id),
  FOREIGN KEY (comment_id) REFERENCES poll_comments(comment_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS chat_meta (
  meta_key TEXT PRIMARY KEY,
  meta_value TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS reading (
  user_id INTEGER PRIMARY KEY,
  base_post INTEGER NOT NULL,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS topic_reads (
  user_id INTEGER NOT NULL,
  topic_id INTEGER NOT NULL,
  post_id INTEGER NOT NULL,
  PRIMARY KEY (user_id, topic_id),
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE,
  FOREIGN KEY (topic_id) REFERENCES topics(topic_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS topic_watches (
  user_id INTEGER NOT NULL,
  topic_id INTEGER NOT NULL,
  created_at TIMESTAMP NOT NULL,
  PRIMARY KEY (user_id, topic_id),
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE,
  FOREIGN KEY (topic_id) REFERENCES topics(topic_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS topic_flags (
  topic_id INTEGER PRIMARY KEY,
  pinned INTEGER NOT NULL DEFAULT 0,
  locked INTEGER NOT NULL DEFAULT 0,
  FOREIGN KEY (topic_id) REFERENCES topics(topic_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS post_reports (
  post_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  reason TEXT NOT NULL,
  created_at TIMESTAMP NOT NULL,
  closed_by INTEGER,
  closed_at TIMESTAMP,
  PRIMARY KEY (post_id, user_id),
  FOREIGN KEY (post_id) REFERENCES posts(post_id) ON DELETE CASCADE,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS events (
  event_id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  title TEXT NOT NULL,
  place TEXT NOT NULL DEFAULT '',
  details TEXT NOT NULL DEFAULT '',
  starts_at TIMESTAMP NOT NULL,
  private INTEGER NOT NULL DEFAULT 0,
  created_at TIMESTAMP NOT NULL,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS event_reminders (
  event_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  minutes INTEGER NOT NULL DEFAULT 0,
  remind_at TIMESTAMP NOT NULL,
  sent INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (event_id, user_id),
  FOREIGN KEY (event_id) REFERENCES events(event_id) ON DELETE CASCADE,
  FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE
);
-- indexes
CREATE INDEX IF NOT EXISTS idx_chat_created_at ON chat(created_at);
CREATE INDEX IF NOT EXISTS idx_chat_room_id ON chat(room_id);
CREATE INDEX IF NOT EXISTS idx_chat_user_id ON chat(user_id);
CREATE INDEX IF NOT EXISTS idx_notes_user_id ON notes(user_id);
CREATE INDEX IF NOT EXISTS idx_notes_updated_at ON notes(updated_at);
CREATE INDEX IF NOT EXISTS idx_blocked_senders_user ON blocked_senders(user_id);
CREATE INDEX IF NOT EXISTS idx_topics_conference_id ON topics(conference_id);
CREATE INDEX IF NOT EXISTS idx_topics_user_id ON topics(user_id);
CREATE INDEX IF NOT EXISTS idx_posts_user_id ON posts(user_id);
CREATE INDEX IF NOT EXISTS idx_posts_topic_id ON posts(topic_id);
CREATE INDEX IF NOT EXISTS idx_events_starts_at ON events(starts_at);
CREATE INDEX IF NOT EXISTS idx_event_reminders_due ON event_reminders(sent, remind_at);
CREATE INDEX IF NOT EXISTS idx_messages_sender_id ON messages(sender_id);
CREATE INDEX IF NOT EXISTS idx_topics_created_at ON topics(created_at);
CREATE INDEX IF NOT EXISTS idx_conference_subscriptions_user ON conference_subscriptions(user_id);
CREATE INDEX IF NOT EXISTS idx_conference_subscriptions_conference ON conference_subscriptions(conference_id);
CREATE INDEX IF NOT EXISTS idx_conference_subscriptions_notifications ON conference_subscriptions(conference_id, notification_enabled);
CREATE INDEX IF NOT EXISTS idx_oneliners_created_at ON oneliners(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_oneliners_user_id ON oneliners(user_id);
CREATE INDEX IF NOT EXISTS idx_pastedfiles_user_id ON pastedfiles(user_id);
CREATE INDEX IF NOT EXISTS idx_pastedfiles_created_at ON pastedfiles(created_at);
CREATE INDEX IF NOT EXISTS idx_polls_created_at ON polls(created_at);
CREATE INDEX IF NOT EXISTS idx_poll_votes_poll_id ON poll_votes(poll_id);
CREATE INDEX IF NOT EXISTS idx_poll_comments_poll ON poll_comments(poll_id, comment_id);
CREATE UNIQUE INDEX IF NOT EXISTS users_lower_username_idx ON users(LOWER(username));
`
