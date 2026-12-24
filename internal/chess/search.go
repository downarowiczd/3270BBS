package chess

import (
	"context"
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

const (
	infinite  int32 = 32000
	mateScore int32 = 31000 // less the number of plies to the mate
	nearMate  int32 = 30000
	maxPly          = 100
)

// Request asks for the best move of a position.
type Request struct {
	Game  *Game
	Time  time.Duration
	Depth int  // the most plies to look ahead; 0 for no limit
	Book  bool // play known openings
	Weak  bool // choose among several good moves
	Full  bool // use the whole time unless a mate is found
	Goal  int  // the solver stops at a mate in so many moves or less
	Watch *Progress
}

// Result is the best move and what the engine thinks of it.
type Result struct {
	Move  Move
	Found bool // there is a move
	Book  bool
	Info
}

// Info is the state of a search. Score and Mate are for the side to move;
// Mate counts moves and is negative when the side to move is mated.
type Info struct {
	Depth, Nodes int
	Score, Mate  int
	Line         []Move
	Took         time.Duration
}

// Progress lets others watch a running search.
type Progress struct {
	mu           sync.Mutex
	info         Info
	started      time.Time
	root         Move
	index, count int
}

// Load returns the state of the search, the move that is examined, its
// number, and how many moves there are. It is false before the start.
func (w *Progress) Load() (in Info, root Move, index, count int, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	in = w.info
	in.Took = time.Since(w.started)
	return in, w.root, w.index, w.count, !w.started.IsZero()
}

func (w *Progress) set(f func()) {
	if w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		f()
	}
}

type entry struct {
	key   uint64
	move  Move
	score int16
	depth int8
	bound uint8
}

const (
	exact uint8 = iota + 1
	atLeast
	atMost
)

// engine is the one searcher of the BBS. It works on one position at a
// time, so that games cannot use up the machine.
var engine struct {
	busy  chan struct{}
	table []entry
}

func init() { engine.busy = make(chan struct{}, 1) }

type searcher struct {
	ctx      context.Context
	end      time.Time
	stop     bool
	nodes    int
	table    []entry
	keys     []uint64 // positions since the start of the game
	killers  [maxPly + 2][2]Move
	history  [2][64][64]int32
	line     [maxPly + 2][maxPly + 2]Move
	length   [maxPly + 2]int
	watch    *Progress
	rootOnly []Move
}

// Search looks for the best move. It waits until the engine is free, and
// ends early when the context does.
func Search(ctx context.Context, r Request) Result {
	g := r.Game
	if r.Book {
		if m, ok := g.book(); ok {
			return Result{Move: m, Found: true, Book: true}
		}
	}
	select {
	case engine.busy <- struct{}{}:
	case <-ctx.Done():
		return Result{}
	}
	defer func() { <-engine.busy }()
	if engine.table == nil {
		engine.table = make([]entry, 1<<20)
	}
	clear(engine.table)
	start := time.Now()
	s := &searcher{ctx: ctx, end: start.Add(r.Time), table: engine.table, keys: slices.Clone(g.keys), watch: r.Watch}
	r.Watch.set(func() { r.Watch.started = start })
	moves := g.now.legal()
	if len(moves) == 0 {
		return Result{}
	}
	out := Result{Move: moves[0], Found: true}
	limit := r.Depth
	if limit == 0 {
		limit = maxPly - 20
	}
	best := int32(0)
	for depth := 1; depth <= limit; depth++ {
		window := int32(30)
		alpha, beta := best-window, best+window
		if depth < 5 {
			alpha, beta = -infinite, infinite
		}
		var v int32
		for {
			v = s.root(&g.now, moves, depth, alpha, beta)
			if s.stop {
				break
			}
			if v <= alpha && alpha > -infinite {
				alpha = max(alpha-window, -infinite)
			} else if v >= beta && beta < infinite {
				beta = min(beta+window, infinite)
			} else {
				break
			}
			window *= 4
		}
		if n := s.length[0]; n > 0 && (!s.stop || depth > 1 && s.line[0][0] != out.Move) || depth == 1 {
			out.Move = s.line[0][0]
			out.Line = slices.Clone(s.line[0][:max(n, 1)])
			if !s.stop {
				best = v
				out.Depth, out.Score, out.Mate = depth, int(v), 0
				if v > nearMate {
					out.Mate = int(mateScore-v+1) / 2
				} else if v < -nearMate {
					out.Mate = -int(mateScore+v+1) / 2
				}
			}
		}
		out.Nodes, out.Took = s.nodes, time.Since(start)
		r.Watch.set(func() { r.Watch.info = out.Info })
		if s.stop {
			break
		}
		// The best move goes first in the next round.
		if i := slices.Index(moves, out.Move); i > 0 {
			copy(moves[1:i+1], moves[:i])
			moves[0] = out.Move
		}
		spent := time.Since(start)
		switch {
		case out.Mate > 0 && (r.Goal == 0 && depth > 2*out.Mate+2 || out.Mate <= r.Goal),
			out.Mate < 0 && depth > -2*out.Mate+2,
			!r.Full && (len(moves) == 1 || spent > r.Time/2):
			limit = 0
		}
	}
	if r.Weak && len(moves) > 1 && out.Mate == 0 {
		out.Move = s.weak(&g.now, moves, int32(out.Score))
	}
	return out
}

