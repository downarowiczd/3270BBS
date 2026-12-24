package basic

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Listing is the result of CHECK.
type Listing struct {
	Text             string
	Errors, Warnings int
}

type use struct{ defined, used []int }

type item struct {
	name, size, about string
	cells             int
}

type checker struct {
	p        *Program
	errs     []Fault // in the order of the lines; line 0 is the program as a whole
	warns    []Fault
	vars     map[string]*use
	funcs    map[string]*use
	arrays   map[string]item
	folded   []change
	base     int
	comments int
}

type change struct {
	line          int
	kind, was, is string
}

// Check compiles a program without running it and writes the listing.
func Check(p *Program, now time.Time) Listing {
	k := &checker{p: p, vars: map[string]*use{}, funcs: map[string]*use{}, arrays: map[string]item{}}
	c := compile(p)
	k.errs = c.faults
	jumps, returns, ends, sleeps, subs := map[string]bool{}, false, false, false, false
	type forLoop struct {
		name  string
		line  int
		count float64
	}
	type loopWarn struct {
		line int
		text string
	}
	var open []forLoop
	var loops []loopWarn
	depth := make([]int, len(p.Lines))
	nest := 0
	lines := map[int]bool{}
	for _, l := range p.Lines {
		lines[l.Num] = true
	}
	for i, l := range p.Lines {
		depth[i] = nest
		toks, err := scan(l.Text)
		if len(toks) == 0 || toks[len(toks)-1].kind != tEnd {
			toks = append(toks, token{at: len(l.Text)})
		}
		if len(toks) > 1 && toks[len(toks)-2].kind == tComment {
			k.comments++
		}
		if p.Labels && len(toks) > 2 && toks[0].kind == tName && toks[1].text == ":" && !isKeyword(toks[0].text) {
			toks = toks[2:]
		}
		bad := err != nil || slices.ContainsFunc(k.errs, func(f Fault) bool { return f.Line == l.Num })
		if n := statements(toks); n >= 3 {
			k.warn(l.Num, "Complex line: %d statements - consider splitting it", n)
		}
		if n := len(p.source(l)); n > 120 {
			k.warn(l.Num, "Long line: %d characters (over 120)", n)
		}
		for at, t := range toks {
			first := at == 0 || toks[at-1].text == ":" || toks[at-1].text == "THEN" || toks[at-1].text == "ELSE"
			after := token{}
			if at+1 < len(toks) {
				after = toks[at+1]
			}
			if t.kind == tString || t.kind != tName {
				continue
			}
			switch t.text {
			case "SLEEP":
				sleeps = true
			case "RETURN":
				returns = true
			case "END":
				ends = ends || first && after.text != "IF" && after.text != "SELECT"
				if first && (after.text == "IF" || after.text == "SELECT") {
					nest = max(0, nest-1)
					depth[i] = nest
				}
			case "ENDIF", "WEND", "NEXT":
				nest = max(0, nest-1)
				if at == 0 {
					depth[i] = nest
				}
				if t.text == "NEXT" && len(open) > 0 {
					open = open[:len(open)-1]
				}
			case "WHILE":
				nest++
				loops = append(loops, loopWarn{l.Num, "WHILE loop without SLEEP may trigger loop detector"})
			case "SELECT":
				if first {
					nest++
				}
			case "THEN":
				if (after.kind == tEnd || after.kind == tComment) && !slices.ContainsFunc(toks[:at], func(t token) bool { return t.text == "ELSEIF" }) {
					nest++
				}
			case "ELSE", "ELSEIF", "CASE":
				if at == 0 {
					depth[i] = max(0, nest-1)
				}
			case "FOR":
				if !first || after.kind != tName {
					break
				}
				nest++
				for _, o := range open {
					if o.name == after.text {
						k.warn(l.Num, "Loop variable %s reused - shadow outer loop? (first used %d)", o.name, o.line)
						break
					}
				}
				f := forLoop{name: after.text, line: l.Num}
				if x := toks[at:]; len(x) > 5 && x[3].kind == tNumber && x[4].text == "TO" && x[5].kind == tNumber && x[5].num-x[3].num >= 1e6 && (len(x) < 7 || x[6].text != "STEP") {
					loops = append(loops, loopWarn{l.Num, fmt.Sprintf("FOR loop with %.0f iterations without SLEEP may trigger loop detector", x[5].num-x[3].num+1)})
				}
				open = append(open, f)
			case "GOTO", "GOSUB":
				subs = subs || t.text == "GOSUB"
			case "OPTION":
				if after.text == "BASE" && toks[at+2].num == 1 {
					k.base = 1
				}
			case "ERROR":
				if at > 0 && toks[at-1].text == "ON" {
					k.err(l.Num, "ON ERROR NOT SUPPORTED")
				}
			}
			if t.text != "GOTO" && t.text != "GOSUB" && t.text != "THEN" && t.text != "ELSE" {
				continue
			}
			// The targets of a jump.
			list := t.text[0] == 'G'
			for j := at + 1; j < len(toks); j += 2 {
				switch x := toks[j]; {
				case x.kind == tNumber && p.Labels:
					k.err(l.Num, "JUMP TO LINE NUMBER %d IN LABEL PROGRAM", int(x.num))
				case x.kind == tNumber && !lines[int(x.num)]:
					k.err(l.Num, "UNDEFINED LINE %d", int(x.num))
				case x.kind == tNumber:
				case x.kind == tName && list && !isKeyword(x.text):
					jumps[x.text] = true
					if _, ok := c.labels[x.text]; !p.Labels {
						k.err(l.Num, "LABEL JUMP IN NUMBERED PROGRAM: %s", x.text)
					} else if !ok {
						k.err(l.Num, "UNDEFINED LABEL %s", x.text)
					}
				default:
					j = len(toks)
					continue
				}
				if !list || j+1 >= len(toks) || toks[j+1].text != "," {
					break
				}
			}
		}
		k.references(l.Num, toks)
		if !bad {
			k.fold(l.Num, toks)
		}
	}
	if !sleeps {
		for _, w := range loops {
			k.warn(w.line, "%s", w.text)
		}
	}
	slices.SortStableFunc(k.warns, func(a, b Fault) int { return a.Line - b.Line })
	if p.Labels {
		if _, ok := c.labels["START"]; !ok {
			k.err(0, "MISSING START: LABEL")
		}
		for _, name := range slices.Sorted(maps.Keys(c.labels)) {
			if name != "START" && !jumps[name] {
				k.warn(0, "Label '%s' is defined but never referenced", name)
			}
		}
	}
	if subs && !returns {
		k.err(0, "GOSUB WITHOUT RETURN STATEMENT")
	}
	if !ends && len(p.Lines) >= 10 {
		k.warn(0, "Program has no END statement - consider adding END for clarity")
	}
	code := len(p.Lines) - k.comments
	if want := code / 10; k.comments < want {
		k.warn(0, "Too few comments: %d for %d lines of code (want %d)", k.comments, code, want)
	}
	slices.SortStableFunc(k.errs, func(a, b Fault) int { return last(a.Line) - last(b.Line) })
	return Listing{k.listing(depth, now), len(k.errs), len(k.warns)}
}

