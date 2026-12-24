package bbs

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/chess"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const fenWidth = 61 // of the first field for the position

// chessRun is one search of the solver.
type chessRun struct {
	stop   context.CancelFunc
	done   chan struct{}
	watch  *chess.Progress
	begin  time.Time
	proven bool // by trying everything, not by the engine
	result chess.Result
	halted bool
}

func startChessRun(g *chess.Game, limit time.Duration, goal int) *chessRun {
	ctx, stop := context.WithCancel(context.Background())
	r := &chessRun{stop: stop, done: make(chan struct{}), watch: &chess.Progress{}, begin: time.Now()}
	go func() {
		defer close(r.done)
		if line := g.Mate(3, chessTries); line != nil {
			r.proven = true
			r.result = chess.Result{Move: line[0], Found: true, Info: chess.Info{Mate: (len(line) + 1) / 2, Line: line, Took: time.Since(r.begin)}}
			return
		}
		r.result = chess.Search(ctx, chess.Request{Game: g, Time: limit, Full: true, Goal: goal, Watch: r.watch})
	}()
	return r
}

func (r *chessRun) running() bool {
	if r == nil {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// numbered writes a line of moves with their numbers: 1. Ra6 bxa6 2. b7#
func numbered(g *chess.Game, names []string) string {
	n, side := g.First()
	n += (g.Plies() + int(side)) / 2
	var b strings.Builder
	for i, m := range names {
		c := side
		if (g.Plies()+i)%2 == 1 {
			c = side.Other()
		}
		if c == chess.White {
			fmt.Fprintf(&b, "%d. ", n)
		} else {
			if i == 0 {
				fmt.Fprintf(&b, "%d... ", n)
			}
			n++
		}
		b.WriteString(m + " ")
	}
	return strings.TrimSpace(b.String())
}

// chessSolver lets the computer solve a position.
func (s *Session) chessSolver() {
	examples, top := chess.Examples(), 0
	fen, secs := "", "5"
	goal, goalFEN := 0, ""
	msg, color := "", blue
	say := func(c Color, format string, args ...any) { msg, color = fmt.Sprintf(format, args...), c }
	var run *chessRun
	var runGame *chess.Game
	runGoal, runSecs := 0, 0
	var play *chess.Game // the solution is being played
	var playAt time.Time
	defer func() {
		if run != nil {
			run.stop()
		}
	}()
	k := newChessPicker(chess.White)
	step := func() {
		line := run.result.Line
		if i := play.Plies() - runGame.Plies(); i < len(line) {
			before := numbered(play, []string{play.Name(line[i])})
			play.Play(line[i])
			say(blue, "Move %d of %d: %s - Enter=Next", i+1, len(line), before)
			if i == len(line)-1 {
				say(green, "%s (%s) - F11=Replay  F3=End play", play.Status(), before)
			}
		}
		playAt = time.Now().Add(3 * time.Second)
	}
	reported := true
	for {
		s.at("chess_solver")
		busy := run.running()
		if !busy && !reported {
			reported = true
			say(run.verdict(runGame, runGoal, runSecs))
		}
		if play != nil && time.Now().After(playAt) && play.Plies()-runGame.Plies() < len(run.result.Line) {
			step()
		}
		p := s.panel()
		title(p, "Chess - Solve a position")
		p.Text(1, 1, color, tn3270.Cut(msg, 78))
		var g *chess.Game
		if fen != "" {
			g, _ = chess.FromFEN(fen)
		}
		if play != nil {
			g = play
		}
		look := chessLook{}
		if g != nil {
			if last, ok := g.Last(); ok {
				look.last = &last
			}
		}
		k.board(p, g, look)
		chessHeading(p, 2, "Position")
		if g == nil {
			p.Text(3, 40, blue, "Type a FEN, or F4 for an example")
		} else {
			chessLabel(p, 3, "To move:", g.Side().String(), blue)
			if st := g.Status(); st != chess.Ongoing {
				chessLabel(p, 4, "Status:", st.String(), yellow)
			} else if goal > 0 && goalFEN == fen {
				chessLabel(p, 4, "Goal:", fmt.Sprintf("Mate in %d", goal), yellow)
			}
		}
		chessHeading(p, 5, "Result")
		size := p.Rows - 6
		text := func(row int, head, line string, c Color) {
			chessHeading(p, row, "Line")
			p.Text(row, 52, white, head)
			lines := wrapped(line, 38)
			if n := size - row; len(lines) > n {
				lines = lines[:n]
				lines[n-1] = tn3270.Cut(lines[n-1], 34) + " ..."
			}
			for i, l := range lines {
				p.Text(row+1+i, 40, c, l)
			}
		}
		switch {
		case busy:
			cpu := fmt.Sprintf("CPU %.2f%%", s.srv.perf.read().m[cpuLoad].now)
			p.Right(0, pink, cpu)
			chessLabel(p, 6, "Status:", fmt.Sprintf("Thinking... %d of %d s", int(time.Since(run.begin).Seconds()), runSecs), blue)
			in, root, i, n, ok := run.watch.Load()
			if !ok {
				p.Text(7, 40, blue, "Waiting for the engine to start")
				break
			}
			p.Text(7, 40, white, "Depth:").Text(7, 51, blue, fmt.Sprintf("%-5d", in.Depth)).Text(7, 57, white, "Nodes:").Text(7, 64, blue, fmt.Sprint(in.Nodes))
			if n > 0 {
				chessLabel(p, 8, "Searching:", fmt.Sprintf("%d/%d %s", i, n, runGame.Name(root)), blue)
			}
			if len(in.Line) > 0 {
				text(9, chessValue(in, runGame.Side()), numbered(runGame, runGame.Line(in.Line)), blue)
			}
		case run == nil:
			p.Text(6, 40, blue, "Enter a FEN and press Enter")
		default:
			r := run.result
			solved := run.solved(runGoal)
			switch {
			case solved:
				p.Text(6, 40, green, fmt.Sprintf("SOLVED: %s mates in %d", runGame.Side(), r.Mate))
			case run.halted:
				p.Text(6, 40, red, "NOT SOLVED: cancelled")
			case r.Mate > 0:
				p.Text(6, 40, red, fmt.Sprintf("NOT SOLVED: mate in %d, goal %d", r.Mate, runGoal))
			default:
				p.Text(6, 40, red, fmt.Sprintf("NOT SOLVED: no mate found in %d s", runSecs))
			}
			if !r.Found {
				break
			}
			best := runGame.Name(r.Move)
			if !solved {
				best += " (" + chessValue(r.Info, runGame.Side()) + ")"
			}
			chessLabel(p, 7, "Best move:", best, white)
			row := 8
			if run.proven {
				chessLabel(p, 8, "Found by:", fmt.Sprintf("mate prover, %.3f s", r.Took.Seconds()), blue)
				row = 9
			} else {
				chessLabel(p, 8, "Depth:", fmt.Sprint(r.Depth), blue)
				chessLabel(p, 9, "Nodes:", fmt.Sprint(r.Nodes), blue)
				row = 10
			}
			chessLabel(p, row, "Took:", fmt.Sprintf("%.2f s", r.Took.Seconds()), blue)
			if solved {
				text(row+2, fmt.Sprintf("%s mates in %d", runGame.Side(), r.Mate), numbered(runGame, runGame.Line(r.Line)), green)
			}
		}
		p.Text(-4, 1, white, "Position (FEN):").Text(-2, 1, white, "Time limit:").Text(-2, 23, blue, "s (1-45)")
		first, second := splitFEN(fen)
		input(p, "chessFEN", -4, 18, fenWidth, first, green)
		input(p, "chessFEN2", -3, 1, 41, second, green)
		input(p, "chessSecs", -2, 18, 2, secs, green)
		legend := "F1=Help  F3=Back  F4=Examples  Enter=Solve"
		switch {
		case busy:
			legend = "F1=Help  F3=Back  F4=Examples  F12=Cancel run"
		case play != nil:
			legend = "F1=Help  F3=End play  F11=Replay"
		case run != nil && run.solved(runGoal):
			legend += "  F11=Play it"
		}
		keys(p, blue, legend)
		var every time.Duration
		var wake <-chan struct{}
		if busy {
			every, wake = time.Second, run.done
		} else if play != nil && play.Plies()-runGame.Plies() < len(run.result.Line) {
			every = max(time.Until(playAt), 10*time.Millisecond)
		}
		r, tick := s.ShowFor(p.CursorTo("chessFEN"), every, wake)
		if tick {
			continue
		}
		if !busy && play == nil {
			fen = joinFEN(r.Values["chessFEN"], r.Values["chessFEN2"])
			secs = field(r, "chessSecs")
		}
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.chessHelp(p, 71, "Chess solver - any key closes",
				"Type or paste a position in FEN (Forsyth-Edwards Notation): the",
				"Position field has two rows, 102 characters, the first running on",
				"into the second. Set the Time limit (1-45 seconds), press Enter.",
				"  Example: rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1",
				`F4 lists 24 very hard example positions (6-7 stars); "(claimed)"`,
				"marks a mate the source claims and the engine may not prove.",
				"First an exhaustive mate prover looks for mates in up to 3 moves;",
				"a mate it proves is the answer. Otherwise the engine searches for",
				"the whole time limit, showing its current line and score live.",
				"The result: SOLVED when a forced mate was proven (no longer than an",
				"example's goal); the mating line is shown in green. NOT SOLVED",
				"otherwise (no line): the best move with its evaluation (+ is good",
				"for the side to move), the depth, nodes and time taken.",
				"F12 stops a run (not solved; the best move so far is named).",
				"F11=Play it (SOLVED only) plays the line, one move every 3 s or",
				"at once on Enter; F11=Replay at the end; F3 ends play.")
		case tn3270.F3:
			if play != nil {
				play = nil
				say(run.verdict(runGame, runGoal, runSecs))
				continue
			}
			return
		case tn3270.F4:
			if busy {
				say(red, "Still thinking - F12 cancels")
				continue
			}
			s.at("chess_examples")
			if n := s.chessList("Chess - Example positions for the solver", "very hard positions", "Load", examples, nil, &top); n >= 0 {
				x := examples[n]
				fen, goalFEN, goal, run, play = x.FEN, x.FEN, x.Mate, nil, nil
				say(blue, "Loaded: %s - Enter solves", x.Title)
				if x.Claimed {
					msg += " (claimed)"
				}
			}
		case tn3270.F11:
			switch {
			case busy || run == nil || !run.solved(runGoal):
				say(red, "F11 plays a solved line only")
			default:
				play = runGame.Clone()
				playAt = time.Now().Add(3 * time.Second)
				say(blue, "Playing the solution: %d moves, one every 3 s - Enter=Next", len(run.result.Line))
			}
		case tn3270.F12:
			if busy {
				run.halted = true
				run.stop()
				<-run.done
			}
		case tn3270.KeyEnter:
			if play != nil {
				step()
				continue
			}
			if busy {
				say(red, "Still thinking - F12 cancels")
				continue
			}
			n, err := strconv.Atoi(secs)
			if err != nil || n < 1 || n > 45 {
				say(red, "The time limit is 1 to 45 seconds")
				continue
			}
			g, err := chess.FromFEN(fen)
			if err != nil {
				say(red, "%v", err)
				continue
			}
			if st := g.Status(); st == chess.Checkmate || st == chess.Stalemate {
				say(red, "The game is already over: %s", st)
				continue
			}
			runGame, runSecs, runGoal = g, n, 0
			if goalFEN == fen {
				runGoal = goal
			}
			run = startChessRun(g, time.Duration(n)*time.Second, runGoal)
			reported = false
			say(blue, "Thinking for up to %d s...", n)
		}
	}
}

// splitFEN divides a position between the two fields.
func splitFEN(fen string) (string, string) {
	if len(fen) <= fenWidth {
		return fen, ""
	}
	n := fenWidth
	if fen[n] == ' ' {
		// The space would get lost at the start of a field.
		n = max(strings.LastIndexByte(fen[:n], ' '), 0)
	}
	return fen[:n], strings.TrimSpace(fen[n:])
}

// joinFEN puts the two fields together. The first one runs on into the
// second when it is full.
func joinFEN(a, b string) string {
	a = strings.TrimSpace(a)
	if b != "" && len(a) < fenWidth {
		a += " "
	}
	return strings.Join(strings.Fields(a+b), " ")
}

func (r *chessRun) solved(goal int) bool {
	return r != nil && r.result.Mate > 0 && (goal == 0 || r.result.Mate <= goal)
}

// verdict is the message at the end of a run, with its color.
func (r *chessRun) verdict(g *chess.Game, goal, secs int) (Color, string, any) {
	x := r.result
	best := ""
	if x.Found {
		best = numbered(g, []string{g.Name(x.Move)})
	}
	switch {
	case r.solved(goal):
		how := fmt.Sprintf("in %.2f s", x.Took.Seconds())
		if r.proven {
			how = fmt.Sprintf("by the mate prover in %.3f s", x.Took.Seconds())
		}
		return green, "%s", fmt.Sprintf("Solved %s: %s mates in %d - %s", how, g.Side(), x.Mate, best)
	case r.halted && !x.Found:
		return red, "%s", "Cancelled - not solved"
	case r.halted:
		return red, "%s", fmt.Sprintf("Cancelled - not solved (best so far %s)", best)
	case !x.Found:
		return red, "%s", "Not solved: the engine is busy, try again"
	case x.Mate > 0:
		return red, "%s", fmt.Sprintf("Not solved: mate in %d, goal %d - best %s", x.Mate, goal, best)
	}
	return red, "%s", fmt.Sprintf("Not solved: no mate in %d s - best %s, %s", secs, best, chessValue(x.Info, g.Side()))
}
