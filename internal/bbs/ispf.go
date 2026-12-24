package bbs

import (
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/basic"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// source is a file that is open in the source editor.
type source struct {
	name     string
	lines    []*sourceLine
	readOnly bool
	fixed    bool                                          // SAVE cannot give it another name
	save     func(name, text string) (now string, e error) // nil if it cannot be stored
	stored   bool                                          // it was saved at least once
	text     string                                        // as saved last

	top, left int
	at        spot // of the cursor: a line of the screen and a column; line 0 is the command line
	cmd, msg  string
	hi        string // BASIC or ASM
	numbers   bool
	ruler     bool
	find      string
	found     spot
	changed   bool
	undo      []undoStep
	fresh     bool // the message was just set
}

type sourceLine struct {
	text   string
	edited bool
	hidden bool
	cmd    string // a line command that waits for its other half
}

type undoStep struct {
	lines   []*sourceLine
	changed bool
}

const maxSources = 9

//go:embed data/ispf.txt
var editorHelp string

func newSource(name, text string) *source {
	f := &source{name: name, numbers: true}
	f.set(text)
	return f
}

func (f *source) set(text string) {
	f.lines = nil
	text = strings.TrimSuffix(strings.ReplaceAll(text, "\r", ""), "\n")
	for _, l := range strings.Split(text, "\n") {
		f.lines = append(f.lines, &sourceLine{text: strings.ReplaceAll(l, "\t", "    ")})
	}
}

func (f *source) String() string {
	var b strings.Builder
	n := len(f.lines)
	for n > 0 && f.lines[n-1].text == "" {
		n--
	}
	for _, l := range f.lines[:n] {
		b.WriteString(l.text + "\n")
	}
	return b.String()
}

// sourceRow is a row of the text area.
type sourceRow struct {
	line  int // -1 for the top, len(lines) for the bottom
	count int // of excluded lines
}

func (f *source) rows() []sourceRow {
	out := []sourceRow{{line: -1}}
	for i := 0; i < len(f.lines); i++ {
		if !f.lines[i].hidden {
			out = append(out, sourceRow{line: i})
			continue
		}
		n := i
		for i+1 < len(f.lines) && f.lines[i+1].hidden {
			i++
		}
		out = append(out, sourceRow{n, i - n + 1})
	}
	return append(out, sourceRow{line: len(f.lines)})
}

// rowOf finds the row in which a line is shown.
func (f *source) rowOf(line int) int {
	at := 0
	for i, r := range f.rows() {
		if r.line <= line {
			at = i
		}
	}
	return at
}

const sourceKeys = `Function Keys:
  F1 = Help overlay     F7/F8 = Scroll up/down
  F2 = File browser     F9 = Cycle open files (1-9)
  F3 = Exit             F10/F11 = Scroll left/right
  F4 = Help buffer      F12 = Save and exit
  F5 = ReFind
Commands:
  COLS = Column ruler   FIND txt      = Search for text
  RFIND = Repeat find   CHANGE old new (ALL)
  TOP/BOTTOM            LOCATE n      = Go to line n
  SAVE/CANCEL           RESET         = Clear all
  EDIT = File browser   CHECK         = Run BASIC check
  PRINT = Print to HELD output (SDSF)
  HI BASIC/ASM/OFF      NUMBER ON/OFF = Line numbers
  UNDO = Undo last line command
Line Commands:
  D n = Delete n lines      C     = Copy (CC block)
  I n = Insert n lines      M     = Move (MM block)
  X   = Exclude (XX block)  Press any key to close.`

// sourceEditor is the editor for programs. It returns when the last file is
// closed. lib may be nil; then other files cannot be opened.
func (s *Session) sourceEditor(f *source, lib *basic.Library) {
	files := []*source{f}
	n := 0
	scroll := scrollMode(s.Prefs().EditorScroll)
	overlay := ""
	for {
		f = files[n]
		size := s.Rows() - 3
		rows := f.rows()
		f.top = min(max(f.top, 0), max(0, len(rows)-size))
		show := rows[f.top:min(len(rows), f.top+size)]
		p := f.panel(s, n+1, scroll, show)
		switch overlay {
		case "keys":
			p.Freeze()
			popup(p, 2, 10, 61, yellow, colored('G', strings.Split(sourceKeys, "\n"))...)
		case "abandon":
			p.Freeze()
			popup(p, 8, 18, 45, red, "|R Changes have not been saved!", "", "|R Press F9 to abandon changes", "|R Press any other key to continue editing")
		}
		r := s.Show(p)
		if overlay != "" {
			if overlay == "abandon" && r.Key == tn3270.F9 {
				if files, n = slices.Delete(files, n, n+1), 0; len(files) == 0 {
					return
				}
			}
			overlay = ""
			continue
		}
		f.msg = ""
		amount := scrollMode(field(r, "scroll"))
		if amount != scroll {
			scroll = amount
			pr := s.Prefs()
			pr.EditorScroll = amount
			s.savePrefs(pr)
		}
		f.accept(r, show)
		f.at = spot{r.Row, r.Col}
		cmd := strings.TrimSpace(r.Values["cmd"])
		page := scrollBy(scroll, size, r.Row-2)
		closing, open := false, false
		switch r.Key {
		case tn3270.KeyEnter:
			f.lineCommands()
			if cmd == "" {
				f.nextLine(size)
				break
			}
			switch f.command(s, lib, cmd) {
			case "close":
				closing = true
			case "drop":
				f.changed = false
				closing = true
			case "browse":
				open = true
			case "check":
				if x := f.check(s, lib); x != nil {
					if len(files) == maxSources {
						f.msg = "Maximum files open (9)"
						break
					}
					files = append(files, x)
					n = len(files) - 1
				}
			}
			f.at = spot{1, 14}
		case tn3270.F1:
			overlay = "keys"
		case tn3270.F2:
			open = true
		case tn3270.F3:
			closing = true
		case tn3270.F4:
			if len(files) == maxSources {
				f.msg = "Maximum files open (9)"
				break
			}
			h := newSource("HELP", editorHelp)
			h.readOnly = true
			files = append(files, h)
			n = len(files) - 1
		case tn3270.F5:
			f.seek(size)
		case tn3270.F7:
			f.top -= page
		case tn3270.F8:
			f.top += page
		case tn3270.F9:
			n = (n + 1) % len(files)
		case tn3270.F10:
			f.left = max(0, f.left-8)
		case tn3270.F11:
			f.left = min(f.left+8, 200)
		case tn3270.F12:
			if !f.changed || f.store(f.name) {
				closing = true
			}
		}
		if closing {
			if f.changed {
				overlay = "abandon"
				continue
			}
			if files, n = slices.Delete(files, n, n+1), 0; len(files) == 0 {
				return
			}
		}
		if open && lib != nil {
			if name := s.fileBrowser(lib); name != "" {
				if i := slices.IndexFunc(files, func(x *source) bool { return x.name == name }); i >= 0 {
					n = i
				} else if len(files) == maxSources {
					f.msg = "Maximum files open (9)"
				} else if x, err := s.openSource(lib, name); err != nil {
					f.msg = err.Error()
				} else {
					files = append(files, x)
					n = len(files) - 1
				}
			}
		}
	}
}

func colored(c byte, lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = "|" + string(c) + " " + l
	}
	return out
}

