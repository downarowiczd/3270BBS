package bbs

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// editWidth is the number of characters in a line of the content editor.
const editWidth = 78

// spot is a position in a text.
type spot struct{ line, col int }

func (a spot) before(b spot) bool { return a.line < b.line || a.line == b.line && a.col < b.col }

// contentEditor is the editor for everything a user writes to be read by
// others.
type contentEditor struct {
	s       *Session
	head    string
	lines   []string
	top     int // first line on the screen
	at      spot
	changed bool
	msg     string
	find    string
	copied  string
	copy    bool
	doubt   map[int]bool // lines with misspelled words

	from, to spot // selection
	marking  bool // one end has been set
	selected bool
	size     int // text lines on the screen
	undo     *undo
}

// edit runs the content editor over text. When the user saves, save gets the
// text; a message from save keeps the editor open. The result is false when
// the edit was abandoned.
func (s *Session) edit(head, text string, save func(text string) string) bool {
	e := &contentEditor{s: s, head: head, size: s.Rows() - 2}
	if s.Rows() >= 32 {
		e.size -= 2
	}
	e.lines = strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	e.lines = fold(e.lines, editWidth)
	help, abandon := false, false
	for {
		p := e.panel()
		switch {
		case help:
			e.help(p)
		case abandon:
			q := (p.Rows - 2) / 2
			popup(p, q, 18, 44, red, "|R Press F9 to abandon the editor session", "|R All content will be lost.")
		}
		r := s.Show(p)
		e.msg = ""
		if help {
			help = false
			continue
		}
		if abandon {
			if r.Key == tn3270.F9 {
				return false
			}
			abandon = false
			continue
		}
		e.accept(r)
		done := false
		switch r.Key {
		case tn3270.F1:
			help = true
		case tn3270.F3:
			abandon = true
		case tn3270.F12:
			done = true
		case tn3270.KeyEnter:
			var cancel bool
			if done, cancel = e.command(field(r, "command")); cancel {
				return false
			}
		default:
			e.key(r.Key, r)
		}
		if done {
			if e.msg = save(e.text()); e.msg == "" {
				return true
			}
		}
	}
}

// text is the text without blanks at the ends of lines and without empty
// lines at its end.
func (e *contentEditor) text() string {
	l := make([]string, len(e.lines))
	for i := range l {
		l[i] = strings.TrimRight(e.lines[i], " ")
	}
	return strings.TrimRight(strings.Join(l, "\n"), "\n")
}

// fold breaks lines that are longer than width at the last blank.
func fold(in []string, width int) []string {
	var out []string
	for _, l := range in {
		r := []rune(strings.TrimRight(l, " "))
		for len(r) > width {
			cut := width
			for i := width; i > 0; i-- {
				if r[i] == ' ' {
					cut = i
					break
				}
			}
			out = append(out, strings.TrimRight(string(r[:cut]), " "))
			r = []rune(strings.TrimLeft(string(r[cut:]), " "))
		}
		out = append(out, string(r))
	}
	return out
}

// accept takes over what was typed on the screen.
func (e *contentEditor) accept(r Response) {
	for i := range e.size {
		v, ok := r.Values["l"+strconv.Itoa(i)]
		if !ok {
			continue
		}
		n := e.top + i
		v = strings.TrimRight(v, " ")
		if n < len(e.lines) && v == strings.TrimRight(e.lines[n], " ") || n >= len(e.lines) && v == "" {
			continue
		}
		for len(e.lines) <= n {
			e.lines = append(e.lines, "")
		}
		e.lines[n] = v
		e.changed = true
		delete(e.doubt, n)
	}
	if r.Row >= 2 && r.Row < 2+e.size {
		e.at = spot{e.top + r.Row - 2, max(r.Col-1, 0)}
	}
}

// statistics counts words, lines and paragraphs.
func statistics(lines []string) (words, count, paragraphs int) {
	inside := false
	for i, l := range lines {
		words += store.Words(l)
		if strings.TrimSpace(l) == "" {
			inside = false
			continue
		}
		count = i + 1
		if strings.TrimSpace(store.StripTags(l)) == "" {
			continue // a line of tags does not separate paragraphs
		}
		if !inside {
			paragraphs++
		}
		inside = true
	}
	return
}

