package bbs

import (
	"fmt"
	"log"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	invadersStep  = 100 * time.Millisecond
	invadersWidth = 60 // the field takes columns 1 to 60
	invadersCols  = 11
	invadersRows  = 5
	cannonStride  = 2
	mostBombs     = 3
)

type cell struct{ col, row int }

// invadersGame is the state of a game.
type invadersGame struct {
	rows     int // of the screen
	aliens   [invadersRows][invadersCols]bool
	left     int // column of the first alien
	top      int // row of the first alien
	dir      int
	wings    bool // the aliens' other shape
	march    int  // steps until the aliens move
	cannon   int  // column of its middle
	shot     *cell
	bombs    []cell
	bunkers  map[cell]int // what is left of the shelters: 3 to 1
	score    int
	lives    int
	wave     int
	hit      int // steps for which the wreck is shown
	ready    int // steps until the wave begins
	paused   bool
	over     bool
	auto     bool // the machine plays
	usedAuto bool // it has played in this game
}

func newInvaders(rows int) *invadersGame {
	g := &invadersGame{rows: rows, lives: 3, cannon: 30}
	g.nextWave()
	return g
}

func (g *invadersGame) cannonRow() int { return g.rows - 4 }
func (g *invadersGame) bunkerRow() int { return g.rows - 7 }

func (g *invadersGame) nextWave() {
	g.wave++
	for r := range g.aliens {
		for c := range g.aliens[r] {
			g.aliens[r][c] = true
		}
	}
	g.left, g.top, g.dir, g.march = 9, 2+min(g.wave-1, 3), 1, g.pace()
	g.shot, g.bombs = nil, nil
	g.ready = 30
	g.bunkers = map[cell]int{}
	for _, col := range []int{8, 21, 34, 47} {
		for i := range 10 {
			g.bunkers[cell{col + i%5, g.bunkerRow() + i/5}] = 3
		}
	}
}

func (g *invadersGame) alive() (n, first, last, low int) {
	first, low = invadersCols, -1
	for r := range g.aliens {
		for c, on := range g.aliens[r] {
			if on {
				n, first, last, low = n+1, min(first, c), max(last, c), r
			}
		}
	}
	return n, first, last, low
}

// pace is the number of steps between two moves of the aliens. The fewer are
// left the faster they come.
func (g *invadersGame) pace() int {
	n, _, _, _ := g.alive()
	return max(1, 2+n/9-(g.wave-1)/2)
}

// alienAt finds the alien that covers a position.
func (g *invadersGame) alienAt(q cell) (r, c int, ok bool) {
	dr, dc := q.row-g.top, q.col-g.left
	if dr < 0 || dc < 0 || dr%2 != 0 || dc%4 == 3 {
		return 0, 0, false
	}
	r, c = dr/2, dc/4
	return r, c, r < invadersRows && c < invadersCols && g.aliens[r][c]
}

func (g *invadersGame) fire() {
	if g.shot == nil && g.hit == 0 && g.ready == 0 {
		g.shot = &cell{g.cannon, g.cannonRow() - 1}
	}
}

func (g *invadersGame) steer(by int) {
	if g.hit == 0 {
		g.cannon = max(2, min(invadersWidth-1, g.cannon+by))
	}
}

// step advances the game by a tenth of a second.
func (g *invadersGame) step() {
	if g.paused || g.over {
		return
	}
	if g.hit > 0 {
		if g.hit--; g.hit == 0 {
			if g.lives == 0 {
				g.over = true
			}
			g.cannon = 30
		}
		return
	}
	if g.auto {
		g.play()
	}
	if g.ready > 0 {
		g.ready--
		return
	}
	g.flyShot()
	if n, _, _, _ := g.alive(); n == 0 {
		g.nextWave()
		return
	}
	g.flyBombs()
	if g.hit > 0 {
		return
	}
	if g.march--; g.march <= 0 {
		g.advance()
		g.march = g.pace()
	}
}

