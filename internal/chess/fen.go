package chess

import (
	"errors"
	"fmt"
	"math/bits"
	"strconv"
	"strings"
)

const startFEN = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"

// parseFEN reads a position. The last four fields may be missing.
func parseFEN(s string) (position, error) {
	p := position{ep: -1, full: 1}
	f := strings.Fields(s)
	if len(f) == 0 {
		return p, errors.New("Enter a FEN and press Enter")
	}
	if len(f) > 6 {
		return p, errors.New("FEN: too many fields")
	}
	f = append(f, []string{"", "w", "-", "-", "0", "1"}[len(f):]...)
	rows := strings.Split(f[0], "/")
	if len(rows) != 8 {
		return p, errors.New("FEN board: 8 ranks expected")
	}
	for i, row := range rows {
		file := 0
		for _, c := range row {
			switch k := strings.IndexRune(letters, c&^0x20); {
			case c >= '1' && c <= '8':
				file += int(c - '0')
			case k < 1 || c > 'z':
				return p, fmt.Errorf("FEN board: bad character '%c'", c)
			default:
				if file < 8 {
					color := White
					if c >= 'a' {
						color = Black
					}
					p.put(file+8*(7-i), newPiece(color, Kind(k)))
				}
				file++
			}
		}
		if file != 8 {
			return p, fmt.Errorf("FEN rank %d does not have 8 squares", 8-i)
		}
	}
	w, b := &p.of[White], &p.of[Black]
	switch {
	case bits.OnesCount64(w[King]) != 1 || bits.OnesCount64(b[King]) != 1:
		return p, errors.New("FEN: each side needs one king")
	case (w[Pawn]|b[Pawn])&0xFF000000000000FF != 0:
		return p, errors.New("FEN: pawn on rank 1 or 8")
	case bits.OnesCount64(w[0]) > 16 || bits.OnesCount64(b[0]) > 16:
		return p, errors.New("FEN: more than 16 pieces for a side")
	}
	switch f[1] {
	case "w":
	case "b":
		p.side = Black
		p.key ^= sideKey
	default:
		return p, errors.New("FEN: side to move must be w or b")
	}
	if f[2] != "-" {
		for _, c := range f[2] {
			i := strings.IndexRune("KQkq", c)
			if i < 0 {
				return p, fmt.Errorf("FEN castling: bad character '%c'", c)
			}
			side := Color(i / 2)
			home := 56 * int(side)
			if p.at[home+4] != newPiece(side, King) || p.at[home+[2]int{7, 0}[i&1]] != newPiece(side, Rook) {
				return p, fmt.Errorf("FEN castling %c: king or rook not at home", c)
			}
			p.castle |= 1 << i
		}
	}
	p.key ^= castleKey[p.castle]
	if f[3] != "-" {
		sq, ok := parseSquare(f[3])
		row, behind := 5, sq-8
		if p.side == Black {
			row, behind = 2, sq+8
		}
		if !ok || rankOf(sq) != row || p.at[sq] != 0 || p.at[behind] != newPiece(p.side.Other(), Pawn) {
			return p, fmt.Errorf("FEN en passant square %s is not possible", f[3])
		}
		if pawnTo[p.side.Other()][sq]&p.of[p.side][Pawn] != 0 {
			p.ep = int8(sq)
			p.key ^= epKey[sq&7]
		}
	}
	half, err1 := strconv.Atoi(f[4])
	full, err2 := strconv.Atoi(f[5])
	if err1 != nil || err2 != nil || half < 0 || half > 200 || full < 0 || full > 9999 {
		return p, errors.New("FEN: bad move number")
	}
	p.half, p.full = int16(half), int16(max(full, 1))
	if p.attacked(p.king(p.side.Other()), p.side) {
		return p, errors.New("FEN: the side not to move is in check")
	}
	return p, nil
}

func (p *position) fen() string {
	var b strings.Builder
	for r := 7; r >= 0; r-- {
		empty := 0
		flush := func() {
			if empty > 0 {
				b.WriteByte(byte('0' + empty))
			}
			empty = 0
		}
		for f := range 8 {
			x := p.at[f+8*r]
			if x == 0 {
				empty++
				continue
			}
			flush()
			b.WriteByte(x.Kind().Letter() | byte(x.Color())<<5)
		}
		flush()
		if r > 0 {
			b.WriteByte('/')
		}
	}
	side, rights, ep := "w", "", "-"
	if p.side == Black {
		side = "b"
	}
	for i, c := range "KQkq" {
		if p.castle>>i&1 != 0 {
			rights += string(c)
		}
	}
	if rights == "" {
		rights = "-"
	}
	if p.ep >= 0 {
		ep = SquareName(int(p.ep))
	}
	fmt.Fprintf(&b, " %s %s %s %d %d", side, rights, ep, p.half, p.full)
	return b.String()
}
