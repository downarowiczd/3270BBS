package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// systemUsers are the accounts that nobody logs on with.
var systemUsers = []string{"noreply", "smtp"}

// NJEUser is the sender of the NOTEs that come over the NJE network. The
// account is made when the node is started for the first time.
const NJEUser = "nje"

// User is an account.
type User struct {
	ID        int64
	Name      string
	Hash      string
	Email     string
	City      string
	Country   string
	Units     string
	Calendar  string // calendar_preferences, a JSON object
	Admin     Bool
	Mod       Bool
	Karma     int64
	Created   Time
	LastLogin Time
	Closed    Bool
	ClosedAt  Time
}

const userCols = `user_id, username, password_hash, email, COALESCE(city, ''), COALESCE(country, ''), COALESCE(units, 'imperial'),
	COALESCE(calendar_preferences, '{}'), COALESCE(is_admin, 0), COALESCE(is_moderator, 0), COALESCE(karma, 0), registered_at, last_login,
	COALESCE(is_closed, 0), closed_at`

// TimeZone is the name of the user's time zone.
func (u *User) TimeZone() string {
	var c struct {
		Zone string `json:"time_zone"`
	}
	if json.Unmarshal([]byte(u.Calendar), &c); c.Zone == "" {
		return "UTC"
	}
	return c.Zone
}

// SetTimeZone changes the time zone; SaveUser stores it.
func (u *User) SetTimeZone(zone string) {
	u.Calendar = setJSON(u.Calendar, map[string]any{"time_zone": zone})
}

// setJSON changes some members of a JSON object and keeps the others.
func setJSON(object string, set map[string]any) string {
	m := map[string]any{}
	d := json.NewDecoder(strings.NewReader(object))
	d.UseNumber()
	if d.Decode(&m) != nil || m == nil {
		m = map[string]any{}
	}
	maps.Copy(m, set)
	b, _ := json.Marshal(m)
	return string(b)
}

// Location is the time zone of the user.
func (u *User) Location() *time.Location {
	if l, err := time.LoadLocation(u.TimeZone()); err == nil {
		return l
	}
	return time.UTC
}

// IsMod reports whether the user has the functions of a moderator.
func (u *User) IsMod() bool { return u.Admin.On() || u.Mod.On() }

// System reports whether this is an account that nobody logs on with.
func (u *User) System() bool {
	return slices.Contains(systemUsers, strings.ToLower(u.Name)) || strings.EqualFold(u.Name, AIBot) || strings.EqualFold(u.Name, NJEUser)
}

// AIBot is the author of the answers of the chat robot.
const AIBot = "AI-bot"

// Prefs are the settings on the profile screen.
type Prefs struct {
	Screensaver   bool   `json:"screensaver_enabled"`
	Timeout       int    `json:"screensaver_timeout"`
	EditorScroll  string `json:"editor_scroll_mode"`
	LineNum       bool   `json:"editor_number_on"`
	Refresh       int    `json:"monitor_refresh_secs"`
	PrintHeld     bool   `json:"print_to_held"`
	ProgramLog    bool   `json:"send_asmbasic_log_to_held"`
	TopicsActive  bool   `json:"topic_sort_by_activity"`
	PostsNewest   bool   `json:"posts_newest_first"`
	Ticker        bool   `json:"stock_ticker"`
	LoginCount    int64  `json:"login_count"`
	ConfirmDelete bool   `json:"-"`
	Stocks        string `json:"-"`
}

// NewUser holds the fields of the registration screen.
type NewUser struct {
	Name, Password, Email, City, Country, Units, TimeZone string
}

