package store

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Item is a marketplace advertisement.
type Item struct {
	ID      int64
	UserID  int64
	Author  string
	Karma   int64
	Kind    string // Selling, Buying or Wanting
	Title   string
	Price   string
	Content string
	Created Time
}

const itemSQL = "SELECT m.item_id, m.user_id, " + author + ", COALESCE(u.karma, 0), m.item_type, m.title, m.price, m.description, m.created_at FROM market m JOIN users u ON u.user_id = m.user_id "

// Items lists the marketplace, newest first. An empty kind lists all.
func (d *DB) Items(kind string) ([]Item, error) {
	return list[Item](d, itemSQL+"WHERE m.item_type LIKE ? ORDER BY m.created_at DESC, m.item_id DESC", kind+"%")
}

// Item returns one advertisement.
func (d *DB) Item(id int64) (*Item, error) {
	i, err := one[Item](d, itemSQL+"WHERE m.item_id = ?", id)
	return &i, err
}

// SaveItem stores an advertisement; ID 0 creates one.
func (d *DB) SaveItem(i Item) error {
	if i.ID == 0 {
		_, err := d.insert("INSERT INTO market (user_id, item_type, title, price, description, created_at) VALUES (?, ?, ?, ?, ?, ?)", i.UserID, i.Kind, i.Title, i.Price, i.Content, Now())
		return err
	}
	_, err := d.exec("UPDATE market SET item_type = ?, title = ?, price = ?, description = ? WHERE item_id = ?", i.Kind, i.Title, i.Price, i.Content, i.ID)
	return err
}

// DeleteItem removes a user's own advertisement.
func (d *DB) DeleteItem(user, id int64) error {
	_, err := d.exec("DELETE FROM market WHERE item_id = ? AND user_id = ?", id, user)
	return err
}

// Paste is a file shared with PASTEBIN.
type Paste struct {
	ID          int64 // the number in its link
	UserID      int64
	User        string
	Name        string
	Mime        string
	Description string
	Size        int64
	SHA256      string
	Link        string
	Keep        Bool
	Created     Time
	Ext         string
}

// PasteDays is how long a file is kept.
const PasteDays = 180

// Expires tells when the file will be deleted; 0 means never.
func (p *Paste) Expires() Time {
	var x struct {
		Expires string `json:"expires_at"`
	}
	json.Unmarshal([]byte(p.Ext), &x)
	var t Time
	if x.Expires != "" && t.Scan(x.Expires) == nil {
		return t
	}
	if p.Keep.On() {
		return 0
	}
	return p.Created + PasteDays*86400
}

const pasteSQL = `SELECT f.paste_id, f.user_id, f.username, f.filename, f.content_type, f.description, f.size, f.sha256, f.link,
	COALESCE(f.keep_forever, 0), f.created_at, COALESCE(f.ext1_json, '') FROM pastedfiles f `

// Pastes lists the shared files of a user, or of all users for user 0.
func (d *DB) Pastes(user int64) ([]Paste, error) {
	if user == 0 {
		return list[Paste](d, pasteSQL+"ORDER BY f.created_at DESC")
	}
	return list[Paste](d, pasteSQL+"WHERE f.user_id = ? ORDER BY f.created_at DESC", user)
}

// Paste finds a file by its number.
func (d *DB) Paste(id int64) (*Paste, error) {
	p, err := one[Paste](d, pasteSQL+"WHERE f.paste_id = ?", id)
	if err == nil && p.Expires() != 0 && p.Expires() < Now() {
		err = ErrNotFound
	}
	return &p, err
}