func (e *contentEditor) panel() *Panel {
	p := e.s.panel()
	p.Buffer = true
	if e.msg != "" {
		p.Text(0, 1, turquoise, tn3270.Cut(e.msg, 78))
	} else {
		w, l, para := statistics(e.lines)
		p.Text(0, 1, turquoise, tn3270.Ellipsis(e.head, 56))
		p.Text(0, 59, green, fmt.Sprintf("Crsr: L%d | W%d L%d P%d", e.at.line+1, w, l, para))
		if e.changed {
			p.Text(0, 79, red, "*")
		}
	}
	p.Text(1, 1, white, "Command:")
	input(p, "command", 1, 11, 19, "", red)
	p.Text(1, 31, blue, "SAVE/CANCEL/FIND  F1=HELP!  F7=Up F8=Down")
	for i := range e.size {
		v, c := "", green
		n := e.top + i
		if n < len(e.lines) {
			v = e.lines[n]
		}
		if p.Rows < 32 && i >= e.size-2 {
			c = turquoise
		}
		if e.doubt[n] {
			c = yellow
		}
		in := p.Field("l"+strconv.Itoa(i), 2+i, 1, editWidth, v, c)
		if a, b, ok := e.selection(n); ok && b > a {
			in.Mark = &tn3270.Mark{From: a, To: b, HL: reverse}
		}
	}
	if p.Rows >= 32 {
		p.Text(-2, 1, blue, "F2=Spell F3=Exit F4=DelLine F5=InsBlw F6=InsAbv F9=Select F10=Center F11=CtrBox", reverse)
		p.Text(-1, 1, blue, "F12=Save&Exit F16=Copy F17=PasteAbv F18=PasteBlw F19=RFind F22=PasteLink", reverse)
	}
	if e.at.line < e.top || e.at.line >= e.top+e.size {
		e.at = spot{e.top, 0}
	}
	return p.Cursor(2+e.at.line-e.top, 1+min(e.at.col, editWidth-1))
}

func (e *contentEditor) help(p *Panel) {
	bot := e.s.srv.ai.careful
	lines := []string{
		"|Y F1  = Show this help                 F12 = Save and exit",
		"|Y F2  = Spell checker                  F13 = Center box to next empty row",
		"|Y F3  = Abandon edit session           F14 = Go to first line of text",
		"|Y F4  = Delete current line            F15 = Make left aligned box",
		"|Y F5  = Insert line below              F16 = Copy current line",
		"|Y F6  = Insert line above              F17 = Paste above cursor",
		"|Y F7  = Scroll up                      F18 = Paste below cursor",
		"|Y F8  = Scroll down                    F19 = Find next (same as RFIND)",
		"|Y F9  = Select text (press twice)      F21 = Insert SIGNATURE note",
		"|Y F10 = Center current line            F22 = Paste copied bbs:// link",
		"|Y F11 = Make centered box",
		"|Y Commands (on the Command: line):",
		"|Y SAVE      Save and exit              FIND text Find the text",
		"|Y CANCEL    Exit without saving        RFIND     Find next occurrence",
		"|Y TOP       Go to the first line       BOTTOM    Go to the last line",
	}
	if bot {
		lines = append(lines, "|Y IMPROVE   AI grammar/style fix       UNDO      Undo last AI change", "|Y TRANSLATE Foreign text to English")
	} else {
		lines = slices.Insert(lines, 11, "")
	}
	popup(p, 2, 1, 78, yellow, lines...)
	p.Text(2+len(lines)+1, 1, yellow, "└── Crsr: L4=cursor line  W=words L=lines P=paragraphs  *=changed ───────────┘")
}

func (e *contentEditor) command(c string) (save, cancel bool) {
	word, arg, _ := strings.Cut(c, " ")
	switch strings.ToUpper(word) {
	case "":
	case "SAVE":
		return true, false
	case "CANCEL":
		return false, true
	case "TOP":
		e.top, e.at = 0, spot{}
	case "BOTTOM":
		_, n, _ := statistics(e.lines)
		n = max(n, 1)
		e.top, e.at = max(0, n-e.size), spot{n - 1, 0}
	case "FIND", "F":
		e.find = strings.Trim(strings.TrimSpace(arg), `"'`)
		if e.find == "" {
			e.msg = "FIND what? Type FIND text"
			break
		}
		e.search(spot{0, -1})
	case "RFIND":
		e.search(e.at)
	case "IMPROVE":
		e.rewrite(improve)
	case "TRANSLATE":
		e.rewrite(translate)
	case "UNDO":
		e.msg = e.takeBack()
	default:
		e.msg = "Unknown command: " + tn3270.Cut(word, 30)
	}
	return false, false
}

// search moves to the next place behind from that holds the FIND text.
func (e *contentEditor) search(from spot) {
	if e.find == "" {
		e.msg = "No previous find."
		return
	}
	want := strings.ToLower(e.find)
	for n := range len(e.lines) + 1 {
		i := (from.line + n) % len(e.lines)
		l := []rune(strings.ToLower(e.lines[i]))
		start := 0
		if n == 0 {
			start = min(from.col+1, len(l))
		}
		if j := strings.Index(string(l[start:]), want); j >= 0 {
			e.at = spot{i, start + tn3270.Width(string(l[start:])[:j])}
			if i < e.top || i >= e.top+e.size {
				e.top = i
				e.doubt = nil
			}
			return
		}
	}
	e.msg = "Not found: " + e.find
}