var mailRE = regexp.MustCompile(`^[A-Za-z0-9.!#$%&'*+/=?^_{|}~-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)

// ValidEmail reports whether s is one plain Internet mail address.
func ValidEmail(s string) bool { return len(s) <= 254 && mailRE.MatchString(s) }

// CheckUsername applies the rules for new user names.
func CheckUsername(s string) error {
	switch {
	case len(s) < 6:
		return errors.New("Username must be at least 6 characters long")
	case len(s) > 7:
		return errors.New("Username must be at most 7 characters long")
	case s[0] >= '0' && s[0] <= '9':
		return errors.New("Username cannot start with a number")
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return errors.New("Username can only contain letters and numbers (no special characters)")
		}
	}
	if slices.Contains([]string{"noreply", "closed"}, strings.ToLower(s)) {
		return errors.New("That username is reserved. Please choose another.")
	}
	return nil
}

// CheckPassword applies the length rules.
func CheckPassword(s string) error {
	switch n := utf8.RuneCountInString(s); {
	case n < 6:
		return errors.New("Password must be at least 6 characters long")
	case n > 22:
		return errors.New("Password too long (max 22 characters). Please try again.")
	}
	return nil
}

func hashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

// CreateUser adds an account without checking the name.
func (d *DB) CreateUser(n NewUser) (int64, error) {
	h, err := hashPassword(n.Password)
	if err != nil {
		return 0, err
	}
	u := User{Calendar: "{}"}
	if n.TimeZone != "" {
		u.SetTimeZone(n.TimeZone)
	}
	return d.insert(`INSERT INTO users (username, password_hash, email, city, country, units, calendar_preferences, registered_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, n.Name, h, n.Email, n.City, n.Country, n.Units, u.Calendar, Now())
}

func (d *DB) users(where string, args ...any) ([]*User, error) {
	rows, err := list[User](d, "SELECT "+userCols+" FROM users "+where, args...)
	out := make([]*User, len(rows))
	for i := range rows {
		out[i] = &rows[i]
	}
	return out, err
}

func (d *DB) user(where string, args ...any) (*User, error) {
	l, err := d.users(where, args...)
	if err == nil && len(l) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return l[0], nil
}

// UserByName finds an open account; upper and lower case are the same.
func (d *DB) UserByName(name string) (*User, error) {
	return d.user("WHERE LOWER(username) = LOWER(?) AND COALESCE(is_closed, 0) = 0", strings.TrimSpace(name))
}

// NameTaken reports whether a name was ever used, by a closed account too.
func (d *DB) NameTaken(name string) bool {
	return d.count("SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER(?)", name) > 0
}

// UserByID finds an account.
func (d *DB) UserByID(id int64) (*User, error) { return d.user("WHERE user_id = ?", id) }

// Users lists the open or the closed accounts whose names begin with prefix.
func (d *DB) Users(prefix string, closed bool) ([]*User, error) {
	return d.users("WHERE COALESCE(is_closed, 0) = ? AND LOWER(username) LIKE ? ESCAPE '!' ORDER BY user_id", B(closed), like(prefix)[1:])
}

var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("no such user"), bcrypt.DefaultCost)

// Authenticate checks a password. It takes as long for a name that does not
// exist, and system accounts cannot log on.
func (d *DB) Authenticate(name, pw string) (*User, error) {
	u, err := d.UserByName(name)
	if err != nil {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
		return nil, ErrNotFound
	}
	if u.System() || !u.CheckPassword(pw) {
		return nil, ErrNotFound
	}
	if !strings.HasPrefix(u.Hash, "$2") {
		// The first releases stored an unsalted SHA-256.
		if err := d.SetPassword(u.ID, pw); err != nil {
			return nil, err
		}
	}
	return u, nil
}

// CheckPassword reports whether pw is the password of the user.
func (u *User) CheckPassword(pw string) bool {
	if len(u.Hash) == sha256.Size*2 {
		sum := sha256.Sum256([]byte(pw))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(u.Hash))) == 1
	}
	return bcrypt.CompareHashAndPassword([]byte(u.Hash), []byte(pw)) == nil
}

// SetPassword replaces the password.
func (d *DB) SetPassword(id int64, pw string) error {
	h, err := hashPassword(pw)
	if err == nil {
		_, err = d.exec("UPDATE users SET password_hash = ? WHERE user_id = ?", h, id)
	}
	return err
}

