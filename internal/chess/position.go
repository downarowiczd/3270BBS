// Package chess knows the rules of chess, plays it and solves mates.
package chess

import (
	"math/bits"
	"math/rand/v2"
)

// Color is a side.
type Color int8

const (
	White Color = iota
	Black
)

func (c Color) Other() Color { return c ^ 1 }

func (c Color) String() string {
	if c == White {
		return "White"
	}
	return "Black"
}

// Kind is a sort of piece.
type Kind uint8

const (
	None Kind = iota
	Pawn
	Knight
	Bishop
	Rook
	Queen
	King
)

const letters = " PNBRQK"

// Letter is the letter of a piece in the notation of moves.
func (k Kind) Letter() byte { return letters[k] }

func (k Kind) String() string {
	return [...]string{"", "Pawn", "Knight", "Bishop", "Rook", "Queen", "King"}[k]
}

// Piece is a kind and a side; zero is an empty square.
type Piece uint8

func newPiece(c Color, k Kind) Piece { return Piece(k) | Piece(c)<<3 }
func (p Piece) Kind() Kind           { return Kind(p & 7) }
func (p Piece) Color() Color         { return Color(p >> 3) }

// Squares are numbered from a1, b1 ... to h8.
func fileOf(sq int) int { return sq & 7 }
func rankOf(sq int) int { return sq >> 3 }

// SquareName names a square: e4.
func SquareName(sq int) string { return string([]byte{byte('a' + fileOf(sq)), byte('1' + rankOf(sq))}) }

func parseSquare(s string) (int, bool) {
	if len(s) != 2 || s[0] < 'a' || s[0] > 'h' || s[1] < '1' || s[1] > '8' {
		return 0, false
	}
	return int(s[0]-'a') + 8*int(s[1]-'1'), true
}

// Move goes from a square to a square; promo is the new piece of a pawn.
type Move struct {
	From, To uint8
	Promo    Kind
}

// UCI is a move as two squares: e2e4, e7e8q.
func (m Move) UCI() string {
	s := SquareName(int(m.From)) + SquareName(int(m.To))
	if m.Promo != None {
		s += string(letters[m.Promo] | 0x20)
	}
	return s
}

// rights to castle.
const (
	whiteShort uint8 = 1 << iota
	whiteLong
	blackShort
	blackLong
)

// position is a board. It is small enough to be copied for every move.
type position struct {
	of     [2][7]uint64 // squares by side and kind; kind 0 has all of a side
	at     [64]Piece
	key    uint64
	score  [2]int32 // material and squares for White, middle game and end game
	phase  int32
	side   Color
	castle uint8
	ep     int8 // square a pawn has just passed, or -1
	half   int16
	full   int16
}

var (
	knightTo, kingTo [64]uint64
	pawnTo           [2][64]uint64
	rays             [8][64]uint64 // the first four directions count upwards
	between          [64]uint8     // rights to castle that are lost on a square
	pieceKey         [16][64]uint64
	castleKey        [16]uint64
	epKey            [8]uint64
	sideKey          uint64
)

var directions = [8][2]int{{1, 0}, {0, 1}, {1, 1}, {-1, 1}, {-1, 0}, {0, -1}, {-1, -1}, {1, -1}}

func init() {
	step := func(sq, df, dr int) uint64 {
		f, r := fileOf(sq)+df, rankOf(sq)+dr
		if f < 0 || f > 7 || r < 0 || r > 7 {
			return 0
		}
		return 1 << (f + 8*r)
	}
	for sq := range 64 {
		for _, d := range [][2]int{{1, 2}, {2, 1}, {2, -1}, {1, -2}, {-1, -2}, {-2, -1}, {-2, 1}, {-1, 2}} {
			knightTo[sq] |= step(sq, d[0], d[1])
		}
		for i, d := range directions {
			kingTo[sq] |= step(sq, d[0], d[1])
			for n := 1; n < 8; n++ {
				rays[i][sq] |= step(sq, n*d[0], n*d[1])
			}
		}
		pawnTo[White][sq] = step(sq, 1, 1) | step(sq, -1, 1)
		pawnTo[Black][sq] = step(sq, 1, -1) | step(sq, -1, -1)
	}
	for sq, r := range map[int]uint8{0: whiteLong, 4: whiteLong | whiteShort, 7: whiteShort, 56: blackLong, 60: blackLong | blackShort, 63: blackShort} {
		between[sq] = r
	}
	r := rand.New(rand.NewPCG(3270, 1972)) // the same keys in every run
	for i := range pieceKey {
		for j := range pieceKey[i] {
			pieceKey[i][j] = r.Uint64()
		}
	}
	for i := range castleKey {
		castleKey[i] = r.Uint64()
	}
	for i := range epKey {
		epKey[i] = r.Uint64()
	}
	sideKey = r.Uint64()
}

