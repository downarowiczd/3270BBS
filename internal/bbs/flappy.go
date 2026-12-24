package bbs

import (
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	flappyStep   = 50 * time.Millisecond
	flappyBird   = 5   // column of the bird, which is three wide
	flappyFlap   = -60 // speed of a wing beat, in hundredths of a row
	flappyFall   = 6   // gravity
	flappyDive   = 60  // the fastest fall
	flappyLives  = 3
	flappyLevels = 5 // pipes to the next level
)

// flappyPipe is a pair of pipes with a gap between them.
type flappyPipe struct {
	x        int // left column, in hundredths
	gap      int // first free row
	size     int // rows of the gap
	scored   bool
	straight bool // the bird was in the middle of the gap all the way
}

func (p *flappyPipe) col() int { return floorDiv(p.x, 100) }

func floorDiv(a, b int) int {
	if a < 0 {
		return -((-a + b - 1) / b)
	}
	return a / b
}

// house is a building of the city in the background.
type house struct {
	width, height int
	color         Color
}

type flappyGame struct {
	rows, cols int
	y, v       int // height and speed of the bird, in hundredths of a row
	pipes      []flappyPipe
	city       []house
	cityAt     int // columns, in hundredths, that the first house has moved out
	ground     int
	birds      []cell
	birdStep   int
	score      int
	best       int
	cleared    int
	lives      int
	started    bool
	paused     bool
	over       bool
	crash      int // steps for which the wreck is shown
	hover      int // steps for which the bird stays up after a crash
	flash      string
	flashFor   int
	record     bool // a new best of the user
	auto       bool
	usedAuto   bool
	steps      int
}

func newFlappy(rows, cols, best int) *flappyGame {
	g := &flappyGame{rows: rows, cols: cols, lives: flappyLives, best: best}
	g.y = 100 * (g.floor() / 2)
	g.fillCity()
	return g
}

func (g *flappyGame) floor() int { return g.rows - 4 } // the lowest row of the air
func (g *flappyGame) level() int { return 1 + g.cleared/flappyLevels }
func (g *flappyGame) row() int   { return (g.y + 50) / 100 }

// speed is how far the pipes move in a step, in hundredths of a column.
func (g *flappyGame) speed() int { return min(120, 70+5*g.level()) }

func (g *flappyGame) flap() {
	switch {
	case g.over || g.paused || g.crash > 0:
	default:
		g.started, g.hover = true, 0
		g.v = flappyFlap
	}
}

func (g *flappyGame) announce(text string) { g.flash, g.flashFor = text, 20 }

// step advances the game by a twentieth of a second.
func (g *flappyGame) step() {
	if g.paused || g.over {
		return
	}
	g.steps++
	if g.crash > 0 {
		if g.crash--; g.crash == 0 {
			g.respawn()
		}
		return
	}
	g.scenery()
	if !g.started {
		g.y = 100*(g.floor()/2) + 100*(g.steps/10%2)
		return
	}
	if g.flashFor > 0 {
		g.flashFor--
	}
	if g.auto && g.wantsFlap() {
		g.flap()
	}
	if g.hover > 0 {
		g.hover--
	} else {
		g.y += g.v
		g.v = min(flappyDive, g.v+flappyFall)
	}
	if g.y < 100 {
		g.y, g.v = 100, max(0, g.v)
	}
	g.course()
	if g.row() > g.floor() || g.hits() {
		g.y = min(g.y, 100*g.floor())
		g.lives--
		g.over = g.lives == 0
		g.crash = 30
	}
}

// course moves the pipes and counts those the bird has passed.
func (g *flappyGame) course() {
	level := g.level()
	for i := range g.pipes {
		p := &g.pipes[i]
		p.x -= g.speed()
		if col := p.col(); !p.scored && col+2 >= flappyBird && col <= flappyBird+2 {
			p.straight = p.straight && abs(g.row()-(p.gap+p.size/2)) <= 1
		}
		if !p.scored && p.col()+2 < flappyBird {
			p.scored = true
			g.score++
			g.cleared++
			if p.straight {
				g.score++
				g.announce("PERFECT +1")
			}
		}
	}
	if g.level() > level {
		g.announce("SPEED UP!")
	}
	if !g.usedAuto && g.score > g.best {
		g.best, g.record = g.score, true
	}
	if len(g.pipes) > 0 && g.pipes[0].col() < -3 {
		g.pipes = g.pipes[1:]
	}
	if n := len(g.pipes); n == 0 {
		g.add(100 * g.cols)
	} else if next := g.pipes[n-1].x + 2600; next <= 100*g.cols {
		g.add(next)
	}
}

// add puts a pair of pipes on the course. The gap is within reach of the last.
func (g *flappyGame) add(x int) {
	size := max(6, 7-(g.level()-1)/5)
	lowest := g.floor() - size - 1
	gap := 3 + rand.IntN(lowest-3)
	if n := len(g.pipes); n > 0 {
		// The bird can sink only so far between two pairs of pipes.
		last, steps := g.pipes[n-1].gap, 1900/g.speed()
		gap = min(last+min(8, steps*3/5-5), max(last-8, gap))
	}
	g.pipes = append(g.pipes, flappyPipe{x: x, gap: gap, size: size, straight: true})
}

