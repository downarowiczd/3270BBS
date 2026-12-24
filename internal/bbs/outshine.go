package bbs

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/outshine"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// calcSheet is an open spreadsheet.
type calcSheet struct {
	s      *Session
	sh     *outshine.Sheet
	store  outshine.Store
	me     outshine.Owner
	owner  outshine.Owner // whose sheet it is
	shared bool           // it is another user's, opened through a link
	depth  int            // sheets opened from sheets

	col, row  int // the current cell
	left, top int // the first cell shown

	msg   string
	color Color
	entry string // what is typed but not stored yet
	kept  bool   // entry holds
	cur   int    // column to leave the cursor in, 0 for the entry field's first
	done  bool
}

// maxCalcDepth is how many sheets can wait for each other.
const maxCalcDepth = 8

// spreadsheet is Outshine.
func (s *Session) spreadsheet() { s.calcRun(s.newCalc(0)) }

func (s *Session) newCalc(depth int) *calcSheet {
	u := s.User()
	me := outshine.Owner{Name: u.Name, ID: u.ID}
	k := &calcSheet{s: s, me: me, owner: me, depth: depth, store: s.srv.sheets()}
	k.sh = k.blank()
	return k
}

// sheets is where the spreadsheets are kept.
func (s *Server) sheets() outshine.Store {
	return outshine.Store{Dir: "spreadsheets"}
}

func (k *calcSheet) blank() *outshine.Sheet { return outshine.New(k.order(), k.s.now) }

func (k *calcSheet) order() outshine.DateOrder {
	if k.s.User().Units == "metric" {
		return outshine.DayFirst
	}
	return outshine.MonthFirst
}

func (k *calcSheet) say(c Color, format string, a ...any) {
	k.msg, k.color = fmt.Sprintf(format, a...), c
}

// open shows another sheet in k.
func (k *calcSheet) open(sh *outshine.Sheet, owner outshine.Owner) {
	k.sh, k.owner, k.shared = sh, owner, owner.ID != k.me.ID
	k.col, k.row, k.left, k.top, k.kept = 0, 0, 0, 0, false
}

func (k *calcSheet) sample() bool { return outshine.IsSample(k.sh.Name) }

// openSheet follows a link to a spreadsheet.
func (s *Session) openSheet(owner, name string, depth int) string {
	u, err := s.srv.DB.UserByName(owner)
	if err != nil {
		return noLink
	}
	if depth >= maxCalcDepth {
		return "Too many changed sheets open through links - /SAVE or F3 first"
	}
	k := s.newCalc(depth)
	o := outshine.Owner{Name: u.Name, ID: u.ID}
	sh := k.blank()
	note, err := k.store.Load(o, name, sh)
	if err != nil {
		return noLink
	}
	k.open(sh, o)
	if k.shared {
		k.say(turquoise, "%s", k.sharedNote())
	}
	if note != "" {
		k.say(turquoise, "%s", note)
	}
	s.calcRun(k)
	return ""
}

func (k *calcSheet) sharedNote() string {
	return "Shared sheet of " + k.owner.Name + ": /SAVE name saves your own copy"
}

var sheetLink = regexp.MustCompile(`(?i)^bbs://sheet/([^/\s]+)/([A-Z0-9_-]{1,16})$`)

func (s *Session) calcRun(k *calcSheet) {
	for !s.leave && !k.done {
		s.at("spreadsheet")
		p := k.panel()
		k.msg = ""
		r := s.Show(p)
		k.step(p, r)
	}
}

const (
	calcEntryCol = 11
	calcGridCol  = 5
	calcGridRow  = 4
)

func calcRows(p *Panel) int { return p.Rows - calcGridRow - 2 }

// columns are the columns shown when left is the first one, with their
// places on the screen.
func (k *calcSheet) columns(width, left int) (cols, at []int) {
	x := calcGridCol
	for c := left; c < outshine.Cols; c++ {
		w := k.sh.Width(c)
		if x+w >= width && c > left {
			break
		}
		cols, at = append(cols, c), append(at, x)
		x += w + 1
	}
	return cols, at
}

