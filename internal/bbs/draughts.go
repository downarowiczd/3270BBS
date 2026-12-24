package bbs

import (
	"math/rand/v2"
	"slices"
)

// The rules of checkers on an 8x8 board. Row 0 is the computer's back row and
// is labelled 8. Jumps are mandatory, and so is going on with the same piece;
// a man that reaches the far row becomes a king, which ends the move.

const (
	noPiece = iota
	man
	king
)

// draughts is a position: positive pieces are the user's, negative ones the computer's.
type draughts [8][8]int8

type square struct{ row, col int }

func (q square) String() string { return string(rune('A'+q.col)) + string(rune('8'-q.row)) }

func (q square) on() bool { return q.row >= 0 && q.row < 8 && q.col >= 0 && q.col < 8 }

// step is one step or one jump of a piece.
type step struct {
	from, to square
	jump     bool
}

func newDraughts() draughts {
	var d draughts
	for row := range 8 {
		for col := range 8 {
			if (row+col)%2 == 1 {
				switch {
				case row < 3:
					d[row][col] = -man
				case row > 4:
					d[row][col] = man
				}
			}
		}
	}
	return d
}

func (d *draughts) at(q square) int8 { return d[q.row][q.col] }

// of lists the steps of the piece on q, or only its jumps.
func (d *draughts) of(q square, jumps bool) []step {
	x := d.at(q)
	if x == noPiece {
		return nil
	}
	side := 1
	if x < 0 {
		side = -1
	}
	var out []step
	for _, dr := range []int{-side, side} {
		if dr == side && x != king && x != -king {
			continue // men go forward only
		}
		for _, dc := range []int{-1, 1} {
			near, far := square{q.row + dr, q.col + dc}, square{q.row + 2*dr, q.col + 2*dc}
			if !near.on() {
				continue
			}
			switch n := d.at(near); {
			case n == noPiece && !jumps:
				out = append(out, step{q, near, false})
			case int(n)*side < 0 && far.on() && d.at(far) == noPiece:
				out = append(out, step{q, far, true})
			}
		}
	}
	return out
}

// steps lists what a side, 1 or -1, may do. Where it can jump it must.
func (d *draughts) steps(side int) []step {
	var out []step
	for _, jumps := range []bool{true, false} {
		for row := range 8 {
			for col := range 8 {
				if int(d[row][col])*side > 0 {
					out = append(out, d.of(square{row, col}, jumps)...)
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// make carries out a step and reports whether the same piece must go on.
func (d *draughts) make(m step) (more bool) {
	x := d.at(m.from)
	d[m.from.row][m.from.col] = noPiece
	if m.jump {
		d[(m.from.row+m.to.row)/2][(m.from.col+m.to.col)/2] = noPiece
	}
	crowned := false
	if x == man && m.to.row == 0 || x == -man && m.to.row == 7 {
		x, crowned = x*king, true
	}
	d[m.to.row][m.to.col] = x
	return m.jump && !crowned && len(d.of(m.to, true)) > 0
}

// moves lists the whole moves of a side: single steps, and jumps with all that
// must follow them.
func (d *draughts) moves(side int) [][]step {
	var out [][]step
	var follow func(d draughts, done []step)
	follow = func(d draughts, done []step) {
		if !d.make(done[len(done)-1]) {
			out = append(out, done)
			return
		}
		for _, m := range d.of(done[len(done)-1].to, true) {
			follow(d, append(slices.Clone(done), m))
		}
	}
	for _, m := range d.steps(side) {
		follow(*d, []step{m})
	}
	return out
}

func (d *draughts) after(move []step) draughts {
	n := *d
	for _, m := range move {
		n.make(m)
	}
	return n
}

func (d *draughts) count(side int) (pieces, kings int) {
	for _, row := range d {
		for _, x := range row {
			if int(x)*side > 0 {
				pieces++
				if x == king || x == -king {
					kings++
				}
			}
		}
	}
	return pieces, kings
}

// value rates a position for the user, in hundredths of a man.
func (d *draughts) value() int {
	v := 0
	for row := range 8 {
		for col := range 8 {
			x := int(d[row][col])
			if x == noPiece {
				continue
			}
			side, ahead := 1, 7-row
			if x < 0 {
				side, ahead = -1, row
			}
			n := 100 + 4*ahead
			if x*side == king {
				n = 175
			} else if ahead == 0 {
				n += 12 // a man at home keeps the other side from a king
			}
			if col > 1 && col < 6 && row > 1 && row < 6 {
				n += 6
			}
			v += side * n
		}
	}
	return v
}

const (
	lostGame = 100000
	infinite = 1 << 30 // beyond every value, and safe to negate in 32 bits
)

// search returns the value of a position for the side to move.
func (d *draughts) search(side, depth, alpha, beta int) int {
	moves := d.moves(side)
	if len(moves) == 0 {
		return -lostGame - depth
	}
	if depth <= 0 && !moves[0][0].jump {
		return side * d.value()
	}
	for _, m := range moves {
		n := d.after(m)
		alpha = max(alpha, -n.search(-side, depth-1, -beta, -alpha))
		if alpha >= beta {
			break
		}
	}
	return alpha
}

// best chooses a move for a side, at random among equally good ones.
func (d *draughts) best(side, depth int) []step {
	var pick []step
	top, same := -infinite, 0
	for _, m := range d.moves(side) {
		n := d.after(m)
		v := -n.search(-side, depth-1, -infinite, -top+1)
		switch {
		case v > top:
			pick, top, same = m, v, 1
		case v == top:
			if same++; rand.IntN(same) == 0 {
				pick = m
			}
		}
	}
	return pick
}
