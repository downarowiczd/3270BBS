package chess

import "math/bits"

// Values of the pieces in the middle game and in the end game.
var kindValue = [2][7]int32{
	{0, 82, 337, 365, 477, 1025, 0},
	{0, 94, 281, 297, 512, 936, 0},
}

var phaseOf = [7]int32{0, 0, 1, 1, 2, 4, 0} // a full board has 24

var (
	squareValue    [2][16][64]int32 // by phase, piece and square, for White
	fileMask       [8]uint64
	besideMask     [8]uint64 // the files next to a file
	passedMask     [2][64]uint64
	shieldMask     [2][64]uint64
	distance       [64][64]int32 // between two squares, in king moves
	passedValue    = [2][8]int32{{0, 5, 10, 15, 35, 65, 110, 0}, {0, 10, 20, 35, 65, 115, 190, 0}}
	attackWeight   = [7]int32{0, 0, 20, 18, 35, 60, 0}
	mobilityWeight = [2][7]int32{{0, 0, 4, 5, 2, 1, 0}, {0, 0, 4, 5, 4, 3, 0}}
)

func init() {
	abs := func(n int) int { return max(n, -n) }
	for f := range 8 {
		fileMask[f] = 0x0101010101010101 << f
	}
	for f := range 8 {
		if f > 0 {
			besideMask[f] |= fileMask[f-1]
		}
		if f < 7 {
			besideMask[f] |= fileMask[f+1]
		}
	}
	for sq := range 64 {
		f, r := fileOf(sq), rankOf(sq)
		// 0 on the edge, 3 in the centre, for files and ranks.
		cf, cr := 3-min(abs(2*f-7)/2, 3), 3-min(abs(2*r-7)/2, 3)
		centre := cf + cr
		value := [2][7]int{}
		value[0][Pawn] = [8]int{0, 0, 2, 8, 16, 30, 60, 0}[r] + (cf-1)*[8]int{0, 0, 4, 9, 6, 4, 0, 0}[r]
		if r == 1 && cf == 3 {
			value[0][Pawn] -= 18
		}
		value[1][Pawn] = [8]int{0, 0, 2, 8, 22, 50, 90, 0}[r]
		value[0][Knight] = 11*centre - 34
		value[1][Knight] = 8*centre - 24
		value[0][Bishop] = 5*centre - 12
		value[1][Bishop] = 3*centre - 9
		value[0][Rook] = 4*cf - 6
		value[0][Queen] = 2*centre - 6
		value[1][Queen] = 5*centre - 15
		value[0][King] = -12*cf - 22*min(r, 4) + 24
		if r == 0 {
			value[0][Knight] -= 10
			value[0][Bishop] -= 10
		}
		if r == 6 {
			value[0][Rook] += 20
			value[1][Rook] += 12
		}
		value[1][King] = 11*centre - 30
		for ph := range 2 {
			for k := Pawn; k <= King; k++ {
				squareValue[ph][newPiece(White, k)][sq] = kindValue[ph][k] + int32(value[ph][k])
				squareValue[ph][newPiece(Black, k)][sq^56] = -kindValue[ph][k] - int32(value[ph][k])
			}
		}
		for t := range 64 {
			tf, tr := fileOf(t), rankOf(t)
			distance[sq][t] = int32(max(abs(f-tf), abs(r-tr)))
			if abs(f-tf) > 1 {
				continue
			}
			if tr > r {
				passedMask[White][sq] |= 1 << t
			} else if tr < r {
				passedMask[Black][sq] |= 1 << t
			}
			if tr > r && tr <= r+2 {
				shieldMask[White][sq] |= 1 << t
			} else if tr < r && tr >= r-2 {
				shieldMask[Black][sq] |= 1 << t
			}
		}
	}
}

// eval rates a position in hundredths of a pawn for the side to move.
func (p *position) eval() int32 {
	mid, end := p.score[0], p.score[1]
	all := p.all()
	for c := White; c <= Black; c++ {
		own, other := &p.of[c], &p.of[c.Other()]
		var m, e int32
		if own[Bishop]&(own[Bishop]-1) != 0 {
			m, e = m+25, e+45
		}
		guarded := uint64(0) // squares under a pawn of the other side
		if c == White {
			guarded = other[Pawn]>>7&^fileMask[0] | other[Pawn]>>9&^fileMask[7]
		} else {
			guarded = other[Pawn]<<7&^fileMask[7] | other[Pawn]<<9&^fileMask[0]
		}
		for b := own[Pawn]; b != 0; b &= b - 1 {
			sq := bits.TrailingZeros64(b)
			f, r := fileOf(sq), rankOf(sq)
			if c == Black {
				r = 7 - r
			}
			ahead := passedMask[c][sq]
			if own[Pawn]&ahead&fileMask[f] != 0 {
				m, e = m-8, e-20
			}
			if own[Pawn]&besideMask[f] == 0 {
				m, e = m-12, e-12
			}
			if other[Pawn]&ahead == 0 && own[Pawn]&ahead&fileMask[f] == 0 {
				m, e = m+passedValue[0][r], e+passedValue[1][r]
				front := sq + 8 - 16*int(c)
				if r >= 3 {
					e += int32(r-2) * 5 * (distance[p.king(c.Other())][front] - distance[p.king(c)][front])
					if all>>front&1 != 0 {
						e -= passedValue[1][r] / 3
					}
				}
			}
		}
		target := p.king(c.Other())
		zone := kingTo[target] | 1<<target
		attackers, weight := 0, int32(0)
		for k := Knight; k <= Queen; k++ {
			for b := own[k]; b != 0; b &= b - 1 {
				sq := bits.TrailingZeros64(b)
				t := reach(k, sq, all) &^ own[0]
				n := int32(bits.OnesCount64(t &^ guarded))
				m += (n - int32(k)) * mobilityWeight[0][k]
				e += (n - int32(k)) * mobilityWeight[1][k]
				if hit := t & zone; hit != 0 {
					attackers++
					weight += attackWeight[k] * int32(bits.OnesCount64(hit))
				}
				if k == Rook {
					if f := fileMask[fileOf(sq)]; own[Pawn]&f == 0 {
						m += 14
						if other[Pawn]&f == 0 {
							m, e = m+14, e+8
						}
					}
				}
			}
		}
		if attackers > 1 && own[Queen] != 0 {
			m += weight * int32(min(attackers, 6)) / 8
		}
		// Pawns in front of the king.
		if other[Queen] != 0 {
			m += 12 * int32(min(bits.OnesCount64(own[Pawn]&shieldMask[c][p.king(c)]), 3))
		}
		if c == Black {
			m, e = -m, -e
		}
		mid, end = mid+m, end+e
	}
	// With a winning end game the lone king is driven to the edge.
	for c := White; c <= Black; c++ {
		if o := &p.of[c.Other()]; o[0] == o[King] && !p.lone(c) {
			k := p.king(c.Other())
			f, r := fileOf(k), rankOf(k)
			away := int32(max(3-f, f-4) + max(3-r, r-4))
			n := 15*away + 8*(8-distance[k][p.king(c)])
			end += n - 2*n*int32(c)
		}
	}
	ph := min(p.phase, 24)
	v := (mid*ph + end*(24-ph)) / 24
	if v > 0 && p.lone(White) || v < 0 && p.lone(Black) {
		v /= 16
	}
	if p.half > 40 {
		v = v * (140 - int32(p.half)) / 100
	}
	if p.side == Black {
		v = -v
	}
	return v + 10
}