// follow moves the view so that the current cell is in it.
func (k *calcSheet) followCell(rows, width int) {
	k.top = max(0, min(k.top, outshine.Rows-rows))
	if k.row < k.top {
		k.top = k.row
	}
	if k.row >= k.top+rows {
		k.top = k.row - rows + 1
	}
	if k.col < k.left {
		k.left = k.col
	}
	for {
		cols, _ := k.columns(width, k.left)
		if k.left >= k.col || cols[len(cols)-1] >= k.col {
			return
		}
		k.left++
	}
}

func (k *calcSheet) raw() string {
	if c := k.sh.Cell(k.col, k.row); c != nil {
		return c.Raw
	}
	return ""
}

func (k *calcSheet) panel() *Panel {
	p := k.s.fullPanel()
	rows := calcRows(p)
	k.followCell(rows, p.Cols)
	sh := k.sh
	head := "Outshine - (new sheet)"
	switch {
	case k.sample():
		head = "Outshine: SAMPLE (built-in example)"
	case k.shared:
		head = "Outshine - " + sh.Name + "  SHARED (" + k.owner.Name + ")"
	case sh.Name != "":
		head = "Outshine - " + sh.Name
	}
	if sh.Modified {
		p.Text(0, 1, yellow, "Modified")
	}
	title(p, head)
	p.Text(0, p.Cols-6, green, k.s.now().Format("15:04"))
	p.Text(1, 1, white, fmt.Sprintf("%-5s", outshine.CellName(k.col, k.row))).Text(1, 7, turquoise, "==>")
	limit := p.Cols - calcEntryCol - 1
	entry := k.raw()
	if k.kept {
		entry = k.entry
	}
	if n := tn3270.Width(entry); n > limit {
		if k.msg == "" {
			k.say(yellow, "Cell text has %d characters, too long to edit here: typing replaces it", n)
		}
		entry = ""
	}
	input(p, "calcEntry", 1, calcEntryCol, limit, entry, yellow)

	cols, at := k.columns(p.Cols, k.left)
	for i, c := range cols {
		w := sh.Width(c)
		name := outshine.ColName(c)
		text := tn3270.Fit(strings.Repeat(" ", max(0, (w-len(name))/2))+name, w)
		if c == k.col {
			p.Text(3, at[i], white, text, reverse)
		} else {
			p.Text(3, at[i], blue, text)
		}
	}
	for y := range rows {
		row := k.top + y
		if row >= outshine.Rows {
			break
		}
		if row == k.row {
			p.Text(calcGridRow+y, 1, white, fmt.Sprintf("%3d", row+1), reverse)
		} else {
			p.Text(calcGridRow+y, 1, blue, fmt.Sprintf("%3d", row+1))
		}
		for i, c := range cols {
			text, color := k.look(c, row)
			if c == k.col && row == k.row {
				p.Text(calcGridRow+y, at[i], color, text, reverse)
			} else {
				p.Text(calcGridRow+y, at[i], color, text)
			}
		}
	}
	if k.msg == "" {
		k.say(green, "%s", k.about())
		if len(sh.Circular) > 0 && k.color == green && k.msg == "" {
			k.say(red, "%s", k.circular())
		}
	}
	p.Text(-2, 1, k.color, tn3270.Cut(k.msg, p.Cols-2))
	keys(p, blue, "F1=Help F3=Exit F5=Top F6=Home F7/F8=Up/Down F10/F11=Left/Right F22=Link")
	p.CursorTo("calcEntry")
	if k.cur > 0 {
		p.Cursor(1, k.cur)
	}
	k.cur = 0
	return p
}

var calcColors = [...]Color{green, blue, red, pink, green, turquoise, yellow, white}

// look is a cell as the grid shows it.
func (k *calcSheet) look(col, row int) (string, Color) {
	w := k.sh.Width(col)
	c := k.sh.Cell(col, row)
	if c == nil {
		return strings.Repeat(" ", w), green
	}
	v := c.Value()
	color := green
	switch {
	case c.Format.Color != 0:
		color = calcColors[c.Format.Color]
	case v.Kind == outshine.Failed:
		color = red
	case c.Formula():
		color = white
	case v.Kind == outshine.Text:
		color = turquoise
	}
	text, align := outshine.Show(v, c.Format, k.order(), w)
	text = strings.Map(func(r rune) rune {
		if r < ' ' {
			return ' '
		}
		return r
	}, text)
	n := tn3270.Width(text)
	switch {
	case n >= w:
	case align == outshine.Right:
		text = strings.Repeat(" ", w-n) + text
	case align == outshine.Center:
		text = strings.Repeat(" ", (w-n)/2) + text
	}
	return tn3270.Fit(text, w), color
}