// openSource opens a file of a program library.
func (s *Session) openSource(lib *basic.Library, name string) (*source, error) {
	file, text, err := lib.Source(name)
	if err != nil {
		return nil, err
	}
	f := newSource(file, text)
	f.bind(lib, strings.HasPrefix(name, "_") || strings.Contains(name, "/"))
	return f, nil
}

// bind lets the file be saved in a library.
func (f *source) bind(lib *basic.Library, readOnly bool) {
	if f.readOnly = readOnly; readOnly {
		return
	}
	f.save = func(name, text string) (string, error) {
		target, err := lib.Target(name)
		if err == nil && lib.Ext == ".bas" && strings.HasSuffix(target, ".bas") {
			err = basic.Editable(text)
		}
		if err == nil && len(text) > 256<<10 {
			err = basic.Error("FILE SIZE LIMIT EXCEEDED")
		}
		if err == nil {
			err = lib.Store(target, []byte(text))
		}
		return target, err
	}
}

func (f *source) store(name string) bool {
	if f.save == nil || f.readOnly {
		f.msg = "File is read-only"
		return false
	}
	text := f.String()
	now, err := f.save(name, text)
	if err != nil {
		f.msg = "Save failed: " + err.Error()
		if _, ok := err.(basic.Error); ok {
			f.msg = err.Error()
		}
		return false
	}
	f.name, f.stored, f.text, f.changed = now, true, text, false
	f.msg = "Saved " + now
	for _, l := range f.lines {
		l.edited = false
	}
	return true
}