// weak picks a move at random among those that are not much worse.
func (s *searcher) weak(p *position, moves []Move, best int32) Move {
	s.stop, s.end = false, time.Now().Add(time.Second)
	total, pick := int32(0), moves[0]
	for _, m := range moves {
		q := *p
		q.play(m)
		s.keys = append(s.keys, p.key)
		v := -s.search(&q, 1, 1, -infinite, infinite, false)
		s.keys = s.keys[:len(s.keys)-1]
		if w := 120 - (best - v); w > 0 {
			w = min(w, 150)
			if total += w * w; rand.Int32N(total) < w*w {
				pick = m
			}
		}
	}
	return pick
}

func (s *searcher) root(p *position, moves []Move, depth int, alpha, beta int32) int32 {
	best := -infinite
	s.length[0] = 0
	check := p.inCheck()
	for i, m := range moves {
		s.watch.set(func() {
			s.watch.root, s.watch.index, s.watch.count, s.watch.info.Nodes = m, i+1, len(moves), s.nodes
		})
		q := *p
		q.play(m)
		s.keys = append(s.keys, p.key)
		var v int32
		if i == 0 {
			v = -s.search(&q, depth-1, 1, -beta, -alpha, true)
		} else {
			d := depth - 1
			if i > 4 && depth > 3 && !check && p.at[m.To] == 0 && !q.inCheck() {
				d--
			}
			v = -s.search(&q, d, 1, -alpha-1, -alpha, true)
			if v > alpha && !s.stop {
				v = -s.search(&q, depth-1, 1, -beta, -alpha, true)
			}
		}
		s.keys = s.keys[:len(s.keys)-1]
		if s.stop {
			break
		}
		if v > best {
			best = v
			if v > alpha {
				alpha = v
				s.follow(0, m)
			}
			if v >= beta {
				break
			}
		}
	}
	return best
}

// follow puts a move before the best line of the next ply.
func (s *searcher) follow(ply int, m Move) {
	s.line[ply][0] = m
	n := copy(s.line[ply][1:], s.line[ply+1][:s.length[ply+1]])
	s.length[ply] = n + 1
}

func (s *searcher) out() bool {
	if s.nodes&2047 == 0 && (time.Now().After(s.end) || s.ctx.Err() != nil) {
		s.stop = true
	}
	return s.stop
}

// repeated tells that the position was on the board before.
func (s *searcher) repeated(p *position) bool {
	for i := 2; i <= int(p.half) && i <= len(s.keys); i += 2 {
		if s.keys[len(s.keys)-i] == p.key {
			return true
		}
	}
	return false
}

var reductions = func() (t [64][64]int) {
	for d := 1; d < 64; d++ {
		for n := 1; n < 64; n++ {
			t[d][n] = int(0.6 + math.Log(float64(d))*math.Log(float64(n))/2.2)
		}
	}
	return
}()