// about tells more of the current cell than the grid can show.
func (k *calcSheet) about() string {
	c := k.sh.Cell(k.col, k.row)
	if c == nil {
		return ""
	}
	v, f := c.Value(), c.Format
	var out []string
	full := outshine.Full(v, f, k.order())
	switch {
	case v.Kind == outshine.Number && f.Kind != outshine.FmtGeneral:
		out = append(out, "Value: "+full+" ("+outshine.Full(v, outshine.Format{}, k.order())+")")
	case c.Formula():
		out = append(out, "Value: "+full)
	}
	if f.Kind != outshine.FmtGeneral {
		out = append(out, "Format: "+f.String())
	}
	if f.Color != 0 {
		out = append(out, "Colour: "+outshine.ColorNames[f.Color])
	}
	return strings.Join(out, "   ")
}

func (k *calcSheet) circular() string {
	s := "Circular reference:"
	for i, c := range k.sh.Circular {
		if i == 5 {
			s += " ..."
			break
		}
		s += " " + c.String()
	}
	return s + " (shown as #CIRC!)"
}

// at finds the cell at a place of the screen.
func (k *calcSheet) at(p *Panel, row, col int) (c, r int, ok bool) {
	r = k.top + row - calcGridRow
	if row < calcGridRow || row >= calcGridRow+calcRows(p) || r >= outshine.Rows {
		return 0, 0, false
	}
	cols, at := k.columns(p.Cols, k.left)
	for i := range cols {
		if col >= at[i]-1 && col < at[i]+k.sh.Width(cols[i]) {
			return cols[i], r, true
		}
	}
	return 0, 0, false
}

func (k *calcSheet) move(col, row int) {
	k.col = max(0, min(col, outshine.Cols-1))
	k.row = max(0, min(row, outshine.Rows-1))
}

func (k *calcSheet) step(p *Panel, r Response) {
	in := p.Input("calcEntry")
	entry := strings.TrimRight(r.Values["calcEntry"], " ")
	changed := entry != strings.TrimRight(in.Value, " ") || k.kept
	k.entry, k.kept = entry, changed
	command := strings.HasPrefix(entry, "/")
	switch r.Key {
	case tn3270.F1:
		if r.Row == 1 {
			k.cur = r.Col
		}
		in.Value = entry
		switch {
		case command:
			k.s.calcHelp(p, "COMMANDS", calcHelpCommands())
		case strings.HasPrefix(entry, "=") && r.Row == 1:
			if f := outshine.FunctionAt(entry, r.Col-calcEntryCol); f != "" {
				l, _ := calcHelpFunction(f)
				k.s.calcHelp(p, f, l)
				return
			}
			fallthrough
		default:
			k.s.calcHelp(p, "HELP", calcHelpGeneral())
		}
	case tn3270.F3:
		k.kept = false
		if k.mayLeave(p) {
			k.done = true
		}
	case tn3270.F5:
		k.kept = false
		k.move(k.col, 0)
	case tn3270.F6:
		k.kept = false
		k.move(0, 0)
		k.left, k.top = 0, 0
	case tn3270.F7:
		k.page(-calcRows(p))
	case tn3270.F8:
		k.page(calcRows(p))
	case tn3270.F10:
		k.pageCols(p, -1)
	case tn3270.F11:
		k.pageCols(p, 1)
	case tn3270.F12:
		k.kept = false
		k.say(turquoise, "Cancelled")
	case tn3270.F22:
		k.link(p, r, in)
	case tn3270.KeyEnter:
		col, row, onCell := k.at(p, r.Row, r.Col)
		switch {
		case command && changed:
			k.kept = false
			if !k.command(p, strings.TrimSpace(entry[1:])) {
				k.kept = true
			}
			return
		case changed && !k.enter(entry):
			return
		}
		k.kept = false
		if onCell {
			k.move(col, row)
		} else {
			k.move(k.col, k.row+1)
		}
	}
}

