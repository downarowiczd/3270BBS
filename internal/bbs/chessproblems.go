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

// chessTries limits the search for forced mates, which tries every move.
const chessTries = 3_000_000

// chessList shows a list of problems and returns the number of the one that
// the user has chosen, or -1.
func (s *Session) chessList(head, count, enter string, list []chess.Problem, marks map[int]string, top *int) int {
	msg := ""
	for {
		p := s.panel()
		title(p, head)
		p.Text(0, 78, green, fmt.Sprint(s.N))
		p.Text(1, 1, blue, "Option ===>").Text(1, 17, blue, fmt.Sprintf("%d %s", len(list), count))
		input(p, "chessPick", 1, 13, 2, "", green)
		size := p.Rows - 5
		*top = min(max(*top, 0), max(0, (len(list)-1)/size*size))
		for i := 0; i < size && *top+i < len(list); i++ {
			x := list[*top+i]
			p.Text(3+i, 1, yellow, fmt.Sprint(*top+i+1)).Text(3+i, 4, yellow, strings.Repeat("*", x.Stars))
			p.Text(3+i, 13, white, x.Goal()).Text(3+i, 33, blue, x.Title)
			if x.Claimed {
				p.Text(3+i, 70, blue, "(claimed)")
			} else if m := marks[*top+i]; m != "" {
				p.Text(3+i, 70, green, m)
			}
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F3=Back  F7=Up  F8=Down  Enter="+enter+"  F23=Session List  F24=Next Session")
		r := s.Show(p.CursorTo("chessPick"))
		msg = ""
		switch r.Key {
		case tn3270.F3:
			return -1
		case tn3270.F7:
			*top -= size
		case tn3270.F8:
			if *top+size < len(list) {
				*top += size
			}
		case tn3270.KeyEnter:
			n, err := strconv.Atoi(field(r, "chessPick"))
			if field(r, "chessPick") == "" && r.Row >= 3 && r.Row < 3+size {
				n, err = *top+r.Row-2, nil
			}
			if err == nil && n >= 1 && n <= len(list) {
				return n - 1
			}
			msg = fmt.Sprintf("Type a number 1-%d, or put the cursor on a row", len(list))
		}
	}
}

func (s *Session) chessProblems() {
	list, top := chess.Problems(), 0
	for {
		s.at("chess_problems")
		n := s.chessList("Chess - Problems", "problems, easiest first", "Open", list, s.board.marks, &top)
		if n < 0 {
			return
		}
		for n < len(list) && s.chessProblem(list, n) {
			n++
		}
	}
}

// chessProblem lets the user solve a problem. It returns true for the next.
func (s *Session) chessProblem(list []chess.Problem, n int) bool {
	x, side := list[n], list[n].Side()
	g, err := chess.FromFEN(x.FEN)
	if err != nil {
		return false
	}
	k := newChessPicker(side)
	k.say(blue, "%s: your move", x.Goal())
	begin, took := time.Now(), time.Duration(0)
	wrong, step, line := 0, 0, true // line: the user follows the known solution
	hinted, gaveUp, solved := false, false, false
	var hint *chessHint
	defer func() { hint.cancel() }()
	shown := time.Now().Add(-time.Hour) // when the user made the last right move
	var reply *chess.Move
	mark := func(s string) string {
		if hinted {
			return s + " (hint)"
		}
		return s
	}
	for {
		if reply != nil && time.Since(shown) > 700*time.Millisecond {
			before := strings.TrimSpace(k.msg[:strings.Index(k.msg, " - ")])
			name := g.Play(*reply)
			reply = nil
			k.say(blue, "%s - right! Reply %s. Your move", before, name)
		}
		p := s.panel()
		title(p, fmt.Sprintf("Chess - Problem %d: %s", n+1, x.Title))
		look := chessLook{}
		if last, ok := g.Last(); ok {
			look.last = &last
		}
		text, move := hint.view()
		look.hint = move
		k.board(p, g, look)
		chessHeading(p, 2, fmt.Sprintf("Problem %d of %d", n+1, len(list)))
		row := 3
		for _, l := range wrapped(x.Title+" - "+x.Source, 39) {
			p.Text(row, 40, blue, l)
			row++
		}
		chessLabel(p, row, "Goal:", x.Goal(), yellow)
		chessLabel(p, row+1, "Level:", strings.Repeat("*", x.Stars), yellow)
		spent := took
		if !solved && !gaveUp {
			spent = time.Since(begin)
		}
		chessLabel(p, row+2, "Time:", fmt.Sprintf("%02d:%02d", int(spent.Minutes()), int(spent.Seconds())%60), blue)
		switch {
		case solved && hinted:
			chessLabel(p, row+3, "Status:", "Solved with a hint", green)
		case solved:
			chessLabel(p, row+3, "Status:", "Solved", green)
		case gaveUp:
			chessLabel(p, row+3, "Status:", "Given up", red)
		case wrong > 0:
			chessLabel(p, row+3, "Wrong:", plural(wrong, "try"), red)
			if wrong > 1 {
				chessLabel(p, row+3, "Wrong:", fmt.Sprintf("%d tries", wrong), red)
			}
		}
		no, first := g.First()
		if gaveUp {
			q, _ := chess.FromFEN(x.FEN)
			for _, m := range x.Solution {
				q.PlayUCI(m)
			}
			chessMoves(p, 10, "Solution", q.Names(), no, first)
		} else {
			chessMoves(p, 10, "Moves", g.Names(), no, first)
		}
		note := "F10 piece, F10 target, F9 confirms. F2=Hint, F6 shows the solution."
		if solved || gaveUp {
			note = ""
		}
		if hint != nil && k.from < 0 {
			k.say(blue, "%s", text)
		}
		k.entry(p, note, "F1=Help F2=Hint F3=List F5=Next F6=Solve F9=Confirm F10=Select F12=Cancel")
		every := time.Second
		if solved || gaveUp {
			every = 0
		}
		if reply != nil {
			every = 750 * time.Millisecond
		}
		r, tick := s.ShowFor(p, every, hint.wake())
		if tick {
			continue
		}
		k.read(r)
		turn := func() bool {
			switch {
			case solved || gaveUp:
				k.say(red, "This problem is done. F5 = next problem")
			case reply != nil:
				k.say(red, "%s", k.msg)
			default:
				return true
			}
			return false
		}
		switch r.Key {
		case tn3270.F1:
			s.chessHelp(p, 72, "Chess problems - any key closes",
				"Find the mate. The goal says who moves and in how many moves.",
				"Cursor on your piece, F10; cursor on the target, F10; F9 plays it.",
				"Or type the move (Nf7, Qxh7+, e8=Q, or UCI g5f7) and Enter, then F9.",
				"A right move is answered by the defender's best reply; a wrong one",
				"is taken back. Any move that still mates in time counts as right.",
				"",
				"F2 a hint: the computer thinks 3 seconds and marks a move that",
				"   keeps the mate (the problem then counts as solved with a hint).",
				"F5 next problem   F6 show the solution (counts as given up)",
				"F3 back to the list   F12 cancel the selection")
		case tn3270.F2:
			if turn() {
				hinted = true
				k.cancel()
				hint.cancel()
				left, known := x.Mate-step, ""
				if line {
					known = x.Solution[2*step]
				}
				hint = startChessHint(g, 3*time.Second, func(ctx context.Context, g *chess.Game) (chess.Move, bool) {
					if known != "" {
						if m, err := g.Parse(known); err == nil {
							return m, true
						}
					}
					if left <= 3 {
						if l := g.Mate(left, chessTries); l != nil {
							return l[0], true
						}
					}
					r := chess.Search(ctx, chess.Request{Game: g, Time: 3 * time.Second, Full: true, Goal: left})
					return r.Move, r.Found
				})
			}
		case tn3270.F3:
			return false
		case tn3270.F5:
			if n == len(list)-1 {
				k.say(red, "This is the last problem")
				continue
			}
			return true
		case tn3270.F6:
			if turn() {
				gaveUp, took = true, time.Since(begin)
				hint.cancel()
				hint = nil
				k.cancel()
				s.board.marks[n] = "given up"
				k.say(blue, "Solution shown in the panel. F5 = next problem")
			}
		case tn3270.F9:
			if !turn() {
				continue
			}
			m, ok := k.confirm(g)
			if !ok {
				continue
			}
			hint.cancel()
			hint = nil
			name := g.Name(m)
			q := g.Clone()
			q.Play(m)
			answer, right := chessReply(x, q, step, line && x.Solution[2*step] == m.UCI())
			if !right {
				wrong++
				k.say(red, "%s is not the solution - try again", name)
				continue
			}
			line = line && x.Solution[2*step] == m.UCI() && (answer == nil || x.Solution[2*step+1] == answer.UCI())
			g = q
			step++
			if answer == nil {
				solved, took = true, time.Since(begin)
				s.board.marks[n] = mark("solved")
				k.say(green, "%s - checkmate! Solved in %02d:%02d", name, int(took.Minutes()), int(took.Seconds())%60)
				if hinted {
					k.msg += " with a hint"
				}
				continue
			}
			reply, shown = answer, time.Now()
			k.say(blue, "%s - right! The defender is thinking...", name)
		case tn3270.F10:
			if turn() {
				hint = nil
				k.at(g, side, r.Row, r.Col)
			}
		case tn3270.F12:
			if k.cancel() || hint != nil {
				k.say(blue, "Cancelled")
			}
			hint = nil
		case tn3270.KeyEnter:
			if v := field(r, "chessMove"); (v != "" || k.from >= 0) && turn() {
				hint = nil
				k.typed(g, v)
			}
		}
	}
}

// chessReply judges a move of the user. It returns the reply of the
// defender, nil when he is mated.
func chessReply(x chess.Problem, g *chess.Game, step int, known bool) (*chess.Move, bool) {
	if g.Status() == chess.Checkmate {
		return nil, true
	}
	left := x.Mate - step - 1 // moves the user still has
	if left == 0 || g.Status() != chess.Ongoing {
		return nil, false
	}
	if known {
		m, err := g.Parse(x.Solution[2*step+1])
		return &m, err == nil
	}
	if left <= 2 {
		if m, ok := g.Defence(left, chessTries); ok {
			return &m, true
		}
		return nil, false
	}
	// A long mate that is not the known one: the engine must confirm it.
	r := chess.Search(context.Background(), chess.Request{Game: g, Time: 3 * time.Second, Full: true})
	if r.Mate < 0 && -r.Mate <= left {
		return &r.Move, true
	}
	return nil, false
}