// last puts what belongs to no line behind the rest.
func last(line int) int {
	if line == 0 {
		return 1 << 30
	}
	return line
}

func (k *checker) err(line int, f string, a ...any) {
	k.errs = append(k.errs, Fault{line, fmt.Sprintf(f, a...)})
}

func (k *checker) warn(line int, f string, a ...any) {
	k.warns = append(k.warns, Fault{line, fmt.Sprintf(f, a...)})
}

// source is a line as it was typed.
func (p *Program) source(l Line) string {
	if p.Labels {
		return l.Text
	}
	return fmt.Sprintf("%d %s", l.Num, l.Text)
}

func statements(toks []token) int {
	n, full := 0, false
	for _, t := range toks {
		if t.kind == tOp && t.text == ":" || t.kind == tEnd || t.kind == tComment {
			if full {
				n++
			}
			full = false
			if t.kind == tComment {
				break
			}
			continue
		}
		full = true
	}
	return n
}

func note(m map[string]*use, name string, line int, defined bool) {
	u := m[name]
	if u == nil {
		u = &use{}
		m[name] = u
	}
	list := &u.used
	if defined {
		list = &u.defined
	}
	if !slices.Contains(*list, line) {
		*list = append(*list, line)
	}
}

// references notes where the line defines and uses variables and functions.
func (k *checker) references(line int, toks []token) {
	word, param := "", ""
	depth := 0
	begin := true
	for i, t := range toks {
		if t.kind == tOp {
			switch t.text {
			case "(", "{":
				depth++
			case ")", "}":
				depth--
			case ":":
				word, param, depth, begin = "", "", 0, true
			}
			continue
		}
		if t.kind != tName {
			continue
		}
		next := toks[min(i+1, len(toks)-1)]
		jump := i > 0 && (toks[i-1].text == "GOTO" || toks[i-1].text == "GOSUB")
		_, builtin := functions[t.text]
		switch {
		case t.text == "THEN" || t.text == "ELSE":
			word, depth, begin = "", 0, true
			continue
		case isKeyword(t.text) || t.text == "IS" && word == "CASE" || t.text == "NEXT" && word == "GET":
			if begin {
				word = t.text
			}
		case jump || t.text == param || word == "PRINT" && i > 0 && toks[i-1].text == "COLOR" || t.text == "BLINK" || t.text == "REVERSEVIDEO":
		case word == "DEF" && strings.HasPrefix(t.text, "FN"):
			note(k.funcs, t.text, line, true)
			if i+2 < len(toks) {
				param = toks[i+2].text
			}
			word = "DEF="
		case strings.HasPrefix(t.text, "FN") && len(t.text) > 2, builtin, t.text == "EVAL", t.text == "SLEEP":
			note(k.funcs, t.text, line, false)
		case word == "DIM" && depth == 0:
			note(k.vars, t.text, line, true)
			k.dim(t.text, toks[i+1:])
		case depth > 0:
			note(k.vars, t.text, line, false)
		case begin || word == "LET":
			note(k.vars, t.text, line, true)
			word = "LET="
		case word == "FOR":
			note(k.vars, t.text, line, true)
			word = "FOR="
		case word == "INPUT", word == "GET", word == "COMMON" && next.kind != tName:
			note(k.vars, t.text, line, true)
		default:
			note(k.vars, t.text, line, false)
		}
		begin = false
	}
}