// enter stores an entry in the current cell.
func (k *calcSheet) enter(entry string) bool {
	if err := k.sh.Set(k.col, k.row, entry); err != nil {
		k.say(red, "%v", err)
		return false
	}
	return true
}

func (k *calcSheet) page(n int) {
	row, top := k.row, k.top
	k.move(k.col, k.row+n)
	k.top = max(0, min(k.top+n, outshine.Rows-max(n, -n)))
	switch {
	case row != k.row || top != k.top:
	case n < 0:
		k.say(turquoise, "Top of sheet")
	default:
		k.say(turquoise, "Bottom of sheet (row %d)", outshine.Rows)
	}
}

func (k *calcSheet) pageCols(p *Panel, dir int) {
	was, left := k.col, k.left
	cols, _ := k.columns(p.Cols, k.left)
	if dir > 0 {
		next := cols[len(cols)-1] + 1
		if next >= outshine.Cols {
			k.move(outshine.Cols-1, k.row)
		} else {
			k.left = next
			k.move(k.col+next-left, k.row)
		}
	} else if k.left == 0 {
		k.move(0, k.row)
	} else {
		// The page before ends where this one begins.
		first := k.left - 1
		for first > 0 {
			c, _ := k.columns(p.Cols, first-1)
			if c[len(c)-1] < left-1 {
				break
			}
			first--
		}
		k.left = first
		k.move(k.col-(left-first), k.row)
	}
	if was == k.col && left == k.left {
		if dir < 0 {
			k.say(turquoise, "Left edge of sheet (column A)")
		} else {
			k.say(turquoise, "Right edge of sheet (column IV)")
		}
	}
}

// link pastes the copied link into the entry field, or copies the link of
// the sheet when the cursor is on the grid.
func (k *calcSheet) link(p *Panel, r Response, in *tn3270.Input) {
	if r.Row < calcGridRow-1 {
		v, msg := k.s.pasteInto(in, r)
		if msg != "" {
			k.say(turquoise, "%s", msg)
			return
		}
		k.entry, k.kept = v, true
		k.say(turquoise, "Link pasted - Enter stores it; /link follows it")
		return
	}
	switch {
	case k.sample():
		k.say(red, "The built-in SAMPLE has no link: /SAVE name, then F22")
	case k.sh.Name == "":
		k.say(turquoise, "/SAVE the sheet first, then F22 copies its link")
	default:
		l := "bbs://sheet/" + strings.ToLower(k.owner.Name) + "/" + k.sh.Name
		k.s.setClip(l)
		k.say(turquoise, "Link copied: %s", l)
	}
}

// window draws a question over the sheet.
func (k *calcSheet) window(p *Panel, head string, frame Color, lines ...string) Response {
	const w = 48
	if k.entry != "" {
		p.Input("calcEntry").Value = k.entry
	}
	q := p.Clone()
	col := (p.Cols - w) / 2
	q.Text(-2, 0, green, strings.Repeat(" ", p.Cols))
	calcFrame(q, 5, col, len(lines)+2, w, frame, " "+head+" ", "")
	for i, l := range lines {
		c := green
		if i < 2 {
			c = white
		}
		q.Text(6+i, col, c, "|"+tn3270.Fit(l, w-2)+"|")
	}
	return k.s.Show(q.Freeze())
}

// mayLeave asks before changes are lost.
func (k *calcSheet) mayLeave(p *Panel) bool {
	if !k.sh.Modified {
		return true
	}
	if k.sh.Name == "" || k.shared || k.sample() {
		r := k.window(p, "UNSAVED CHANGES", yellow, "The sheet has unsaved changes.", "",
			"F12   = cancel, then /SAVE name keeps a copy", "F9    = discard the changes and continue", "(any other key cancels too)")
		switch r.Key {
		case tn3270.F9:
			return true
		case tn3270.KeyEnter:
			k.say(turquoise, "Type /SAVE name to keep your own copy")
			return false
		}
	} else {
		r := k.window(p, "UNSAVED CHANGES", yellow, "The sheet has unsaved changes.", "",
			"Enter = /SAVE and continue", "F9    = discard the changes and continue", "F12   = cancel (any other key too)")
		switch r.Key {
		case tn3270.F9:
			return true
		case tn3270.KeyEnter:
			return k.save("")
		}
	}
	k.say(turquoise, "Cancelled")
	return false
}

