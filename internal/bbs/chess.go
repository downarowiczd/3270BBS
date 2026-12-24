package bbs

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/chess"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// chessSettings are what a user has chosen; they last as long as the session.
type chessSettings struct {
	level, colour, clock, code string
	marks                      map[int]string // problems that the user has worked on
}

// chess is the menu of the chess games.
func (s *Session) chess() {
	if s.board == nil {
		s.board = &chessSettings{level: "M", colour: "W", clock: "Untimed", marks: map[int]string{}}
	}
	b := s.board
	msg, color := "", red
	say := func(c Color, format string, args ...any) { msg, color = fmt.Sprintf(format, args...), c }
	focus := "chessOpt"
	for !s.leave {
		s.at("chess")
		match, invite := s.srv.chess.of(s.User().ID)
		p := s.panel()
		title(p, s.srv.Cfg().BBSName+" - Chess")
		p.Text(0, 78, green, fmt.Sprint(s.N))
		p.Text(1, 1, blue, "Option ===>")
		input(p, "chessOpt", 1, 13, 43, "", green)
		for i, o := range [][2]string{{"Computer", "Play against the computer"}, {"Friend", "Play another user with an invite code"},
			{"Problems", "Solve a chess problem"}, {"Solver", "Let the computer solve a position"}} {
			p.Text(3+i, 1, yellow, fmt.Sprint(i+1)).Text(3+i, 4, white, o[0]).Text(3+i, 22, blue, o[1])
		}
		if match != nil {
			text := "Resume your game with "
			if !match.open() {
				text = "Your finished game with "
			}
			p.Text(7, 1, yellow, "R").Text(7, 4, white, "Resume").Text(7, 22, blue, text+match.other(s.User().ID))
		} else if invite != nil {
			p.Text(7, 1, yellow, "R").Text(7, 4, white, "Resume").Text(7, 22, blue, "Wait for your friend (invite "+invite.code+")")
		}
		p.Text(9, 3, blue, "Settings")
		for i, x := range []struct {
			label, name, value, help string
			n                        int
		}{{"Level:", "chessLevel", b.level, "E/M/H  Easy, Medium, Hard", 1}, {"Colour:", "chessColour", b.colour, "W/B/R  White, Black, Random", 1},
			{"Clock:", "chessClock", b.clock, "Untimed, 3+2, 5, 10, 15+10", 7}, {"Invite code:", "chessCode", b.code, "F4=Generate", 8}} {
			p.Text(10+i, 3, white, x.label).Text(10+i, 17+x.n+3, blue, x.help)
			input(p, x.name, 10+i, 17, x.n, x.value, green)
		}
		p.Text(15, 3, blue, "Friend: both of you enter the same code; the first one sets the clock.")
		p.Text(-2, 1, color, msg)
		keys(p, blue, "F1=Help  F3=Back  F4=Generate  F23=Session List  F24=Next Session")
		r := s.Show(p.CursorTo(focus))
		msg, focus = "", "chessOpt"
		b.level, b.colour = strings.ToUpper(field(r, "chessLevel")), strings.ToUpper(field(r, "chessColour"))
		b.clock, b.code = field(r, "chessClock"), strings.ToUpper(field(r, "chessCode"))
		switch r.Key {
		case tn3270.F1:
			s.chessHelp(p, 74, "Chess - any key closes",
				"1  Computer: set Level, Colour and Clock, then option 1. The",
				"   computer thinks on the BBS while you wait or do other work.",
				"2  Friend: agree on an Invite code (or F4 makes one); both enter",
				"   it and choose option 2. The first one waits and sets the Clock;",
				"   the game starts when the second joins. Colours are drawn.",
				"3  Problems: classic mates in 1 to 5, easiest first.",
				"4  Solver: paste a FEN (or F4 for an example), the computer solves it.",
				"R  Back to a game with a friend that is still open.",
				"",
				"Level: the computer thinks 0.5 s (Easy, and plays weakly), 1.3 s",
				"(Medium) or 4 s (Hard) per move.",
				"Clock: Untimed, 3+2 (3 min + 2 s per move), 5, 10 (minutes) or",
				"15+10. F3 leaves Chess. F23/F24 work on every chess screen.")
			continue
		case tn3270.F3:
			return
		case tn3270.F4:
			b.code = newInviteCode()
			say(blue, "Invite code %s: tell your friend, then both choose option 2", b.code)
			continue
		case tn3270.KeyEnter:
		default:
			continue
		}
		option := strings.ToUpper(field(r, "chessOpt"))
		t, ok := chessTimeOf(b.clock)
		level := strings.Index("EMH", b.level)
		switch {
		case option == "3":
			s.chessProblems()
			continue
		case option == "4":
			s.chessSolver()
			continue
		case option == "R" && match != nil:
			s.chessGame(match, match.side(s.User().ID))
			continue
		case option == "R" && invite != nil:
			s.chessWait(invite)
			continue
		case option != "1" && option != "2":
			if option != "" {
				say(red, "Invalid option. Please try again.")
			}
			continue
		case len(b.level) != 1 || level < 0:
			say(red, "Level: E, M or H")
			focus = "chessLevel"
			continue
		case len(b.colour) != 1 || !strings.Contains("WBR", b.colour):
			say(red, "Colour: W, B or R")
			focus = "chessColour"
			continue
		case !ok:
			say(red, "Clock: Untimed, 3+2, 5, 10, 15+10")
			focus = "chessClock"
			continue
		}
		b.clock = strings.TrimSuffix(t.String(), " min")
		if option == "2" {
			if !inviteCode.MatchString(b.code) {
				say(red, "Invite code: Code must be 4 to 8 letters or digits (or F4)")
				focus = "chessCode"
				continue
			}
			m, v, err := s.srv.chess.enter(s.User(), b.code, t)
			switch {
			case err != nil:
				say(red, "%v", err)
			case m != nil:
				s.chessGame(m, m.side(s.User().ID))
			default:
				s.chessWait(v)
			}
			continue
		}
		for again := true; again && !s.leave; {
			side := chess.White
			if b.colour == "B" || b.colour == "R" && rand.IntN(2) == 1 {
				side = chess.Black
			}
			m := newChessMatch(t)
			m.level = chessLevels[level]
			m.users[side], m.names[side] = s.User().ID, s.User().Name
			m.names[side.Other()] = "Computer (" + m.level.name + ")"
			ctx, stop := context.WithCancel(context.Background())
			m.stop = stop
			go m.computer(ctx, side.Other())
			again = func() bool {
				defer stop()
				return s.chessGame(m, side)
			}()
		}
	}
}

