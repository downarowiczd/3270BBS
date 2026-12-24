package bbs

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	checkersDepth = 6  // how many moves the computer looks ahead
	checkersQuiet = 80 // moves without a jump or a step of a man until it is a draw
)

// checkersStats is a user's line in the statistics file.
type checkersStats struct {
	Username string `json:"username"`
	Games    int    `json:"games"`
	Won      int    `json:"won"`
	Lost     int    `json:"lost"`
	Draw     int    `json:"draw"`
	Moves    int    `json:"moves"`
	Hints    int    `json:"hints"`
	Streak   int    `json:"streak"`
	Best     int    `json:"best"`
	Last     string `json:"last"`
}

func readCheckers() []checkersStats {
	data, err := os.ReadFile(checkersRecords)
	if err != nil {
		return nil
	}
	var list []checkersStats
	for in := bufio.NewScanner(bytes.NewReader(data)); in.Scan(); {
		var x checkersStats
		if json.Unmarshal(in.Bytes(), &x) == nil && x.Username != "" {
			list = append(list, x)
		}
	}
	return list
}

func checkersOf(user string) checkersStats {
	scoreLock.Lock()
	defer scoreLock.Unlock()
	for _, x := range readCheckers() {
		if strings.EqualFold(x.Username, user) {
			return x
		}
	}
	return checkersStats{Username: user}
}

// checkersGame is a game of a user against the computer.
type checkersGame struct {
	board    draughts
	picked   *square // the piece to move
	forced   bool    // it must go on jumping
	cursor   square
	moves    int
	hints    int
	quiet    int
	hint     string
	note     string
	bad      bool // the note is about a mistake
	last     *square
	over     string // how the game ended
	recorded bool
}

func newCheckersGame() *checkersGame {
	return &checkersGame{board: newDraughts(), cursor: square{5, 0}}
}

// record enters the game in the statistics. A game that was begun and left
// counts as lost.
func (g *checkersGame) record(user string, result int) {
	if g.recorded || g.moves == 0 {
		return
	}
	g.recorded = true
	scoreLock.Lock()
	defer scoreLock.Unlock()
	list := readCheckers()
	at := -1
	for i := range list {
		if strings.EqualFold(list[i].Username, user) {
			at = i
		}
	}
	if at < 0 {
		list = append(list, checkersStats{Username: user})
		at = len(list) - 1
	}
	x := &list[at]
	x.Games++
	x.Moves += g.moves
	x.Hints += g.hints
	x.Last = time.Now().UTC().Format(time.RFC3339)
	switch {
	case result > 0:
		x.Won++
		x.Streak++
		x.Best = max(x.Best, x.Streak)
	case result < 0:
		x.Lost++
		x.Streak = 0
	default:
		x.Draw++
		x.Streak = 0
	}
	var b bytes.Buffer
	for _, x := range list {
		line, _ := json.Marshal(x)
		b.Write(append(line, '\n'))
	}
	if err := replaceFile(checkersRecords, b.Bytes()); err != nil {
		log.Printf("Checkers statistics: %v", err)
	}
}

func (g *checkersGame) say(bad bool, format string, args ...any) {
	g.note, g.bad = fmt.Sprintf(format, args...), bad
}

// pick chooses the piece to move.
func (g *checkersGame) pick(q square, typed bool) bool {
	switch x := g.board.at(q); {
	case x == noPiece:
		g.say(true, "No piece at %s", q)
		return false
	case x < 0:
		g.say(true, "That's the computer's piece!")
		return false
	}
	if len(g.board.of(q, true)) == 0 {
		if m := g.board.steps(1); len(m) > 0 && m[0].jump {
			g.say(true, "You must jump! This piece can't jump.")
			return false
		}
		if len(g.board.of(q, false)) == 0 {
			g.say(true, "This piece has no valid moves")
			return false
		}
	}
	g.picked, g.cursor = &q, q
	if typed {
		g.say(false, "Selected %s. Type destination (e.g. B4)", q)
	} else {
		g.say(false, "Selected piece at %s. Press Enter on destination.", q)
	}
	return true
}