func (k *calcSheet) save(args string) bool {
	word := strings.Fields(strings.ToUpper(args))
	name := k.sh.Name
	replace := false
	switch {
	case len(word) == 0 && k.sample():
		k.say(red, "SAMPLE is built in: /SAVE name saves your own copy")
		return false
	case len(word) == 0 && k.shared:
		k.say(red, "%s", k.sharedNote())
		return false
	case len(word) == 0 && name == "":
		k.say(red, "/SAVE needs a name, e.g. /SAVE BUDGET")
		return false
	case len(word) > 2 || len(word) == 2 && word[1] != "REPLACE":
		k.say(red, "/SAVE name* REPLACE* (* = optional)")
		return false
	case len(word) > 0:
		name, replace = word[0], len(word) == 2
	}
	switch {
	case outshine.IsSample(name):
		k.say(red, "SAMPLE is reserved for the built-in example - pick another name")
		return false
	case !outshine.ValidName(name):
		k.say(red, "%v", outshine.ErrNameRule)
		return false
	case !replace && (k.shared || name != k.sh.Name) && k.store.Exists(k.me, name):
		k.say(red, "Sheet %s exists - /SAVE %s REPLACE overwrites it", name, name)
		return false
	}
	if err := k.store.Save(k.me, name, k.sh); err != nil {
		log.Printf("outshine: %s: %v", k.me.Name, err)
		k.say(red, "SAVE failed: %v", publicError(err))
		return false
	}
	k.owner, k.shared = k.me, false
	k.say(turquoise, "Saved %s", name)
	return true
}

// publicError hides the paths that errors of the file system name.
func publicError(err error) error {
	var p interface{ Unwrap() error }
	if errors.As(err, &p) {
		if e := p.Unwrap(); e != nil {
			return e
		}
	}
	return err
}

func (k *calcSheet) load(p *Panel, name string) bool {
	name = strings.ToUpper(name)
	sample := outshine.IsSample(name)
	if !sample && !k.store.Exists(k.me, name) {
		k.say(red, "No sheet %s - /FILES lists yours", name)
		return false
	}
	if !k.mayLeave(p) {
		return false
	}
	if sample {
		k.open(outshine.Sample(k.order(), k.s.now), k.me)
		k.say(turquoise, "SAMPLE loaded: change it freely, /SAVE name keeps a copy")
		return true
	}
	sh := k.blank()
	note, err := k.store.Load(k.me, name, sh)
	if err != nil {
		k.say(red, "%s: %v", name, publicError(err))
		return false
	}
	k.open(sh, k.me)
	k.say(turquoise, "Loaded %s", name)
	if note != "" {
		k.say(turquoise, "Loaded %s (%s)", name, note)
	}
	return true
}

// remove deletes one of the user's sheets after asking.
func (k *calcSheet) remove(p *Panel, name string) {
	name = strings.ToUpper(name)
	switch {
	case outshine.IsSample(name):
		k.say(red, "SAMPLE is built in and cannot be deleted")
		return
	case !k.store.Exists(k.me, name):
		k.say(red, "No sheet %s", name)
		return
	}
	r := k.window(p, "DELETE", red, "Delete sheet "+name+"? This cannot be undone.", "",
		"F9  = delete it", "F12 = cancel (any other key too)")
	if r.Key != tn3270.F9 {
		k.say(turquoise, "Cancelled")
		return
	}
	if err := k.store.Delete(k.me, name); err != nil {
		k.say(red, "DELETE failed: %v", publicError(err))
		return
	}
	if !k.shared && k.sh.Name == name {
		// What is on the screen is now a sheet that was never saved.
		k.sh.Name, k.sh.Modified = "", true
	}
	k.say(turquoise, "Deleted %s", name)
}