func (f *source) panel(s *Session, n int, scroll string, show []sourceRow) *Panel {
	p := s.panel()
	what := "EDIT"
	if f.readOnly {
		what = "VIEW"
	}
	p.Text(0, 1, white, fmt.Sprintf("%s  %-16s", what, tn3270.Cut(f.name, 16)))
	if tn3270.Width(f.msg) <= 27 { // a longer one takes the whole row
		p.Text(0, 52, white, fmt.Sprintf("Columns %05d %05d", f.left+1, f.left+71))
	}
	p.Text(0, 24, red, tn3270.Cut(f.msg, 53))
	p.Text(0, 78, yellow, strconv.Itoa(n))
	p.Text(1, 1, white, "Command ===>")
	input(p, "cmd", 1, 14, 41, f.cmd, red)
	f.cmd = ""
	p.Text(1, 57, white, "Scroll ===>")
	input(p, "scroll", 1, 69, 6, scroll, red)
	cursor := false
	for i, x := range show {
		row := 2 + i
		if i == 0 && f.ruler {
			var b strings.Builder
			for c := f.left + 1; c <= f.left+71; c++ {
				switch {
				case c%10 == 0:
					b.WriteString(strconv.Itoa(c / 10 % 10))
				case c%5 == 0:
					b.WriteByte('+')
				default:
					b.WriteByte('-')
				}
			}
			p.Text(row, 1, blue, "******")
			p.Text(row, 8, blue, b.String())
			continue
		}
		switch {
		case x.line < 0:
			input(p, "top", row, 1, 6, "******", blue).Attr.HL = 0
			p.Text(row, 8, blue, strings.Repeat("*", 28)+" Top of Data "+strings.Repeat("*", 30))
			continue
		case x.line == len(f.lines):
			p.Text(row, 1, blue, "******")
			p.Text(row, 8, blue, strings.Repeat("*", 27)+" Bottom of Data "+strings.Repeat("*", 28))
			continue
		case x.count > 0:
			p.Field("p"+strconv.Itoa(i), row, 1, 6, "- - - ", turquoise)
			p.Text(row, 8, turquoise, tn3270.Cut(strings.Repeat("- ", 23)+fmt.Sprintf("%d Line(s) excluded", x.count), 71))
			continue
		}
		l := f.lines[x.line]
		mark := "''''''"
		if f.numbers {
			mark = fmt.Sprintf("%06d", x.line+1)
		}
		c := red
		if l.cmd != "" {
			mark, c = l.cmd, white
		}
		if l.edited {
			c = turquoise
		}
		if row == f.at.line {
			c, cursor = yellow, true
		}
		p.Field("p"+strconv.Itoa(i), row, 1, 6, mark, c)
		all := []rune(l.text)
		text := ""
		if f.left < len(all) {
			text = string(all[f.left:min(len(all), f.left+71)])
		}
		in := p.Field("t"+strconv.Itoa(i), row, 8, 71, text, green)
		in.Attrs = f.paint(l.text, len([]rune(text)))
	}
	if f.at.line > 1 && (cursor || f.at.line < p.Rows-1) && f.at.col >= 0 {
		p.Cursor(min(f.at.line, 1+len(show)), min(f.at.col, 78))
	} else {
		p.Cursor(1, 14)
	}
	return p
}