func (e *contentEditor) scroll(to int) {
	e.top, e.doubt = max(to, 0), nil
	e.at = spot{e.top, 0}
}

func (e *contentEditor) key(k tn3270.AID, r Response) {
	n := min(e.at.line, len(e.lines)-1)
	cur := e.lines[n]
	switch k {
	case tn3270.F2:
		e.spell()
	case tn3270.F4:
		e.changed = true
		if len(e.lines) == 1 {
			e.lines[0] = ""
			return
		}
		e.replace(n, 1)
	case tn3270.F5:
		for len(e.lines) <= e.at.line {
			e.lines = append(e.lines, "")
		}
		n = e.at.line
		e.replace(n+1, 0, "")
		e.at = spot{n + 1, 0}
		if e.at.line >= e.top+e.size {
			e.top++
		}
	case tn3270.F6:
		e.replace(n, 0, "")
		e.at = spot{n, 0}
	case tn3270.F7:
		e.scroll(e.top - e.size)
	case tn3270.F8:
		if _, l, _ := statistics(e.lines); e.top+e.size <= l {
			e.scroll(e.top + e.size)
		}
	case tn3270.F9:
		e.mark(r)
	case tn3270.F10:
		if t := strings.TrimSpace(cur); t != "" {
			e.lines[n] = strings.Repeat(" ", max(0, (editWidth-tn3270.Width(t))/2)) + t
			e.changed = e.changed || e.lines[n] != cur
		}
	case tn3270.F11:
		e.replace(n, 1, box([]string{cur}, true)...)
	case tn3270.F13, tn3270.F15:
		last := n
		for last < len(e.lines) && strings.TrimSpace(e.lines[last]) != "" {
			last++
		}
		if last == n {
			last++
		}
		e.replace(n, last-n, box(e.lines[n:last], k == tn3270.F13)...)
	case tn3270.F14:
		e.scroll(0)
	case tn3270.F16:
		e.copied, e.copy = cur, true
		e.msg = "Line copied"
	case tn3270.F17, tn3270.F18:
		if !e.copy {
			e.msg = "No line copied yet - press F16 on a line first"
			return
		}
		if k == tn3270.F18 {
			n++
		}
		e.replace(n, 0, e.copied)
	case tn3270.F19:
		e.search(e.at)
	case tn3270.F21:
		sig, err := e.s.srv.DB.NoteBySubject(e.s.User().ID, "SIGNATURE")
		if err != nil {
			e.msg = "You have no SIGNATURE note"
			return
		}
		t := strings.Split(e.text(), "\n")
		e.lines = append(append(t, ""), fold(strings.Split(sig.Content, "\n"), editWidth)...)
		e.changed = true
	case tn3270.F22:
		link := e.s.clip()
		if link == "" {
			e.msg = "No link copied yet - PF22"
			return
		}
		for len(e.lines) <= e.at.line {
			e.lines = append(e.lines, "")
		}
		l := []rune(tn3270.Fit(e.lines[e.at.line], max(e.at.col, tn3270.Width(e.lines[e.at.line]))))
		c := min(e.at.col, len(l))
		joined := string(l[:c]) + link + string(l[c:])
		if tn3270.Width(joined) > editWidth {
			e.replace(e.at.line+1, 0, link)
			e.at = spot{e.at.line + 1, tn3270.Width(link)}
		} else {
			e.lines[e.at.line] = joined
			e.at.col = c + tn3270.Width(link)
		}
		e.changed = true
	}
}

// replace puts lines in the place of n lines from at, and moves the selection
// along with its text.
func (e *contentEditor) replace(at, n int, with ...string) {
	e.changed = true
	e.doubt = nil
	at = min(at, len(e.lines))
	n = min(n, len(e.lines)-at)
	e.lines = append(append(append([]string(nil), e.lines[:at]...), with...), e.lines[at+n:]...)
	d := len(with) - n
	if u := e.undo; u != nil && u.part && d != 0 {
		switch {
		case at < u.from.line || at == u.from.line && n == 0:
			u.from.line += d
			u.to.line += d
		case at <= u.to.line:
			u.to.line = max(u.from.line, u.to.line+d)
		}
	}
	if !e.selected && !e.marking {
		return
	}
	if e.selected && n > 0 && len(with) == 0 && e.from.line == at && e.to.line == at {
		e.selected = false
		return
	}
	move := func(s *spot, end bool) {
		switch {
		case s.line >= at+n && (n > 0 || s.line >= at):
			s.line += d
		case n > 0 && len(with) == 0 && s.line >= at && end:
			s.line = max(at-1, 0)
			s.col = max(0, tn3270.Width(e.lines[s.line])-1)
		case n > 0 && len(with) == 0 && s.line >= at:
			s.line, s.col = min(at, len(e.lines)-1), 0
		}
	}
	move(&e.from, false)
	if e.selected {
		move(&e.to, true)
	}
}

