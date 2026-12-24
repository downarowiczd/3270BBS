package chess

import (
	_ "embed"
	"strconv"
	"strings"
)

// Problem is a position in which a side forces mate.
type Problem struct {
	Title, Source string
	Mate          int // in so many moves
	Stars         int
	Claimed       bool // the mate is claimed, not proven
	FEN           string
	Solution      []string // as two squares, both sides
}

//go:embed problems.tsv
var problemData string

//go:embed examples.tsv
var exampleData string

func problems(data string) []Problem {
	var out []Problem
	for line := range strings.Lines(data) {
		c := strings.Split(strings.TrimRight(line, "\n"), "\t")
		mate, _ := strconv.Atoi(c[2])
		stars, _ := strconv.Atoi(c[3])
		out = append(out, Problem{c[0], c[1], mate, stars, c[4] == "claimed", c[5], strings.Fields(c[6])})
	}
	return out
}

// Problems are the problems to solve, the easiest first.
func Problems() []Problem { return problems(problemData) }

// Examples are the very hard positions for the solver.
func Examples() []Problem { return problems(exampleData) }

// Side is the side that mates.
func (p *Problem) Side() Color {
	if strings.Contains(p.FEN, " b ") {
		return Black
	}
	return White
}

// Goal says what is to be done: White to mate in 2.
func (p *Problem) Goal() string { return p.Side().String() + " to mate in " + strconv.Itoa(p.Mate) }
