package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// The colours of the wizard, as numbers of an SGR sequence.
const (
	inCyan       = "36"
	inBoldCyan   = "36;1"
	inYellow     = "33"
	inBoldYellow = "33;1"
	inWhite      = "37"
	inBoldWhite  = "37;1"
	inEntry      = "37;44;1"
	inGreen      = "32"
	inBoldGreen  = "32;1"
	inRed        = "31"
	inBoldRed    = "31;1"
	inBoldBlue   = "34;1"
)

type inkedRune struct {
	r   rune
	ink string
}

// canvas is a screen that is composed before it is written.
type canvas struct {
	cells      [][]inkedRune
	cols, rows int
}

func (w *wizard) canvas() *canvas {
	cols, rows := w.size()
	c := &canvas{cols: max(cols, 80), rows: max(rows, 16)}
	for range c.rows {
		c.cells = append(c.cells, slices.Repeat([]inkedRune{{' ', ""}}, c.cols))
	}
	for r := range c.rows {
		c.text(r, 0, inBoldCyan, "║").text(r, c.cols-1, inBoldCyan, "║")
	}
	c.rule(0, inBoldCyan, "╔═╗").rule(2, inBoldCyan, "╠═╣")
	c.rule(c.rows-3, inCyan, "╠═╣").rule(c.rows-1, inCyan, "╚═╝")
	c.text(c.rows-2, 0, inCyan, "║").text(c.rows-2, c.cols-1, inCyan, "║")
	return c
}

func (c *canvas) text(row, col int, ink, s string) *canvas {
	for _, r := range s {
		if row >= 0 && row < c.rows && col >= 0 && col < c.cols {
			c.cells[row][col] = inkedRune{r, ink}
		}
		col++
	}
	return c
}

// rule draws a line from edge to edge, with the three runes of parts.
func (c *canvas) rule(row int, ink, parts string) *canvas {
	p := []rune(parts)
	return c.text(row, 0, ink, string(p[0])+strings.Repeat(string(p[1]), c.cols-2)+string(p[2]))
}

func (c *canvas) center(row, width int, ink, s string) *canvas {
	return c.text(row, 1+(width-tn3270.Width(s))/2, ink, s)
}

// show writes the canvas and puts the cursor at a place, or hides it.
func (w *wizard) show(c *canvas, row, col int) {
	var b strings.Builder
	b.WriteString("\x1b[?25l")
	for i, line := range c.cells {
		fmt.Fprintf(&b, "\x1b[%d;1H", i+1)
		ink := "?"
		for _, x := range line {
			if x.ink != ink {
				ink = x.ink
				b.WriteString("\x1b[0;" + ink + "m")
			}
			b.WriteRune(x.r)
		}
	}
	b.WriteString("\x1b[0m")
	if col >= 0 {
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h", row+1, col+1)
	}
	fmt.Fprint(w.out, b.String())
}

// draw shows the page.
func (w *wizard) draw() {
	c := w.canvas()
	p := w.pages[w.page]
	section := fmt.Sprintf("[Section %d/%d]", w.page+1, len(w.pages))
	c.center(1, c.cols-2-len(section), inBoldYellow, "3270BBS — First Time Setup")
	c.text(1, c.cols-1-len(section), inBoldYellow, section)
	c.text(3, 3, inBoldYellow, p.title).rule(4, inBoldCyan, "╟─╢")

	colon := 0
	for _, f := range p.fields {
		colon = max(colon, 5+len(f.label))
	}
	visible := (c.rows - 12) / 2
	w.top = max(min(w.top, w.at), w.at-visible+1)
	cursor := -1
	for i, f := range p.fields[w.top:] {
		if i >= visible {
			break
		}
		if col := w.drawField(c, 5+2*i, colon, f); f == w.field() {
			cursor = col
		}
	}
	if w.top > 0 {
		c.text(5, c.cols-3, inBoldYellow, "▲")
	}
	if w.top+visible < len(p.fields) {
		c.text(5+2*(visible-1), c.cols-3, inBoldYellow, "▼")
	}

	c.rule(c.rows-6, inCyan, "╟─╢")
	first, rest := splitHelp(w.field().help, c.cols-7)
	c.text(c.rows-5, 3, inWhite, first).text(c.rows-4, 3, inWhite, tn3270.Cut(rest, c.cols-6))
	if w.status != "" {
		ink := inBoldRed
		if w.warning {
			ink = inBoldYellow
		}
		c.text(c.rows-3, 3, ink, " "+tn3270.Cut(w.status, c.cols-8)+" ")
	}
	const keys, write = " PgUp/PgDn: Sections  Tab/↑↓: Fields  ", "F10: Write & Create DB  "
	c.text(c.rows-2, 1, inWhite, keys)
	at := 1 + tn3270.Width(keys)
	if w.page == len(w.pages)-1 {
		c.text(c.rows-2, at, inBoldGreen, write)
		at += len(write)
	}
	c.text(c.rows-2, at, inWhite, "Ctrl+C: Abort")
	w.show(c, 5+2*(w.at-w.top), cursor)
}