// files lists the user's sheets.
func (k *calcSheet) files() bool {
	s := k.s
	first := 0
	msg, color := "", red
	for !s.leave {
		s.at("spreadsheet")
		list, err := k.store.List(k.me)
		if err != nil {
			k.say(red, "/FILES failed: %v", publicError(err))
			return false
		}
		p := s.fullPanel()
		title(p, "Outshine - spreadsheets of "+k.me.Name)
		p.Text(1, 1, green, fmt.Sprintf("%d sheet(s) of your own", len(list)))
		bar := strings.Repeat("=", (p.Cols-2-6)/2)
		p.Text(2, 1, blue, bar+"SHEETS"+bar)
		p.Text(3, 1, turquoise, "S Name              Size      Saved")
		size := p.Rows - 6
		first = max(0, min(first, len(list)+1-size))
		names := []string{}
		for i := first; i <= len(list) && i < first+size; i++ {
			row := 4 + i - first
			input(p, "sel"+strconv.Itoa(row), row, 1, 1, "", yellow)
			if i == 0 {
				p.Text(row, 3, green, fmt.Sprintf("%-16s (built-in example)", outshine.SampleName))
				names = append(names, outshine.SampleName)
				continue
			}
			x := list[i-1]
			p.Text(row, 3, green, fmt.Sprintf("%-16s %9d  %s", x.Name, x.Size, x.Time.In(s.now().Location()).Format("2006-01-02 15:04")))
			names = append(names, x.Name)
		}
		p.Text(-2, 1, color, msg)
		keys(p, blue, "S=Load D=Delete (or cursor on a row + Enter)  F3=Back  F7/F8=Scroll")
		msg, color = "", red
		r := s.Show(p)
		switch r.Key {
		case tn3270.F3:
			return false
		case tn3270.F7:
			first -= size
			continue
		case tn3270.F8:
			first += size
			continue
		case tn3270.KeyEnter:
		default:
			continue
		}
		row, char := selected(r, "sel")
		if char == "" {
			if row = r.Row; row < 4 || row >= 4+len(names) || r.Col < 2 {
				continue
			}
			char = "S"
		}
		name := names[row-4]
		switch char {
		case "S":
			if k.load(p, name) {
				return true
			}
			msg, color, k.msg = k.msg, k.color, ""
		case "D":
			k.remove(p, name)
			msg, color, k.msg = k.msg, k.color, ""
		default:
			msg = "Use S to load or D to delete"
		}
	}
	return true
}

// mail sends the sheet to the user's own address.
func (k *calcSheet) mail() bool {
	s, u := k.s, k.s.User()
	fail := func(m string) bool { k.say(red, "%s", m); return false }
	if !s.srv.mailEnabled() {
		return fail("Email functionality not configured")
	}
	if u.Email == "" {
		return fail("No email address in your profile")
	}
	b, err := k.sh.Bytes(u.ID)
	if err != nil {
		return fail("Could not build the .xlsx file")
	}
	if len(b) > 5<<20 {
		return fail("Sheet too large to email (over 5 MB)")
	}
	if err := s.srv.mayMail(u, 1); err != nil {
		return fail(err.Error())
	}
	name := k.sh.Name
	if name == "" {
		name = "outshine"
	}
	bbs := s.srv.Cfg().BBSName
	err = s.srv.sendOut(letter{To: []string{u.Email}, Subject: "Outshine spreadsheet " + name,
		Text:  fmt.Sprintf("Attached is your %s spreadsheet %s from %s, as an Excel .xlsx file.", "Outshine", name, bbs),
		Files: []mailFile{{name + ".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", b}}})
	if err != nil {
		log.Printf("Outshine: /EMAIL for %s failed: %v", u.Name, err)
		return fail("Email failed - please try again later")
	}
	k.say(turquoise, "Sent %s to your email", name)
	return true
}

// cellOf reads the name of a cell; its row may come first.
func cellOf(s string) (outshine.Ref, bool) {
	if i := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }); i > 0 {
		s = s[i:] + s[:i]
	}
	return outshine.ParseRef(s)
}

// colSpan reads a column or two of them with a colon.
func colSpan(s string) (from, to int, ok bool) {
	a, b, two := strings.Cut(s, ":")
	if !two {
		b = a
	}
	from, ok = outshine.ParseCol(a)
	to, ok2 := outshine.ParseCol(b)
	if from > to {
		from, to = to, from
	}
	return from, to, ok && ok2 && to < outshine.Cols
}