// ResetPassword gives the user a random password if address and city agree
// with the profile. Administrators are refused like unknown users.
func (d *DB) ResetPassword(name, email, city string) (string, error) {
	u, err := d.UserByName(name)
	if err != nil || u.Admin.On() || u.System() || u.City == "" ||
		!strings.EqualFold(u.Email, strings.TrimSpace(email)) || !closeEnough(u.City, city) {
		return "", ErrNotFound
	}
	const set = "abcdefghjkmnpqrstuvwxyz23456789"
	pw := make([]byte, 10)
	for i := range pw {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			return "", err
		}
		pw[i] = set[n.Int64()]
	}
	return string(pw), d.SetPassword(u.ID, string(pw))
}

// closeEnough compares the letters of two city names and forgives one typing
// error in names of five letters or more.
func closeEnough(a, b string) bool {
	norm := func(s string) []rune {
		return []rune(strings.Map(func(r rune) rune {
			if strings.ContainsRune(" .,-'", r) {
				return -1
			}
			return r
		}, strings.ToLower(s)))
	}
	x, y := norm(a), norm(b)
	if len(x) < 5 {
		return string(x) == string(y)
	}
	prev := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := range x {
		cur := make([]int, len(y)+1)
		cur[0] = i + 1
		for j := range y {
			cost := 1
			if x[i] == y[j] {
				cost = 0
			}
			cur[j+1] = min(prev[j]+cost, prev[j+1]+1, cur[j]+1)
		}
		prev = cur
	}
	return prev[len(y)] <= 1
}

// SaveUser stores the profile and the roles.
func (d *DB) SaveUser(u *User) error {
	_, err := d.exec(`UPDATE users SET username = ?, email = ?, city = ?, country = ?, units = ?, is_admin = ?, is_moderator = ? WHERE user_id = ?`,
		u.Name, u.Email, u.City, u.Country, u.Units, u.Admin, u.Mod, u.ID)
	if err != nil {
		return err
	}
	return d.updateJSON("calendar_preferences", u.ID, map[string]any{"time_zone": u.TimeZone()})
}

// updateJSON changes members of a JSON column of a user.
func (d *DB) updateJSON(column string, id int64, set map[string]any) error {
	return d.tx(func(t *sql.Tx) error {
		var old sql.NullString
		if err := t.QueryRow(d.rebind("SELECT "+column+" FROM users WHERE user_id = ?"), id).Scan(&old); err != nil {
			return err
		}
		_, err := d.execOn(t, "UPDATE users SET "+column+" = ? WHERE user_id = ?", setJSON(old.String, set), id)
		return err
	})
}

// Prefs reads the preferences of a user.
func (d *DB) Prefs(id int64) (Prefs, error) {
	r, err := one[struct {
		JSON    string
		Confirm Bool
		Stocks  string
	}](d, "SELECT COALESCE(user_preferences, '{}'), COALESCE(confirm_delete, 1), COALESCE(stocks, '') FROM users WHERE user_id = ?", id)
	p := Prefs{Screensaver: true, Timeout: 4, EditorScroll: "CSR", Refresh: 5, ProgramLog: true}
	if err == nil && r.JSON != "" {
		if err := json.Unmarshal([]byte(r.JSON), &p); err != nil {
			log.Printf("preferences of user %d: %v", id, err)
		}
	}
	p.Timeout, p.Refresh = min(max(p.Timeout, 1), 30), min(max(p.Refresh, 1), 5)
	p.ConfirmDelete, p.Stocks = r.Confirm.On(), r.Stocks
	return p, err
}

// SavePrefs stores the preferences of a user, except the logon count.
func (d *DB) SavePrefs(id int64, p Prefs) error {
	b, _ := json.Marshal(p)
	set := map[string]any{}
	if err := json.Unmarshal(b, &set); err != nil {
		return err
	}
	delete(set, "login_count")
	if err := d.updateJSON("user_preferences", id, set); err != nil {
		return err
	}
	_, err := d.exec("UPDATE users SET confirm_delete = ?, stocks = ? WHERE user_id = ?", B(p.ConfirmDelete), p.Stocks, id)
	return err
}