// paint works out the colors of the visible part of a line.
func (f *source) paint(line string, n int) []tn3270.Attr {
	if n == 0 || f.hi == "" && f.find == "" {
		return nil
	}
	all := make([]tn3270.Attr, len([]rune(line)))
	if len(all) != len(line) { // only plain text is colored
		return nil
	}
	switch f.hi {
	case "BASIC":
		for i, c := range basic.Paint(line, true) {
			all[i].Color = colorOf(c)
		}
	case "ASM":
		paintAsm(line, all)
	}
	if f.find != "" {
		up, find := strings.ToUpper(line), strings.ToUpper(f.find)
		for at := 0; ; {
			i := strings.Index(up[at:], find)
			if i < 0 {
				break
			}
			for j := range len(find) {
				all[at+i+j] = tn3270.Attr{Color: red, HL: underline}
			}
			at += i + len(find)
		}
	}
	return slices.Clone(all[f.left : f.left+n])
}

// accept takes the text and the line commands from the screen.
func (f *source) accept(r Response, show []sourceRow) {
	for i, x := range show {
		if x.line < 0 || x.line >= len(f.lines) {
			continue
		}
		l := f.lines[x.line]
		if v, ok := r.Values["p"+strconv.Itoa(i)]; ok {
			was := "''''''"
			switch {
			case l.cmd != "":
				was = l.cmd
			case x.count > 0:
				was = "- - -"
			case f.numbers:
				was = fmt.Sprintf("%06d", x.line+1)
			}
			if strings.TrimRight(v, " ") != was {
				l.cmd = lineCommand(v, was)
			}
		}
		v, ok := r.Values["t"+strconv.Itoa(i)]
		if !ok || f.readOnly {
			continue
		}
		all := []rune(l.text)
		old, rest := "", ""
		if f.left < len(all) {
			old = string(all[f.left:min(len(all), f.left+71)])
		}
		if len(all) > f.left+71 {
			rest = string(all[f.left+71:])
		}
		if v = strings.TrimRight(v, " "); v == strings.TrimRight(old, " ") {
			continue
		}
		text := v
		if f.left > 0 {
			text = tn3270.Fit(string(all[:min(len(all), f.left)]), f.left) + v
		}
		if rest != "" {
			text = tn3270.Fit(text, f.left+71) + rest
		}
		l.text, l.edited, f.changed = strings.TrimRight(text, " "), true, true
	}
}

var (
	commandRE = regexp.MustCompile(`^(CC|DD|MM|RR|UU|LL|XX|\)\)|\(\(|[DICMRULBAOX)(])(\d*)$`)
	leading   = regexp.MustCompile(`^(CC|DD|MM|RR|UU|LL|XX|\)\)|\(\(|[DICMRULBAOX)(])(.*)$`)
)

// lineCommand finds what was typed over a line number.
func lineCommand(v, was string) string {
	v = strings.ToUpper(strings.TrimRight(v, " "))
	v = strings.NewReplacer("UC", "U", "LC", "L").Replace(v)
	if x := strings.ReplaceAll(v, " ", ""); commandRE.MatchString(x) && len(x) < 6 {
		return x
	}
	// Leave out the characters that were there before.
	i := 0
	for i < len(v) && !strings.ContainsRune("DICMRULBAOX)(", rune(v[i])) {
		i++
	}
	m := leading.FindStringSubmatch(v[i:])
	if m == nil {
		return ""
	}
	out := m[1]
	at := i + len(m[1])
	for ; at < len(v); at++ {
		if v[at] < '0' || v[at] > '9' || at < len(was) && v[at] == was[at] && i == 0 {
			break
		}
		out += v[at : at+1]
	}
	return out
}

func (f *source) nextLine(size int) {
	if f.at.line < 2 {
		return
	}
	f.at = spot{f.at.line + 1, 8}
	if f.at.line >= size+2 {
		f.at.line = size + 1
		f.top++
	}
}