// drawField draws a field. The result is the column for the cursor, or -1.
func (w *wizard) drawField(c *canvas, row, colon int, f *wizardField) int {
	here := f == w.field()
	label, value, hint := inWhite, inGreen, inWhite
	if here {
		label, value = inBoldWhite, inEntry
		c.text(row, 1, label, "►")
	}
	c.text(row, 3, label, f.label).text(row, colon, label, ":")
	at := colon + 3
	switch {
	case w.needsMail(f):
		if f.kind == kindYesNo {
			at++
		}
		c.text(row, at, inWhite, "[---]").text(row, at+6, inRed, "(no SendGrid key)")
		return -1
	case f.kind == kindYesNo:
		if here {
			value = inBoldGreen
		}
		s := "[" + f.value + "]"
		c.text(row, at+1, value, s)
		if here {
			c.text(row, at+2+len(s), inBoldWhite, "(Space to toggle)")
		}
		return -1
	}
	note := f.hint
	if w.skipped(f) {
		value = inWhite
		switch {
		case !strings.HasPrefix(f.key, "nje_"):
			note = "(pg only)"
		case note != "" || f.kind == kindPort:
			note = "(NJE on)"
		}
	}
	size := min(f.size, c.cols-at-6)
	v := []rune(f.value)
	cursor := at + 1 + min(len(v), size-1)
	if len(v) == size {
		cursor++
	} else if len(v) > size {
		v = v[len(v)-size+1:]
	}
	c.text(row, at, value, "["+tn3270.Fit(string(v), size)+"]")
	if end := at + size + 3 + len(note); end <= c.cols-3 {
		c.text(row, end-len(note), hint, note)
	}
	return cursor
}

// splitHelp takes as many words as fit off a text.
func splitHelp(s string, width int) (line, rest string) {
	if len(s) <= width {
		return s, ""
	}
	n := strings.LastIndexByte(s[:width+1], ' ')
	return s[:n], s[n+1:]
}

// browse lets the user pick a file with one of two extensions. The result is
// empty when none was picked.
func (w *wizard) browse(ext string) (string, error) {
	dir, err := filepath.Abs(w.dir)
	if err != nil {
		return "", nil
	}
	at, top := 0, 0
	names := browseList(dir, ext)
	for {
		c := w.canvas()
		size := c.rows - 8
		at = max(0, min(at, len(names)-1))
		top = max(min(top, at), at-size+1)
		c.center(1, c.cols-2, inBoldYellow, "File Browser ("+ext+", .pem)")
		c.text(3, 3, inBoldWhite, tn3270.Cut(dir, c.cols-6)).rule(4, inBoldCyan, "╟─╢")
		for i, n := range names[top:min(top+size, len(names))] {
			ink := inGreen
			if strings.HasSuffix(n, "/") {
				ink = inBoldBlue
			}
			if top+i == at {
				c.text(5+i, 2, inBoldYellow, "►")
			}
			c.text(5+i, 4, ink, tn3270.Cut(n, c.cols-8))
		}
		if len(names) == 1 {
			c.text(6, 4, inYellow, "(no matching files)")
		}
		if top > 0 {
			c.text(5, c.cols-3, inBoldYellow, "▲")
		}
		if top+size < len(names) {
			c.text(5+size-1, c.cols-3, inBoldYellow, "▼")
		}
		c.text(c.rows-2, 1, inWhite, " Enter: Select/Open  Esc: Cancel")
		w.show(c, 0, -1)

		k, err := w.keys.next()
		switch {
		case err != nil:
			return "", err
		case k == keyEscape || k == keyAbort:
			return "", nil
		case k == keyUp:
			at--
		case k == keyDown:
			at++
		case k == keyPageUp:
			at -= size
		case k == keyPageDown:
			at += size
		case k == keyEnter:
			path := filepath.Join(dir, names[at])
			if !strings.HasSuffix(names[at], "/") {
				w.dir = dir
				return path, nil
			}
			dir, at, top = path, 0, 0
			names = browseList(dir, ext)
		}
	}
}