func ray(dir, sq int, all uint64) uint64 {
	r := rays[dir][sq]
	if hit := r & all; hit != 0 {
		if dir < 4 {
			return r &^ rays[dir][bits.TrailingZeros64(hit)]
		}
		return r &^ rays[dir][63-bits.LeadingZeros64(hit)]
	}
	return r
}

func rookTo(sq int, all uint64) uint64 {
	return ray(0, sq, all) | ray(1, sq, all) | ray(4, sq, all) | ray(5, sq, all)
}

func bishopTo(sq int, all uint64) uint64 {
	return ray(2, sq, all) | ray(3, sq, all) | ray(6, sq, all) | ray(7, sq, all)
}

func (p *position) all() uint64 { return p.of[White][0] | p.of[Black][0] }

// reach has the squares that a piece other than a pawn attacks.
func reach(k Kind, sq int, all uint64) uint64 {
	switch k {
	case Knight:
		return knightTo[sq]
	case Bishop:
		return bishopTo(sq, all)
	case Rook:
		return rookTo(sq, all)
	case Queen:
		return rookTo(sq, all) | bishopTo(sq, all)
	case King:
		return kingTo[sq]
	}
	return 0
}

// attackers has the pieces of both sides that attack a square.
func (p *position) attackers(sq int, all uint64) uint64 {
	w, b := &p.of[White], &p.of[Black]
	return pawnTo[Black][sq]&w[Pawn] | pawnTo[White][sq]&b[Pawn] |
		knightTo[sq]&(w[Knight]|b[Knight]) | kingTo[sq]&(w[King]|b[King]) |
		bishopTo(sq, all)&(w[Bishop]|b[Bishop]|w[Queen]|b[Queen]) |
		rookTo(sq, all)&(w[Rook]|b[Rook]|w[Queen]|b[Queen])
}

func (p *position) attacked(sq int, by Color) bool {
	o := &p.of[by]
	if pawnTo[by.Other()][sq]&o[Pawn]|knightTo[sq]&o[Knight]|kingTo[sq]&o[King] != 0 {
		return true
	}
	all := p.all()
	return bishopTo(sq, all)&(o[Bishop]|o[Queen]) != 0 || rookTo(sq, all)&(o[Rook]|o[Queen]) != 0
}

func (p *position) king(c Color) int { return bits.TrailingZeros64(p.of[c][King]) & 63 }

func (p *position) inCheck() bool { return p.attacked(p.king(p.side), p.side.Other()) }

func (p *position) put(sq int, x Piece) {
	c, k := x.Color(), x.Kind()
	p.of[c][k] |= 1 << sq
	p.of[c][0] |= 1 << sq
	p.at[sq] = x
	p.key ^= pieceKey[x][sq]
	p.score[0] += squareValue[0][x][sq]
	p.score[1] += squareValue[1][x][sq]
	p.phase += phaseOf[k]
}

func (p *position) take(sq int) {
	x := p.at[sq]
	c, k := x.Color(), x.Kind()
	p.of[c][k] &^= 1 << sq
	p.of[c][0] &^= 1 << sq
	p.at[sq] = 0
	p.key ^= pieceKey[x][sq]
	p.score[0] -= squareValue[0][x][sq]
	p.score[1] -= squareValue[1][x][sq]
	p.phase -= phaseOf[k]
}

// play makes a move. It tells whether the move left the own king in check,
// which makes it illegal.
func (p *position) play(m Move) bool {
	from, to, us := int(m.From), int(m.To), p.side
	x := p.at[from]
	if p.ep >= 0 {
		p.key ^= epKey[p.ep&7]
	}
	ep := int(p.ep)
	p.ep = -1
	p.half++
	if p.at[to] != 0 {
		p.take(to)
		p.half = 0
	}
	p.take(from)
	switch {
	case x.Kind() == Pawn:
		p.half = 0
		if m.Promo != None {
			x = newPiece(us, m.Promo)
		}
		if to == ep {
			p.take(to ^ 8)
		}
		// The square behind a pawn counts only if a pawn could take there.
		if to-from == 16 || from-to == 16 {
			if mid := (from + to) / 2; pawnTo[us][mid]&p.of[us.Other()][Pawn] != 0 {
				p.ep = int8(mid)
				p.key ^= epKey[mid&7]
			}
		}
	case x.Kind() == King && to-from == 2:
		p.take(to + 1)
		p.put(to-1, newPiece(us, Rook))
	case x.Kind() == King && from-to == 2:
		p.take(to - 2)
		p.put(to+1, newPiece(us, Rook))
	}
	p.put(to, x)
	p.key ^= castleKey[p.castle]
	p.castle &^= between[from] | between[to]
	p.key ^= castleKey[p.castle] ^ sideKey
	p.side = us.Other()
	if us == Black {
		p.full++
	}
	return !p.attacked(p.king(us), p.side)
}

