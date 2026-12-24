package bbs

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const blackjackStake = 100

// blackjackPlayer is an entry of the high score file.
type blackjackPlayer struct {
	Username string    `json:"username"`
	Money    int       `json:"money"`
	Played   int       `json:"games_played"`
	Won      int       `json:"games_won"`
	Tied     int       `json:"games_tied"`
	Lost     int       `json:"games_lost"`
	Restaked bool      `json:"restaked,omitempty"` // has had the second stake
	At       time.Time `json:"timestamp"`
}

func readBlackjack() []blackjackPlayer {
	var list []blackjackPlayer
	if data, err := os.ReadFile(blackjackScores); err == nil {
		json.Unmarshal(data, &list)
	}
	slices.SortStableFunc(list, func(a, b blackjackPlayer) int { return b.Money - a.Money })
	return list
}

func blackjackRecord(list []blackjackPlayer, user string) *blackjackPlayer {
	for i := range list {
		if strings.EqualFold(list[i].Username, user) {
			return &list[i]
		}
	}
	return nil
}

func saveBlackjack(x blackjackPlayer) error {
	scoreLock.Lock()
	defer scoreLock.Unlock()
	list := readBlackjack()
	if old := blackjackRecord(list, x.Username); old != nil {
		*old = x
	} else {
		list = append(list, x)
	}
	slices.SortStableFunc(list, func(a, b blackjackPlayer) int { return b.Money - a.Money })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return replaceFile(blackjackScores, data)
}

// card is a playing card: 0 to 51, thirteen of each suit from the ace up.
type card int

func (c card) rank() string { return cardRanks[c%13] }
func (c card) suit() string { return "SHDC"[c/13 : c/13+1] }
func (c card) color() Color {
	if s := c.suit(); s == "H" || s == "D" {
		return red
	}
	return blue
}

var cardRanks = [13]string{"A", "2", "3", "4", "5", "6", "7", "8", "9", "10", "J", "Q", "K"}

// handScore counts a hand; an ace is 11 where that does not bust.
func handScore(hand []card) int {
	n, ace := 0, false
	for _, c := range hand {
		n += min(10, int(c%13)+1)
		ace = ace || c%13 == 0
	}
	if ace && n <= 11 {
		n += 10
	}
	return n
}

func natural(hand []card) bool { return len(hand) == 2 && handScore(hand) == 21 }

// blackjackTable is the table of a user.
type blackjackTable struct {
	blackjackPlayer
	deck           []card
	dealer, player []card
	bet            int
	open           bool // a hand is being played
	result, note   string
}

func (t *blackjackTable) draw() card {
	if len(t.deck) == 0 {
		t.shuffle()
	}
	c := t.deck[len(t.deck)-1]
	t.deck = t.deck[:len(t.deck)-1]
	return c
}

// shuffle makes a new deck of the cards that are not on the table.
func (t *blackjackTable) shuffle() {
	t.deck = nil
	for _, i := range rand.Perm(52) {
		if c := card(i); !slices.Contains(t.dealer, c) && !slices.Contains(t.player, c) {
			t.deck = append(t.deck, c)
		}
	}
}

// deal begins a hand.
func (t *blackjackTable) deal() {
	if t.Money <= 0 {
		return
	}
	t.bet = min(max(1, t.bet), t.Money)
	t.dealer, t.player, t.result, t.note = nil, nil, "", ""
	if len(t.deck) < 15 {
		if len(t.deck) > 0 {
			t.note = "Shuffling new deck..."
		}
		t.shuffle()
	}
	t.player = []card{t.draw()}
	t.dealer = []card{t.draw()}
	t.player = append(t.player, t.draw())
	t.dealer = append(t.dealer, t.draw())
	t.Played++
	t.open = true
	switch p, d := natural(t.player), natural(t.dealer); {
	case p && d:
		t.end("Push! Both had Blackjack.", 0)
	case p:
		t.end("Blackjack! You win 1.5x your bet!", t.bet+t.bet/2)
	case d:
		t.end("Dealer wins!", -t.bet)
	}
}

func (t *blackjackTable) hit() {
	t.note = ""
	t.player = append(t.player, t.draw())
	switch n := handScore(t.player); {
	case n > 21:
		t.end("Bust! You lose.", -t.bet)
	case n == 21:
		t.stand()
	}
}

func (t *blackjackTable) stand() {
	t.note = ""
	for handScore(t.dealer) < 17 {
		t.dealer = append(t.dealer, t.draw())
	}
	switch d, p := handScore(t.dealer), handScore(t.player); {
	case d > 21:
		t.end("Dealer busts! You win!", t.bet)
	case d > p:
		t.end("Dealer wins!", -t.bet)
	case d < p:
		t.end("You win!", t.bet)
	default:
		t.end("Push! It's a tie.", 0)
	}
}

// end closes the hand and settles the bet.
func (t *blackjackTable) end(result string, money int) {
	t.open, t.result = false, result
	t.Money += money
	switch {
	case money > 0:
		t.Won++
	case money < 0:
		t.Lost++
	default:
		t.Tied++
	}
	if t.Money <= 0 {
		t.Money = 0
		if !t.Restaked {
			t.Money, t.Restaked = blackjackStake, true
			t.note = fmt.Sprintf("You're broke! Here's %d credits - the only stake you get.", blackjackStake)
		}
	}
	t.bet = max(1, min(t.bet, t.Money))
	t.At = time.Now()
	if err := saveBlackjack(t.blackjackPlayer); err != nil {
		log.Printf("Blackjack scores: %v", err)
	}
}

// blackjackTables holds the hands that users have left unfinished.
var blackjackTables = struct {
	sync.Mutex
	m map[string]*blackjackTable
}{m: map[string]*blackjackTable{}}