// lineCommands carries out the commands of the prefix area.
func (f *source) lineCommands() {
	type job struct {
		at, n int
		cmd   string
		block bool
	}
	var jobs []job
	block := map[string]int{}
	for i, l := range f.lines {
		m := commandRE.FindStringSubmatch(l.cmd)
		if m == nil {
			l.cmd = ""
			continue
		}
		count, _ := strconv.Atoi(m[2])
		if len(m[1]) == 2 {
			from, ok := block[m[1]]
			if !ok {
				block[m[1]] = i
				continue
			}
			delete(block, m[1])
			jobs = append(jobs, job{from, i - from + 1, m[1][:1], true})
			continue
		}
		jobs = append(jobs, job{i, max(count, 1), m[1], false})
	}
	if len(jobs) == 0 && len(block) == 0 {
		return
	}
	if f.readOnly && slices.ContainsFunc(jobs, func(j job) bool { return j.cmd != "X" }) {
		f.clearCommands()
		f.msg = "File is read-only"
		return
	}
	if len(block) > 0 {
		f.msg = "Block command incomplete"
		return
	}
	from, to := -1, -1
	for i, j := range jobs {
		switch j.cmd {
		case "C", "M":
			if from >= 0 {
				f.msg = "Only one copy or move at a time"
				return
			}
			from = i
		case "A", "B", "O":
			to = i
		}
	}
	if (from < 0) != (to < 0) {
		f.msg = "MOVE/COPY is pending"
		if from < 0 {
			f.msg = "Destination without C or M"
		}
		return
	}
	step := undoStep{changed: f.changed}
	for _, l := range f.lines {
		c := *l
		c.cmd = ""
		step.lines = append(step.lines, &c)
	}
	f.clearCommands()

	// Work on the lines by identity, so that no command moves the target of
	// another one.
	lines := slices.Clone(f.lines)
	part := func(j job) []*sourceLine { return lines[j.at:min(len(lines), j.at+j.n)] }
	touch := func() { f.changed = true }
	index := func(l *sourceLine) int { return slices.Index(f.lines, l) }
	if from >= 0 {
		j, d := jobs[from], jobs[to]
		if j.cmd == "M" && d.at >= j.at && d.at < j.at+j.n {
			f.msg = "Destination inside the block"
			return
		}
		var with []*sourceLine
		for _, l := range part(j) {
			with = append(with, &sourceLine{text: l.text, edited: true})
		}
		if d.cmd == "O" {
			for i, l := range part(job{at: d.at, n: max(len(with), d.n)}) {
				if len(with) > 0 {
					l.text, l.edited = lay(l.text, with[i%len(with)].text), true
				}
			}
		} else {
			at := index(lines[d.at])
			if d.cmd == "A" {
				at++
			}
			f.lines = slices.Insert(f.lines, at, with...)
		}
		if j.cmd == "M" {
			gone := part(j)
			f.lines = slices.DeleteFunc(f.lines, func(l *sourceLine) bool { return slices.Contains(gone, l) })
		}
		touch()
	}
	for _, j := range jobs {
		switch j.cmd {
		case "D":
			gone := part(j)
			f.lines = slices.DeleteFunc(f.lines, func(l *sourceLine) bool { return slices.Contains(gone, l) })
			touch()
		case "I":
			at := index(lines[j.at]) + 1
			for range min(j.n, 999) {
				f.lines = slices.Insert(f.lines, at, &sourceLine{edited: true})
			}
			touch()
		case "R":
			from, times := []*sourceLine{lines[j.at]}, min(j.n, 999)
			if j.block {
				from, times = part(j), 1
			}
			if at := index(from[len(from)-1]) + 1; at > 0 {
				for range times {
					for i, l := range from {
						f.lines = slices.Insert(f.lines, at+i, &sourceLine{text: l.text, edited: true})
					}
				}
			}
			touch()
		case "U", "L", ")", "(":
			shift := 2
			if (j.cmd == ")" || j.cmd == "(") && !j.block {
				if j.n > 1 {
					shift = min(j.n, 72)
				}
				j.n = 1
			}
			for _, l := range part(j) {
				was := l.text
				switch j.cmd {
				case "U":
					l.text = strings.ToUpper(was)
				case "L":
					l.text = strings.ToLower(was)
				case ")":
					l.text = strings.Repeat(" ", shift) + was
				case "(":
					l.text = was[min(shift, len(was)-len(strings.TrimLeft(was, " "))):]
				}
				l.edited = l.edited || l.text != was
			}
			touch()
		case "X":
			for _, l := range part(j) {
				l.hidden = true
			}
		}
	}
	if len(f.lines) == 0 {
		f.lines = []*sourceLine{{}}
	}
	if f.undo = append(f.undo, step); len(f.undo) > 20 {
		f.undo = f.undo[1:]
	}
}