// flyShot moves the cannon's shot two rows.
func (g *invadersGame) flyShot() {
	for range 2 {
		if g.shot == nil {
			return
		}
		q := *g.shot
		if r, c, ok := g.alienAt(q); ok {
			g.aliens[r][c] = false
			g.score += [invadersRows]int{30, 20, 20, 10, 10}[r]
			g.shot = nil
			return
		}
		for i, b := range g.bombs {
			if b.col == q.col && abs(b.row-q.row) <= 1 {
				g.bombs = append(g.bombs[:i], g.bombs[i+1:]...)
				g.shot = nil
				return
			}
		}
		if g.damage(q) {
			g.shot = nil
			return
		}
		if g.shot.row--; g.shot.row < 1 {
			g.shot = nil
		}
	}
}

// damage wears away the shelter at a position.
func (g *invadersGame) damage(q cell) bool {
	if g.bunkers[q] == 0 {
		return false
	}
	if g.bunkers[q]--; g.bunkers[q] == 0 {
		delete(g.bunkers, q)
	}
	return true
}

func (g *invadersGame) flyBombs() {
	keep := g.bombs[:0]
	for _, b := range g.bombs {
		b.row++
		switch {
		case g.damage(b):
		case b.row >= g.cannonRow() && abs(b.col-g.cannon) <= 1:
			g.wreck()
			return
		case b.row <= g.cannonRow():
			keep = append(keep, b)
		}
	}
	g.bombs = keep
	if len(g.bombs) >= min(mostBombs, 1+g.wave) || rand.IntN(6) > 0 {
		return
	}
	// The lowest alien of a column drops it.
	c := rand.IntN(invadersCols)
	for r := invadersRows - 1; r >= 0; r-- {
		if g.aliens[r][c] {
			g.bombs = append(g.bombs, cell{g.left + 4*c + 1, g.top + 2*r + 1})
			return
		}
	}
}

func (g *invadersGame) wreck() {
	g.lives--
	g.hit = 15
	g.shot, g.bombs = nil, nil
}

// advance moves the aliens sideways, or down at the edge of the field.
func (g *invadersGame) advance() {
	g.wings = !g.wings
	_, first, last, low := g.alive()
	if g.left+4*first+g.dir < 1 || g.left+4*last+2+g.dir > invadersWidth {
		g.dir = -g.dir
		g.top++
	} else {
		g.left += g.dir
	}
	for q := range g.bunkers {
		if _, _, ok := g.alienAt(q); ok {
			delete(g.bunkers, q)
		}
	}
	if g.top+2*low >= g.cannonRow()-1 {
		// They have landed.
		g.lives, g.hit = 0, 15
	}
}

// play is the machine at the controls: it keeps clear of the bombs, and
// otherwise shoots where the nearest alien will be when the shot arrives.
func (g *invadersGame) play() {
	danger := func(col int) bool {
		for _, b := range g.bombs {
			if abs(b.col-col) <= 1 && g.cannonRow()-b.row <= 5 {
				return true
			}
		}
		return false
	}
	if danger(g.cannon) {
		for _, by := range []int{cannonStride, -cannonStride, 2 * cannonStride, -2 * cannonStride} {
			if to := g.cannon + by; to >= 2 && to < invadersWidth && !danger(to) {
				g.steer(min(cannonStride, max(-cannonStride, by)))
				return
			}
		}
	}
	best, aim := 1000, g.cannon
	for r := range g.aliens {
		for c, on := range g.aliens[r] {
			if !on {
				continue
			}
			flight := (g.cannonRow() - 1 - g.top - 2*r) / 2
			at := g.left + 4*c + 1 + g.dir*(flight/g.pace())
			if d := abs(at-g.cannon) - 3*r; d < best && at >= 2 && at < invadersWidth {
				best, aim = d, at
			}
		}
	}
	switch {
	case abs(aim-g.cannon) <= 1:
		g.fire()
	case danger(g.cannon+cannonStride) && aim > g.cannon, danger(g.cannon-cannonStride) && aim < g.cannon:
	case aim > g.cannon:
		g.steer(min(cannonStride, aim-g.cannon))
	default:
		g.steer(max(-cannonStride, aim-g.cannon))
	}
}