// LoggedOn records a logon and brings the karma points up to date. The user
// keeps the time of the previous logon: what is newer is new.
func (d *DB) LoggedOn(u *User) error {
	if _, err := d.exec("UPDATE users SET last_login = ? WHERE user_id = ?", Now(), u.ID); err != nil {
		return err
	}
	p, err := d.Prefs(u.ID)
	if err != nil {
		return err
	}
	if err := d.updateJSON("user_preferences", u.ID, map[string]any{"login_count": p.LoginCount + 1}); err != nil {
		return err
	}
	return d.UpdateKarma(u)
}

// GameKarma returns the karma points a user has earned by playing. The games
// keep their records in files, so another package supplies it.
var GameKarma = func(u *User) int { return 0 }

// UpdateKarma calculates the karma points of a user from the activity on
// record, by the table in chapter 12 of the user's guide.
func (d *DB) UpdateKarma(u *User) error {
	p, err := d.Prefs(u.ID)
	if err != nil {
		return err
	}
	k := int(p.LoginCount/10) + GameKarma(u)
	for _, r := range []struct {
		points int
		q      string
	}{
		{5, "SELECT COUNT(*) FROM topics WHERE user_id = ?"},
		{1, "SELECT COUNT(*) FROM posts p JOIN topics t ON t.topic_id = p.topic_id WHERE p.user_id = ? AND t.user_id <> p.user_id"},
		{1, `SELECT COUNT(*) FROM likes l JOIN posts p ON p.post_id = l.post_id JOIN topics t ON t.topic_id = p.topic_id
			WHERE t.user_id = ? AND l.is_like = 1 AND l.user_id <> t.user_id`},
		{1, "SELECT COUNT(*) FROM market WHERE user_id = ?"},
		{2, "SELECT COUNT(DISTINCT room_id) FROM chat WHERE room_id LIKE 'dm:%' AND user_id = ?"},
		{3, "SELECT COUNT(*) FROM oneliners WHERE user_id = ?"},
		{15, "SELECT COUNT(*) FROM polls WHERE user_id = ?"},
		{3, "SELECT COUNT(*) FROM poll_votes WHERE user_id = ?"},
		{4, "SELECT COUNT(*) FROM poll_comments WHERE user_id = ? AND hidden = 0"},
		{1, `SELECT COUNT(*) FROM poll_comment_likes l JOIN poll_comments c ON c.comment_id = l.comment_id
			WHERE l.user_id = ? AND c.user_id <> l.user_id AND c.hidden = 0`},
		{50, "SELECT COUNT(DISTINCT subject) FROM notes WHERE user_id = ? AND subject = 'PUBLIC' AND TRIM(content) <> ''"},
		{30, "SELECT COUNT(DISTINCT subject) FROM notes WHERE user_id = ? AND subject = 'FINGER' AND TRIM(content) <> ''"},
	} {
		k += r.points * d.count(r.q, u.ID)
	}
	u.Karma = int64(max(k, 1))
	_, err = d.exec("UPDATE users SET karma = ? WHERE user_id = ?", u.Karma, u.ID)
	return err
}

// UpdateAllKarma brings the karma points of every open account up to date and
// returns the number of accounts.
func (d *DB) UpdateAllKarma() (int, error) {
	l, err := d.Users("", false)
	if err != nil {
		return 0, err
	}
	for i, u := range l {
		if err := d.UpdateKarma(u); err != nil {
			return i, err
		}
	}
	return len(l), nil
}

// CloseAccount ends an account. Public contributions stay, under the name
// "closed"; everything private is deleted.
func (d *DB) CloseAccount(id int64) error {
	return d.tx(func(t *sql.Tx) error {
		if _, err := d.execOn(t, `UPDATE users SET password_hash = '!', is_closed = 1, closed_at = ?, is_admin = 0,
			is_moderator = 0, user_preferences = '{}', calendar_preferences = '{}', stocks = '' WHERE user_id = ?`, Now(), id); err != nil {
			return err
		}
		// Copies of the user's letters disappear from other mailboxes as well.
		if _, err := d.execOn(t, "DELETE FROM messages WHERE recipient_id = ? OR sender_id = ?", id, id); err != nil {
			return err
		}
		if _, err := d.execOn(t, "DELETE FROM chat WHERE room_id LIKE ? OR room_id LIKE ? OR room_id LIKE ? OR room_id LIKE ?",
			"dm:"+itoa(id)+":%", "dm:%:"+itoa(id), "dminv:"+itoa(id)+":%", "dminv:%:"+itoa(id)); err != nil {
			return err
		}
		for _, table := range []string{"notes", "market", "blocked_senders", "conference_subscriptions", "topic_notification_optouts",
			"activity", "user_activity", "pastedfiles", "reading", "topic_reads", "topic_watches", "event_reminders"} {
			if _, err := d.execOn(t, "DELETE FROM "+table+" WHERE user_id = ?", id); err != nil {
				return err
			}
		}
		_, err := d.execOn(t, "DELETE FROM events WHERE user_id = ? AND private = 1", id)
		return err
	})
}

