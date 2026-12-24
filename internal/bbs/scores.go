package bbs

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
)

// The files in which the games keep their scores.
const (
	blackjackScores = "3270bbs.blackjack.score"
	invadersScores  = "3270bbs.invaders.scores"
	flappyScores    = "3270bbs.flappy.scores"
	wordleRecords   = "3270bbs.world.stats"
	checkersRecords = "3270bbs.checkers.stats"
)

// scoreLock guards the score files. Changes read the file again first, since
// several users play at once.
var scoreLock sync.Mutex

// replaceFile writes a file in one step, so that a reader never sees half of it.
func replaceFile(name string, data []byte) error {
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// highScore is the best game of a user in one of the arcade games.
type highScore struct {
	Name  string
	Score int
	Date  string
}

const highScoresKept = 100

func readHighScores(file string) []highScore {
	var list []highScore
	if data, err := os.ReadFile(file); err == nil {
		json.Unmarshal(data, &list)
	}
	list = slices.DeleteFunc(list, func(h highScore) bool { return h.Name == "" || h.Score <= 0 })
	slices.SortStableFunc(list, func(a, b highScore) int { return b.Score - a.Score })
	seen := map[string]bool{}
	return slices.DeleteFunc(list, func(h highScore) bool {
		k := strings.ToLower(h.Name)
		old := seen[k]
		seen[k] = true
		return old
	})
}

// highScores reads the table of an arcade game, one entry for each user with
// the best one first.
func highScores(file string) []highScore {
	scoreLock.Lock()
	defer scoreLock.Unlock()
	return readHighScores(file)
}

func bestScore(list []highScore, user string) int {
	for _, h := range list {
		if strings.EqualFold(h.Name, user) {
			return h.Score
		}
	}
	return 0
}

// saveHighScore enters a score if it is the best of the user, and returns the table.
func saveHighScore(file, user string, score int) ([]highScore, error) {
	scoreLock.Lock()
	defer scoreLock.Unlock()
	list := readHighScores(file)
	if score <= bestScore(list, user) {
		return list, nil
	}
	list = slices.DeleteFunc(list, func(h highScore) bool { return strings.EqualFold(h.Name, user) })
	list = append(list, highScore{user, score, time.Now().Format("2006-01-02")})
	slices.SortStableFunc(list, func(a, b highScore) int { return b.Score - a.Score })
	list = list[:min(len(list), highScoresKept)]
	data, err := json.Marshal(list)
	if err != nil {
		return list, err
	}
	return list, replaceFile(file, data)
}

// gameKarma is what a user has earned by playing: 25 points for each story of
// which the user keeps a position, and 30 for each game with a score on record.
func gameKarma(u *store.User) int {
	k := infocomKarma(u)
	scoreLock.Lock()
	defer scoreLock.Unlock()
	for _, file := range []string{invadersScores, flappyScores} {
		if bestScore(readHighScores(file), u.Name) > 0 {
			k += 30
		}
	}
	if x := blackjackRecord(readBlackjack(), u.Name); x != nil && x.Played > 0 {
		k += 30
	}
	if x := wordleRecord(readWordle(), u.Name); x != nil && x.played > 0 {
		k += 30
	}
	return k
}

// clockwork paces a game that runs while the user does nothing.
type clockwork struct {
	step time.Duration
	next time.Time
}

// wait shows the panel until a key is pressed or the next step is due.
func (c *clockwork) wait(s *Session, p *Panel) (Response, bool) {
	now := time.Now()
	// After a pause, such as a visit to another virtual session, the game goes
	// on from where it was and does not catch up.
	if c.next.Before(now.Add(-5 * c.step)) {
		c.next = now.Add(c.step)
	}
	r, tick := s.ShowFor(p, max(time.Millisecond, time.Until(c.next)), nil)
	if tick {
		c.next = c.next.Add(c.step)
	}
	return r, tick
}