// move takes the picked piece to a square and lets the computer answer.
func (g *checkersGame) move(user string, to square) {
	from := *g.picked
	var m *step
	for _, x := range g.board.steps(1) {
		if x.from == from && x.to == to {
			m = &x
		}
	}
	if m == nil {
		must := g.board.steps(1)
		if len(must) > 0 && must[0].jump && abs(from.row-to.row) == 1 && abs(from.col-to.col) == 1 && g.board.at(to) == noPiece {
			g.say(true, "You must make a jump!")
		} else {
			g.say(true, "Invalid move from %s to %s", from, to)
		}
		return
	}
	crowned := g.board.at(from)
	more := g.board.make(*m)
	g.moves++
	g.cursor, g.last, g.hint = to, nil, ""
	g.quiet++
	if m.jump || crowned == man {
		g.quiet = 0
	}
	taken := ""
	if m.jump {
		taken = " - captured!"
	}
	g.say(false, "Moved %s to %s%s", from, to, taken)
	if more {
		g.picked, g.forced = &to, true
		g.note += " Multi-jump available!"
		return
	}
	g.picked, g.forced = nil, false
	if g.finished(user, -1) {
		return
	}
	answer := g.board.best(-1, checkersDepth)
	first, last := answer[0], answer[len(answer)-1]
	g.quiet++
	if first.jump || g.board.at(first.from) == -man {
		g.quiet = 0
	}
	g.board = g.board.after(answer)
	g.last = &last.to
	how := ""
	if first.jump {
		how = " (jump!)"
	}
	g.say(false, "Computer moved %s to %s%s", first.from, last.to, how)
	g.finished(user, 1)
}

func abs(n int) int { return max(n, -n) }

// finished ends the game if the side to move has lost, or nobody can win.
func (g *checkersGame) finished(user string, side int) bool {
	end := func(result int, text string) bool {
		g.over = text
		g.record(user, result)
		return true
	}
	if len(g.board.steps(side)) == 0 {
		n, _ := g.board.count(side)
		switch {
		case side < 0 && n == 0:
			return end(1, "You win! Computer has no pieces left.")
		case side < 0:
			return end(1, "You win! Computer has no valid moves.")
		case n == 0:
			return end(-1, "Computer wins! You have no pieces left.")
		}
		return end(-1, "Computer wins! You have no valid moves.")
	}
	if g.quiet >= checkersQuiet {
		return end(0, "Draw! No piece taken for a long time.")
	}
	return false
}

// advise makes the hint: where to look, not the move itself.
func (g *checkersGame) advise() string {
	move := g.board.best(1, checkersDepth)
	if g.forced {
		move = g.board.of(*g.picked, true)[:1]
	}
	if len(move) == 0 {
		return "No moves available!"
	}
	from := move[0].from
	switch {
	case move[0].jump && from.col < 4:
		return "A jump is available on the left side"
	case move[0].jump:
		return "A jump is available on the right side"
	case g.board.at(from) == king:
		return fmt.Sprintf("Your king at %s has good options", from)
	case move[0].to.row == 0:
		return "Look for pieces that can advance"
	}
	return fmt.Sprintf("Consider a piece on row %d", 8-from.row)
}

