package chess

import (
	"errors"
	"strings"
)

// san names a legal move the way players write it: Nf3, exd5, O-O, e8=Q+.
func (p *position) san(m Move) string {
	x, from, to := p.at[m.From].Kind(), int(m.From), int(m.To)
	var b strings.Builder
	takes := p.at[to] != 0 || x == Pawn && fileOf(from) != fileOf(to)
	switch {
	case x == King && to-from == 2:
		b.WriteString("O-O")
	case x == King && from-to == 2:
		b.WriteString("O-O-O")
	case x == Pawn:
		if takes {
			b.WriteByte(byte('a' + fileOf(from)))
		}
	default:
		b.WriteByte(x.Letter())
		other, sameFile, sameRank := false, false, false
		for _, o := range p.legal() {
			if o.To == m.To && o.From != m.From && p.at[o.From].Kind() == x {
				other = true
				sameFile = sameFile || fileOf(int(o.From)) == fileOf(from)
				sameRank = sameRank || rankOf(int(o.From)) == rankOf(from)
			}
		}
		name := SquareName(from)
		switch {
		case other && !sameFile:
			b.WriteByte(name[0])
		case other && !sameRank:
			b.WriteByte(name[1])
		case other:
			b.WriteString(name)
		}
	}
	if b.Len() == 0 || b.String()[0] != 'O' {
		if takes {
			b.WriteByte('x')
		}
		b.WriteString(SquareName(to))
	}
	if m.Promo != None {
		b.WriteString("=" + string(m.Promo.Letter()))
	}
	q := *p
	q.play(m)
	if q.inCheck() {
		if len(q.legal()) == 0 {
			b.WriteByte('#')
		} else {
			b.WriteByte('+')
		}
	}
	return b.String()
}

var errNoMove = errors.New("Not a move (try e4, Nf3, O-O or e2e4)")

// parse reads a move as SAN or as two squares.
func (p *position) parse(s string) (Move, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "+#!?")
	legal := p.legal()
	low := strings.ToLower(strings.ReplaceAll(s, "-", ""))
	if plain := strings.ReplaceAll(s, "-", ""); (len(low) == 4 || len(low) == 5) && (plain == low || plain == strings.ToUpper(low)) {
		from, ok1 := parseSquare(low[:2])
		to, ok2 := parseSquare(low[2:4])
		promo := None
		if len(low) == 5 {
			promo = Kind(max(strings.IndexByte(letters, low[4]&^0x20), 0))
		}
		if ok1 && ok2 && (len(low) == 4 || promo != None) {
			return p.pick(legal, from, to, promo)
		}
	}
	if c := strings.ReplaceAll(low, "0", "o"); c == "oo" || c == "ooo" {
		from := p.king(p.side)
		to := from + 2
		if c == "ooo" {
			to = from - 2
		}
		if m, err := p.pick(legal, from, to, None); err == nil && p.at[from].Kind() == King {
			return m, nil
		}
		return Move{}, errors.New("You cannot castle there now")
	}
	kind, promo := Pawn, None
	text := strings.NewReplacer("x", "", ":", "", "-", "").Replace(s)
	if text != "" && strings.IndexByte(letters[1:], text[0]) >= 0 {
		kind, text = Kind(strings.IndexByte(letters, text[0])), text[1:]
	}
	if n := len(text); n > 2 && kind == Pawn {
		if k := strings.IndexByte("NBRQ", text[n-1]&^0x20); k >= 0 && text[n-1] != 'b' {
			promo, text = Kind(k)+Knight, strings.TrimSuffix(text[:n-1], "=")
		}
	}
	if len(text) < 2 || len(text) > 4 {
		return Move{}, errNoMove
	}
	to, ok := parseSquare(text[len(text)-2:])
	if !ok {
		return Move{}, errNoMove
	}
	file, rank := -1, -1
	for _, c := range text[:len(text)-2] {
		switch {
		case c >= 'a' && c <= 'h':
			file = int(c - 'a')
		case c >= '1' && c <= '8':
			rank = int(c - '1')
		default:
			return Move{}, errNoMove
		}
	}
	found := Move{}
	n := 0
	for _, m := range legal {
		from := int(m.From)
		want := promo
		if want == None && m.Promo != None {
			want = Queen
		}
		if int(m.To) == to && p.at[from].Kind() == kind && m.Promo == want && (file < 0 || fileOf(from) == file) && (rank < 0 || rankOf(from) == rank) {
			found = m
			n++
		}
	}
	switch n {
	case 0:
		return Move{}, errors.New(s + " is not possible here")
	case 1:
		return found, nil
	}
	return Move{}, errors.New(s + " is ambiguous: say which piece, like " + p.san(found))
}

func (p *position) pick(legal []Move, from, to int, promo Kind) (Move, error) {
	for _, m := range legal {
		if int(m.From) == from && int(m.To) == to && (m.Promo == promo || promo == None && m.Promo == Queen) {
			return m, nil
		}
	}
	x := p.at[from]
	if x == 0 {
		return Move{}, errors.New("No piece on " + SquareName(from))
	}
	return Move{}, errors.New(x.Kind().String() + " " + SquareName(from) + " cannot move to " + SquareName(to))
}