func (s *searcher) search(p *position, depth, ply int, alpha, beta int32, null bool) int32 {
	s.length[ply] = 0
	if p.half >= 100 || p.dead() || s.repeated(p) {
		return 0
	}
	check := p.inCheck()
	if check {
		depth++
	}
	if depth <= 0 || ply >= maxPly {
		return s.quiet(p, ply, alpha, beta)
	}
	s.nodes++
	if s.out() {
		return 0
	}
	alpha, beta = max(alpha, -mateScore+int32(ply)), min(beta, mateScore-int32(ply)-1)
	if alpha >= beta {
		return alpha
	}
	wide := beta-alpha > 1
	e := &s.table[p.key&uint64(len(s.table)-1)]
	first := Move{}
	if e.key == p.key {
		first = e.move
		v := int32(e.score)
		if v > nearMate {
			v -= int32(ply)
		} else if v < -nearMate {
			v += int32(ply)
		}
		if !wide && int(e.depth) >= depth && (e.bound == exact || e.bound == atLeast && v >= beta || e.bound == atMost && v <= alpha) {
			return v
		}
	}
	us := p.side
	stand := int32(0)
	if !check {
		stand = p.eval()
		pieces := p.of[us][0] &^ (p.of[us][Pawn] | p.of[us][King])
		if !wide && beta < nearMate && beta > -nearMate {
			if depth <= 6 && stand-85*int32(depth) >= beta {
				return stand
			}
			if null && depth >= 3 && stand >= beta && pieces != 0 {
				q := *p
				q.pass()
				s.keys = append(s.keys, p.key)
				v := -s.search(&q, depth-4-depth/5, ply+1, -beta, -beta+1, false)
				s.keys = s.keys[:len(s.keys)-1]
				if s.stop {
					return 0
				}
				if v >= beta {
					return min(v, nearMate)
				}
			}
		}
	}
	if first == (Move{}) && depth >= 5 {
		depth--
	}
	var room [128]Move
	var rates [128]int32
	moves := p.moves(room[:0], false)
	s.rate(p, moves, rates[:0], first, ply)
	rate := rates[:]
	if len(moves) > len(rates) {
		rate = make([]int32, len(moves))
		s.rate(p, moves, rate[:0], first, ply)
	}
	best, pick, bound, played := -infinite, Move{}, atMost, 0
	for i := range moves {
		next(moves, rate, i)
		m := moves[i]
		noisy := p.at[m.To] != 0 || m.Promo != None
		q := *p
		if !q.play(m) {
			continue
		}
		played++
		gives := q.inCheck()
		if !noisy && !check && !gives && !wide && best > -nearMate {
			if depth <= 6 && played > 4+depth*depth {
				continue
			}
			if depth <= 6 && stand+90+85*int32(depth) <= alpha {
				best = max(best, stand+90+85*int32(depth))
				continue
			}
		}
		s.keys = append(s.keys, p.key)
		var v int32
		if played == 1 {
			v = -s.search(&q, depth-1, ply+1, -beta, -alpha, true)
		} else {
			d := depth - 1
			if depth >= 3 && played > 2 && !noisy {
				r := reductions[min(depth, 63)][min(played, 63)]
				if wide || check || gives {
					r--
				}
				if s.history[us][m.From][m.To] < 0 {
					r++
				}
				d = min(max(d-r, 1), d)
			}
			v = -s.search(&q, d, ply+1, -alpha-1, -alpha, true)
			if v > alpha && d < depth-1 {
				v = -s.search(&q, depth-1, ply+1, -alpha-1, -alpha, true)
			}
			if v > alpha && v < beta {
				v = -s.search(&q, depth-1, ply+1, -beta, -alpha, true)
			}
		}
		s.keys = s.keys[:len(s.keys)-1]
		if s.stop {
			return 0
		}
		if v > best {
			best = v
			if v > alpha {
				alpha, pick, bound = v, m, exact
				s.follow(ply, m)
			}
		}
		if alpha >= beta {
			bound = atLeast
			if !noisy {
				if s.killers[ply][0] != m {
					s.killers[ply][1], s.killers[ply][0] = s.killers[ply][0], m
				}
				bonus := int32(min(depth*depth, 400))
				s.learn(us, m, bonus)
				for _, o := range moves[:i] {
					if p.at[o.To] == 0 && o.Promo == None {
						s.learn(us, o, -bonus)
					}
				}
			}
			break
		}
	}
	if played == 0 {
		if check {
			return -mateScore + int32(ply)
		}
		return 0
	}
	if e.key != p.key || int(e.depth) <= depth || bound == exact {
		v := best
		if v > nearMate {
			v += int32(ply)
		} else if v < -nearMate {
			v -= int32(ply)
		}
		if pick == (Move{}) {
			pick = first
		}
		*e = entry{p.key, pick, int16(v), int8(min(depth, 127)), bound}
	}
	return best
}

