package bbs

import (
	"fmt"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/outshine"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const calcHelpText = `SAVING AND OPENING (type these in the entry field at the top)
 /SAVE test1           saves this spreadsheet as test1
 /LOAD test1           loads your spreadsheet test1
 /FILES                shows all the spreadsheets you own (or /LIST)
 /RENAME test1 budget  renames your spreadsheet test1 to budget
 /LOAD SAMPLE          opens the built-in example of every function
 /EMAIL                mails this sheet as .xlsx to your own address
 Anything without the / goes into the current cell: 42, =A1*2, text.

KEYS
 Enter      store the entry field in the current cell, then go down one
            row; with the cursor on a cell (no entry change): select it
            A /command in the entry field is run instead: /SAVE BUDGET
 F1         this help; on a formula's function name: that function;
            with a /command in the entry field: the command list
 F3         back to the menu (asks first if there are unsaved changes)
 F5         top: row 1 of the current column      F6  home: cell A1
 F7 / F8    one page up / down                    F12 cancel typing
 F10 / F11  one page of columns left / right
 F22        on the grid: copy this sheet's bbs:// link (/SAVE first);
            in the entry field: paste the copied link (/link follows it)
 F23 / F24  virtual sessions (the sheet is kept as it is)

ENTERING
 =formula   Excel notation: =SUM(A1:A9)*2  =IF(B2>0,"yes","no")
            + - * / ^ & % = <> < > <= >=, $A$1 absolute, A1:B5 range
            A bad formula is refused; it stays in the entry field.
 12.5  50%  $1,200  TRUE   numbers, percents, money, logicals
 2026-11-23              ISO date, the same for everyone
 9/11/26  9-11-2026      imperial users: Sep 11; metric: 9 Nov 2026
                         (your Units profile setting; 2-digit years
                         00-29 = 2000s, 30-99 = 1900s; an impossible
                         date like 2/30/26 stays text)
 14:30  2:30 PM          times;  'text forces text ('/x stores /x)
 B12  SAVE               plain text; commands start with / (/B12, /SAVE)
 Grid A1:IV999 (256 columns, 999 rows). Errors: #DIV/0! #VALUE! #REF!
 #NAME? #NUM! #N/A, and #CIRC! for cells in a circular reference.
 Colours: typed numbers green, typed text turquoise, formula results
 white, errors red; /COLOR sets a cell's own colour. Too narrow
 columns show ####. A formula starting with DATE, TODAY, EDATE ...
 shows as a date (NOW as date and time). Blank cells count
 as 0 in arithmetic and are skipped by SUM, AVERAGE, COUNT ...
 Differences from Excel: a range used where one value is needed is
 #VALUE! (no implicit intersection); MOVE does not rewrite formulas
 that point at the moved cells.

FUNCTIONS (put the cursor on a name in a formula, then F1)`

const calcCommandsHead = `COMMANDS: type them in the entry field, starting with /, any case.
x* = optional. Without the / the text goes into the cell: SAVE is text.
 Capitals show the shortest form: /F, /FI ... /FILES all mean FILES,
 /FO is FORMAT, /DEL is DELETE. Shorter than that (/DE, /RE) is refused
 naming the candidates. /U /D /L /R move; a cell like /B12 jumps.