// RolodexEntry is a line of the user rolodex.
type RolodexEntry struct {
	ID            int64
	Name          string
	Mod, Admin    Bool
	Topics, Posts int64
	LastLogin     Time
	Country       string
	Karma         int64
	About         int64
}

// Rolodex lists the open accounts whose names contain s.
func (d *DB) Rolodex(s string) ([]RolodexEntry, error) {
	return list[RolodexEntry](d, `SELECT u.user_id, u.username, COALESCE(u.is_moderator, 0), COALESCE(u.is_admin, 0),
		(SELECT COUNT(*) FROM topics t WHERE t.user_id = u.user_id), (SELECT COUNT(*) FROM posts p WHERE p.user_id = u.user_id),
		u.last_login, COALESCE(u.country, ''), COALESCE(u.karma, 0),
		(SELECT COUNT(*) FROM notes n WHERE n.user_id = u.user_id AND n.subject = 'PUBLIC')
		FROM users u WHERE COALESCE(u.is_closed, 0) = 0 AND LOWER(u.username) LIKE ? ESCAPE '!'
		ORDER BY u.last_login IS NULL, u.last_login DESC, u.user_id`, like(s))
}

// UserCounts returns the number of topics and posts a user has written.
func (d *DB) UserCounts(id int64) (topics, posts int) {
	return d.count("SELECT COUNT(*) FROM topics WHERE user_id = ?", id), d.count("SELECT COUNT(*) FROM posts WHERE user_id = ?", id)
}

// Seen records what a user is doing now, for the lists of active users.
func (d *DB) Seen(user int64, what string, session int) {
	d.exec(`INSERT INTO user_activity (user_id, last_activity, activity_type, virtual_session) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET last_activity = excluded.last_activity, activity_type = excluded.activity_type,
		virtual_session = excluded.virtual_session`, user, Now(), what, session)
}

// NewsMail is what a user has chosen for the mail about newsgroups.
type NewsMail struct {
	UserID int64
	Name   string
	Email  string
	Data   string // subscriptions and visits, in JSON
	On     string // yes or no
	Mode   string // daily or all
}

const newsMailSQL = `SELECT user_id, username, COALESCE(email, ''), COALESCE(newsgroup_data, '{}'), COALESCE(newsgroup_email_delivery, 'no'),
	COALESCE(newsgroup_email_mode, 'daily') FROM users `

// NewsMail returns the settings of a user.
func (d *DB) NewsMail(user int64) (NewsMail, error) {
	return one[NewsMail](d, newsMailSQL+"WHERE user_id = ?", user)
}

// NewsMailers lists the users who want mail about newsgroups.
func (d *DB) NewsMailers() ([]NewsMail, error) {
	return list[NewsMail](d, newsMailSQL+"WHERE newsgroup_email_delivery = 'yes' AND COALESCE(is_closed, 0) = 0")
}

// SetNewsMail stores the settings of a user.
func (d *DB) SetNewsMail(user int64, on, mode string) error {
	_, err := d.exec("UPDATE users SET newsgroup_email_delivery = ?, newsgroup_email_mode = ? WHERE user_id = ?", on, mode, user)
	return err
}

// SetNewsData stores the subscriptions and visits of a user.
func (d *DB) SetNewsData(user int64, data string) error {
	_, err := d.exec("UPDATE users SET newsgroup_data = ? WHERE user_id = ?", data, user)
	return err
}
