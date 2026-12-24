package bbs

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/chess"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// chessPicker is the move that the user puts together on the board.
type chessPicker struct {
	from  int // the picked square, or -1
	move  *chess.Move
	promo string

	msg     string
	color   Color
	r, c    int // the cursor
	flipped bool
}

func newChessPicker(side chess.Color) chessPicker {
	k := chessPicker{from: -1, flipped: side == chess.Black, color: blue}
	k.r, k.c = 20, 8
	return k
}

func (k *chessPicker) say(c Color, format string, args ...any) {
	k.msg, k.color = fmt.Sprintf(format, args...), c
}

// place is where a square is on the screen.
func (k *chessPicker) place(sq int) (row, col int) {
	f, r := sq&7, 7-sq>>3
	if k.flipped {
		f, r = 7-f, 7-r
	}
	return 4 + 2*r, 6 + 4*f
}

// square is the square at a place of the screen, or -1.
func (k *chessPicker) square(row, col int) int {
	if row < 4 || row > 18 || row%2 != 0 || col < 5 || col > 35 {
		return -1
	}
	f, r := (col-5)/4, 7-(row-4)/2
	if k.flipped {
		f, r = 7-f, 7-r
	}
	return f + 8*r
}

// chessLook tells how the board is drawn.
type chessLook struct {
	last  *chess.Move // the move made last
	hint  *chess.Move
	empty bool
}

// board draws the board and what the user has picked.
func (k *chessPicker) board(p *Panel, g *chess.Game, look chessLook) {
	files := "A   B   C   D   E   F   G   H"
	if k.flipped {
		files = "H   G   F   E   D   C   B   A"
	}
	p.Text(2, 6, blue, files)
	p.Text(3, 4, blue, "┌"+strings.Repeat("─", 31)+"┐").Text(19, 4, blue, "└"+strings.Repeat("─", 31)+"┘")
	for i := range 8 {
		n := 8 - i
		if k.flipped {
			n = i + 1
		}
		if i > 0 {
			p.Text(3+2*i, 4, blue, strings.Repeat("│───", 8)+"│")
		}
		p.Text(4+2*i, 4, blue, strings.Repeat("│   ", 8)+"│").Text(4+2*i, 1, blue, fmt.Sprint(n))
	}
	if g == nil {
		return
	}
	targets := map[int]bool{}
	if k.from >= 0 {
		for _, m := range g.Legal() {
			if int(m.From) == k.from && (k.move == nil || m.To == k.move.To) {
				targets[int(m.To)] = true
			}
		}
	} else if look.hint != nil {
		targets[int(look.hint.To)] = true
	}
	for sq := range 64 {
		row, col := k.place(sq)
		x := g.At(sq)
		if x == 0 {
			if targets[sq] {
				p.Text(row, col, yellow, ".")
			}
			continue
		}
		c := white
		if x.Color() == chess.Black {
			c = turquoise
		}
		switch {
		case targets[sq]:
			c = yellow
		case x.Kind() == chess.King && x.Color() == g.Side() && g.InCheck():
			c = red
		case look.last != nil && int(look.last.To) == sq:
			c = pink
		}
		p.Text(row, col, c, string(x.Kind().Letter()))
		if sq == k.from || k.from < 0 && look.hint != nil && int(look.hint.From) == sq {
			p.Text(row, col+1, yellow, "*")
		}
	}
}

// entry draws the line for typed moves and the message below it.
func (k *chessPicker) entry(p *Panel, note, legend string) {
	text := ""
	if k.move != nil {
		text = k.move.UCI()
	} else if k.from >= 0 {
		text = chess.SquareName(k.from)
	}
	p.Text(-4, 1, white, "Move:").Text(-4, 19, white, "Promote:").Text(-4, 33, blue, "Q/R/B/N    Move: SAN e4 Nf3 O-O, or UCI e2e4")
	in := input(p, "chessMove", -4, 8, 8, text, green)
	if text != "" {
		in.Attr = tn3270.Attr{Color: red, HL: blink}
	}
	input(p, "chessPromo", -4, 29, 1, k.promo, green)
	p.Text(-3, 1, k.color, tn3270.Cut(k.msg, p.Cols-2))
	p.Text(-2, 1, yellow, tn3270.Cut(note, p.Cols-2))
	keys(p, blue, legend)
	row := k.r
	if row == 20 {
		row = p.Rows - 4
	}
	p.Cursor(row, k.c)
}