// command runs what is typed after a slash. It returns false when the entry
// has to stay in the field.
func (k *calcSheet) command(p *Panel, text string) bool {
	if text == "" {
		k.say(red, "Type a command after the /, e.g. /SAVE BUDGET (F1 lists them)")
		return false
	}
	if strings.HasPrefix(strings.ToLower(text), "bbs://") {
		return k.followLink(text)
	}
	word := strings.Fields(strings.ToUpper(text))
	typed, args := word[0], word[1:]
	fail := func(format string, a ...any) bool { k.say(red, format, a...); return false }
	// done shows how a change went.
	done := func(err error, format string, a ...any) bool {
		if err != nil {
			return fail("%v", err)
		}
		k.say(turquoise, format, a...)
		return true
	}
	const outside = "Ranges must be inside A1:IV999"
	here := outshine.Range{C1: k.col, R1: k.row, C2: k.col, R2: k.row}

	name, could, least := calcCommandNamed(typed)
	if name == "" {
		if r, ok := outshine.ParseRef(typed); ok && len(args) == 0 {
			k.move(r.Col, r.Row)
			return true
		}
		switch len(could) {
		case 0:
			return fail("Unknown command /%s - F1 on a / command lists them", typed)
		case 1:
			return fail("/%s is too short for %s - type at least /%s", typed, could[0], could[0][:least])
		}
		return fail("/%s is ambiguous: %s", typed, strings.Join(could, " "))
	}
	switch name {
	case "SAVE":
		return k.save(strings.Join(args, " "))
	case "LOAD":
		if len(args) != 1 {
			return fail("/LOAD needs a sheet name")
		}
		return k.load(p, args[0])
	case "FILES":
		return k.files()
	case "NEW":
		if !k.mayLeave(p) {
			return false
		}
		k.open(k.blank(), k.me)
	case "RENAME":
		return k.rename(args)
	case "DELETE":
		if len(args) != 1 {
			return fail("/DELETE needs a sheet name")
		}
		k.remove(p, args[0])
		return false
	case "EMAIL":
		if len(args) > 0 {
			return fail("/EMAIL takes no argument: it mails this sheet to your own address")
		}
		return k.mail()
	case "JUMP":
		if len(args) != 1 {
			return fail("/JUMP needs a cell, e.g. /JUMP B12 or /J 12B")
		}
		r, ok := cellOf(args[0])
		if !ok {
			return fail("Not a cell in A1:IV999: %s", args[0])
		}
		k.move(r.Col, r.Row)
	case "U", "D", "L", "R":
		n := 1
		if len(args) > 0 {
			var err error
			if n, err = strconv.Atoi(args[0]); err != nil || len(args) > 1 {
				return fail("/%s n*, e.g. /%s 5 (* = optional)", name, name)
			}
			if n < 1 || n > outshine.Rows {
				return fail("Count must be 1 to %d", outshine.Rows)
			}
		}
		switch name {
		case "U":
			k.move(k.col, k.row-n)
		case "D":
			k.move(k.col, k.row+n)
		case "L":
			k.move(k.col-n, k.row)
		case "R":
			k.move(k.col+n, k.row)
		}
	case "TOP":
		k.move(k.col, 0)
	case "BOTTOM":
		used, _ := k.sh.Used()
		k.move(k.col, used.R2)
	case "HOME":
		k.move(0, 0)
		k.left, k.top = 0, 0
	case "CLEAR":
		r := here
		if len(args) > 0 {
			var ok bool
			if r, ok = outshine.ParseRange(args[0]); !ok || len(args) > 1 {
				return fail("/CLEAR range*, e.g. /CLEAR A1:C10 (* = optional)")
			}
		}
		return done(k.sh.Clear(r), "Cleared %s", r)
	case "COPY", "MOVE":
		if len(args) != 2 {
			return fail("/%s source target, e.g. /%s A1:A3 C1", name, name)
		}
		from, ok := outshine.ParseRange(args[0])
		to, ok2 := outshine.ParseRange(args[1])
		if !ok || !ok2 {
			return fail(outside)
		}
		if name == "COPY" {
			to = outshine.PasteArea(from, to)
			return done(k.sh.Copy(from, to), "Copied %s to %s", from, to)
		}
		return done(k.sh.Move(from, to.C1, to.R1), "Moved %s to %s", from, to)
	case "WIDTH":
		usage := fmt.Sprintf("/WIDTH column 1-%d, e.g. /WIDTH B 12 or /WIDTH A:C 5", outshine.MaxWidth)
		from, to := k.col, k.col
		if len(args) == 2 {
			var ok bool
			if from, to, ok = colSpan(args[0]); !ok {
				return fail("%s", usage)
			}
			args = args[1:]
		}
		if len(args) != 1 {
			return fail("/WIDTH column* n, e.g. /WIDTH B 12 (* = optional)")
		}
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 1 || n > outshine.MaxWidth {
			return fail("%s", usage)
		}
		k.sh.SetWidth(from, to, n)
		k.say(turquoise, "Width set")
	case "FORMAT":
		r := here
		if len(args) > 1 {
			if x, ok := outshine.ParseRange(args[0]); ok {
				r, args = x, args[1:]
			}
		}
		f, err := outshine.ParseFormat(args)
		if err != nil {
			return fail("%v", err)
		}
		return done(k.sh.SetFormat(r, f), "%s formatted %s", r, f)
	case "COLOR":
		if len(args) != 2 {
			return fail("/COLOR range colour, e.g. /COLOR A1:D1 TURQUOISE (or DEFAULT)")
		}
		r, ok := outshine.ParseRange(args[0])
		if !ok {
			return fail(outside)
		}
		c, ok := outshine.ParseColor(args[1])
		if !ok {
			return fail("Colours: WHITE BLUE TURQUOISE YELLOW PINK RED GREEN, or DEFAULT")
		}
		return done(k.sh.SetColor(r, c), "%s colour %s", r, outshine.ColorNames[c])
	case "SORT":
		if len(args) < 2 || len(args) > 3 {
			return fail("/SORT range column A|D*, e.g. /SORT A2:C20 B D")
		}
		r, ok := outshine.ParseRange(args[0])
		if !ok {
			return fail(outside)
		}
		c, ok := outshine.ParseCol(args[1])
		if !ok {
			return fail("/SORT range column A|D*, e.g. /SORT A2:C20 B D")
		}
		down := false
		if len(args) == 3 {
			if args[2] != "A" && args[2] != "D" {
				return fail("Order is A (ascending) or D (descending)")
			}
			down = args[2] == "D"
		}
		return done(k.sh.Sort(r, c, down), "Sorted %s", r)
	case "RECALC":
		return done(k.sh.Recalc(), "Recalculated")
	case "HELP":
		k.s.calcHelp(p, "HELP", calcHelpGeneral())
		return false
	}
	return true
}