func (g *invadersGame) panel(s *Session, top []highScore) *Panel {
	p := s.panel()
	p.Text(0, 34, turquoise, "SPACE INVADERS")
	if g.auto {
		p.Text(-2, 49, yellow, "AI PLAYING")
	}
	shapes := [invadersRows]string{"<M>", "(A)", "(A)", `/X\`, `/X\`}
	if g.wings {
		shapes = [invadersRows]string{">M<", "|A|", "|A|", `\X/`, `\X/`}
	}
	for r := range g.aliens {
		for c, on := range g.aliens[r] {
			if on {
				p.Text(g.top+2*r, g.left+4*c, [invadersRows]Color{red, yellow, yellow, green, green}[r], shapes[r])
			}
		}
	}
	for q, n := range g.bunkers {
		p.Text(q.row, q.col, green, [4]string{"", ".", "+", "#"}[n])
	}
	for _, b := range g.bombs {
		p.Text(b.row, b.col, red, "+")
	}
	if g.shot != nil {
		p.Text(g.shot.row, g.shot.col, white, "|")
	}
	if row := g.cannonRow(); g.hit > 0 {
		p.Text(row, g.cannon-1, red, "*X*")
		p.Text(row-4, 26, red, "SHIP HIT!")
	} else {
		p.Text(row-1, g.cannon, turquoise, "|").Text(row, g.cannon-1, turquoise, `/#\`)
	}
	middle := func(row int, c Color, text string) {
		col := 1 + (invadersWidth-len(text))/2
		p.Text(row, col-1, c, " "+text+" ")
	}
	at := g.rows/2 - 1
	switch {
	case g.over:
		middle(at, red, "GAME OVER")
		if g.usedAuto {
			middle(at+1, yellow, fmt.Sprintf("AI Final Score: %d (not saved)", g.score))
		} else {
			middle(at+1, yellow, fmt.Sprintf("Final Score: %d", g.score))
		}
		middle(at+2, white, "Press ENTER to play again, F12 to exit")
	case g.paused:
		middle(at+1, white, "GAME PAUSED - Press F10 to resume")
	case g.ready > 0 && g.hit == 0:
		middle(at+1, yellow, fmt.Sprintf("WAVE %d - GET READY: %d", g.wave, (g.ready+9)/10))
	}
	p.Text(-3, 1, blue, strings.Repeat("-", invadersWidth))
	p.Text(-2, 3, green, fmt.Sprintf("Score: %-6d  Lives: %-2d  Wave: %-2d", g.score, g.lives, g.wave))
	p.Text(-1, 3, blue, "F1=Left F3=Right F2=Fire F5=AI ON/OFF F10=Pause F12=Exit")
	p.Text(3, 64, white, "HIGH SCORES")
	for i, h := range top[:min(len(top), 10)] {
		p.Text(5+i, 63, green, fmt.Sprintf("%-8s%5d", tn3270.Cut(h.Name, 8), h.Score))
	}
	return p.Cursor(-1, 40)
}

func (s *Session) invaders() {
	s.at("space_invaders")
	defer func() { s.saver = false }()
	user := s.User().Name
	top := highScores(invadersScores)
	g, saved := newInvaders(s.panel().Rows), false
	save := func() {
		if saved || g.usedAuto || g.score == 0 {
			return
		}
		saved = true
		list, err := saveHighScore(invadersScores, user, g.score)
		if err != nil {
			log.Printf("Invaders scores: %v", err)
		}
		top = list
	}
	defer save()
	clock := clockwork{step: invadersStep}
	for {
		if g.over {
			save()
		}
		s.saver = !g.over && !g.paused // no screensaver during the game
		r, tick := clock.wait(s, g.panel(s, top))
		if tick {
			g.step()
			continue
		}
		playing := !g.paused && !g.over
		switch r.Key {
		case tn3270.F1:
			if playing {
				g.steer(-cannonStride)
			}
		case tn3270.F3:
			if playing {
				g.steer(cannonStride)
			}
		case tn3270.F2:
			if playing {
				g.fire()
			}
		case tn3270.F5:
			if !g.over {
				g.auto = !g.auto
				g.usedAuto = true
			}
		case tn3270.F10:
			g.paused = !g.paused && !g.over
		case tn3270.KeyEnter:
			if g.over {
				g, saved = newInvaders(g.rows), false
			}
		case tn3270.F12:
			return
		}
	}
}