func (g *flappyGame) hits() bool {
	row := g.row()
	for _, p := range g.pipes {
		if c := p.col(); c <= flappyBird+2 && c+2 >= flappyBird && (row < p.gap || row >= p.gap+p.size) {
			return true
		}
	}
	return false
}

// respawn sets the course back, so that the bird has room, and lets it hover.
func (g *flappyGame) respawn() {
	g.pipes = slices.DeleteFunc(g.pipes, func(p flappyPipe) bool { return p.scored })
	if len(g.pipes) > 0 {
		if back := 3000 - g.pipes[0].x; back > 0 {
			for i := range g.pipes {
				g.pipes[i].x += back
				g.pipes[i].straight = true
			}
		}
		g.y = 100 * (g.pipes[0].gap + g.pipes[0].size/2)
	} else {
		g.y = 100 * (g.floor() / 2)
	}
	g.v, g.hover = 0, 30
}

// wantsFlap is the machine at the controls. It does what the habit says unless
// that ends in a crash soon and the opposite does not.
func (g *flappyGame) wantsFlap() bool {
	if g.hover > 0 {
		return g.hover == 1
	}
	flap := g.habit(g.y, g.v, 0)
	return flap == (g.foresee(flap) >= g.foresee(!flap))
}

// habit beats the wings just before the bird would sink out of the gap ahead.
// The pipes are taken as they will be after some more steps.
func (g *flappyGame) habit(y, v, steps int) bool {
	target := 100 * (g.floor() / 2)
	for _, p := range g.pipes {
		if floorDiv(p.x-steps*g.speed(), 100)+2 >= flappyBird {
			target = 100 * (p.gap + p.size - 1)
			break
		}
	}
	return v >= 0 && y+v >= target
}

// foresee counts the steps until a crash, up to a limit, when the bird beats
// its wings now, or does not, and then follows the habit.
func (g *flappyGame) foresee(flap bool) int {
	const limit = 60
	y, v := g.y, g.v
	for n := range limit {
		if flap {
			v = flappyFlap
		}
		y, v = y+v, min(flappyDive, v+flappyFall)
		if y < 100 {
			y, v = 100, max(0, v)
		}
		row := (y + 50) / 100
		if row > g.floor() {
			return n
		}
		for _, p := range g.pipes {
			if c := floorDiv(p.x-(n+1)*g.speed(), 100); c <= flappyBird+2 && c+2 >= flappyBird && (row < p.gap || row >= p.gap+p.size) {
				return n
			}
		}
		flap = g.habit(y, v, n+1)
	}
	return limit
}

// scenery moves the city, the ground and the other birds.
func (g *flappyGame) scenery() {
	if g.started {
		g.ground += g.speed()
	}
	g.cityAt += 25
	if g.cityAt >= 100*g.city[0].width {
		g.cityAt -= 100 * g.city[0].width
		g.city = g.city[1:]
	}
	g.fillCity()
	if g.birdStep++; g.birdStep%4 == 0 {
		for i := range g.birds {
			g.birds[i].col--
		}
		g.birds = slices.DeleteFunc(g.birds, func(b cell) bool { return b.col < -2 })
		if len(g.birds) < 3 && rand.IntN(20) == 0 {
			g.birds = append(g.birds, cell{g.cols, 2 + rand.IntN(g.floor()-3)})
		}
	}
}

func (g *flappyGame) fillCity() {
	width := 0
	for _, h := range g.city {
		width += h.width
	}
	hues := []Color{turquoise, red, blue}
	for width < g.cols+20 {
		h := house{2 + rand.IntN(9), 1 + rand.IntN(5), hues[rand.IntN(3)]}
		if n := len(g.city); n > 0 && (g.city[n-1].height == h.height || g.city[n-1].color == h.color) {
			continue
		}
		g.city = append(g.city, h)
		width += h.width
	}
}