// side is the color of a user.
func (m *chessMatch) side(user int64) chess.Color {
	if m.users[chess.White] == user {
		return chess.White
	}
	return chess.Black
}

func (m *chessMatch) other(user int64) string { return m.names[m.side(user).Other()] }

// chessWait waits for the friend. The invitation stays open when the user
// leaves the screen with F3.
func (s *Session) chessWait(v *chessInvite) {
	k := newChessPicker(chess.White)
	k.say(blue, "Invite %s is open - waiting for your friend", v.code)
	for {
		select {
		case m := <-v.match:
			s.chessGame(m, m.side(s.User().ID))
			return
		default:
		}
		left := time.Until(v.expires)
		p := s.panel()
		title(p, "Chess - Game with a friend")
		k.board(p, chess.NewGame(), chessLook{})
		chessHeading(p, 2, "Invite")
		chessLabel(p, 3, "Code:", v.code, yellow)
		chessLabel(p, 4, "Clock:", v.time.String(), blue)
		if left <= 0 {
			chessLabel(p, 5, "Status:", "Invite expired", red)
		} else {
			chessLabel(p, 5, "Status:", "Waiting for opponent", blue)
			chessLabel(p, 6, "Expires:", "in "+chessClock(left), blue)
			for i, l := range []string{"Your friend opens Chess, option 2", "Friend, with this code in Invite code.", "The game starts by itself."} {
				p.Text(8+i, 40, blue, l)
			}
		}
		k.entry(p, "", "F1=Help  F3=Back  F12=Cancel invite")
		wake := make(chan struct{})
		stop := make(chan struct{})
		go func() {
			select {
			case m := <-v.match:
				v.match <- m
				close(wake)
			case <-stop:
			}
		}()
		r, tick := s.ShowFor(p, time.Second, wake)
		close(stop)
		if tick {
			continue
		}
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F12:
			s.srv.chess.cancel(v)
			return
		case tn3270.F1:
			s.chessPlayHelp(p)
		default:
			k.say(blue, "Waiting for your opponent - F12 cancels the invite")
		}
	}
}

func (s *Session) chessPlayHelp(p *Panel) {
	s.chessHelp(p, 76, "Chess help - any key closes",
		"1. Cursor on one of your pieces, F10: it gets a * and its legal",
		"   targets show a yellow . (a piece you can take turns yellow).",
		"2. Cursor on the target square, F10: the move is proposed.",
		"3. F9 plays it (your clock stops, your opponent's starts).",
		"F10 on the selected piece again, or F12, cancels.",
		"Or type the move in Move (SAN e4 Nf3 exd5 O-O e8=Q, or UCI e2e4",
		"e7e8q) and press Enter, then F9. Promote: Q, R, B or N (blank Q).",
		"F2 (against the computer): a hint - the computer thinks for a",
		"  second and marks the move it would play; you still play it.",
		"Pink: the piece that moved last. Red king: in check.",
		"F5 resigns. F6 offers a draw (a friend only) or accepts one;",
		"moving declines an offered draw. F3 leaves: leaving a game that",
		"is still on loses it. F4 after a game: a new one, same settings.",
		"The clock starts after White's first move, then runs without any key;",
		"a flag falls on its own. Time out against a lone king, K+B or K+N: draw.",
		"F23/F24: the game keeps running in its virtual session.")
}