func (k *chessPicker) cancel() bool {
	had := k.from >= 0
	k.from, k.move = -1, nil
	return had
}

func (k *chessPicker) propose(g *chess.Game, m chess.Move) {
	k.from, k.move = int(m.From), &m
	x := g.At(k.from).Kind()
	letter := ""
	if x != chess.Pawn {
		letter = string(x.Letter())
	}
	from, to := chess.SquareName(int(m.From)), chess.SquareName(int(m.To))
	if m.Promo != chess.None {
		k.promo = string(m.Promo.Letter())
		k.say(blue, "Move %s-%s=%s (%s): Promote Q/R/B/N, F9=Confirm F12=Cancel", from, to, k.promo, g.Name(m))
		return
	}
	k.say(blue, "Move %s%s-%s (%s): F9=Confirm F12=Cancel", letter, from, to, g.Name(m))
}

// promotion is the piece named in the Promote field.
func (k *chessPicker) promotion() chess.Kind {
	switch k.promo {
	case "N":
		return chess.Knight
	case "B":
		return chess.Bishop
	case "R":
		return chess.Rook
	}
	return chess.Queen
}

func (k *chessPicker) pick(g *chess.Game, from, to int) {
	m, err := g.Pick(from, to, chess.None)
	if err == nil && m.Promo != chess.None {
		m, err = g.Pick(from, to, k.promotion())
	}
	if err != nil {
		k.say(red, "%v", err)
		return
	}
	k.propose(g, m)
}

// at handles F10: the first square is the piece, the second one its target.
func (k *chessPicker) at(g *chess.Game, side chess.Color, row, col int) {
	sq := k.square(row, col)
	k.r, k.c = row, col
	switch {
	case sq < 0:
		k.say(red, "Put the cursor on a square of the board, then F10")
	case sq == k.from:
		k.cancel()
		k.say(blue, "Selection cancelled")
	case g.At(sq) != 0 && g.At(sq).Color() == side:
		can := false
		for _, m := range g.Legal() {
			can = can || int(m.From) == sq
		}
		name := g.At(sq).Kind().String() + " " + chess.SquareName(sq)
		if !can {
			k.say(red, "%s cannot move", name)
			return
		}
		k.from, k.move = sq, nil
		k.say(blue, "Selected %s: cursor on its target and F10", name)
	case k.from >= 0:
		k.pick(g, k.from, sq)
	default:
		k.say(red, "That is not your piece")
	}
}

// typed handles ENTER with a move in the field.
func (k *chessPicker) typed(g *chess.Game, text string) {
	if k.move != nil && strings.EqualFold(text, k.move.UCI()) {
		k.pick(g, int(k.move.From), int(k.move.To)) // the promotion may be another one
		return
	}
	if k.from >= 0 && strings.EqualFold(text, chess.SquareName(k.from)) {
		return
	}
	k.cancel()
	k.r, k.c = 20, 8
	if text == "" {
		k.msg = ""
		return
	}
	m, err := g.Parse(text)
	if err != nil {
		k.say(red, "%v", err)
		return
	}
	if m.Promo != chess.None && !strings.ContainsAny(text[len(text)-1:], "QRBNqrbn") {
		m, _ = g.Pick(int(m.From), int(m.To), k.promotion())
	}
	k.propose(g, m)
}

// read takes over what the user has typed besides the move.
func (k *chessPicker) read(r Response) {
	if v, ok := r.Values["chessPromo"]; ok {
		k.promo = strings.ToUpper(strings.Trim(v, " _"))
	}
	if r.Row > 0 {
		k.r, k.c = r.Row, r.Col
		if r.Row > 19 {
			k.r = 20
		}
	}
}

// confirm returns the move that F9 plays.
func (k *chessPicker) confirm(g *chess.Game) (chess.Move, bool) {
	if k.move == nil {
		k.say(red, "Nothing to confirm: select a piece with F10 first")
		return chess.Move{}, false
	}
	m, err := g.Pick(int(k.move.From), int(k.move.To), k.move.Promo)
	if err == nil && m.Promo != chess.None {
		m, err = g.Pick(int(m.From), int(m.To), k.promotion())
	}
	k.cancel()
	k.promo = ""
	k.r, k.c = 20, 8
	if err != nil {
		k.say(red, "%v", err)
		return m, false
	}
	return m, true
}