func (f *source) clearCommands() {
	for _, l := range f.lines {
		l.cmd = ""
	}
}

// lay puts a text into the blanks of another one.
func lay(under, over string) string {
	a, b := []rune(under), []rune(over)
	for len(a) < len(b) {
		a = append(a, ' ')
	}
	for i, r := range b {
		if a[i] == ' ' {
			a[i] = r
		}
	}
	return strings.TrimRight(string(a), " ")
}

// command carries out a primary command. The result asks for something that
// concerns more than the file.
func (f *source) command(s *Session, lib *basic.Library, in string) string {
	word, arg, _ := strings.Cut(in, " ")
	word, arg = strings.ToUpper(word), strings.TrimSpace(arg)
	size := s.Rows() - 3
	switch word {
	case "SAVE":
		name := strings.Trim(arg, `"'`)
		if name == "" {
			name = f.name
		} else if f.fixed {
			f.msg = "SAVE takes no name here"
			break
		} else {
			name = strings.ToUpper(name)
			if !strings.Contains(name, ".") && lib != nil {
				name += lib.Ext
			}
		}
		f.store(name)
	case "CANCEL", "CAN":
		return "drop"
	case "END", "EXIT":
		return "close"
	case "FIND", "F":
		if arg == "" {
			f.msg = "FIND requires a text"
			break
		}
		f.find, f.found = strings.Trim(arg, `"'`), spot{0, -1}
		f.seek(size)
		return ""
	case "RFIND":
		f.seek(size)
	case "CHANGE", "CHG", "C":
		f.change(arg)
	case "LOCATE", "L", "LOC":
		n, err := strconv.Atoi(arg)
		if err != nil {
			f.msg = "LOCATE requires a number"
			break
		}
		f.top = f.rowOf(min(max(n, 1), len(f.lines)) - 1)
	case "TOP", "UP":
		f.top = 0
	case "BOTTOM", "BOT", "DOWN":
		f.top = 1 << 20
	case "COLS":
		f.ruler = !f.ruler
	case "NUMBER", "NUM", "NONUM", "NONUMBER":
		on := strings.ToUpper(arg)
		f.numbers = on == "ON" || on == "" && word[0:2] == "NU" && !f.numbers
		f.msg = "Number OFF"
		if f.numbers {
			f.msg = "Number ON"
		}
	case "HI", "HILITE":
		switch f.hi = strings.ToUpper(arg); f.hi {
		case "BASIC", "ASM":
			f.msg = f.hi + " highlighting"
		case "OFF", "":
			f.hi, f.msg = "", "Highlighting off"
		default:
			f.hi, f.msg = "", "HI BASIC/ASM or HI OFF"
		}
	case "RESET", "RES":
		for _, l := range f.lines {
			l.hidden, l.cmd = false, ""
		}
		f.hi, f.find, f.ruler = "", "", false
	case "UNDO":
		n := len(f.undo) - 1
		if n < 0 {
			f.msg = "Nothing to undo"
			break
		}
		f.lines, f.changed = f.undo[n].lines, f.undo[n].changed || f.stored
		f.undo = f.undo[:n]
		f.msg = "Undone"
	case "PRINT":
		d := document{Title: f.name, Lines: strings.Split(strings.TrimRight(f.String(), "\n"), "\n"), Wide: strings.HasSuffix(f.name, ".list")}
		for i, l := range d.Lines {
			d.Lines[i] = untag(l)
		}
		switch {
		case strings.HasSuffix(f.name, ".bas"):
			d.Kind, d.Program = "SRC", "BAS"
		case strings.HasSuffix(f.name, ".asm"):
			d.Kind, d.Program = "SRC", "ASM"
		}
		if _, err := hold(s.User().Name, d); err != nil {
			f.msg = "PRINT failed"
			break
		}
		f.msg = "Printed to HELD output"
	case "EDIT", "E":
		return "browse"
	case "CHECK":
		return "check"
	case "HELP":
		f.msg = "F1 = Help"
	default:
		f.msg = "Unknown command: " + word
	}
	return ""
}

