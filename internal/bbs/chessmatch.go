package bbs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/chess"
	"github.com/downarowiczd/3270BBS/internal/store"
)

// chessTime is the thinking time of a game: a stock, and more for each move.
type chessTime struct{ base, more time.Duration }

var chessTimes = []chessTime{{}, {3 * time.Minute, 2 * time.Second}, {5 * time.Minute, 0}, {10 * time.Minute, 0}, {15 * time.Minute, 10 * time.Second}}

func (t chessTime) String() string {
	switch {
	case t.base == 0:
		return "Untimed"
	case t.more == 0:
		return fmt.Sprintf("%d min", t.base/time.Minute)
	}
	return fmt.Sprintf("%d+%d", t.base/time.Minute, t.more/time.Second)
}

// chessTimeOf reads what the user has typed: 3+2, 5, 10 min ...
func chessTimeOf(s string) (chessTime, bool) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), "min"))
	for _, t := range chessTimes {
		if name := strings.TrimSuffix(strings.ToLower(t.String()), " min"); s == name || s == "" || s == "u" && t.base == 0 {
			return t, true
		}
	}
	return chessTime{}, false
}

type chessLevel struct {
	name  string
	time  time.Duration
	depth int
}

var chessLevels = []chessLevel{{"Easy", 500 * time.Millisecond, 2}, {"Medium", 1300 * time.Millisecond, 0}, {"Hard", 4 * time.Second, 0}}

const (
	inviteLife = 10 * time.Minute
	matchLife  = 24 * time.Hour // of a game that nobody plays on
)

// chessMatch is a game of a user against another one or the computer.
type chessMatch struct {
	mu      sync.Mutex
	game    *chess.Game
	users   [2]int64 // by color; 0 is the computer
	names   [2]string
	time    chessTime
	left    [2]time.Duration
	since   time.Time // the clock of the side to move runs since then
	touched time.Time
	over    string
	offer   chess.Color // who offers a draw, or -1
	gone    [2]bool
	changed chan struct{} // closed at every change

	level    chessLevel
	progress *chess.Progress
	stop     context.CancelFunc
}

func newChessMatch(t chessTime) *chessMatch {
	return &chessMatch{game: chess.NewGame(), time: t, left: [2]time.Duration{t.base, t.base}, touched: time.Now(), offer: -1, changed: make(chan struct{})}
}

// notify tells the screens that something has happened. The caller has the
// lock.
func (m *chessMatch) notify() {
	m.touched = time.Now()
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *chessMatch) wake() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changed
}

// remaining is the time a side has left. The caller has the lock.
func (m *chessMatch) remaining(c chess.Color) time.Duration {
	left := m.left[c]
	if m.over == "" && !m.since.IsZero() && m.game.Side() == c {
		left -= time.Since(m.since)
	}
	return max(left, 0)
}

// flag ends the game when the time of the side to move has run out.
func (m *chessMatch) flag() {
	c := m.game.Side()
	if m.over != "" || m.time.base == 0 || m.since.IsZero() || m.remaining(c) > 0 {
		return
	}
	m.left[c] = 0
	if m.game.CanMate(c.Other()) {
		m.end(c.Other().String() + " wins on time")
	} else {
		m.end("Draw by time vs insufficient material")
	}
}

func (m *chessMatch) end(how string) {
	m.over = how
	if m.stop != nil {
		m.stop()
	}
	m.notify()
}

var errGameOver = errors.New("The game is over")

func (m *chessMatch) play(c chess.Color, v chess.Move) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flag()
	switch {
	case m.over != "":
		return "", errGameOver
	case m.game.Side() != c:
		return "", errors.New("It is not your turn")
	}
	if _, err := m.game.Pick(int(v.From), int(v.To), v.Promo); err != nil {
		return "", err
	}
	if m.time.base > 0 {
		if !m.since.IsZero() {
			m.left[c] = m.remaining(c) + m.time.more
		}
		m.since = time.Now() // from White's first move on
	}
	if m.offer == c.Other() {
		m.offer = -1
	}
	name := m.game.Play(v)
	switch s := m.game.Status(); s {
	case chess.Ongoing:
		m.notify()
	case chess.Checkmate:
		m.end("Checkmate - " + c.String() + " wins")
	case chess.Stalemate:
		m.end("Draw by stalemate")
	default:
		m.end(s.String())
	}
	return name, nil
}

// quit ends the game for a side that resigns or leaves.
func (m *chessMatch) quit(c chess.Color, leave bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flag()
	how := " resigned - "
	if leave {
		how = " left - "
		m.gone[c] = true
	}
	if m.over == "" {
		m.end(c.String() + how + c.Other().String() + " wins")
	}
}