func (g *checkersGame) panel(s *Session, x checkersStats) *Panel {
	p := s.panel()
	p.Text(0, 1, white, "CHECKERS")
	if g.over == "" {
		p.Text(0, 13, white, "Your turn (White)")
	} else {
		p.Text(0, 13, yellow, "Game Over!")
	}
	p.Text(2, 4, turquoise, "  A   B   C   D   E   F   G   H")
	p.Text(3, 4, blue, "┌"+strings.Repeat("─", 31)+"┐").Text(19, 4, blue, "└"+strings.Repeat("─", 31)+"┘")
	for row := range 8 {
		y := 4 + 2*row
		if row > 0 {
			p.Text(y-1, 4, blue, strings.Repeat("│───", 8)+"│")
		}
		p.Text(y, 4, blue, strings.Repeat("│   ", 8)+"│").Text(y, 38, turquoise, fmt.Sprint(8-row))
		for col := range 8 {
			q := square{row, col}
			piece := g.board.at(q)
			c, face := white, "O"
			switch {
			case piece == noPiece && q == g.cursor && (row+col)%2 == 1:
				c, face = yellow, "."
			case piece == noPiece:
				continue
			case piece < 0:
				c = red
			}
			if piece == king || piece == -king {
				face = "K"
			}
			if g.last != nil && *g.last == q {
				c = green
			}
			if g.picked != nil && *g.picked == q {
				face += "*"
			}
			p.Text(y, 5+4*col, c, face)
		}
	}
	p.Text(20, 3, turquoise, "Move:").Text(20, 20, turquoise, "(e.g. A3 or A3-B4)")
	input(p, "checkersCmd", 20, 9, 10, "", green)
	if g.picked != nil && !g.forced {
		p.Text(21, 3, green, "F2 to abandon this move", reverse)
	}
	switch {
	case g.over != "":
		p.Text(22, 3, yellow, g.over+" Press Enter or F5 for a new game.")
	case g.hint != "":
		p.Text(22, 3, yellow, "Hint: "+g.hint)
	case g.bad:
		p.Text(22, 3, red, g.note)
	default:
		p.Text(22, 3, green, g.note)
	}
	p.Text(-1, 1, blue, "F3=Exit  F5=New Game  F10=Hint  Select piece and Enter, or input  A1-H8 to move")

	row := 2
	side := func(c Color, format string, args ...any) {
		p.Text(row, 47, c, fmt.Sprintf(format, args...))
		row++
	}
	side(turquoise, "-- Game Stats --")
	n, kings := g.board.count(1)
	side(white, "Your pieces: %2d", n)
	if kings > 0 {
		side(yellow, "(%d kings)", kings)
	}
	n, kings = g.board.count(-1)
	side(green, "Computer:    %2d", n)
	if kings > 0 {
		side(yellow, "(%d kings)", kings)
	}
	side(turquoise, "Moves: %d", g.moves)
	if g.hints > 0 {
		side(yellow, "Hints used: %d", g.hints)
	}
	row++
	side(turquoise, "-- Career Stats --")
	if x.Games == 0 {
		side(white, "No games played yet")
	} else {
		side(white, "W:%d L:%d D:%d", x.Won, x.Lost, x.Draw)
		side(green, "Win rate: %.0f%%", 100*float64(x.Won)/float64(x.Games))
		side(yellow, "Best streak: %d", x.Best)
	}
	return p.Cursor(4+2*g.cursor.row, 5+4*g.cursor.col)
}

var squares = regexp.MustCompile(`^\s*([A-H][1-8])(?:[\s,-]*([A-H][1-8]))?\s*$`)

func squareOf(s string) square { return square{int('8' - s[1]), int(s[0] - 'A')} }

func (s *Session) checkers() {
	s.at("checkers")
	user := s.User().Name
	g, stats := newCheckersGame(), checkersOf(user)
	defer func() { g.record(user, -1) }()
	for {
		r := s.Show(g.panel(s, stats))
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F5:
			g.record(user, -1)
			g, stats = newCheckersGame(), checkersOf(user)
		case tn3270.F2:
			if g.picked != nil && !g.forced {
				g.picked, g.hint = nil, ""
				g.say(false, "Move abandoned. Select another piece.")
			}
		case tn3270.F10:
			if g.over == "" {
				g.hints++
				g.hint = g.advise()
			}
		case tn3270.KeyEnter:
			if g.over != "" {
				g = newCheckersGame()
				continue
			}
			g.hint, g.note = "", ""
			text := strings.ToUpper(field(r, "checkersCmd"))
			if text != "" {
				m := squares.FindStringSubmatch(text)
				switch {
				case m == nil:
					g.say(true, "Invalid position: %s", text)
				case m[2] != "":
					from := squareOf(m[1])
					if g.forced && *g.picked != from {
						g.say(true, "You must make a jump!")
					} else if g.forced || g.pick(from, true) {
						g.move(user, squareOf(m[2]))
					}
				default:
					g.touch(user, squareOf(m[1]), true)
				}
			} else if q := (square{(r.Row - 4) / 2, (r.Col - 4) / 4}); r.Row >= 4 && r.Row%2 == 0 && r.Col >= 4 && q.on() {
				g.cursor = q
				g.touch(user, q, false)
			} else {
				g.say(true, "No player piece at the cursor")
			}
			if g.recorded {
				stats = checkersOf(user)
			}
		}
	}
}

// touch picks the piece on a square, or moves the picked piece there.
func (g *checkersGame) touch(user string, q square, typed bool) {
	if g.picked != nil && (g.forced || g.board.at(q) <= 0) {
		g.move(user, q)
		return
	}
	g.pick(q, typed)
}