func (k *checker) dim(name string, x []token) {
	a := item{name: name}
	switch {
	case x[0].text == "{":
		a.size, a.about = "{}", "Associative array"
	case x[0].text == "(" && len(x) > 2 && x[1].kind == tNumber && x[2].text == ")":
		a.cells = int(x[1].num) - k.base + 1
		a.size, a.about = fmt.Sprintf("(%d)", int(x[1].num)), fmt.Sprintf("1D Array, %d elements", a.cells)
	case x[0].text == "(" && len(x) > 4 && x[1].kind == tNumber && x[2].text == "," && x[3].kind == tNumber && x[4].text == ")":
		a.cells = (int(x[1].num) - k.base + 1) * (int(x[3].num) - k.base + 1)
		a.size, a.about = fmt.Sprintf("(%d,%d)", int(x[1].num), int(x[3].num)), fmt.Sprintf("2D Array, %d elements", a.cells)
	default:
		a.size, a.about = "(VAR)", "Array, size set at run time"
	}
	k.arrays[name] = a
}

// fold repeats what the compiler works out in advance, for the report.
func (k *checker) fold(line int, toks []token) {
	toks = slices.Clone(toks)
	value := func(t token) (Value, bool) {
		switch t.kind {
		case tNumber:
			return num(t.num), true
		case tString:
			return str(t.text), true
		}
		return Value{}, false
	}
	show := func(t token) string {
		if t.kind == tString {
			return `"` + t.text + `"`
		} else if t.kind == tNumber {
			return format(t.num)
		}
		return t.text
	}
	replace := func(at, n int, v Value, kind, was string) {
		t := token{kind: tNumber, num: v.N}
		if v.Str {
			t = token{kind: tString, text: v.S}
		}
		t.at = toks[at].at
		k.folded = append(k.folded, change{line, kind, was, show(t)})
		toks = slices.Replace(toks, at, at+n, t)
	}
	try := func(f func() Value) (v Value, ok bool) {
		defer func() { recover() }()
		return f(), true
	}
	// How strongly the token holds the operand next to it.
	bind := func(t token) int {
		if t.kind == tOp || t.kind == tName {
			switch t.text {
			case "^":
				return 3
			case "*", "/", "MOD":
				return 2
			case "+", "-":
				return 1
			}
		}
		return 0
	}
	for again := true; again; {
		again = false
		for i := 0; i+3 < len(toks) && !again; i++ {
			f, ok := functions[toks[i].text]
			v, literal := value(toks[i+2])
			if toks[i].kind != tName || !ok || !f.pure || toks[i+1].text != "(" || !literal || toks[i+3].text != ")" {
				continue
			}
			if r, ok := try(func() Value { return f.do(nil, []Value{v}) }); ok {
				replace(i, 4, r, "FUNC_PRECOMPUTE", toks[i].text+"("+show(toks[i+2])+")")
				again = true
			}
		}
		for level := 3; level > 0 && !again; level-- {
			for i := 1; i+1 < len(toks); i++ {
				a, ok1 := value(toks[i-1])
				b, ok2 := value(toks[i+1])
				if !ok1 || !ok2 || toks[i].kind == tString || bind(toks[i]) != level || i > 1 && bind(toks[i-2]) >= level || i+2 < len(toks) && bind(toks[i+2]) > level {
					continue
				}
				if r, ok := try(func() Value { return binary(toks[i].text, a, b) }); ok {
					replace(i-1, 3, r, "CONSTANT_FOLD", show(toks[i-1])+" "+toks[i].text+" "+show(toks[i+1]))
					again = true
					break
				}
			}
		}
	}
}

