package store

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Message is a letter. Sender and recipient share it until both delete it.
type Message struct {
	ID      int64
	FromID  int64
	From    string
	FromK   int64 // karma points of the sender
	ToID    int64
	To      string
	ToK     int64
	Text    string
	Created Time
	Read    Bool
	Replied Bool
}

const messageSQL = `SELECT m.message_id, m.sender_id, u.username, COALESCE(u.karma, 0), m.recipient_id, r.username, COALESCE(r.karma, 0),
	m.message, m.sent_at, m.read, COALESCE(m.replied, 0)
	FROM messages m JOIN users u ON u.user_id = m.sender_id JOIN users r ON r.user_id = m.recipient_id `

var externalRE = regexp.MustCompile(`(?s)^From: ([^\n]*)\nSubject: ([^\n]*)\n(?:CC: ([^\n]*)\n)?\n?(.*)$`)

// External returns the outside sender, or "" for mail within the BBS.
func (m *Message) External() string {
	if f := externalRE.FindStringSubmatch(m.Text); f != nil && strings.EqualFold(m.From, "smtp") {
		return f[1]
	}
	return ""
}

const njeFrom = "NJE-From: "

// NJE returns the sender of a NOTE from the NJE network, or "". The text has
// the subject, an empty line, the sender, an empty line and the NOTE. A sender
// followed by " via NODE" says that he is of this system, which is not true.
func (m *Message) NJE() string {
	if !strings.EqualFold(m.From, NJEUser) {
		return ""
	}
	if l := strings.SplitN(m.Text, "\n", 4); len(l) > 2 {
		if o, ok := strings.CutPrefix(l[2], njeFrom); ok {
			return o
		}
	}
	return ""
}

// Subject is the subject without color tags.
func (m *Message) Subject() string {
	if m.External() != "" {
		return externalRE.FindStringSubmatch(m.Text)[2]
	}
	s, _, _ := strings.Cut(strings.TrimLeft(m.Text, "\n"), "\n")
	if s = strings.TrimSpace(StripTags(s)); s == "" {
		s = Preview(m.Text)
	}
	return s
}

// Body is the text below the subject.
func (m *Message) Body() string {
	if m.External() != "" {
		return externalRE.FindStringSubmatch(m.Text)[4]
	}
	if m.NJE() != "" {
		if l := strings.SplitN(m.Text, "\n", 4); len(l) > 3 {
			return strings.TrimPrefix(l[3], "\n")
		}
		return ""
	}
	_, b, _ := strings.Cut(m.Text, "\n")
	return strings.TrimPrefix(b, "\n")
}

var noticeRE = regexp.MustCompile(`^(?:New reply in (?:your )?|You were mentioned in )topic "(.*)":`)

// NoticeTopic returns the title of the topic a notification is about.
func (m *Message) NoticeTopic() string {
	if f := noticeRE.FindStringSubmatch(m.Text); f != nil && m.From == "noreply" {
		return f[1]
	}
	return ""
}

// TopicByTitle finds a topic that was announced under this title.
func (d *DB) TopicByTitle(u *User, title string) (*Topic, error) {
	l, err := list[Topic](d, topicSQL+"WHERE t.title = ? ORDER BY t.topic_id DESC", title)
	if err != nil {
		return nil, err
	}
	for i := range l {
		if _, err := d.Conference(u, l[i].Conf); err == nil {
			return &l[i], nil
		}
	}
	return nil, ErrNotFound
}

// Messages lists the inbox or the sent mail of a user, newest first.
func (d *DB) Messages(user int64, sent bool, search string) ([]Message, error) {
	p := like(search)
	return list[Message](d, messageSQL+"WHERE "+folder("m.", sent)+` AND (LOWER(m.message) LIKE ? ESCAPE '!' OR LOWER(u.username) LIKE ? ESCAPE '!'
		OR LOWER(r.username) LIKE ? ESCAPE '!') ORDER BY m.sent_at DESC, m.message_id DESC`, user, p, p, p)
}

func folder(prefix string, sent bool) string {
	if sent {
		return prefix + "sender_id = ? AND " + prefix + "sender_deleted = 0"
	}
	return prefix + "recipient_id = ? AND " + prefix + "recipient_deleted = 0"
}

