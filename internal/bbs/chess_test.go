package bbs

import (
	"testing"
	"time"

	"github.com/downarowiczd/3270BBS/internal/chess"
	"github.com/downarowiczd/3270BBS/internal/store"
)

func TestChessMatch(t *testing.T) {
	room := newChessRoom()
	ann, bob, cat := &store.User{ID: 1, Name: "ann"}, &store.User{ID: 2, Name: "bob"}, &store.User{ID: 3, Name: "cat"}
	blitz, ok := chessTimeOf("5 min")
	if !ok || blitz.base != 5*time.Minute {
		t.Fatal(blitz, ok)
	}
	if m, v, err := room.enter(ann, "ABCD", blitz); m != nil || v == nil || err != nil {
		t.Fatal(m, v, err)
	}
	m, _, err := room.enter(bob, "ABCD", chessTime{})
	if err != nil || m == nil || m.time != blitz {
		t.Fatal(m, err)
	}
	if got, _ := room.of(1); got != m {
		t.Error("the first player is not in the game")
	}
	if _, _, err := room.enter(ann, "EFGH", blitz); err == nil {
		t.Error("a second game was allowed")
	}
	if _, v, _ := room.enter(cat, "ABCD", blitz); v == nil {
		t.Error("the used code is still taken")
	}
	play := func(c chess.Color, text string) error {
		v, err := m.game.Parse(text)
		if err != nil {
			t.Fatal(text, err)
		}
		_, err = m.play(c, v)
		return err
	}
	if play(chess.Black, "e4") == nil {
		t.Error("Black moved first")
	}
	m.draw(chess.Black)
	for i, s := range []string{"f3", "e5", "g4", "Qh4"} {
		if err := play(chess.Color(i%2), s); err != nil {
			t.Fatal(s, err)
		}
	}
	if m.over != "Checkmate - Black wins" {
		t.Error(m.over)
	}
	m = newChessMatch(blitz)
	play(chess.White, "e4")
	m.since = m.since.Add(-6 * time.Minute)
	if play(chess.Black, "e5") == nil || m.over != "White wins on time" {
		t.Error(m.over)
	}
}

func TestJoinFEN(t *testing.T) {
	long := "r1bqkb1r/pppp1ppp/2n2n2/4p2Q/2B1P3/8/PPPP1PPP/RNB1K1NR w KQkq - 4 4"
	if got := joinFEN(splitFEN(long)); got != long {
		t.Error(got)
	}
	if got := joinFEN(long[:fenWidth], long[fenWidth:]); got != long {
		t.Error(got)
	}
	if got := joinFEN("8/8/8/8/8/8/8/K1k5 w", " - -"); got != "8/8/8/8/8/8/8/K1k5 w - -" {
		t.Error(got)
	}
}