// draw offers a draw, or accepts the one that was offered.
func (m *chessMatch) draw(c chess.Color) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flag()
	switch {
	case m.over != "":
		return errGameOver.Error()
	case m.offer == c.Other():
		m.end("Draw by agreement")
		return ""
	}
	m.offer = c
	m.notify()
	return "Draw offered"
}

// computer plays for a side until the game is over.
func (m *chessMatch) computer(ctx context.Context, c chess.Color) {
	for ctx.Err() == nil {
		wake := m.wake()
		m.mu.Lock()
		m.flag()
		mine, over := m.game.Side() == c, m.over != ""
		g := m.game.Clone()
		limit := m.level.time
		if m.time.base > 0 {
			limit = min(limit, max(m.remaining(c)/20, 50*time.Millisecond))
		}
		watch := &chess.Progress{}
		if mine && !over {
			m.progress = watch
		}
		m.mu.Unlock()
		if over {
			return
		}
		if !mine {
			select {
			case <-wake:
			case <-ctx.Done():
			}
			continue
		}
		start := time.Now()
		r := chess.Search(ctx, chess.Request{Game: g, Time: limit, Depth: m.level.depth, Weak: m.level.depth > 0, Book: true, Watch: watch})
		// An answer without a pause would look like a misprint.
		if d := min(limit, 500*time.Millisecond) - time.Since(start); d > 0 {
			select {
			case <-time.After(d):
			case <-ctx.Done():
			}
		}
		m.mu.Lock()
		m.progress = nil
		m.mu.Unlock()
		if r.Found && ctx.Err() == nil {
			m.play(c, r.Move)
		}
	}
}

// chessRoom has the games between users and the invitations to them.
type chessRoom struct {
	mu      sync.Mutex
	invites map[string]*chessInvite
	matches map[int64]*chessMatch // by user; both users have the same
}

type chessInvite struct {
	code    string
	user    int64
	name    string
	time    chessTime
	expires time.Time
	match   chan *chessMatch // gets the game when the friend has come
}

func newChessRoom() *chessRoom {
	return &chessRoom{invites: map[string]*chessInvite{}, matches: map[int64]*chessMatch{}}
}

var inviteCode = regexp.MustCompile(`^[A-Z0-9]{4,8}$`)

// newInviteCode leaves out letters and digits that look alike.
func newInviteCode() string {
	const set = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"
	b := make([]byte, 6)
	rand.Read(b)
	for i := range b {
		b[i] = set[int(b[i])%len(set)]
	}
	return string(b)
}

// clean drops what is too old. The caller has the lock.
func (r *chessRoom) clean() {
	for k, v := range r.invites {
		if time.Now().After(v.expires) {
			delete(r.invites, k)
		}
	}
	for u, m := range r.matches {
		m.mu.Lock()
		m.flag()
		old := time.Since(m.touched) > matchLife || m.over != "" && time.Since(m.touched) > inviteLife
		m.mu.Unlock()
		if old {
			delete(r.matches, u)
		}
	}
}

// enter joins the game of an invitation, or makes the invitation.
func (r *chessRoom) enter(u *store.User, code string, t chessTime) (*chessMatch, *chessInvite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clean()
	if m := r.matches[u.ID]; m != nil && m.open() {
		return nil, nil, errors.New("You still have a game with a friend - R takes you back to it")
	}
	v := r.invites[code]
	if v == nil || v.user == u.ID {
		for k, o := range r.invites {
			if o.user == u.ID {
				delete(r.invites, k)
			}
		}
		v = &chessInvite{code: code, user: u.ID, name: u.Name, time: t, expires: time.Now().Add(inviteLife), match: make(chan *chessMatch, 1)}
		r.invites[code] = v
		return nil, v, nil
	}
	delete(r.invites, code)
	m := newChessMatch(v.time)
	ids, names := [2]int64{v.user, u.ID}, [2]string{v.name, u.Name}
	coin := make([]byte, 1)
	rand.Read(coin)
	if coin[0]&1 == 1 {
		ids[0], ids[1], names[0], names[1] = ids[1], ids[0], names[1], names[0]
	}
	m.users, m.names = ids, names
	r.matches[v.user], r.matches[u.ID] = m, m
	v.match <- m
	return m, nil, nil
}

func (r *chessRoom) cancel(v *chessInvite) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.invites[v.code] == v {
		delete(r.invites, v.code)
	}
}

func (r *chessRoom) forget(user int64, m *chessMatch) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.matches[user] == m {
		delete(r.matches, user)
	}
}

// of returns the game or the invitation of a user.
func (r *chessRoom) of(user int64) (*chessMatch, *chessInvite) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clean()
	for _, v := range r.invites {
		if v.user == user {
			return r.matches[user], v
		}
	}
	return r.matches[user], nil
}

func (m *chessMatch) open() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flag()
	return m.over == ""
}