// browseList is the way up, the directories and the files that fit.
func browseList(dir, ext string) []string {
	list, _ := os.ReadDir(dir) // what cannot be read shows as empty
	var dirs, files []string
	for _, e := range list {
		n := e.Name()
		if strings.HasPrefix(n, ".") {
			continue
		}
		st, err := os.Stat(filepath.Join(dir, n)) // follows links
		x := strings.ToLower(filepath.Ext(n))
		switch {
		case err != nil:
		case st.IsDir():
			dirs = append(dirs, n+"/")
		case st.Mode().IsRegular() && (x == ext || x == ".pem"):
			files = append(files, n)
		}
	}
	fold := func(a, b string) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a), strings.ToLower(b)), cmp.Compare(a, b))
	}
	slices.SortFunc(dirs, fold)
	slices.SortFunc(files, fold)
	return append(append([]string{"../"}, dirs...), files...)
}

// database creates the SQLite database after a look at what it will hold.
// It returns false when the user gives up.
func (w *wizard) database(c *config.Config, password string, wrote bool) (bool, error) {
	name := filepath.Base(c.SQLiteDB)
	screen := func() *canvas {
		v := w.canvas()
		v.center(1, v.cols-2, inBoldYellow, "3270BBS — Create Database")
		if wrote {
			v.text(5, 4, inBoldGreen, "Configuration file "+filepath.Base(w.file)+" has been written successfully!")
		} else {
			v.text(5, 4, inBoldYellow, "Configuration exists but "+name+" is missing - check sqlite_db")
			for _, f := range []string{config.OldSQLiteFile, config.SQLiteFile} {
				if f != name && !missing(filepath.Join(filepath.Dir(w.file), f)) {
					v.text(6, 4, inYellow, tn3270.Fit("Found "+f+" instead", 30))
				}
			}
		}
		for i, l := range []struct{ ink, text string }{
			{inWhite, "Now ready to create the SQLite3 database."},
			{},
			{inCyan, "  Database file:    " + name},
			{inCyan, "  Database engine:  SQLite3 (WAL mode)"},
			{},
			{inBoldYellow, "  Default accounts:"},
			{inWhite, "    admin   / " + password + "  (administrator)"},
			{inWhite, "    noreply             (system account, nobody can log on to it)"},
			{},
			{inBoldYellow, "  Default conferences:"},
			{inWhite, "    General, User Content, Help, 3270BBS"},
			{},
			{inBoldRed, "  IMPORTANT: Note the password of admin, change it after first login!"},
		} {
			if 7+i < v.rows-4 || i == 6 {
				v.text(7+i, 4, l.ink, l.text)
			}
		}
		return v
	}
	for {
		v := screen()
		v.text(v.rows-2, 2, inBoldGreen, "F10: Create Database & Start BBS").text(v.rows-2, 34, inWhite, "    Ctrl+C: Abort")
		w.show(v, 0, -1)
		k, err := w.keys.next()
		if err != nil || k == keyAbort {
			return false, nil
		}
		if k == keyF10 {
			break
		}
	}
	err := createDatabase(c, password)
	v := screen()
	blank := strings.Repeat(" ", v.cols-2)
	v.text(v.rows-6, 1, "", blank).text(v.rows-5, 1, "", blank)
	if err != nil {
		v.text(v.rows-6, 6, inBoldRed, tn3270.Cut("✗ Error: "+err.Error(), v.cols-8))
		v.text(v.rows-2, 2, inWhite, "Press any key to exit.")
		w.show(v, 0, -1)
		w.keys.next()
		return true, err
	}
	v.text(v.rows-6, 6, inBoldGreen, "✓ Database "+name+" created successfully!").text(v.rows-5, 6, inBoldGreen, "Setup complete.")
	v.text(v.rows-2, 2, inWhite, "BBS will start momentarily...")
	w.show(v, v.rows-1, v.cols-1)
	return true, nil
}

func createDatabase(c *config.Config, password string) error {
	if err := store.CreateSQLite(c.SQLiteDB); err != nil {
		return err
	}
	db, err := store.Open(c)
	if err != nil {
		return err
	}
	defer db.Close()
	u, err := db.UserByName("admin")
	if err != nil {
		return err
	}
	return db.SetPassword(u.ID, password)
}
