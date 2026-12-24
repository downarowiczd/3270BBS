package chess

// prover looks for a forced mate by trying everything.
type prover struct{ left int }

// forced returns the line of a mate in n moves or less, or nil. The defence
// is the one that holds out longest.
func (s *prover) forced(p *position, n int) []Move {
	moves := p.legal()
	// Checks first: they leave few replies.
	at := 0
	for i, m := range moves {
		if q := *p; q.play(m) && q.inCheck() {
			moves[i], moves[at] = moves[at], moves[i]
			at++
		}
	}
	for i, m := range moves {
		if n == 1 && i >= at || s.left <= 0 {
			return nil
		}
		s.left--
		q := *p
		q.play(m)
		if line, ok := s.lost(&q, n-1); ok {
			return append([]Move{m}, line...)
		}
	}
	return nil
}

// lost tells that every reply is mated in n more moves.
func (s *prover) lost(p *position, n int) ([]Move, bool) {
	replies := p.legal()
	if len(replies) == 0 {
		return nil, p.inCheck()
	}
	if n == 0 {
		return nil, false
	}
	var worst []Move
	for _, m := range replies {
		s.left--
		q := *p
		q.play(m)
		var line []Move
		for k := 1; k <= n && line == nil; k++ {
			line = s.forced(&q, k)
		}
		if line == nil {
			return nil, false
		}
		if len(line)+1 > len(worst) {
			worst = append([]Move{m}, line...)
		}
	}
	return worst, true
}

// Mate finds the shortest forced mate in at most n moves. It gives up after
// so many tried moves.
func (g *Game) Mate(n, tries int) []Move {
	s := &prover{tries}
	for k := 1; k <= n; k++ {
		if line := s.forced(&g.now, k); line != nil {
			return line
		}
	}
	return nil
}

// Defence is the reply that holds out longest when every reply is mated in
// n moves. It is false when a reply escapes or the search gives up.
func (g *Game) Defence(n, tries int) (Move, bool) {
	line, ok := (&prover{tries}).lost(&g.now, n)
	if !ok || len(line) == 0 {
		return Move{}, false
	}
	return line[0], true
}
