package chess

import (
	"embed"
	"math/rand/v2"
	"strings"
	"sync"
)

// The names of the openings are the list of lichess.org (chess-openings),
// which is in the public domain under CC0.
//
//go:embed openings/*.tsv
var openingFiles embed.FS

type opening struct {
	name string // with its ECO code
	next map[Move]int
}

var openings = sync.OnceValue(func() map[uint64]*opening {
	all := map[uint64]*opening{}
	at := func(k uint64) *opening {
		if all[k] == nil {
			all[k] = &opening{next: map[Move]int{}}
		}
		return all[k]
	}
	for _, f := range "abcde" {
		data, _ := openingFiles.ReadFile("openings/" + string(f) + ".tsv")
		for _, line := range strings.Split(string(data), "\n")[1:] {
			col := strings.Split(strings.TrimSpace(line), "\t")
			if len(col) != 3 {
				continue
			}
			p, _ := parseFEN(startFEN)
			for _, w := range strings.Fields(col[2]) {
				if strings.HasSuffix(w, ".") {
					continue
				}
				m, err := p.parse(w)
				if err != nil {
					break
				}
				at(p.key).next[m]++
				p.play(m)
			}
			at(p.key).name = col[0] + " " + col[1]
		}
	}
	return all
})

// Opening names the opening of a game: the last position that has a name.
func (g *Game) Opening() string {
	all := openings()
	for i := len(g.keys); i >= 0; i-- {
		k := g.now.key
		if i < len(g.keys) {
			k = g.keys[i]
		}
		if o := all[k]; o != nil && o.name != "" {
			return o.name
		}
	}
	return ""
}

// book proposes a move of a known opening, common ones more often.
func (g *Game) book() (Move, bool) {
	o := openings()[g.now.key]
	if o == nil {
		return Move{}, false
	}
	total := 0
	for _, n := range o.next {
		total += sound(n)
	}
	if total == 0 {
		return Move{}, false
	}
	at := rand.IntN(total)
	for m, n := range o.next {
		if at -= sound(n); at < 0 {
			return m, true
		}
	}
	return Move{}, false
}

// sound gives the moves that lead to few named openings no chance: many of
// them are named because they are bad.
func sound(n int) int {
	if n < 12 {
		return 0
	}
	return n
}