// Message returns a message of the user's own and marks it read.
func (d *DB) Message(user, id int64) (*Message, error) {
	m, err := one[Message](d, messageSQL+`WHERE m.message_id = ? AND ((m.sender_id = ? AND m.sender_deleted = 0)
		OR (m.recipient_id = ? AND m.recipient_deleted = 0))`, id, user, user)
	if err == nil && !m.Read.On() && m.ToID == user {
		_, err = d.exec("UPDATE messages SET read = 1 WHERE message_id = ?", id)
	}
	return &m, err
}

// Recipients lists everybody who was sent the same message at the same time.
func (d *DB) Recipients(m *Message) ([]string, error) {
	return list[string](d, `SELECT DISTINCT r.username FROM messages m JOIN users r ON r.user_id = m.recipient_id
		WHERE m.sender_id = ? AND m.message = ? AND m.sent_at BETWEEN ? AND ? ORDER BY 1`, m.FromID, m.Text, m.Created-5, m.Created+5)
}

// Unread counts the unread mail.
func (d *DB) Unread(user int64) int {
	return d.count("SELECT COUNT(*) FROM messages WHERE recipient_id = ? AND read = 0 AND recipient_deleted = 0", user)
}

// SendMail files a message with every recipient.
func (d *DB) SendMail(from *User, to []*User, subject, content string) error {
	text := content
	if subject != "" {
		text = subject + "\n\n" + content
	}
	for _, u := range to {
		if _, err := d.insert("INSERT INTO messages (sender_id, recipient_id, message, read, sent_at) VALUES (?, ?, ?, 0, ?)", from.ID, u.ID, text, Now()); err != nil {
			return err
		}
	}
	return nil
}

// Replied marks a message as answered.
func (d *DB) Replied(user, id int64) {
	d.exec("UPDATE messages SET replied = 1 WHERE message_id = ? AND recipient_id = ?", id, user)
}

// blocks reports whether the user has blocked a sender, and counts it.
func (d *DB) blocks(u *User, addr string) (bool, error) {
	n, err := d.exec("UPDATE blocked_senders SET blocked_count = blocked_count + 1, last_blocked_at = ? WHERE user_id = ? AND LOWER(TRIM(sender_email)) = ?",
		Now(), u.ID, strings.ToLower(addr))
	return n > 0, err
}

// ReceiveNote files a NOTE from the NJE network unless the sender is blocked.
func (d *DB) ReceiveNote(to *User, origin, subject, text string) (delivered bool, err error) {
	addr, _, _ := strings.Cut(origin, " ")
	if blocked, err := d.blocks(to, addr); err != nil || blocked {
		return false, err
	}
	nje, err := d.UserByName(NJEUser)
	if err != nil {
		return false, err
	}
	text = strings.ReplaceAll("\n"+text, "\n"+njeFrom, "\n> "+njeFrom)[1:]
	err = d.SendMail(nje, []*User{to}, subject, njeFrom+origin+"\n\n"+text)
	return err == nil, err
}

// ReceiveMail files a message from the Internet unless the sender is blocked.
func (d *DB) ReceiveMail(to *User, addr, subject, cc, content string) (delivered bool, err error) {
	if blocked, err := d.blocks(to, addr); err != nil || blocked {
		return false, err
	}
	smtp, err := d.UserByName("smtp")
	if err != nil {
		return false, err
	}
	text := "From: " + addr + "\nSubject: " + subject + "\n"
	if cc != "" {
		text += "CC: " + cc + "\n"
	}
	err = d.SendMail(smtp, []*User{to}, "", text+"\n"+content)
	return err == nil, err
}

// DeleteMessage removes a message from the user's own folder.
func (d *DB) DeleteMessage(user, id int64) error {
	if _, err := d.exec(`UPDATE messages SET sender_deleted = CASE WHEN sender_id = ? THEN 1 ELSE sender_deleted END,
		recipient_deleted = CASE WHEN recipient_id = ? THEN 1 ELSE recipient_deleted END WHERE message_id = ?`, user, user, id); err != nil {
		return err
	}
	return d.dropMail()
}

// dropMail removes the messages that both sides have deleted. A system
// account does not read its mail.
func (d *DB) dropMail() error {
	_, err := d.exec(`DELETE FROM messages WHERE recipient_deleted = 1 AND (sender_deleted = 1
		OR sender_id IN (SELECT user_id FROM users WHERE username IN ('noreply', 'smtp', 'nje')))`)
	return err
}

