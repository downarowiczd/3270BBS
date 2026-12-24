package store

import (
	"fmt"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

// dated names the column with the date of the tables that can be trimmed.
var dated = map[string]string{"messages": "sent_at", "chat": "created_at", "oneliners": "created_at", "market": "created_at", "activity": "timestamp"}

// CountBefore counts the rows of a table dated before a moment.
func (d *DB) CountBefore(table string, t Time) int {
	return d.count("SELECT COUNT(*) FROM "+table+" WHERE "+dated[table]+" < ?", t)
}

// TrimTable deletes the rows of a table dated before a moment.
func (d *DB) TrimTable(table string, t Time) (int64, error) {
	return d.exec("DELETE FROM "+table+" WHERE "+dated[table]+" < ?", t)
}

// OldestActivity finds the date before which percent of the activity rows
// lie, but no later than limit, and how many rows that are.
func (d *DB) OldestActivity(percent int, limit Time) (Time, int) {
	n := d.count("SELECT COUNT(*) FROM activity") * percent / 100
	l, err := list[Time](d, "SELECT timestamp FROM activity ORDER BY activity_id LIMIT 1 OFFSET ?", n)
	at := limit
	if err == nil && len(l) > 0 {
		at = min(at, l[0])
	}
	return at, d.CountBefore("activity", at)
}

const (
	orphanMail   = "messages WHERE sender_id NOT IN (SELECT user_id FROM users) AND recipient_id NOT IN (SELECT user_id FROM users)"
	orphanChat   = "chat WHERE user_id NOT IN (SELECT user_id FROM users)"
	orphanMarket = "market WHERE user_id NOT IN (SELECT user_id FROM users)"
)

// Orphans counts the rows of users who no longer exist.
func (d *DB) Orphans() (n int) {
	for _, q := range []string{orphanMail, orphanChat, orphanMarket} {
		n += d.count("SELECT COUNT(*) FROM " + q)
	}
	return n
}

// PurgeOrphans deletes these rows.
func (d *DB) PurgeOrphans() (n int64, err error) {
	for _, q := range []string{orphanMail, orphanChat, orphanMarket} {
		k, err := d.exec("DELETE FROM " + q)
		if err != nil {
			return n, err
		}
		n += k
	}
	return n, nil
}

// ChatLines counts the lines of the public chat or those of direct messages.
func (d *DB) ChatLines(direct bool) int {
	if direct {
		return d.count("SELECT COUNT(*) FROM chat WHERE room_id LIKE 'dm:%'")
	}
	return d.count("SELECT COUNT(*) FROM chat WHERE room_id = ?", Global)
}

// WithNote returns the users who have a note of that name.
func (d *DB) WithNote(subject string) map[int64]bool {
	l, _ := list[int64](d, "SELECT user_id FROM notes WHERE subject = ? AND TRIM(content) <> ''", subject)
	m := map[int64]bool{}
	for _, id := range l {
		m[id] = true
	}
	return m
}

var checked atomic.Value // the result of the last integrity check

// Label names the engine with its mode.
func (d *DB) Label() string {
	if d.pg {
		v, _ := one[string](d, "SHOW server_version")
		return "PostgreSQL " + v
	}
	if m, _ := one[string](d, "PRAGMA journal_mode"); m == "wal" {
		return "SQLite3 (WAL)"
	}
	return "SQLite3"
}

// Pool describes the use of the connections.
func (d *DB) Pool() string {
	s := d.sql.Stats()
	return fmt.Sprintf("open %d idle %d inuse %d waits %d idleClosed %d", s.OpenConnections, s.Idle, s.InUse, s.WaitCount, s.MaxIdleClosed)
}

// Facts returns pairs of a label and a value about the database.
func (d *DB) Facts() [][2]string {
	rows := [][2]string{{"Activity rows:", strconv.Itoa(d.count("SELECT COUNT(*) FROM activity"))}, {"Mail rows:", strconv.Itoa(d.count("SELECT COUNT(*) FROM messages"))}}
	if d.pg {
		name, _ := one[string](d, "SELECT current_database()")
		size, _ := one[string](d, "SELECT pg_size_pretty(pg_database_size(current_database()))")
		user, _ := one[string](d, "SELECT current_user::text")
		conns, _ := one[int64](d, "SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database()")
		commits, _ := one[int64](d, "SELECT xact_commit FROM pg_stat_database WHERE datname = current_database()")
		back, _ := one[int64](d, "SELECT xact_rollback FROM pg_stat_database WHERE datname = current_database()")
		return append([][2]string{{"Database:", name}, {"Size:", size}, {"User:", user}, {"Connections:", strconv.FormatInt(conns, 10)},
			{"Commits:", strconv.FormatInt(commits, 10)}, {"Rollbacks:", strconv.FormatInt(back, 10)}}, rows...)
	}
	pragma := func(name string) string { return pragmaText(d, name) }
	size := "-"
	if fi, err := os.Stat(d.path); err == nil {
		size = fmt.Sprintf("%.1f KB", float64(fi.Size())/1024)
	}
	sync := map[string]string{"0": "OFF", "1": "NORMAL", "2": "FULL", "3": "EXTRA"}[pragma("synchronous")]
	cache, _ := strconv.Atoi(pragma("cache_size"))
	page, _ := strconv.Atoi(pragma("page_size"))
	if cache < 0 {
		cache = -cache
	} else {
		cache = cache * page / 1024
	}
	ok, _ := checked.Load().(string)
	if ok == "" {
		ok = "not run"
	}
	return append([][2]string{{"Database:", d.path}, {"Size:", size}, {"Journal:", pragma("journal_mode")}, {"Sync:", sync},
		{"Cache:", fmt.Sprintf("%d KB", cache)}, {"Busy timeout:", pragma("busy_timeout") + " ms"},
		{"WAL autocheckpoint:", pragma("wal_autocheckpoint") + " pages"}, {"Integrity:", ok}}, rows...)
}

func pragmaText(d *DB, name string) string {
	v, err := one[string](d, "PRAGMA "+name)
	if err != nil {
		return "-"
	}
	return v
}

func remember(err error) {
	r := "OK "
	if err != nil {
		r = "FAILED "
	}
	checked.Store(r + time.Now().Format("15:04"))
}
