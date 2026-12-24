package federated

import (
	"database/sql"
	"slices"
	"strings"
	"sync"
	"time"
)

// Line is a message of the federated chat. The user is written as the name of
// the system, a colon and the name.
type Line struct {
	ID   int64
	User string
	Text string
	At   time.Time
}

// Stats is the activity of the federated chat.
type Stats struct {
	Messages int // in 24 hours
	Users    int // in 5 minutes
	Last     time.Time
}

const (
	keepLines = 500
	fastPoll  = time.Second
	slowPoll  = 3 * time.Second
)

// Chat follows the chat that the systems share. It asks the server only while
// somebody is in the chat.
type Chat struct {
	db  *sql.DB
	bbs string

	mu     sync.Mutex
	lines  []Line
	stats  Stats
	err    error
	in     map[chan struct{}]bool
	now    chan struct{} // ask the server at once
	stop   chan struct{}
	polled time.Time // of the statistics
}

// ChatDatabase is the name that the database of the chat always has.
const ChatDatabase = "globalchat"

// OpenChat connects to the chat server for a system.
func OpenChat(s Server, bbs string) (*Chat, error) {
	db, err := s.open(5)
	if err != nil {
		return nil, err
	}
	return &Chat{db: db, bbs: bbs, in: map[chan struct{}]bool{}, now: make(chan struct{}, 1)}, nil
}

// Ping tells whether the server answers.
func (c *Chat) Ping() error { return ping(c.db) }

// Close ends the connections.
func (c *Chat) Close() { c.db.Close() }

// Name is what the chat calls a user of this system.
func (c *Chat) Name(user string) string { return c.bbs + ":" + user }

// Short is a name as the screen shows it, with two characters of the system.
func Short(name string) string {
	bbs, user, ok := strings.Cut(name, ":")
	if r := []rune(bbs); ok && len(r) > 2 {
		return string(r[:2]) + ":" + user
	}
	return name
}

// Enter subscribes to new messages: wake gets a value for each change. The
// function that is returned ends it.
func (c *Chat) Enter(wake chan struct{}) (leave func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.in[wake] = true
	if len(c.in) == 1 {
		c.stop = make(chan struct{})
		go c.poll(c.stop)
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.in[wake] {
			delete(c.in, wake)
			if len(c.in) == 0 {
				close(c.stop)
			}
		}
	}
}

func (c *Chat) poll(stop chan struct{}) {
	quiet := time.Now()
	for {
		wait := slowPoll
		if c.fetch() {
			quiet = time.Now()
		}
		if time.Since(quiet) < time.Minute {
			wait = fastPoll
		}
		select {
		case <-stop:
			return
		case <-c.now:
		case <-time.After(wait):
		}
	}
}

// fetch gets the messages since the last one and reports whether there were
// any.
func (c *Chat) fetch() bool {
	c.mu.Lock()
	last, stale := int64(0), time.Since(c.polled) > 10*time.Second
	if n := len(c.lines); n > 0 {
		last = c.lines[n-1].ID
	}
	c.mu.Unlock()
	var l []Line
	var err error
	scan := func(r *sql.Rows, v *Line) error { return r.Scan(&v.ID, &v.User, &v.Text, &v.At) }
	if last == 0 {
		l, err = list(c.db, scan, "SELECT message_id, username, message, created_at FROM chat WHERE room_id = 'global' ORDER BY message_id DESC LIMIT $1", keepLines)
		slices.Reverse(l)
	} else {
		l, err = list(c.db, scan, "SELECT message_id, username, message, created_at FROM chat WHERE room_id = 'global' AND message_id > $1 ORDER BY message_id LIMIT 100", last)
	}
	var st Stats
	if err == nil && (stale || len(l) > 0) {
		var at sql.NullTime
		err = c.db.QueryRow(`SELECT (SELECT COUNT(*) FROM chat WHERE room_id = 'global' AND created_at > NOW() - INTERVAL '24 hours'),
			(SELECT COUNT(DISTINCT username) FROM chat WHERE room_id = 'global' AND created_at > NOW() - INTERVAL '5 minutes'),
			(SELECT MAX(created_at) FROM chat WHERE room_id = 'global')`).Scan(&st.Messages, &st.Users, &at)
		st.Last = at.Time
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := len(l) > 0 || (err == nil) != (c.err == nil)
	c.err = err
	if err == nil && (stale || len(l) > 0) {
		changed = changed || st != c.stats
		c.stats, c.polled = st, time.Now()
	}
	c.lines = append(c.lines, l...)
	c.lines = c.lines[max(0, len(c.lines)-keepLines):]
	if changed {
		for w := range c.in {
			select {
			case w <- struct{}{}:
			default:
			}
		}
	}
	return len(l) > 0
}

// Lines returns the last messages, the statistics, and why the server cannot
// be reached.
func (c *Chat) Lines() ([]Line, Stats, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.lines), c.stats, c.err
}

// Say posts a message of a user of this system.
func (c *Chat) Say(user, text string) error {
	if _, err := c.db.Exec("INSERT INTO chat (username, message, created_at, room_id) VALUES ($1, $2, CURRENT_TIMESTAMP, 'global')", c.Name(user), text); err != nil {
		return err
	}
	select {
	case c.now <- struct{}{}:
	default:
	}
	return nil
}

// Active counts the users of the last five minutes, for the logon screen.
func (c *Chat) Active() (n int, err error) {
	err = c.db.QueryRow("SELECT COUNT(DISTINCT username) FROM chat WHERE room_id = 'global' AND created_at > NOW() - INTERVAL '5 minutes'").Scan(&n)
	return n, err
}