// CountMail counts the messages of a folder that are older than a moment.
func (d *DB) CountMail(user int64, sent bool, before Time) int {
	return d.count("SELECT COUNT(*) FROM messages WHERE "+folder("", sent)+" AND sent_at < ?", user, before)
}

// PurgeMail removes the messages that CountMail has counted.
func (d *DB) PurgeMail(user int64, sent bool, before Time) (int64, error) {
	col := "recipient_deleted"
	if sent {
		col = "sender_deleted"
	}
	n, err := d.exec("UPDATE messages SET "+col+" = 1 WHERE "+folder("", sent)+" AND sent_at < ?", user, before)
	if err != nil {
		return 0, err
	}
	return n, d.dropMail()
}

// Blocked is an outside sender whose mail is thrown away.
type Blocked struct {
	Address string
	Since   Time
	Count   int64
	Last    Time
}

// SpamList lists the outside senders a user has blocked.
func (d *DB) SpamList(user int64) ([]Blocked, error) {
	return list[Blocked](d, "SELECT sender_email, blocked_at, blocked_count, last_blocked_at FROM blocked_senders WHERE user_id = ? ORDER BY blocked_at DESC, block_id DESC", user)
}

// Block adds an outside sender to the spam list or removes it.
func (d *DB) Block(user int64, addr string, on bool) error {
	addr = strings.ToLower(strings.TrimSpace(addr))
	_, err := d.exec("DELETE FROM blocked_senders WHERE user_id = ? AND LOWER(TRIM(sender_email)) = ?", user, addr)
	if err == nil && on {
		_, err = d.exec("INSERT INTO blocked_senders (user_id, sender_email, blocked_at) VALUES (?, ?, ?)", user, addr, Now())
	}
	return err
}

// Reserved are the note subjects with a meaning of their own.
var Reserved = []string{"PUBLIC", "SIGNATURE", "FINGER", ".FORWARD"}

// Note is a private file.
type Note struct {
	ID      int64
	UserID  int64
	Subject string
	Content string
	Created Time
	Updated Time
}

const noteSQL = "SELECT note_id, user_id, subject, content, created_at, updated_at FROM notes "

// Notes lists the notes of a user, newest first.
func (d *DB) Notes(user int64, search string) ([]Note, error) {
	return list[Note](d, noteSQL+"WHERE user_id = ? AND (LOWER(subject) LIKE ? ESCAPE '!' OR LOWER(content) LIKE ? ESCAPE '!') ORDER BY updated_at DESC, note_id DESC", user, like(search), like(search))
}

// Note returns one of the user's own notes.
func (d *DB) Note(user, id int64) (*Note, error) {
	n, err := one[Note](d, noteSQL+"WHERE user_id = ? AND note_id = ?", user, id)
	return &n, err
}

// NoteBySubject returns the note with exactly this subject.
func (d *DB) NoteBySubject(user int64, subject string) (*Note, error) {
	n, err := one[Note](d, noteSQL+"WHERE user_id = ? AND subject = ? ORDER BY updated_at DESC LIMIT 1", user, subject)
	return &n, err
}

// SaveNote stores a note; ID 0 creates one.
func (d *DB) SaveNote(n Note) (int64, error) {
	if slices.Contains(Reserved, n.Subject) &&
		d.count("SELECT COUNT(*) FROM notes WHERE user_id = ? AND subject = ? AND note_id <> ?", n.UserID, n.Subject, n.ID) > 0 {
		return 0, errors.New("You already have a " + n.Subject + " note; edit it instead")
	}
	if n.ID == 0 {
		return d.insert("INSERT INTO notes (user_id, subject, content, created_at, updated_at) VALUES (?, ?, ?, ?, ?)", n.UserID, n.Subject, n.Content, Now(), Now())
	}
	_, err := d.exec("UPDATE notes SET subject = ?, content = ?, updated_at = ? WHERE note_id = ? AND user_id = ?", n.Subject, n.Content, Now(), n.ID, n.UserID)
	return n.ID, err
}

// PutNote creates or replaces the note with this subject.
func (d *DB) PutNote(user int64, subject, content string) error {
	n, err := d.NoteBySubject(user, subject)
	if errors.Is(err, ErrNotFound) {
		n = &Note{}
	} else if err != nil {
		return err
	}
	_, err = d.SaveNote(Note{ID: n.ID, UserID: user, Subject: subject, Content: content})
	return err
}