// pass gives the move to the other side.
func (p *position) pass() {
	if p.ep >= 0 {
		p.key ^= epKey[p.ep&7]
		p.ep = -1
	}
	p.key ^= sideKey
	p.side = p.side.Other()
	p.half++
}

// moves appends the moves that obey the way pieces go; some may leave the
// king in check. With noisy it gives only captures and promotions to a queen.
func (p *position) moves(ms []Move, noisy bool) []Move {
	us, them := p.side, p.side.Other()
	own, other := p.of[us][0], p.of[them][0]
	all := own | other
	goal := ^own
	if noisy {
		goal = other
	}
	forward, home, last := 8, 1, 7
	if us == Black {
		forward, home, last = -8, 6, 0
	}
	pawn := func(from, to int) {
		if rankOf(to) != last {
			ms = append(ms, Move{uint8(from), uint8(to), None})
			return
		}
		ms = append(ms, Move{uint8(from), uint8(to), Queen})
		if !noisy {
			ms = append(ms, Move{uint8(from), uint8(to), Knight}, Move{uint8(from), uint8(to), Rook}, Move{uint8(from), uint8(to), Bishop})
		}
	}
	for b := p.of[us][Pawn]; b != 0; b &= b - 1 {
		from := bits.TrailingZeros64(b)
		hits := other
		if p.ep >= 0 {
			hits |= 1 << p.ep
		}
		for t := pawnTo[us][from] & hits; t != 0; t &= t - 1 {
			pawn(from, bits.TrailingZeros64(t))
		}
		if to := from + forward; all>>to&1 == 0 && (!noisy || rankOf(to) == last) {
			pawn(from, to)
			if to += forward; rankOf(from) == home && all>>to&1 == 0 {
				pawn(from, to)
			}
		}
	}
	for k := Knight; k <= King; k++ {
		for b := p.of[us][k]; b != 0; b &= b - 1 {
			from := bits.TrailingZeros64(b)
			for t := reach(k, from, all) & goal; t != 0; t &= t - 1 {
				ms = append(ms, Move{uint8(from), uint8(bits.TrailingZeros64(t)), None})
			}
		}
	}
	if !noisy {
		k := 4 + 56*int(us)
		if p.castle>>(2*uint(us))&1 != 0 && all>>(k+1)&3 == 0 && !p.attacked(k, them) && !p.attacked(k+1, them) {
			ms = append(ms, Move{uint8(k), uint8(k + 2), None})
		}
		if p.castle>>(2*uint(us))&2 != 0 && all>>(k-3)&7 == 0 && !p.attacked(k, them) && !p.attacked(k-1, them) {
			ms = append(ms, Move{uint8(k), uint8(k - 2), None})
		}
	}
	return ms
}

// legal has every move that the rules allow.
func (p *position) legal() []Move {
	ms := p.moves(make([]Move, 0, 64), false)
	n := 0
	for _, m := range ms {
		if q := *p; q.play(m) {
			ms[n] = m
			n++
		}
	}
	return ms[:n]
}

// lone tells that a side has too little to give mate.
func (p *position) lone(c Color) bool {
	o := &p.of[c]
	return o[Pawn]|o[Rook]|o[Queen] == 0 && bits.OnesCount64(o[Knight]|o[Bishop]) < 2
}

const lightSquares = 0x55AA55AA55AA55AA

// dead tells that no side can give mate any more.
func (p *position) dead() bool {
	w, b := &p.of[White], &p.of[Black]
	if w[Pawn]|b[Pawn]|w[Rook]|b[Rook]|w[Queen]|b[Queen] != 0 {
		return false
	}
	knights, bishops := w[Knight]|b[Knight], w[Bishop]|b[Bishop]
	if knights == 0 {
		return bishops&lightSquares == 0 || bishops&^lightSquares == 0
	}
	return bits.OnesCount64(knights|bishops) == 1
}
