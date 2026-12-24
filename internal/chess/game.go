package chess

import "slices"

// Status tells how a game stands.
type Status int

const (
	Ongoing Status = iota
	Checkmate
	Stalemate
	FiftyMoves
	Repetition
	Material
)

func (s Status) String() string {
	return [...]string{"Ongoing", "Checkmate", "Stalemate", "Draw by the 50-move rule", "Draw by threefold repetition", "Draw by insufficient material"}[s]
}

// Game is a position and the moves that led to it.
type Game struct {
	start, now position
	moves      []Move
	names      []string
	keys       []uint64 // of the positions before now
}

func NewGame() *Game {
	g, _ := FromFEN(startFEN)
	return g
}

func FromFEN(s string) (*Game, error) {
	p, err := parseFEN(s)
	if err != nil {
		return nil, err
	}
	return &Game{start: p, now: p}, nil
}

func (g *Game) Clone() *Game {
	c := *g
	c.moves, c.names, c.keys = slices.Clone(g.moves), slices.Clone(g.names), slices.Clone(g.keys)
	return &c
}

func (g *Game) FEN() string      { return g.now.fen() }
func (g *Game) Side() Color      { return g.now.side }
func (g *Game) At(sq int) Piece  { return g.now.at[sq] }
func (g *Game) InCheck() bool    { return g.now.inCheck() }
func (g *Game) Names() []string  { return g.names }
func (g *Game) Legal() []Move    { return g.now.legal() }
func (g *Game) Plies() int       { return len(g.moves) }
func (g *Game) King(c Color) int { return g.now.king(c) }

// First is the number of the first move and the side that makes it.
func (g *Game) First() (int, Color) { return int(g.start.full), g.start.side }

// CanMate tells that a side has enough pieces to give mate.
func (g *Game) CanMate(c Color) bool { return !g.now.lone(c) }

// Last is the last move that was made.
func (g *Game) Last() (Move, bool) {
	if len(g.moves) == 0 {
		return Move{}, false
	}
	return g.moves[len(g.moves)-1], true
}

// Parse reads a move without making it.
func (g *Game) Parse(s string) (Move, error) { return g.now.parse(s) }

// Pick is the legal move between two squares. A pawn becomes a queen when
// no other piece is asked for.
func (g *Game) Pick(from, to int, promo Kind) (Move, error) {
	return g.now.pick(g.now.legal(), from, to, promo)
}

// Name is a legal move in algebraic notation.
func (g *Game) Name(m Move) string { return g.now.san(m) }

// Play makes a legal move and returns its name.
func (g *Game) Play(m Move) string {
	name := g.now.san(m)
	g.keys = append(g.keys, g.now.key)
	g.now.play(m)
	g.moves = append(g.moves, m)
	g.names = append(g.names, name)
	return name
}

// PlayUCI makes a move that is given as two squares.
func (g *Game) PlayUCI(s string) (string, error) {
	m, err := g.now.parse(s)
	if err != nil {
		return "", err
	}
	return g.Play(m), nil
}

// Line names a row of moves from here.
func (g *Game) Line(ms []Move) []string {
	p := g.now
	var out []string
	for _, m := range ms {
		out = append(out, p.san(m))
		p.play(m)
	}
	return out
}

func (g *Game) Status() Status {
	switch {
	case len(g.now.legal()) == 0 && g.now.inCheck():
		return Checkmate
	case len(g.now.legal()) == 0:
		return Stalemate
	case g.now.dead():
		return Material
	case g.now.half >= 100:
		return FiftyMoves
	}
	n := 1
	for _, k := range g.keys {
		if k == g.now.key {
			n++
		}
	}
	if n >= 3 {
		return Repetition
	}
	return Ongoing
}