// DeleteNote removes one of the user's own notes.
func (d *DB) DeleteNote(user, id int64) error {
	_, err := d.exec("DELETE FROM notes WHERE note_id = ? AND user_id = ?", id, user)
	return err
}

// OneLiner is a line on the wall.
type OneLiner struct {
	ID      int64
	UserID  int64
	Author  string
	Content string
	Color   string // a letter, "" for green
	Created Time
}

// OneLiners lists the wall, oldest first.
func (d *DB) OneLiners() ([]OneLiner, error) {
	return list[OneLiner](d, "SELECT o.oneliner_id, o.user_id, "+author+", o.message, COALESCE(o.ext1, ''), o.created_at FROM oneliners o JOIN users u ON u.user_id = o.user_id ORDER BY o.oneliner_id")
}

// AddOneLiner writes on the wall.
func (d *DB) AddOneLiner(user int64, text, color string) error {
	_, err := d.insert("INSERT INTO oneliners (user_id, message, ext1, created_at) VALUES (?, ?, ?, ?)", user, text, color, Now())
	return err
}

// EditOneLiner changes a line; an empty text removes it.
func (d *DB) EditOneLiner(id int64, text string) error {
	if text == "" {
		_, err := d.exec("DELETE FROM oneliners WHERE oneliner_id = ?", id)
		return err
	}
	_, err := d.exec("UPDATE oneliners SET message = ? WHERE oneliner_id = ?", text, id)
	return err
}

// Global is the room of the local chat.
const Global = "global"

// ChatLine is a line of local chat or of a private conversation.
type ChatLine struct {
	ID      int64
	Room    string
	UserID  int64
	Author  string
	Content string
	Created Time
}

const chatSQL = "SELECT c.message_id, COALESCE(c.room_id, 'global'), c.user_id, " + author + ", c.message, c.created_at FROM chat c JOIN users u ON u.user_id = c.user_id "

// ChatHistory returns the last n lines of a room, oldest first.
func (d *DB) ChatHistory(room string, n int) ([]ChatLine, error) {
	where := "WHERE c.room_id = ?"
	if room == Global {
		where = "WHERE (c.room_id = ? OR c.room_id = '' OR c.room_id IS NULL)"
	}
	l, err := list[ChatLine](d, chatSQL+where+" ORDER BY c.message_id DESC LIMIT ?", room, n)
	slices.Reverse(l)
	return l, err
}

// ChatLine returns one line of local chat.
func (d *DB) ChatLine(id int64) (*ChatLine, error) {
	l, err := one[ChatLine](d, chatSQL+"WHERE c.message_id = ? AND (c.room_id = 'global' OR c.room_id = '' OR c.room_id IS NULL)", id)
	return &l, err
}

// AddChat stores a line of chat.
func (d *DB) AddChat(room string, u *User, text string) (ChatLine, error) {
	l := ChatLine{Room: room, UserID: u.ID, Author: u.Name, Content: text, Created: Now()}
	var err error
	l.ID, err = d.insert("INSERT INTO chat (room_id, user_id, message, created_at) VALUES (?, ?, ?, ?)", room, u.ID, text, l.Created)
	return l, err
}

// EditChat replaces a user's own line.
func (d *DB) EditChat(user, id int64, text string) error {
	_, err := d.exec("UPDATE chat SET message = ? WHERE message_id = ? AND user_id = ?", text, id, user)
	return err
}

// DeleteChat removes a user's own line.
func (d *DB) DeleteChat(user, id int64) error {
	_, err := d.exec("DELETE FROM chat WHERE message_id = ? AND user_id = ?", id, user)
	return err
}

// TrimChat keeps the newest n lines of all rooms together.
func (d *DB) TrimChat(n int) (int64, error) {
	return d.exec("DELETE FROM chat WHERE message_id NOT IN (SELECT message_id FROM chat ORDER BY message_id DESC LIMIT ?)", n)
}

// ChatTopic is the topic line of the local chat.
func (d *DB) ChatTopic() string {
	s, _ := one[string](d, "SELECT meta_value FROM chat_meta WHERE meta_key = 'chat_topic'")
	return s
}

// SetChatTopic changes the topic line.
func (d *DB) SetChatTopic(s string) error {
	_, err := d.exec("INSERT INTO chat_meta (meta_key, meta_value) VALUES ('chat_topic', ?) ON CONFLICT (meta_key) DO UPDATE SET meta_value = excluded.meta_value", s)
	return err
}