func (g *flappyGame) panel(s *Session, top []highScore, cpu float64, fps int) *Panel {
	p := s.panel()
	bottom := g.floor()
	put := func(row, col int, c Color, text string) {
		for i, r := range text {
			if x := col + i; x >= 1 && x < g.cols {
				p.Text(row, x, c, string(r))
			}
		}
	}
	col := 1 - g.cityAt/100
	for _, h := range g.city {
		for row := bottom - h.height; row < bottom; row++ {
			brick := ":"
			if row == bottom-h.height {
				brick = "-"
			}
			put(row, col, h.color, strings.Repeat(brick, h.width))
		}
		col += h.width
	}
	wing := []string{"-.-", `\./`}[g.steps/6%2]
	for _, b := range g.birds {
		put(b.row, b.col, blue, wing)
	}
	for _, x := range g.pipes {
		for row := 1; row <= bottom; row++ {
			switch {
			case row == x.gap-1 || row == x.gap+x.size:
				put(row, x.col(), green, "===")
			case row < x.gap || row > x.gap+x.size:
				put(row, x.col(), green, "|#|")
			}
		}
	}
	if g.crash > 0 || g.over {
		put(g.row(), flappyBird, red, "*X*")
	} else {
		body := `\o`
		if g.v > 0 && g.started {
			body = "/o"
		}
		put(g.row(), flappyBird, white, body)
		put(g.row(), flappyBird+2, turquoise, ">")
	}

	p.Text(0, 1, green, fmt.Sprintf("CPU %3.0f", cpu)).Text(0, 9, green, fmt.Sprintf("FPS %2d", fps))
	p.Text(0, 16, turquoise, "FLAPPY 3270")
	p.Text(0, 28, yellow, fmt.Sprintf("SCORE %4d  BEST %5d  LVL %d", g.score, g.best, g.level()))
	p.Text(0, 59, green, fmt.Sprintf("LIVES %d", g.lives))
	if g.auto {
		p.Text(0, 67, pink, "AI PLAYING")
	}
	middle := func(row int, c Color, text string) { p.Center(row, c, " "+text+" ") }
	at := g.rows/2 - 6
	switch {
	case g.over:
		middle(at+3, red, "GAME OVER")
		if g.usedAuto {
			middle(at+4, yellow, fmt.Sprintf("AI run - %d pipes (not saved)", g.cleared))
		} else {
			middle(at+4, yellow, fmt.Sprintf("Pipes cleared: %d", g.cleared))
			if g.record {
				middle(at+5, green, "NEW PERSONAL BEST!")
			}
		}
		middle(at+6, white, "Press ENTER to play again, F12 to exit")
	case g.paused:
		middle(at+1, white, "GAME PAUSED - press F10 to resume")
	case !g.started:
		middle(at, yellow, "GET READY")
		middle(at+1, white, "Press ENTER to flap and start")
		middle(at+2, turquoise, "F5 = AI autopilot (score not saved)")
	case g.crash > 0:
		middle(at+4, red, fmt.Sprintf("CRASH! %d LIVES LEFT", g.lives))
	case g.flashFor > 0:
		p.Text(2, 35, pink, g.flash)
	}
	ground := "====+"
	n := g.ground / 100 % len(ground)
	put(-3+g.rows, 1, yellow, strings.Repeat(ground, g.cols/len(ground)+2)[n:n+g.cols-1])
	if len(top) == 0 {
		p.Text(-2, 1, blue, "TOP5 (no scores yet - be the first)")
	} else {
		p.Text(-2, 1, blue, "TOP5")
		for i, h := range top[:min(len(top), 5)] {
			mark := "."
			if strings.EqualFold(h.Name, s.User().Name) {
				mark = ">"
			}
			p.Text(-2, 6+14*i, []Color{yellow, white, pink, turquoise, turquoise}[i], fmt.Sprintf("%d%s%-6s%5d", i+1, mark, tn3270.Cut(h.Name, 6), h.Score))
		}
	}
	p.Text(-1, 1, blue, "ENTER=Flap  F5=AI  F10=Pause  F12=Exit  F23/F24=Session")
	return p.Cursor(-1, 60)
}

func (s *Session) flappy() {
	s.at("flappy_bird")
	defer func() { s.saver = false }()
	user := s.User().Name
	top := highScores(flappyScores)
	screen := s.panel()
	fresh := func() *flappyGame { return newFlappy(screen.Rows, screen.Cols, bestScore(top, user)) }
	g, saved := fresh(), false
	save := func() {
		if saved || g.usedAuto || g.score == 0 {
			return
		}
		saved = true
		list, err := saveHighScore(flappyScores, user, g.score)
		if err != nil {
			log.Printf("Flappy Bird scores: %v", err)
		}
		top = list
	}
	defer save()
	clock := clockwork{step: flappyStep}
	fps, frames, since := 0, 0, time.Now()
	cpu := s.srv.perf.read().m[cpuLoad].now
	for {
		if g.over {
			save()
		}
		if d := time.Since(since); d >= time.Second {
			fps, frames, since = int(float64(frames)/d.Seconds()+0.5), 0, time.Now()
			cpu = s.srv.perf.read().m[cpuLoad].now
		}
		s.saver = g.started && !g.over && !g.paused // no screensaver during the game
		r, tick := clock.wait(s, g.panel(s, top, cpu, fps))
		if tick {
			frames++
			g.step()
			continue
		}
		switch r.Key {
		case tn3270.KeyEnter:
			if g.over {
				g, saved = fresh(), false
			} else {
				g.flap()
			}
		case tn3270.F5:
			if !g.over {
				g.auto = !g.auto
				g.usedAuto, g.started = true, true
			}
		case tn3270.F10:
			g.paused = !g.paused && g.started && !g.over
		case tn3270.F12:
			return
		}
	}
}