// untag keeps what looks like a color tag from being taken for one.
func untag(s string) string { return strings.ReplaceAll(s, "<<", "< <") }

// seek goes to the next place where the text of FIND stands.
func (f *source) seek(size int) {
	if f.find == "" {
		f.msg = "No FIND active"
		return
	}
	find := strings.ToUpper(f.find)
	count := 0
	first, next := spot{-1, 0}, spot{-1, 0}
	for i, l := range f.lines {
		up := strings.ToUpper(l.text)
		for at := 0; at < len(up); {
			j := strings.Index(up[at:], find)
			if j < 0 {
				break
			}
			here := spot{i, at + j}
			if count++; first.line < 0 {
				first = here
			}
			if next.line < 0 && f.found.before(here) {
				next = here
			}
			at += j + len(find)
		}
	}
	if count == 0 {
		f.msg = "Not found"
		return
	}
	if next.line < 0 {
		next = first
	}
	f.found = next
	f.msg = fmt.Sprintf("Found %d matches", count)
	f.lines[next.line].hidden = false
	if next.col < f.left || next.col >= f.left+71 {
		f.left = max(0, next.col-35) / 8 * 8
	}
	row := f.rowOf(next.line)
	if row < f.top || row >= f.top+size {
		f.top = max(0, row-1)
	}
	f.at = spot{2 + row - f.top, 8 + next.col - f.left}
}

// words splits the operands of CHANGE, which may stand in quotation marks.
func operands(s string) []string {
	var out []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		if q := s[0]; q == '"' || q == '\'' {
			if i := strings.IndexByte(s[1:], q); i >= 0 {
				out = append(out, s[1:1+i])
				s = s[i+2:]
				continue
			}
		}
		w, rest, _ := strings.Cut(s, " ")
		out = append(out, w)
		s = rest
	}
	return out
}

func (f *source) change(arg string) {
	w := operands(arg)
	all := len(w) == 3 && strings.EqualFold(w[2], "ALL")
	if len(w) < 2 || len(w) == 3 && !all || len(w) > 3 || w[0] == "" {
		f.msg = "CHANGE old new (ALL)"
		return
	}
	if f.readOnly {
		f.msg = "File is read-only"
		return
	}
	find := strings.ToUpper(w[0])
	n := 0
	for _, l := range f.lines {
		up := strings.ToUpper(l.text)
		if len(up) != len(l.text) {
			continue
		}
		var b strings.Builder
		at := 0
		for all || n == 0 {
			i := strings.Index(up[at:], find)
			if i < 0 {
				break
			}
			b.WriteString(l.text[at:at+i] + w[1])
			at += i + len(find)
			n++
		}
		if at > 0 {
			l.text, l.edited = b.String()+l.text[at:], true
			if !all {
				break
			}
		}
	}
	if n == 0 {
		f.msg = "Not found"
		return
	}
	f.changed = true
	f.msg = fmt.Sprintf("Changed %d", n)
}

// check runs CHECK over a BASIC program and returns the listing.
func (f *source) check(s *Session, lib *basic.Library) *source {
	if lib == nil || !strings.HasSuffix(strings.ToLower(f.name), ".bas") {
		f.msg = "CHECK needs a .bas file"
		return nil
	}
	name := strings.TrimSuffix(f.name, ".bas")
	p, warn := basic.Parse(name, f.String())
	if len(warn) > 0 {
		f.msg = strings.TrimSuffix(strings.TrimPrefix(warn[0], "?WARNING: "), " (SKIPPED)")
		return nil
	}
	if len(p.Lines) == 0 {
		f.msg = "NO PROGRAM TO CHECK"
		return nil
	}
	file := strings.TrimLeft(name, "_") + ".list"
	l := basic.Check(p, s.now())
	if err := lib.Store(file, []byte(l.Text)); err != nil {
		f.msg = "Listing not saved"
	} else {
		f.msg = "Check complete - view " + file
	}
	x := newSource(file, l.Text)
	x.readOnly = true
	return x
}