// Conversation is a private chat between two users, or the invite to one. The
// chat table holds both: an invite is the only line of a room of its own.
type Conversation struct {
	Room     string // dm:1:4, the lower user number first
	Accepted bool
	FromID   int64 // who wrote the first line
	OtherID  int64
	Other    string
	Karma    int64
	Closed   bool
	Lines    int64
	LastID   int64
	LastBy   int64
	LastText string
	LastTime Time
	Unread   bool
}

func room(a, b int64) string {
	return strconv.FormatInt(min(a, b), 10) + ":" + strconv.FormatInt(max(a, b), 10)
}

// Conversations lists a user's conversations and invites, most recent first.
func (d *DB) Conversations(user int64) ([]Conversation, error) {
	me := itoa(user)
	rows, err := list[struct {
		Room         string
		Count, First int64
		ID, By       int64
		Text         string
		Time         Time
	}](d, `SELECT g.room_id, g.cnt, (SELECT user_id FROM chat WHERE message_id = g.minid), c.message_id, c.user_id, c.message, c.created_at
		FROM (SELECT room_id, COUNT(*) AS cnt, MIN(message_id) AS minid, MAX(message_id) AS maxid FROM chat
			WHERE room_id LIKE ? OR room_id LIKE ? OR room_id LIKE ? OR room_id LIKE ? GROUP BY room_id) g
		JOIN chat c ON c.message_id = g.maxid ORDER BY g.maxid DESC`, "dm:"+me+":%", "dm:%:"+me, "dminv:"+me+":%", "dminv:%:"+me)
	if err != nil {
		return nil, err
	}
	seen := d.dmSeen(user)
	var out []Conversation
	for _, r := range rows {
		f := strings.Split(r.Room, ":")
		if len(f) != 3 {
			continue
		}
		c := Conversation{Room: "dm:" + f[1] + ":" + f[2], Accepted: f[0] == "dm", FromID: r.First, Lines: r.Count, LastID: r.ID,
			LastBy: r.By, LastText: r.Text, LastTime: r.Time}
		a, _ := strconv.ParseInt(f[1], 10, 64)
		b, _ := strconv.ParseInt(f[2], 10, 64)
		c.OtherID = a + b - user
		o, err := d.UserByID(c.OtherID)
		if err != nil {
			continue
		}
		c.Other, c.Karma, c.Closed = o.Name, o.Karma, o.Closed.On()
		c.Unread = r.By != user && r.ID > seen[c.Room]
		out = append(out, c)
	}
	return out, nil
}

// Between returns the conversation of two users.
func (d *DB) Between(user, other int64) (*Conversation, error) {
	l, err := d.Conversations(user)
	if err != nil {
		return nil, err
	}
	for i := range l {
		if l[i].OtherID == other {
			return &l[i], nil
		}
	}
	return nil, ErrNotFound
}

// Invite asks another user for a conversation.
func (d *DB) Invite(from *User, to int64, text string) error {
	_, err := d.AddChat("dminv:"+room(from.ID, to), from, text)
	return err
}

// Accept opens the conversation; the invite becomes its first line.
func (d *DB) Accept(c *Conversation) error {
	_, err := d.exec("UPDATE chat SET room_id = ? WHERE room_id = ?", c.Room, "dminv"+strings.TrimPrefix(c.Room, "dm"))
	c.Accepted = err == nil
	return err
}

// Ignore declines an invite and removes it.
func (d *DB) Ignore(c *Conversation) error {
	_, err := d.exec("DELETE FROM chat WHERE room_id = ?", "dminv"+strings.TrimPrefix(c.Room, "dm"))
	return err
}

func (d *DB) dmSeen(user int64) map[string]int64 {
	var c struct {
		Seen map[string]int64 `json:"dm_seen"`
	}
	if u, err := d.UserByID(user); err == nil {
		json.Unmarshal([]byte(u.Calendar), &c)
	}
	return c.Seen
}

// MarkRead records how far a user has read a conversation.
func (d *DB) MarkRead(c *Conversation, user, line int64) {
	seen := d.dmSeen(user)
	if seen[c.Room] >= line {
		return
	}
	if seen == nil {
		seen = map[string]int64{}
	}
	seen[c.Room] = line
	d.updateJSON("calendar_preferences", user, map[string]any{"dm_seen": seen})
}