func refs(list []int) string {
	if len(list) == 0 {
		return "-"
	}
	s := make([]string, len(list))
	for i, n := range list {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}

// wrapText folds a text at blanks.
func wrapText(s string, w int) []string {
	var out []string
	for len(s) > w {
		at := strings.LastIndexByte(s[:w+1], ' ')
		if at <= 0 {
			at = w
		}
		out = append(out, s[:at])
		s = strings.TrimLeft(s[at:], " ")
	}
	return append(out, s)
}

func typeOf(name string) string {
	if strings.HasSuffix(name, "$") {
		return "STRING"
	}
	return "NUMERIC"
}

func (k *checker) listing(depth []int, now time.Time) string {
	var b strings.Builder
	f := func(s string, a ...any) { fmt.Fprintf(&b, s, a...) }
	rule := strings.Repeat("-", 80) + "\n"
	name := strings.ToUpper(k.p.Name)
	if name == "" {
		name = "UNNAMED"
	}
	f("BASIC/3270BBS OPTIMIZING COMPILER v3.0.1 DATE: %s  \n SOURCE: %s.bas\n", strings.ToUpper(now.Format("02 Jan 2006 15:04:05")), name)
	f("NOOBJECT,NODECK,A(FULL),AG,LIST,OPTIMIZE(TIME),NEST,XREF,ESD,MAP;\n\n                  SOURCE  LISTING\n")
	head := "LINE"
	if k.p.Labels {
		head = "STMT"
		f("  STMT  NT  SOURCE TEXT\n")
	} else {
		f("  LINE  STMT  NT  SOURCE TEXT\n")
	}
	size := 0
	for i, l := range k.p.Lines {
		size += len(k.p.source(l)) + 1
		for j, t := range wrapText(l.Text, 61) {
			switch {
			case j > 0:
				f("%18s%s\n", "", t)
			case k.p.Labels:
				f("%6d  %2d  %s\n", l.Num, depth[i], t)
			default:
				f("%6d  %4d  %2d  %s\n", l.Num, i+1, depth[i], t)
			}
		}
		for n, list := range [][]Fault{k.errs, k.warns} {
			for _, e := range list {
				if e.Line != l.Num {
					continue
				}
				start, pad := [2]string{"****  ERROR: ", "----  WARNING: "}[n], [2]int{31, 33}[n]
				for j, t := range wrapText(e.Text, 79-pad) {
					if j == 0 {
						f("%18s%s%s\n", "", start, t)
					} else {
						f("%*s%s\n", pad, "", t)
					}
				}
			}
		}
	}
	f("\nCOMPILER DIAGNOSTIC MESSAGES\n")
	for n, list := range [][]Fault{k.errs, k.warns, nil} {
		title := [3]string{"ERRORS", "WARNINGS", "INFORMATIONAL"}[n]
		f("\n  %s:\n  %s   MESSAGE\n  ----   -------\n", title, head)
		for _, e := range list {
			if e.Line == 0 {
				f("  ----   %s\n", e.Text)
			} else {
				f("%6d   %s\n", e.Line, e.Text)
			}
		}
		if len(list) == 0 {
			f("  (NO %s)\n", [3]string{"ERRORS", "WARNINGS", "INFORMATIONAL MESSAGES"}[n])
		}
	}
	f("\n TOTAL ERRORS: %d    WARNINGS: %d    INFORMATIONAL: 0\n\nEND OF COMPILER DIAGNOSTIC MESSAGES\n\n", len(k.errs), len(k.warns))

	f("%s", "ATTRIBUTE AND CROSS-REFERENCE TABLE (FULL)\n\n  VARIABLE      TYPE      DEFINED       REFERENCED\n"+rule)
	vars := slices.Sorted(maps.Keys(k.vars))
	for _, v := range vars {
		d := refs(k.vars[v].defined)
		for i, t := range wrapText(refs(k.vars[v].used), 40) {
			if i == 0 {
				f("  %-12s  %-8s  %-12s  %s\n", v, typeOf(v), d, t)
			} else {
				f("%40s%s\n", "", t)
			}
		}
	}
	if len(vars) == 0 {
		f("  (NO VARIABLES)\n")
	}
	f("%s", "\nFUNCTION REFERENCE\n\n  NAME          TYPE        RETURN   DEFINED   USED AT\n"+rule)
	names := slices.Sorted(maps.Keys(k.funcs))
	own := 0
	for _, mine := range []bool{true, false} {
		for _, n := range names {
			if strings.HasPrefix(n, "FN") != mine {
				continue
			}
			u, kind, at := k.funcs[n], "BUILTIN", "n/a"
			if mine {
				own++
				kind, at = "USER-DEF", refs(u.defined)
			}
			f("  %-12s  %-10s  %-7s  %6s    %s\n", n, kind, typeOf(n), at, refs(u.used))
		}
	}
	if len(names) == 0 {
		f("  (NO FUNCTIONS USED)\n")
	}
	f("\n  USER-DEFINED FUNCTIONS: %d    BUILT-IN FUNCTIONS: %d\n", own, len(names)-own)
	f("%s", "\nDATA DICTIONARY\n\n  NAME          TYPE        DIM SIZE    DESCRIPTION\n"+rule)
	cells := 0
	for _, v := range vars {
		a, ok := k.arrays[v]
		if !ok {
			a.size, a.about = "-", "Simple variable"
		}
		cells += a.cells
		f("  %-12s  %-10s  %-10s  %s\n", v, typeOf(v), a.size, a.about)
	}
	if len(vars) == 0 {
		f("  (NO DATA ITEMS)\n")
	}
	f("\nOPTIMIZER REPORT\n\n  %s   TYPE              ORIGINAL                 OPTIMIZED\n  ----   ----              --------                 ---------\n", head)
	for _, c := range k.folded {
		f("%6d   %-16s  %-24s %s\n", c.line, c.kind, cutTo(c.was, 24), cutTo(c.is, 24))
	}
	if len(k.folded) == 0 {
		f("  (NO OPTIMIZATIONS APPLIED)\n")
	}
	f("\n  TOTAL OPTIMIZATIONS: %d\n\nLOAD MODULE STATISTICS\n\n", len(k.folded))
	f("  SOURCE LINES:         %6d\n  STATEMENTS:           %6d\n  TOTAL SIZE:           %6d bytes\n", len(k.p.Lines), len(k.p.Lines), size)
	f("  ARRAYS DEFINED:       %6d\n  ARRAY MEMORY:         %6d elements allocated\n\n", len(k.arrays), cells)
	return b.String()
}

func cutTo(s string, w int) string {
	if len(s) > w {
		return s[:w-3] + "..."
	}
	return s
}