// ---------------------------------------------------------------- files

// fileBrowser lets the user choose a file of a library. The result is empty
// if none was chosen.
func (s *Session) fileBrowser(lib *basic.Library) string {
	page, community, byDate := 0, false, false
	msg := ""
	for {
		who, sort := lib.User, "NAME"
		title := "USER FILES"
		if community {
			who, title = "community", "COMMUNITY FILES"
		}
		files := lib.Files(who)
		if byDate {
			sort = "DATE"
			slices.SortStableFunc(files, func(a, b basic.File) int { return b.Time.Compare(a.Time) })
		}
		size := s.Rows() - 4
		pages := max(1, (len(files)+2*size-1)/(2*size))
		page = min(max(page, 0), pages-1)
		show := files[min(len(files), page*2*size):min(len(files), (page+1)*2*size)]
		p := s.panel()
		p.Text(0, 1, white, fmt.Sprintf("FILE BROWSER - %s - Sort: %s - Page %d/%d", title, sort, page+1, pages))
		p.Text(1, 1, white, "Command ===>")
		input(p, "cmd", 1, 14, 17, "", red)
		p.Text(1, 38, turquoise, "Sort: U=User C=Community N=Name D=Date")
		for _, c := range []int{1, 41} {
			p.Text(2, c, pink, "S Filename           Size Date")
		}
		for i, f := range show {
			row, col := 3+i%size, 1+40*(i/size)
			input(p, "s"+strconv.Itoa(i), row, col, 1, "", turquoise)
			c := turquoise
			if strings.HasSuffix(f.Name, lib.Ext) {
				c = blue
			}
			p.Text(row, col+2, c, tn3270.Ellipsis(f.Name, 18))
			n := fmt.Sprintf("%5d", f.Size)
			if f.Size > 99999 {
				n = fmt.Sprintf("%4dK", f.Size/1024)
			}
			p.Text(row, col+21, yellow, n)
			p.Text(row, col+27, turquoise, s.local(store.Time(f.Time.Unix())).Format("02Jan"))
		}
		foot := "F3=Return  F7=Up  F8=Down  Any char=Select  D=Delete"
		p.Text(-1, 1, blue, foot)
		if msg != "" {
			p.Text(-1, 56, red, tn3270.Cut(msg, 23))
			msg = ""
		}
		p.Cursor(1, 14)
		r := s.Show(p)
		switch r.Key {
		case tn3270.F3:
			return ""
		case tn3270.F7:
			page--
			continue
		case tn3270.F8:
			page++
			continue
		case tn3270.KeyEnter:
		default:
			continue
		}
		switch strings.ToUpper(field(r, "cmd")) {
		case "U":
			community, page = false, 0
			continue
		case "C":
			community, page = true, 0
			continue
		case "N":
			byDate, page = false, 0
			continue
		case "D":
			byDate, page = true, 0
			continue
		}
		i, c := selected(r, "s")
		if i < 0 || i >= len(show) {
			continue
		}
		f := show[i]
		if c != "D" {
			if community && !strings.HasPrefix(f.Name, "_") {
				continue
			}
			return f.Name
		}
		if community {
			msg = "Read-only"
			continue
		}
		p.Freeze()
		popup(p, 6, 23, 35, red, "|R Delete file?", "", "|R "+tn3270.Cut(f.Name, 31), "", "|R Press F9 to DELETE", "|R Press any other key to cancel")
		if s.Show(p).Key == tn3270.F9 {
			if _, err := lib.Erase(f.Name); err != nil {
				msg = err.Error()
			} else {
				msg = "Deleted: " + f.Name
			}
		}
	}
}

func (s *Session) library(ext string) *basic.Library {
	root := map[string]string{".bas": "basic", ".asm": "assembler"}[ext]
	return &basic.Library{Root: root, User: strings.ToLower(s.User().Name), Ext: ext}
}