// box draws a frame around lines.
func box(lines []string, center bool) []string {
	w := 0
	t := make([]string, len(lines))
	for i, l := range lines {
		t[i] = tn3270.Cut(strings.TrimSpace(l), editWidth-4)
		w = max(w, tn3270.Width(t[i]))
	}
	pad := ""
	if center {
		pad = strings.Repeat(" ", max(0, (editWidth-w-4)/2))
	}
	rule := pad + "+" + strings.Repeat("-", w+2) + "+"
	out := []string{rule}
	for _, l := range t {
		if center {
			l = strings.Repeat(" ", (w-tn3270.Width(l))/2) + l
		}
		out = append(out, pad+"| "+tn3270.Fit(l, w)+" |")
	}
	return append(out, rule)
}

// mark handles F9: the first press sets one end of the selection, the second
// the other, a third removes it.
func (e *contentEditor) mark(r Response) {
	if r.Row < 2 || r.Row >= 2+e.size {
		e.msg = "Put the cursor on the text first"
		return
	}
	switch {
	case e.selected:
		if e.to.line < e.top || e.from.line >= e.top+e.size {
			e.msg = "Selection is off screen; scroll to it to unselect"
			return
		}
		e.selected, e.marking = false, false
		e.msg = "Selection removed."
	case !e.marking:
		e.from, e.marking = e.at, true
		e.msg = "Selection started. Move cursor and press F9 again."
	default:
		e.to, e.marking, e.selected = e.at, false, true
		if e.to.before(e.from) {
			e.from, e.to = e.to, e.from
		}
		chars := 0
		for n := e.from.line; n <= e.to.line; n++ {
			if a, b, ok := e.selection(n); ok {
				chars += b - a
			}
		}
		e.msg = fmt.Sprintf("%s, %s selected", plural(e.to.line-e.from.line+1, "line"), plural(chars, "character"))
	}
}

// selection returns the selected columns of line n.
func (e *contentEditor) selection(n int) (from, to int, ok bool) {
	if e.marking {
		return e.from.col, e.from.col + 1, n == e.from.line
	}
	if !e.selected || n < e.from.line || n > e.to.line {
		return 0, 0, false
	}
	if n < len(e.lines) {
		to = tn3270.Width(e.lines[n])
	}
	if n == e.from.line {
		from = e.from.col
	}
	if n == e.to.line {
		to = min(to, e.to.col+1)
	}
	return from, max(from, to), true
}

// spell is F2: the correction by a language model, if there is one, and the
// check with the dictionary.
func (e *contentEditor) spell() {
	corrected := e.correct()
	first, last, where := e.top, min(e.top+e.size, len(e.lines)), ""
	if e.selected {
		first, last, where = e.from.line, min(e.to.line+1, len(e.lines)), " in the selection"
	}
	e.doubt = map[int]bool{}
	bad := 0
	for n := first; n < last; n++ {
		l := e.lines[n]
		if e.selected {
			a, b, _ := e.selection(n)
			r := []rune(l)
			l = string(r[min(a, len(r)):min(b, len(r))])
		}
		if k := misspelled(l); k > 0 {
			bad += k
			e.doubt[n] = true
		}
	}
	switch {
	case corrected != "":
		e.msg = corrected
	case bad == 0:
		e.msg = "No spelling errors" + where
	default:
		e.msg = fmt.Sprintf(" Found %d misspelled words%s", bad, where)
	}
}

var (
	dictionary     map[string]bool
	dictionaryOnce sync.Once
	urlRE          = regexp.MustCompile(`\S+://\S+|\S+@\S+`)
)

// misspelled counts the words of a line that are not in dictionary.txt.
func misspelled(line string) int {
	dictionaryOnce.Do(func() {
		dictionary = map[string]bool{}
		f, err := os.Open("dictionary.txt")
		if err != nil {
			return
		}
		defer f.Close()
		for in := bufio.NewScanner(f); in.Scan(); {
			dictionary[strings.ToLower(strings.TrimSpace(in.Text()))] = true
		}
	})
	if len(dictionary) == 0 {
		return 0
	}
	n := 0
	line = urlRE.ReplaceAllString(store.StripTags(line), " ")
	for _, w := range strings.FieldsFunc(line, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' }) {
		w = strings.Trim(strings.ToLower(w), "'")
		if len(w) < 2 || dictionary[w] {
			continue
		}
		if base := strings.TrimSuffix(w, "'s"); base != w && dictionary[base] {
			continue
		}
		n++
	}
	return n
}
