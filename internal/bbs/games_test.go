package bbs

import (
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

func TestBlackjackHands(t *testing.T) {
	ace, five, ten, king := card(0), card(4), card(9), card(12)
	for _, x := range []struct {
		hand []card
		want int
	}{{[]card{ace, king}, 21}, {[]card{ace, ace + 13}, 12}, {[]card{ace, five, ten}, 16}, {[]card{ten, king, five}, 25}, {[]card{ace, five}, 16}} {
		if n := handScore(x.hand); n != x.want {
			t.Errorf("%v scores %d, want %d", x.hand, n, x.want)
		}
	}
	if !natural([]card{ace, king}) || natural([]card{ace, five, five + 13}) {
		t.Error("natural blackjack")
	}
}

// The money moves by the bet, every hand is counted once, and the house gives
// one new stake only.
func TestBlackjackMoney(t *testing.T) {
	t.Chdir(t.TempDir())
	g := &blackjackTable{bet: 40, blackjackPlayer: blackjackPlayer{Username: "ann", Money: blackjackStake}}
	stakes := 0
	for range 5000 {
		if g.Money == 0 {
			break
		}
		before, had := g.Money, g.Restaked
		g.deal()
		bet := g.bet
		for g.open && handScore(g.player) < 19 { // play badly
			g.hit()
		}
		if g.open {
			g.stand()
		}
		if g.Restaked && !had {
			stakes++
			continue
		}
		if d := abs(g.Money - before); d != 0 && d > before && d > bet*3/2 {
			t.Fatalf("money went from %d to %d with a bet of %d", before, g.Money, bet)
		}
	}
	if g.Money != 0 || stakes != 1 {
		t.Errorf("money %d, new stakes %d", g.Money, stakes)
	}
	if g.Won+g.Lost+g.Tied != g.Played {
		t.Errorf("%d games but %d+%d+%d results", g.Played, g.Won, g.Lost, g.Tied)
	}
	if x := blackjackRecord(readBlackjack(), "ANN"); x == nil || x.Played != g.Played || x.Money != 0 || !x.Restaked {
		t.Errorf("on file: %+v", x)
	}
}

func TestWordleJudge(t *testing.T) {
	for _, x := range []struct{ secret, guess, want string }{
		{"CLEAR", "SLATE", "RGYRY"}, {"CLEAR", "JOKER", "RRRYG"}, {"ABBEY", "BABES", "YYGGR"}, {"CRANE", "EERIE", "RRYRG"},
	} {
		var got strings.Builder
		for _, c := range judge(x.secret, x.guess) {
			got.WriteString(map[Color]string{green: "G", yellow: "Y", red: "R"}[c])
		}
		if got.String() != x.want {
			t.Errorf("%s for %s: %s, want %s", x.guess, x.secret, &got, x.want)
		}
	}
}

func TestWordleStatistics(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile(wordleRecords, []byte("bob,2,1,0,1,0,0,1,0,0,0\nbroken line\n"), 0o644)
	for _, n := range []int{3, 0, 4, 1} {
		if err := countWordle("ann", n); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(wordleRecords)
	if want := "bob,2,1,0,1,0,0,1,0,0,0\nann,4,3,2,2,1,0,1,1,0,0\n"; string(data) != want {
		t.Errorf("got %q, want %q", data, want)
	}
}

// Every proposal agrees with what the colours have told.
func TestWordleProposals(t *testing.T) {
	words := []string{"CLEAR", "SLATE", "CLEAN", "GREEN", "PLEAD", "OCEAN"}
	g := newWordleGame(words)
	g.secret = "CLEAR"
	g.guess("CLEAN")
	if p := g.propose(words, nil); len(p) != 1 || p[0] != "CLEAR" {
		t.Errorf("proposals %v", p)
	}
}

// The number of positions after n moves is known for checkers.
func TestDraughtsMoves(t *testing.T) {
	var count func(d draughts, side, depth int) int
	count = func(d draughts, side, depth int) int {
		if depth == 0 {
			return 1
		}
		n := 0
		for _, m := range d.moves(side) {
			n += count(d.after(m), -side, depth-1)
		}
		return n
	}
	for i, want := range []int{7, 49, 302, 1469, 7361, 36768, 179740} {
		if n := count(newDraughts(), 1, i+1); n != want {
			t.Errorf("%d moves deep: %d, want %d", i+1, n, want)
		}
	}
}

// The computer does not lose against a player who moves at random.
func TestDraughtsComputer(t *testing.T) {
	won := 0
	for range 5 {
		d, side := newDraughts(), 1
		for range 200 {
			moves := d.moves(side)
			if len(moves) == 0 {
				if side < 0 {
					t.Error("the computer has lost")
				}
				won++
				break
			}
			m := moves[rand.IntN(len(moves))]
			if side < 0 {
				m = d.best(side, 4)
			}
			d, side = d.after(m), -side
		}
	}
	if won < 3 {
		t.Errorf("the computer has won only %d of 5 games", won)
	}
}

func TestSquares(t *testing.T) {
	for in, want := range map[string][2]string{"A3": {"A3", ""}, "A3-B4": {"A3", "B4"}, "A3 B4": {"A3", "B4"}, "A3B4": {"A3", "B4"}} {
		m := squares.FindStringSubmatch(in)
		if m == nil || m[1] != want[0] || m[2] != want[1] {
			t.Errorf("%q gives %q", in, m)
		} else if q := squareOf(m[1]); q.String() != m[1] {
			t.Errorf("%s became %s", m[1], q)
		}
	}
	for _, in := range []string{"I3", "A9", "A3-", "A3-B", ""} {
		if squares.MatchString(in) {
			t.Errorf("%q was taken", in)
		}
	}
}

func TestArcadeScores(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile(flappyScores, []byte(`[{"Name":"testusr","Score":2,"Date":"2026-12-24"}]`), 0o644)
	saveHighScore(flappyScores, "ann", 5)
	saveHighScore(flappyScores, "Ann", 3)
	list, err := saveHighScore(flappyScores, "TESTUSR", 9)
	if err != nil || len(list) != 2 || list[0].Score != 9 || list[1].Score != 5 || bestScore(list, "ann") != 5 {
		t.Errorf("%+v %v", list, err)
	}
}

// The machine flies through many pipes, so the courses can be flown.
func TestFlappyMachine(t *testing.T) {
	for _, size := range [][2]int{{24, 80}, {43, 80}, {27, 132}} {
		best := 0
		for range 5 {
			g := newFlappy(size[0], size[1], 0)
			g.auto, g.usedAuto, g.started = true, true, true
			for n := 0; n < 10000 && !g.over; n++ {
				g.step()
			}
			best = max(best, g.cleared)
		}
		t.Logf("%v: up to %d pipes", size, best)
		if best < 100 {
			t.Errorf("%v: the machine cleared only %d pipes", size, best)
		}
	}
}

func TestInvadersMachine(t *testing.T) {
	for _, rows := range []int{24, 43} {
		best := 0
		for range 10 {
			g := newInvaders(rows)
			g.auto = true
			for n := 0; n < 20000 && !g.over; n++ {
				g.step()
				if g.cannon < 2 || g.cannon >= invadersWidth {
					t.Fatalf("the cannon is at %d", g.cannon)
				}
			}
			best = max(best, g.wave)
		}
		t.Logf("%d rows: wave %d", rows, best)
		if best < 2 {
			t.Errorf("%d rows: the machine never clears a wave", rows)
		}
	}
}