// chessClock formats the time that is left. The last seconds count in full.
func chessClock(d time.Duration) string {
	n := int((d + time.Second - 1) / time.Second)
	if n >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", n/3600, n/60%60, n%60)
	}
	return fmt.Sprintf("%02d:%02d", n/60, n%60)
}

// chessGame plays a match for one side. It returns true for a new game with
// the same settings.
func (s *Session) chessGame(m *chessMatch, side chess.Color) bool {
	s.at("chess_game")
	cpu := m.users[side.Other()] == 0
	k := newChessPicker(side)
	if cpu && side == chess.White {
		k.say(blue, "You play White - your move")
	} else if cpu {
		k.say(blue, "You play Black - the computer begins")
	} else {
		k.say(blue, "The game is on")
	}
	var hint *chessHint
	defer func() { hint.cancel() }()
	karma := s.srv.karmaOf(m.users)
	plies := m.plies()
	ask := "" // the question that F9 answers: resign or leave
	for {
		m.mu.Lock()
		m.flag()
		g, over, offer, wake := m.game.Clone(), m.over, m.offer, (<-chan struct{})(m.changed)
		clocks := [2]time.Duration{m.remaining(0), m.remaining(1)}
		running, gone, watch := !m.since.IsZero(), m.gone[side.Other()], m.progress
		m.mu.Unlock()
		mine := g.Side() == side && over == ""
		if g.Plies() != plies {
			plies = g.Plies()
			hint.cancel()
			hint = nil
			if mine {
				k.cancel()
			}
		}
		p := s.panel()
		head := "Chess - Game with a friend"
		if cpu {
			head = "Chess - Game against the computer"
		}
		title(p, head)
		look := chessLook{}
		if last, ok := g.Last(); ok {
			look.last = &last
		}
		hintText, hintMove := hint.view()
		look.hint = hintMove
		k.board(p, g, look)

		chessHeading(p, 2, "Players")
		for i, c := range []chess.Color{side.Other(), side} {
			p.Text(3+i, 40, white, c.String()).Text(3+i, 46, red, m.names[c])
			if m.users[c] == 0 {
				p.Text(3+i, 46, blue, m.names[c])
			} else {
				p.Text(3+i, 46, red, fmt.Sprintf("%-8s%+7d", m.names[c], karma[c]))
			}
			if m.time.base > 0 {
				var hl tn3270.Highlight
				if running && over == "" && g.Side() == c {
					hl = reverse
				}
				color := blue
				if clocks[c] < 20*time.Second {
					color = red
				}
				p.Text(3+i, 74, color, chessClock(clocks[c]), hl)
			}
		}
		if m.time.base == 0 {
			chessLabel(p, 5, "Clock:", "Untimed", blue)
		}
		chessHeading(p, 6, "Game")
		switch {
		case over != "":
			p.Text(7, 40, yellow, over)
			if gone {
				p.Text(8, 40, blue, m.names[side.Other()]+" has left")
			}
		case mine:
			p.Text(7, 40, green, "Your move ("+side.String()+")")
		case cpu:
			p.Text(7, 40, blue, "Computer is thinking...")
		default:
			p.Text(7, 40, blue, side.Other().String()+" to move")
		}
		if over == "" && g.InCheck() {
			p.Text(8, 40, red, "Check!")
		}
		if name := g.Opening(); name != "" {
			p.Text(9, 40, blue, "Opening:").Text(9, 49, white, tn3270.Ellipsis(name, 30))
		}
		if watch != nil && !mine && over == "" {
			if in, _, _, _, ok := watch.Load(); ok && in.Depth > 0 {
				p.Text(8, 40, blue, fmt.Sprintf("Depth: %-3d %s", in.Depth, chessValue(in, g.Side())))
				p.Text(10, 40, blue, tn3270.Cut(strings.Join(g.Line(in.Line), " "), 39))
			}
		}
		no, first := g.First()
		chessMoves(p, 11, "Moves", g.Names(), no, first)

		note, legend := "", "F1=Help F2=Hint F3=Leave F5=Resign F9=Confirm F10=Select F12=Cancel"
		if !cpu {
			legend = "F1=Help F3=Leave F5=Resign F6=Draw F9=Confirm F10=Select F12=Cancel"
		}
		if over != "" {
			legend = "F1=Help  F3=Back"
			if cpu {
				legend = "F1=Help  F3=Back  F4=New game"
			}
		} else if offer == side {
			note = "You offered a draw - waiting for the answer"
		} else if offer == side.Other() {
			note = "Your opponent offers a draw: F6=Accept, or play on to decline"
		}
		if hint != nil && k.from < 0 && ask == "" {
			k.say(blue, "%s", hintText)
		}
		k.entry(p, note, legend)
		var every time.Duration
		if over == "" && (m.time.base > 0 || watch != nil) {
			every = time.Second
		}
		if w := hint.wake(); w != nil {
			wake = either(wake, w)
		}
		r, tick := s.ShowFor(p, every, wake)
		if tick {
			continue
		}
		k.read(r)
		k.msg = ""
		if r.Key != tn3270.F9 && ask != "" {
			ask = ""
			if r.Key == tn3270.F12 || r.Key == tn3270.F5 || r.Key == tn3270.F3 {
				k.say(blue, "Cancelled")
				continue
			}
		}
		turn := func() bool {
			switch {
			case over != "":
				k.say(red, "The game is over")
			case !mine:
				k.say(red, "It is not your turn")
			}
			return mine
		}
		switch r.Key {
		case tn3270.F1:
			s.chessPlayHelp(p)
		case tn3270.F2:
			if !cpu {
				k.say(red, "Hints are for games against the computer")
			} else if turn() {
				k.cancel()
				hint.cancel()
				hint = startChessHint(g, time.Second, func(ctx context.Context, g *chess.Game) (chess.Move, bool) {
					r := chess.Search(ctx, chess.Request{Game: g, Time: time.Second, Full: true})
					return r.Move, r.Found
				})
			}
		case tn3270.F3:
			if over != "" {
				if !cpu {
					m.quit(side, true)
					s.srv.chess.forget(s.User().ID, m)
				}
				return false
			}
			ask = "leave"
			k.say(yellow, "The game is still on. Leave and lose it? F9=Yes  F12=No")
		case tn3270.F4:
			if over == "" || !cpu {
				k.say(red, "F4 starts a new game once this one is over")
			} else {
				return true
			}
		case tn3270.F5:
			if over != "" {
				k.say(red, "The game is over")
			} else {
				ask = "resign"
				k.say(yellow, "Resign this game? F9=Yes  F12=No")
			}
		case tn3270.F6:
			if cpu {
				k.say(red, "The computer does not take a draw")
			} else if text := m.draw(side); text != "" {
				k.say(blue, "%s", text)
			}
		case tn3270.F9:
			switch {
			case ask != "":
				m.quit(side, ask == "leave")
				if ask == "leave" {
					s.srv.chess.forget(s.User().ID, m)
					return false
				}
				ask = ""
			case turn():
				if v, ok := k.confirm(g); ok {
					if name, err := m.play(side, v); err != nil {
						k.say(red, "%v", err)
					} else {
						k.say(blue, "You played %s", name)
					}
				}
			}
		case tn3270.F10:
			if turn() {
				hint.cancel()
				hint = nil
				k.at(g, side, r.Row, r.Col)
			}
		case tn3270.F12:
			if k.cancel() || hint != nil {
				k.say(blue, "Cancelled")
			}
			hint.cancel()
			hint = nil
		case tn3270.KeyEnter:
			if text := field(r, "chessMove"); over == "" && (text != "" || k.from >= 0) && turn() {
				hint.cancel()
				hint = nil
				k.typed(g, text)
			}
		}
	}
}

func (m *chessMatch) plies() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.game.Plies()
}

// chessValue writes what the engine thinks of a position.
func chessValue(in chess.Info, side chess.Color) string {
	switch {
	case in.Mate > 0:
		return fmt.Sprintf("%s mates in %d", side, in.Mate)
	case in.Mate < 0:
		return fmt.Sprintf("%s is mated in %d", side, -in.Mate)
	}
	return fmt.Sprintf("%+.2f for %s", float64(in.Score)/100, side)
}

// karmaOf returns the karma of the players of a game.
func (s *Server) karmaOf(users [2]int64) (k [2]int64) {
	for i, id := range users {
		if id != 0 {
			if u, err := s.DB.UserByID(id); err == nil {
				k[i] = u.Karma
			}
		}
	}
	return
}

// either is closed or gets a value when one of two channels does.
func either(a, b <-chan struct{}) <-chan struct{} {
	c := make(chan struct{})
	go func() {
		defer close(c)
		select {
		case <-a:
		case <-b:
		case <-time.After(5 * time.Second):
		}
	}()
	return c
}
