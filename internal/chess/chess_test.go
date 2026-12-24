package chess

import (
	"context"
	"strings"
	"testing"
	"time"
)

func perft(p *position, n int) int {
	ms := p.legal()
	if n == 1 {
		return len(ms)
	}
	t := 0
	for _, m := range ms {
		q := *p
		q.play(m)
		t += perft(&q, n-1)
	}
	return t
}

// The numbers of positions are known.
func TestMoves(t *testing.T) {
	for fen, want := range map[string][]int{
		startFEN: {20, 400, 8902, 197281},
		"r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1": {48, 2039, 97862},
		"8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1":                            {14, 191, 2812, 43238},
		"r3k2r/Pppp1ppp/1b3nbN/nP6/BBP1P3/q4N2/Pp1P2PP/R2Q1RK1 w kq - 0 1":     {6, 264, 9467},
		"rnbq1k1r/pp1Pbppp/2p5/8/2B5/8/PPP1NnPP/RNBQK2R w KQ - 1 8":            {44, 1486, 62379},
	} {
		p, err := parseFEN(fen)
		if err != nil {
			t.Fatal(fen, err)
		}
		if got := p.fen(); got != fen {
			t.Errorf("%s became %s", fen, got)
		}
		for i, n := range want {
			if got := perft(&p, i+1); got != n {
				t.Errorf("%s: %d positions after %d, want %d", fen, got, i+1, n)
			}
		}
	}
}

// Keys and values that are kept up move by move agree with a fresh board.
func TestKeys(t *testing.T) {
	g := NewGame()
	for _, m := range strings.Fields("e4 d5 e5 f5 exf6 Kf7 fxg7 Kg6 gxh8=N+ Kg7 Be2 Qd6 Nf3 c5 O-O") {
		if _, err := g.PlayUCI(m); err != nil {
			t.Fatal(m, err)
		}
		p, err := parseFEN(g.FEN())
		if err != nil || p.key != g.now.key || p.score != g.now.score || p.of != g.now.of {
			t.Errorf("after %s: %v", m, err)
		}
	}
	if s := strings.Join(g.Names(), " "); s != "e4 d5 e5 f5 exf6 Kf7 fxg7 Kg6 gxh8=N+ Kg7 Be2 Qd6 Nf3 c5 O-O" {
		t.Error(s)
	}
}

func TestStatus(t *testing.T) {
	for fen, want := range map[string]Status{
		"7k/5Q2/6K1/8/8/8/8/8 b - - 0 1":  Stalemate,
		"7k/6Q1/6K1/8/8/8/8/8 b - - 0 1":  Checkmate,
		"7k/8/6K1/8/8/8/8/6N1 b - - 0 1":  Material,
		"7k/8/6K1/8/8/8/8/6R1 b - - 99 1": Ongoing,
	} {
		g, err := FromFEN(fen)
		if err != nil || g.Status() != want {
			t.Errorf("%s: %v %v", fen, g.Status(), err)
		}
	}
	g := NewGame()
	for _, m := range strings.Fields("Nf3 Nf6 Ng1 Ng8 Nf3 Nf6 Ng1 Ng8") {
		g.PlayUCI(m)
	}
	if g.Status() != Repetition {
		t.Error("no repetition")
	}
}

func TestOpening(t *testing.T) {
	g := NewGame()
	for _, m := range strings.Fields("d4 d5 c4 c6 Nc3 Nf6 Bg5 dxc4") {
		g.PlayUCI(m)
	}
	if s := g.Opening(); s != "D10 Slav Defense" {
		t.Error(s)
	}
	if _, ok := NewGame().book(); !ok {
		t.Error("the book is empty")
	}
}

// Every problem has a mate of just the given length, and its solution works.
func TestProblems(t *testing.T) {
	for _, p := range Problems() {
		g, err := FromFEN(p.FEN)
		if err != nil {
			t.Fatal(p.Title, err)
		}
		if p.Mate <= 3 {
			if n := len(g.Mate(3, 1<<22)); n != 2*p.Mate-1 {
				t.Errorf("%s: mate in %d plies", p.Title, n)
			}
		}
		for _, m := range p.Solution {
			if _, err := g.PlayUCI(m); err != nil {
				t.Errorf("%s: %v", p.Title, err)
			}
		}
		if g.Status() != Checkmate {
			t.Errorf("%s ends with %v", p.Title, g.Status())
		}
	}
	for _, p := range Examples() {
		if _, err := FromFEN(p.FEN); err != nil {
			t.Error(p.Title, err)
		}
	}
}

func TestSearch(t *testing.T) {
	for _, i := range []int{16, 17, 18} {
		p := Problems()[i]
		g, _ := FromFEN(p.FEN)
		r := Search(context.Background(), Request{Game: g, Time: 5 * time.Second, Full: true, Goal: p.Mate})
		t.Logf("%s: %+v", p.Title, r)
		if r.Mate != p.Mate {
			t.Errorf("%s: mate in %d, want %d", p.Title, r.Mate, p.Mate)
		}
	}
}