func (k *calcSheet) followLink(link string) bool {
	msg := ""
	if m := sheetLink.FindStringSubmatch(link); m != nil {
		msg = k.s.openSheet(m[1], m[2], k.depth+1)
	} else {
		msg = k.s.follow(link)
	}
	if msg != "" {
		k.say(red, "%s", msg)
	}
	return msg == ""
}

func (k *calcSheet) rename(args []string) bool {
	fail := func(format string, a ...any) bool { k.say(red, format, a...); return false }
	saved := k.sh.Name != "" && !k.shared && !k.sample()
	var from, to string
	switch {
	case len(args) == 1 && !saved:
		return fail("/RENAME new renames your own saved sheet; or /RENAME old new")
	case len(args) == 1:
		from, to = k.sh.Name, args[0]
	case len(args) == 2:
		from, to = args[0], args[1]
	default:
		return fail("/RENAME old* new, e.g. /RENAME test1 budget")
	}
	if !outshine.ValidName(from) || !outshine.ValidName(to) {
		return fail("%v", outshine.ErrNameRule)
	}
	if err := k.store.Rename(k.me, from, to); err != nil {
		return fail("/RENAME: %v", publicError(err))
	}
	if saved && k.sh.Name == from {
		k.sh.Name = to
	}
	k.say(turquoise, "Renamed %s to %s", from, to)
	return true
}

// dropSheets removes the spreadsheets of a closed account.
func (s *Server) dropSheets(u *store.User) {
	n, err := s.sheets().DeleteAll(outshine.Owner{Name: u.Name, ID: u.ID})
	if err != nil {
		log.Printf("Outshine: sheets of closed account %s: %v", u.Name, err)
	}
	if n > 0 {
		log.Printf("Outshine: removed %d sheet(s) of closed account %s", n, u.Name)
	}
}