func (s *searcher) learn(c Color, m Move, bonus int32) {
	h := &s.history[c][m.From][m.To]
	*h += bonus*32 - *h*max(bonus, -bonus)/512
}

// quiet follows captures until the position is calm.
func (s *searcher) quiet(p *position, ply int, alpha, beta int32) int32 {
	s.nodes++
	s.length[ply] = 0
	if s.out() {
		return 0
	}
	stand := p.eval()
	if stand >= beta || ply >= maxPly {
		return stand
	}
	alpha = max(alpha, stand)
	best := stand
	var room [128]Move
	var rate [128]int32
	moves := p.moves(room[:0], true)
	if len(moves) > len(rate) {
		moves = moves[:len(rate)]
	}
	for i, m := range moves {
		rate[i] = p.gain(m)
	}
	for i := range moves {
		next(moves, rate[:], i)
		if rate[i] < 0 || stand+rate[i]+150 < alpha && moves[i].Promo == None {
			break
		}
		q := *p
		if !q.play(moves[i]) {
			continue
		}
		v := -s.quiet(&q, ply+1, -beta, -alpha)
		if s.stop {
			return 0
		}
		best = max(best, v)
		if alpha = max(alpha, v); alpha >= beta {
			break
		}
	}
	return best
}

// next moves the best rated of the remaining moves to place i.
func next(moves []Move, rate []int32, i int) {
	b := i
	for j := i + 1; j < len(moves); j++ {
		if rate[j] > rate[b] {
			b = j
		}
	}
	moves[i], moves[b] = moves[b], moves[i]
	rate[i], rate[b] = rate[b], rate[i]
}

func (s *searcher) rate(p *position, moves []Move, rate []int32, first Move, ply int) {
	for _, m := range moves[:min(len(moves), cap(rate))] {
		var v int32
		switch {
		case m == first:
			v = 1 << 30
		case p.at[m.To] != 0 || m.Promo == Queen:
			if v = p.gain(m); v >= 0 {
				v += 1 << 24
			} else {
				v -= 1 << 24
			}
		case m == s.killers[ply][0]:
			v = 1 << 22
		case m == s.killers[ply][1]:
			v = 1<<22 - 1
		default:
			v = s.history[p.side][m.From][m.To]
		}
		rate = append(rate, v)
	}
}

var trade = [7]int32{0, 100, 320, 330, 500, 950, 20000}

// gain is what a capture wins after all captures on the same square.
func (p *position) gain(m Move) int32 {
	to := int(m.To)
	var won [32]int32
	won[0] = trade[p.at[to].Kind()]
	x := trade[p.at[m.From].Kind()]
	if p.at[to] == 0 && p.at[m.From].Kind() == Pawn && fileOf(int(m.From)) != fileOf(to) {
		won[0] = trade[Pawn]
	}
	if m.Promo != None {
		won[0] += trade[m.Promo] - trade[Pawn]
		x = trade[m.Promo]
	}
	all := p.all() &^ (1 << m.From)
	side, n := p.side.Other(), 0
	for n < 31 {
		from := p.attackers(to, all) & all & p.of[side][0]
		if from == 0 {
			break
		}
		k := Pawn
		for from&p.of[side][k] == 0 {
			k++
		}
		n++
		won[n] = x - won[n-1]
		if k == King && p.attackers(to, all)&all&p.of[side.Other()][0] != 0 {
			n--
			break
		}
		x = trade[k]
		from &= p.of[side][k]
		all &^= 1 << bits.TrailingZeros64(from)
		side = side.Other()
	}
	for ; n > 0; n-- {
		won[n-1] = -max(-won[n-1], won[n])
	}
	return won[0]
}
