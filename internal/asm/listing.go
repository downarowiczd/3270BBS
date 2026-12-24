package asm

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const pageLines = 62

// Listing is the printed form of a program.
func (p *Program) Listing(name string, now time.Time) string {
	var b strings.Builder
	line := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	rule := strings.Repeat("-", 80)
	title := strings.ToUpper(name)
	line("\n  TIMESHARING ASSEMBLER v1.7.0 - %s", title)
	line("  Generated: %s\n\n", now.Format("2006-01-02 15:04:05"))
	for i, s := range p.List {
		if i%pageLines == 0 {
			if i > 0 {
				line("\n")
			}
			line("LOC  OBJECT CODE    ADDR1 ADDR2  STMT   SOURCE STATEMENT                 %-8s", tail(title, 8))
			line("%s", rule[:78])
		}
		line("%s", s.listing())
	}
	line("\n\n  DIAGNOSTIC MESSAGES\n%s", rule)
	if len(p.Errors)+len(p.Warnings) == 0 {
		line("  NO ERRORS OR WARNINGS")
	}
	for _, m := range p.Errors {
		line("  **ERROR** Line %d, Col %d: %s", m.Line, m.Col, m.Text)
	}
	for _, m := range p.Warnings {
		line("  *WARNING* Line %d, Col %d: %s", m.Line, m.Col, m.Text)
	}
	line("\n\n  SYMBOL TABLE\n%s", rule)
	line("%s\n%s", symbolHead, rule)
	for _, s := range p.Table() {
		if s.Type != "" {
			line("%s", s)
		}
	}
	line("\n\n  CROSS REFERENCE\n%s", rule)
	line("%-16s %-8s %s\n%s", "SYMBOL", "DEFN", "REFERENCES", rule)
	if len(p.Symbols) == 0 {
		line("  NO CROSS REFERENCES")
	}
	for _, s := range p.Table() {
		defined := "   -"
		if s.Type != "" {
			defined = fmt.Sprintf("%4d", s.Line)
		}
		text := fmt.Sprintf("%-16s %s     ", s.Name, defined)
		for _, r := range s.Refs {
			if len(text) > 74 {
				line("%s", strings.TrimRight(text, " "))
				text = strings.Repeat(" ", 26)
			}
			text += fmt.Sprint(r, " ")
		}
		line("%s", strings.TrimRight(text, " "))
	}
	line("\n\n  ASSEMBLY STATISTICS\n%s", rule)
	line("  Source Lines:     %d", len(p.Source))
	line("  Symbols Defined:  %d", p.Count())
	line("  Program Size:     %d bytes", p.Size)
	line("  Errors:           %d", len(p.Errors))
	line("  Warnings:         %d", len(p.Warnings))
	if len(p.Errors) == 0 {
		line("\n  *** ASSEMBLY SUCCESSFUL ***")
	} else {
		line("\n  *** ASSEMBLY FAILED ***")
	}
	return b.String()
}

func tail(s string, n int) string { return s[:min(n, len(s))] }

func (s *Statement) listing() string {
	loc, code := "", ""
	if s.Loc >= 0 {
		loc = fmt.Sprintf("%05X", s.Loc)
	}
	where := [2]string{}
	for i, at := range []int{s.Addr1, s.Addr2} {
		if at >= 0 {
			where[i] = fmt.Sprintf("%05X", at)
		}
	}
	switch o := ops[s.op]; {
	case s.Equ:
		loc, code = "", fmt.Sprintf("=%05X", uint32(s.Loc)&0xFFFFF)
	case o != nil:
		for i := 0; i+1 < len(s.Code); i += 2 {
			code += fmt.Sprintf("%02X%02X ", s.Code[i], s.Code[i+1])
		}
	case !macros[s.op]:
		for _, c := range s.Code[:min(8, len(s.Code))] {
			code += fmt.Sprintf("%02X", c)
		}
	}
	code = strings.TrimRight(code, " ")
	if s.Addr1 >= 0 || s.Addr2 >= 0 {
		code = fmt.Sprintf("%-14s %-5s %-5s", code, where[0], where[1])
	}
	stmt, mark := "    ", " "
	if s.Line > 0 {
		stmt = fmt.Sprintf("%4d", s.Line)
	}
	if s.Failed {
		mark = "*"
	}
	text := strings.ReplaceAll(s.Text, "\t", "        ")
	if s.Line == 0 {
		text = strings.Repeat(" ", 15) + text
	}
	return strings.TrimRight(fmt.Sprintf("%-5s %-26s %s%s %s", loc, code, stmt, mark, text), " ")
}

var symbolHead = fmt.Sprintf("%-16s %-8s %-8s %s", "SYMBOL", "VALUE", "LENGTH", "TYPE")

func (s *Symbol) String() string {
	return fmt.Sprintf("%-16s %06X   %-8d %s", s.Name, uint32(s.Value)&addressMask, s.Length, s.Type)
}

// Table lists the symbols by name. One without a type is not defined.
func (p *Program) Table() []*Symbol {
	var out []*Symbol
	for _, s := range p.Symbols {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *Symbol) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Paint gives every byte of a line the letter of its color: White, Yellow,
// Turquoise, Red, Pink, Blue or Green.
func Paint(line string) []byte {
	out := make([]byte, len(line))
	fill := func(from, to int, c byte) {
		for i := from; i < min(to, len(line)); i++ {
			out[i] = c
		}
	}
	fill(0, len(line), 'G')
	if line == "" {
		return out
	}
	if line[0] == '*' {
		fill(0, len(line), 'B')
		return out
	}
	at := 0
	word := func() (from, to int) {
		for at < len(line) && line[at] == ' ' {
			at++
		}
		from = at
		for at < len(line) && line[at] != ' ' {
			at++
		}
		return from, at
	}
	if line[0] != ' ' {
		from, to := word()
		fill(from, to, 'W')
	}
	from, to := word()
	op := strings.ToUpper(line[from:to])
	if fill(from, to, 'Y'); macros[op] {
		fill(from, to, 'R')
	}
	for at < len(line) && line[at] == ' ' {
		at++
	}
	args, _ := operands(line[at:])
	end := at + len(args)
	for i := at; i < end; i++ {
		switch c := line[i]; {
		case c == '\'':
			j := min(quoteEnd(line[:end], i), end-1)
			if j == i {
				continue
			}
			k := i
			for k > at && line[k-1] != ',' && line[k-1] != ')' && line[k-1] != '(' {
				k-- // the type and the length belong to the literal
			}
			fill(k, j+1, 'P')
			i = j
		case isLetter(c):
			j := i
			for j < end && (isLetter(line[j]) || isDigit(line[j])) {
				j++
			}
			if register(strings.ToUpper(line[i:j])) >= 0 {
				fill(i, j, 'T')
			}
			i = j - 1
		}
	}
	fill(end, len(line), 'B')
	return out
}