func takeBlackjackTable(user string) *blackjackTable {
	blackjackTables.Lock()
	t := blackjackTables.m[user]
	delete(blackjackTables.m, user)
	blackjackTables.Unlock()
	if t != nil {
		return t
	}
	t = &blackjackTable{bet: 10, blackjackPlayer: blackjackPlayer{Username: user, Money: blackjackStake}}
	scoreLock.Lock()
	if x := blackjackRecord(readBlackjack(), user); x != nil {
		t.blackjackPlayer = *x
	}
	scoreLock.Unlock()
	if t.Money <= 0 && !t.Restaked {
		t.Money, t.Restaked = blackjackStake, true
	}
	t.deal()
	return t
}

func drawHand(p *Panel, row int, hand []card, hideFirst bool) {
	for i, c := range hand {
		col := 3 + 8*i
		if col+7 > p.Cols {
			return
		}
		p.Text(row, col, white, "+-----+").Text(row+4, col, white, "+-----+")
		for r := 1; r <= 3; r++ {
			p.Text(row+r, col, white, "|").Text(row+r, col+6, white, "|")
			if hideFirst && i == 0 {
				p.Text(row+r, col+2, blue, "XX")
			}
		}
		if hideFirst && i == 0 {
			continue
		}
		p.Text(row+1, col+2, c.color(), c.rank()).Text(row+2, col+3, c.color(), c.suit())
		at := col + 3
		if c%13 >= 9 {
			at--
		}
		p.Text(row+5, at, c.color(), c.rank())
	}
}

func (t *blackjackTable) panel(s *Session) *Panel {
	p := s.panel()
	p.Text(0, 29, green, "BLACKJACK").Text(0, 61, yellow, fmt.Sprintf("Money: %d", t.Money))
	p.Text(2, 3, white, "Dealer:").Text(10, 3, white, "Player:")
	if len(t.player) > 0 {
		drawHand(p, 3, t.dealer, t.open)
		drawHand(p, 11, t.player, false)
		if !t.open {
			p.Text(2, 21, turquoise, fmt.Sprintf("Score: %d", handScore(t.dealer)))
		}
		p.Text(10, 21, turquoise, fmt.Sprintf("Score: %d", handScore(t.player)))
	}
	p.Text(18, 3, yellow, "SUITS LEGEND: S=Spades  H=Hearts  D=Diamonds  C=Clubs")
	p.Text(19, 3, blue, fmt.Sprintf("Games: %d | Won: %d | Tied: %d | Lost: %d", t.Played, t.Won, t.Tied, t.Lost))
	p.Text(20, 41, green, t.result, blink)
	p.Text(21, 3, yellow, fmt.Sprintf("Current bet: %d", t.bet))
	p.Text(22, 3, white, t.note)
	switch {
	case t.open:
		p.Text(-1, 2, blue, "F3=Exit  F2=Hit  F4=Stand F10=High Scores")
	case t.Money <= 0:
		p.Text(-1, 2, blue, "F3=Exit  (out of credits)  F10=High Scores")
	default:
		p.Text(-1, 2, blue, "F3=Exit  F2=NEXT HAND  F4=-5  F5=+5  F6=-1  F7=+1  F10=High Scores")
		p.Text(21, 41, white, "PRESS F2 FOR NEXT HAND")
	}
	return p.Cursor(-1, 1)
}

func (s *Session) blackjack() {
	s.at("blackjack")
	t := takeBlackjackTable(s.User().Name)
	defer func() {
		if t.open {
			blackjackTables.Lock()
			blackjackTables.m[t.Username] = t
			blackjackTables.Unlock()
		}
	}()
	for {
		r := s.Show(t.panel(s))
		if !t.open {
			by := map[tn3270.AID]int{tn3270.F4: -5, tn3270.F5: 5, tn3270.F6: -1, tn3270.F7: 1}[r.Key]
			t.bet = max(1, min(t.bet+by, t.Money))
		}
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F2:
			if t.open {
				t.hit()
			} else {
				t.deal()
			}
		case tn3270.F4:
			if t.open {
				t.stand()
			}
		case tn3270.F10:
			s.blackjackTop()
		}
	}
}

func (s *Session) blackjackTop() {
	scoreLock.Lock()
	list := readBlackjack()
	scoreLock.Unlock()
	at := 0
	for {
		p := s.panel()
		size := p.Rows - 6
		first, last, count := pages(len(list), size, &at)
		p.Center(0, white, "BLACKJACK HIGH SCORES")
		p.Right(0, green, fmt.Sprintf("Page %d/%d", at+1, count))
		p.Text(2, 1, turquoise, "Rank  Username            Money    Played   Won     Tied    Lost")
		p.Text(3, 1, blue, "----  --------            -----    ------   ---     ----    ----")
		for i, x := range list[first:last] {
			c := green
			if strings.EqualFold(x.Username, s.User().Name) {
				c = yellow
			}
			p.Text(4+i, 1, c, fmt.Sprintf(" %2d   %-18s  %-8d %-8d %-7d %-7d %-d", first+i+1, tn3270.Cut(x.Username, 18), x.Money, x.Played, x.Won, x.Tied, x.Lost))
		}
		p.Text(-1, 1, blue, "F3=Return to game")
		if count > 1 {
			p.Text(-1, 20, blue, "F7=Back  F8=Forward")
		}
		switch r := s.Show(p.Cursor(-1, 0)); r.Key {
		case tn3270.F7:
			at--
		case tn3270.F8:
			at++
		case tn3270.F3, tn3270.KeyEnter:
			return
		}
	}
}