// AddPaste records an uploaded file.
func (d *DB) AddPaste(p Paste, ip string) error {
	_, err := d.insert(`INSERT INTO pastedfiles (paste_id, user_id, username, filename, content_type, description, size, sha256, link, keep_forever, uploader_ip, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.UserID, p.User, p.Name, p.Mime, p.Description, p.Size, p.SHA256, p.Link, p.Keep, ip, Now())
	return err
}

// DescribePaste changes the description of a user's own file.
func (d *DB) DescribePaste(user, id int64, text string) error {
	_, err := d.exec("UPDATE pastedfiles SET description = ? WHERE paste_id = ? AND user_id = ?", text, id, user)
	return err
}

// ExpirePaste sets the time when a file is deleted.
func (d *DB) ExpirePaste(id int64, at Time) error {
	_, err := d.exec("UPDATE pastedfiles SET ext1_json = ?, keep_forever = 0 WHERE paste_id = ?",
		setJSON("{}", map[string]any{"expires_at": at.In(time.UTC).Format(time.RFC3339)}), id)
	return err
}

// DeletePaste removes the record of a file.
func (d *DB) DeletePaste(id int64) error {
	_, err := d.exec("DELETE FROM pastedfiles WHERE paste_id = ?", id)
	return err
}

// Event is an entry of the activity table.
type Event struct {
	ID      int64
	UserID  int64
	User    string
	Kind    string
	IP      string
	Created Time
}

// LogActivity records what a user does.
func (d *DB) LogActivity(user int64, kind, ip string, session int) {
	d.exec("INSERT INTO activity (user_id, activity_type, ip_address, timestamp, virtual_session) VALUES (?, ?, ?, ?, ?)", user, kind, ip, Now(), session)
}

const eventSQL = "SELECT a.activity_id, a.user_id, u.username, a.activity_type, COALESCE(a.ip_address, ''), a.timestamp FROM activity a JOIN users u ON u.user_id = a.user_id "

// Activity lists the latest events of a kind.
func (d *DB) Activity(kind string, n int) ([]Event, error) {
	return list[Event](d, eventSQL+"WHERE a.activity_type = ? ORDER BY a.activity_id DESC LIMIT ?", kind, n)
}

// CountSince counts the rows of a table that are newer than a moment.
func (d *DB) CountSince(table, column string, since Time) int {
	return d.count("SELECT COUNT(*) FROM "+table+" WHERE "+column+" >= ?", since)
}

// TableCounts returns the number of rows per table, for DB Maint.
func (d *DB) TableCounts() map[string]int {
	out := map[string]int{}
	for _, t := range []string{"users", "conferences", "topics", "posts", "messages", "notes", "chat", "oneliners",
		"market", "polls", "activity", "pastedfiles", "likes"} {
		out[t] = d.count("SELECT COUNT(*) FROM " + t)
	}
	return out
}

// Integrity runs the check of the engine. SQLite only.
func (d *DB) Integrity() error {
	if d.pg {
		return nil
	}
	l, err := list[string](d, "PRAGMA integrity_check")
	if err == nil && (len(l) != 1 || l[0] != "ok") {
		err = errors.New("integrity check: " + strings.Join(l, "; "))
	}
	remember(err)
	return err
}

// Maintain runs VACUUM, ANALYZE or REINDEX.
func (d *DB) Maintain(op string) error {
	switch op {
	case "VACUUM", "ANALYZE":
	case "REINDEX":
		if d.pg {
			return errors.New("REINDEX is available for SQLite3 only")
		}
	default:
		return errors.New("unknown operation")
	}
	_, err := d.exec(op)
	return err
}

// TrimActivity deletes activity records older than the given time.
func (d *DB) TrimActivity(before Time) (int64, error) {
	return d.exec("DELETE FROM activity WHERE timestamp < ?", before)
}

// CountOf counts what a user has in the table chat, notes or messages.
func (d *DB) CountOf(table string, user int64) int {
	where := "user_id = ?"
	if table == "messages" {
		where = "recipient_id = ?"
	}
	return d.count("SELECT COUNT(*) FROM "+table+" WHERE "+where, user)
}

// LogonsSince counts the logons of a user, or of all users, after a moment.
func (d *DB) LogonsSince(user int64, since Time) int {
	if user == 0 {
		return d.count("SELECT COUNT(*) FROM activity WHERE activity_type = 'login' AND timestamp >= ?", since)
	}
	return d.count("SELECT COUNT(*) FROM activity WHERE activity_type = 'login' AND user_id = ? AND timestamp >= ?", user, since)
}

// Views is the number of times topics have been opened.
func (d *DB) Views() int { return d.count("SELECT COALESCE(SUM(view_count), 0) FROM topics") }

// PublicNotes is the number of About Me pages.
func (d *DB) PublicNotes() int { return d.count("SELECT COUNT(*) FROM notes WHERE subject = 'PUBLIC'") }

// LastSeen tells when a user was last active, and on which screen.
func (d *DB) LastSeen(user int64) (Time, string, error) {
	r, err := one[struct {
		At   Time
		What string
	}](d, "SELECT last_activity, activity_type FROM user_activity WHERE user_id = ?", user)
	return r.At, r.What, err
}