// heading writes a heading of the column beside the board.
func chessHeading(p *Panel, row int, s string) { p.Text(row, 40, blue, "-- "+s+" --") }

func chessLabel(p *Panel, row int, label, value string, c Color) {
	p.Text(row, 40, white, label).Text(row, 51, c, tn3270.Cut(value, 28))
}

// chessMoves lists the moves of a game from a row on, the last ones when
// there are too many.
func chessMoves(p *Panel, row int, head string, names []string, n int, side chess.Color) {
	chessHeading(p, row, head)
	if len(names) == 0 {
		p.Text(row+1, 40, blue, "No moves yet")
		return
	}
	type pair struct{ no, white, black string }
	var rows []pair
	last := len(names) - 1
	lastWhite := (last%2 == 0) == (side == chess.White)
	for i, m := range names {
		white := (i%2 == 0) == (side == chess.White)
		if white || i == 0 {
			rows = append(rows, pair{no: fmt.Sprintf("%d.", n+len(rows))})
		}
		if white {
			rows[len(rows)-1].white = m
		} else {
			if i == 0 {
				rows[0].white = "..."
			}
			rows[len(rows)-1].black = m
		}
	}
	size := p.Rows - 6 - row
	if len(rows) > size {
		rows = rows[len(rows)-size:]
	}
	for i, x := range rows {
		cw, cb := white, turquoise
		if i == len(rows)-1 {
			if lastWhite {
				cw = pink
			} else {
				cb = pink
			}
		}
		p.Text(row+1+i, 40, blue, fmt.Sprintf("%3s", x.no)).Text(row+1+i, 44, cw, x.white).Text(row+1+i, 50, cb, x.black)
	}
}

// chessHint is a search for a hint, which runs beside the screen.
type chessHint struct {
	mu   sync.Mutex
	done chan struct{}
	stop context.CancelFunc
	move *chess.Move
	name string
}

func startChessHint(g *chess.Game, d time.Duration, find func(context.Context, *chess.Game) (chess.Move, bool)) *chessHint {
	ctx, stop := context.WithTimeout(context.Background(), d+20*time.Second)
	h := &chessHint{done: make(chan struct{}), stop: stop}
	g = g.Clone()
	go func() {
		defer close(h.done)
		m, ok := find(ctx, g)
		if !ok {
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.move, h.name = &m, g.Name(m)
	}()
	return h
}

// view is the line that tells about the hint, and the move once it is found.
func (h *chessHint) view() (string, *chess.Move) {
	if h == nil {
		return "", nil
	}
	select {
	case <-h.done:
	default:
		return "Thinking about a hint...", nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.move == nil {
		return "Engine busy, try F2 again", nil
	}
	return fmt.Sprintf("Hint: %s (%s-%s)", h.name, chess.SquareName(int(h.move.From)), chess.SquareName(int(h.move.To))), h.move
}

// wake is closed when the hint is there; nil when nobody waits for one.
func (h *chessHint) wake() <-chan struct{} {
	if h != nil {
		select {
		case <-h.done:
		default:
			return h.done
		}
	}
	return nil
}

func (h *chessHint) cancel() {
	if h != nil {
		h.stop()
	}
}

// chessHelp shows help over the board until a key is pressed.
func (s *Session) chessHelp(p *Panel, w int, head string, lines ...string) {
	q := p.Clone()
	q.Inputs = nil
	row, col := 1, 3
	put := func(r int, text string) { q.Text(r, col-1, blue, " "+tn3270.Fit(text, w)+" ") }
	put(row, "+- "+head+" "+strings.Repeat("-", w-5-len(head))+"+")
	for i, l := range lines {
		put(row+1+i, "| "+tn3270.Fit(l, w-4)+" |")
		q.Text(row+1+i, col+2, white, tn3270.Fit(l, w-4))
	}
	put(row+1+len(lines), "+"+strings.Repeat("-", w-2)+"+")
	s.Show(q.Cursor(row, col))
}