`

const calcCommandsTail = ` /bbs://...   follows a link (paste it with F22); F3 comes back.
 '/x stores the text /x. An unknown or failed command stays in the field.
 Sheets are your own: <you>_<NAME>.xlsx, standard Excel files. A sheet
 opened through someone's link is SHARED: you may change it, but only
 /SAVE name keeps your changes, as your own copy. The owner's file is
 never changed. SAMPLE is built in: change it freely, /SAVE name
 keeps a copy; the name SAMPLE is reserved. After a /RENAME, other
 sessions holding the old name, and old links to it, find nothing.`

// calcCommand is a command of the spreadsheet's entry field.
type calcCommand struct {
	names   string // the capitals are the shortest form
	args    string
	desc    string
	example string
}

var calcCommands = []calcCommand{
	{"Save", "name* REPLACE*", "save this sheet; REPLACE overwrites another sheet of yours", "/SAVE test1"},
	{"LOad Open", "name", "open one of your sheets, or the built-in SAMPLE", "/LOAD test1"},
	{"Files LIst", "", "your sheets and SAMPLE: S loads one, D deletes one", "/FILES"},
	{"New", "", "start an empty sheet", "/NEW"},
	{"REName", "old* new", "rename a sheet of yours (just new: the open one)", "/RENAME test1 budget"},
	{"DELete", "name", "delete one of your sheets (asks first)", "/DELETE test1"},
	{"Email", "", "mail this sheet as an .xlsx file to your own address", "/EMAIL"},
	{"Jump Goto", "cell", "make that cell current; the row may come first: /J 8N is N8; /N8 jumps too", "/J 8N   or   /JUMP N8   or   /N8"},
	{"U UP", "n*", "move the current cell up n rows (default 1)", "/U 5"},
	{"D DOwn", "n*", "move the current cell down n rows", "/D"},
	{"L LEft", "n*", "move the current cell left n columns", "/L 2"},
	{"R RIght", "n*", "move the current cell right n columns", "/R"},
	{"Top", "", "row 1 of the current column", "/TOP"},
	{"Bottom", "", "the last row that holds anything", "/BOTTOM"},
	{"HOme", "", "cell A1", "/HOME"},
	{"CLear", "range*", "empty cells: content, format and colour (default: this cell)", "/CLEAR A1:C10"},
	{"Copy", "from to", "copy; relative refs move, $ refs stay; a bigger target repeats the source, which fills a formula down", "/COPY B1 B2:B20"},
	{"Move", "from to", "move contents unchanged; the source becomes empty", "/MOVE A1:A5 C1"},
	{"Width", "col* n", "column width 1-50 (default: this column)", "/WIDTH B 12   or   /WIDTH A:C 5"},
	{"FOrmat FMt", "range* fmt", "GENERAL, FIXED n, COMMA n, PCT n, CUR n, DATE, DATETIME, ISO or TIME; n = decimals (2); DATE uses your order", "/FORMAT B1 CUR 2"},
	{"COLor COLour", "range colour", "WHITE BLUE TURQUOISE YELLOW PINK RED GREEN, or DEFAULT; it wins over the value colours, errors too", "/COLOR A1:D1 TURQUOISE"},
	{"SOrt", "range col A|D*", "sort the rows of range by column col, A ascending (default) or D", "/SORT A2:C20 B D"},
	{"RECalc", "", "recalculate (new RAND values, TODAY after midnight)", "/RECALC"},
	{"Help", "", "keys, navigation and the function index", "/HELP"},
}

// calcCommandNamed finds a command by a name or its beginning. Too short a
// beginning gives the names it could be, or none.
func calcCommandNamed(s string) (name string, could []string, least int) {
	for _, c := range calcCommands {
		names := strings.Fields(c.names)
		first := strings.ToUpper(names[0])
		for _, n := range names {
			full := strings.ToUpper(n)
			if !strings.HasPrefix(full, s) {
				continue
			}
			n := len(n) - len(strings.TrimLeft(n, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
			if s == full || len(s) >= n {
				return first, nil, 0
			}
			could, least = append(could, full), n
		}
	}
	return "", could, least
}

// usage is a command with its arguments, as the help shows it.
func (c calcCommand) usage() string {
	names := strings.Fields(c.names)
	s := "/" + names[0]
	if c.args != "" {
		s += " " + c.args
	}
	if len(names) > 1 {
		s += "   (also /" + names[1] + ")"
	}
	return s
}

func calcHelpGeneral() []string {
	l := strings.Split(calcHelpText, "\n")
	for _, c := range outshine.Categories() {
		for i, x := range fold([]string{strings.Join(outshine.Functions(c), " ")}, 58) {
			head := ""
			if i == 0 {
				head = c
			}
			l = append(l, fmt.Sprintf(" %-13s %s", head, x))
		}
	}
	return l
}

func calcHelpCommands() []string {
	l := strings.Split(calcCommandsHead, "\n")
	for _, c := range calcCommands {
		l = append(l, "|Y "+c.usage())
		for _, x := range fold([]string{c.desc}, 70) {
			l = append(l, "   "+x)
		}
		l = append(l, "|T   Example: "+c.example)
	}
	return append(append(l, ""), strings.Split(calcCommandsTail, "\n")...)
}

// calcHelpFunction explains a function; ok is false when there is none.
func calcHelpFunction(name string) ([]string, bool) {
	h, ok := outshine.Help(name)
	if !ok {
		return nil, false
	}
	l := []string{h.Name + "  (" + h.Category + ")", "|Y " + h.Syntax}
	for i, x := range fold([]string{h.Desc}, 72) {
		if i > 0 {
			x = " " + x
		}
		l = append(l, " "+x)
	}
	if len(h.Args) > 0 {
		l = append(l, "Arguments (x* = optional, may be left out)")
		for _, a := range h.Args {
			for i, x := range fold([]string{a[1]}, 54) {
				head := ""
				if i == 0 {
					head = a[0]
				}
				l = append(l, fmt.Sprintf("  %-16s %s", head, x))
			}
		}
	}
	example := "|TExample: " + h.Example
	if r := outshine.ExampleResult(h.Example); r != "" {
		example += "  -> " + r
	}
	var notes []string
	for _, x := range h.Notes {
		notes = append(notes, "|G"+x)
	}
	l = append(append(l, example), notes...)
	if h.Category == "Date and time" {
		l = append(l, "|GDates are Excel serial numbers (1 = 1900-01-01). Typed dates",
			"|Glike 9/11/26 follow your Units setting (imperial M/D/Y, metric D/M/Y).")
	}
	return l, true
}

// calcFrame draws a window with a text in its upper and lower edge.
func calcFrame(p *Panel, row, col, h, w int, c Color, head, foot string) {
	edge := func(s string) string {
		n := w - 2 - len(s)
		return "+" + strings.Repeat("-", n/2) + s + strings.Repeat("-", n-n/2) + "+"
	}
	p.Text(row, col, c, edge(head)).Text(row+h-1, col, c, edge(foot))
	for r := row + 1; r < row+h-1; r++ {
		p.Text(r, col, c, "|"+strings.Repeat(" ", w-2)+"|")
	}
}

// calcHelp shows a help window over the sheet.
func (s *Session) calcHelp(p *Panel, head string, lines []string) {
	const w = 76
	size := max(1, min(len(lines), p.Rows-7))
	for top := 0; !s.leave; {
		page := lines[top:min(top+size, len(lines))]
		q := p.Clone()
		foot := " any key closes "
		if len(lines) > size {
			foot = fmt.Sprintf(" %d-%d of %d  F7/F8 scroll  any other key closes ", top+1, top+len(page), len(lines))
		}
		col := (p.Cols - w) / 2
		calcFrame(q, 3, col, len(page)+2, w, turquoise, " Outshine Help: "+head+" ", foot)
		for i, l := range page {
			c := green
			if len(l) > 1 && l[0] == '|' {
				c, l = colorOf(l[1]), l[2:]
			} else if l != "" && l[0] != ' ' {
				c = white
			}
			q.Text(4+i, col, c, "|"+tn3270.Fit(l, w-2)+"|")
		}
		switch r := s.Show(q.Freeze()); r.Key {
		case tn3270.F7:
			top = max(0, top-size)
		case tn3270.F8:
			if top+size < len(lines) {
				top += size
			}
		default:
			return
		}
	}
}
