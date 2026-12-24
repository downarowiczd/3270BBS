package bbs

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/basic"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// dataset is an object of the user, shown as a data set.
type dataset struct {
	name, volume, kind string
	message            string
	size               int64
	created, updated   store.Time
	id                 int64
	file               string // in a program library
	ext                string
	sent               bool
}

func (d *dataset) community() bool { return strings.HasPrefix(d.name, "COMMUNITY.") }

var volumes = map[string]string{"NOTES": "NOTES", "BASIC": "BASIC", "ASMBLR": "ASMBLR", "ASM": "ASMBLR", "MAILSM": "MAILSM", "MAIL": "MAILSM",
	"TOPICS": "TOPICS", "POSTS": "TOPICS", "PASTES": "PASTES", "PASTE": "PASTES"}

// dsname makes a qualifier of a data set name from a title.
func dsname(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 32
		case r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			return r
		}
		return -1
	}, store.StripTags(s))
	return tn3270.Cut(s, 20)
}

// datasets lists what the user owns, in the order of the names.
func (s *Session) datasets(level, volume string) []dataset {
	u, db := s.User(), s.srv.DB
	me := strings.ToUpper(u.Name)
	level = strings.TrimRight(strings.ToUpper(level), ".*")
	var out []dataset
	add := func(d dataset) {
		if (d.name == level || strings.HasPrefix(d.name, level+".")) && (volume == "" || d.volume == volume) {
			out = append(out, d)
		}
	}
	notes, _ := db.Notes(u.ID, "")
	for _, n := range notes {
		q := dsname(n.Subject)
		if q == "" {
			q = "NOTE" + strconv.FormatInt(n.ID, 10)
		}
		add(dataset{name: me + ".NOTES." + q, volume: "NOTES", kind: "note", size: int64(len(n.Content)), created: n.Created, updated: n.Updated, id: n.ID})
	}
	for _, ext := range []string{".bas", ".asm"} {
		lib := s.library(ext)
		vol, kind := "BASIC", "basic"
		if ext == ".asm" {
			vol, kind = "ASMBLR", "assembler"
		}
		for _, who := range []string{lib.User, "community"} {
			for _, f := range lib.Files(who) {
				if e := strings.ToLower(filepath.Ext(f.Name)); e != ext && e != ".list" {
					continue
				}
				name := strings.ToUpper(strings.TrimSuffix(f.Name, filepath.Ext(f.Name)))
				if strings.EqualFold(filepath.Ext(f.Name), ".list") {
					name += ".LIST"
				}
				owner := me
				if who == "community" {
					owner, name = "COMMUNITY", strings.TrimPrefix(name, "_")
				}
				t := store.Time(f.Time.Unix())
				add(dataset{name: owner + "." + vol + "." + name, volume: vol, kind: kind, size: f.Size, created: t, updated: t, file: f.Name, ext: ext})
			}
		}
	}
	for _, sent := range []bool{false, true} {
		l, _ := db.Messages(u.ID, sent, "")
		for _, m := range l {
			q := ".MAIL.IN"
			if sent {
				q = ".MAIL.OUT"
			}
			add(dataset{name: me + q + strconv.FormatInt(m.ID, 10), volume: "MAILSM", kind: "message", size: int64(len(m.Text)), created: m.Created, updated: m.Created, id: m.ID, sent: sent})
		}
	}
	topics, _ := db.Topics(u, 0, "")
	for _, t := range topics {
		if t.UserID == u.ID {
			add(dataset{name: fmt.Sprintf("%s.TOPIC.P%d", me, t.ID), volume: "TOPICS", kind: "topic", created: t.Created, updated: t.LastPost, id: t.ID})
		}
	}
	pastes, _ := db.Pastes(u.ID)
	for _, p := range pastes {
		q := dsname(strings.TrimSuffix(p.Name, filepath.Ext(p.Name)))
		if q == "" {
			q = "FILE"
		}
		add(dataset{name: fmt.Sprintf("%s.PASTE.%s.P%d", me, q, p.ID), volume: "PASTES", kind: "paste", message: p.Description, size: p.Size, created: p.Created, updated: p.Created, id: p.ID})
	}
	slices.SortStableFunc(out, func(a, b dataset) int { return strings.Compare(a.name, b.name) })
	return out
}

// dslist is the entry panel of the data set list utility.
func (s *Session) dslist() {
	s.at("dslist")
	level, vol, view, confirm, msg := strings.ToUpper(s.User().Name), "", "VOLUME", "YES", ""
	for {
		p := s.panel()
		p.Text(0, 1, white, strings.Repeat("-", 27)).Text(0, 29, white, " DATA SET LIST UTILITY ").Text(0, 52, white, strings.Repeat("-", 27))
		p.Text(1, 1, white, "OPTION  ===>")
		input(p, "opt", 1, 14, 24, "", turquoise)
		for i, l := range [][4]string{{"blank -", "Display data set list *", "P  -", "Print data set list"}, {"V     -", "Display VTOC information only", "PV -", "Print VTOC information only"}} {
			p.Text(3+i, 3, white, l[0]).Text(3+i, 11, blue, l[1]).Text(3+i, 44, white, l[2]).Text(3+i, 49, blue, l[3])
		}
		p.Text(6, 1, blue, "Enter one or both of the parameters below:")
		p.Text(7, 3, blue, "DSNAME LEVEL  ===>")
		input(p, "dsn", 7, 22, 43, level, red)
		p.Text(8, 3, blue, "VOLUME        ===>")
		input(p, "vol", 8, 22, 43, vol, red)
		p.Text(12, 3, blue, "INITIAL DISPLAY VIEW     ===>")
		input(p, "view", 12, 33, 7, view, yellow)
		p.Text(12, 43, blue, "(VOLUME,SPACE,ATTRIB,TOTAL)")
		p.Text(13, 3, blue, "CONFIRM DELETE REQUEST   ===>")
		input(p, "conf", 13, 33, 7, confirm, yellow)
		p.Text(13, 43, blue, "(YES or NO)")
		p.Text(14, 1, red, msg)
		p.Text(15, 1, blue, "* The following line commands will be available when the list is displayed:")
		for i, l := range [][3]string{{"B - Browse data set", "C - Catalog data set", "F - Free unused space"}, {"E - Edit data set", "U - Uncatalog data set", "= - Repeat last command"},
			{"D - Delete data set", "P - Print data set", ""}, {"R - Rename data set", "X - Print index listing", ""}, {"I - Data set info", "M - Display member list", ""},
			{"S - Info (short)", "Z - Compress data set", ""}} {
			for j, t := range l {
				if t != "" {
					p.Text(17+i, []int{1, 25, 50}[j], white, t[:1]).Text(17+i, []int{3, 27, 52}[j], blue, t[2:])
				}
			}
		}
		p.Text(22, 50, blue, "TSO command or CLIST")
		keys(p, blue, "F1=Help  F3=Exit")
		r := s.Show(p.CursorTo("opt"))
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
			continue
		case tn3270.F3:
			return
		case tn3270.KeyEnter:
		default:
			continue
		}
		level, vol = strings.ToUpper(field(r, "dsn")), strings.ToUpper(field(r, "vol"))
		view, confirm = "VOLUME", "YES"
		for _, v := range []string{"SPACE", "ATTRIB", "TOTAL"} {
			if t := strings.ToUpper(field(r, "view")); t != "" && strings.HasPrefix(v, t) {
				view = v
			}
		}
		if strings.HasPrefix(strings.ToUpper(field(r, "conf")), "N") {
			confirm = "NO"
		}
		v, ok := volumes[vol]
		opt := strings.ToUpper(field(r, "opt"))
		switch {
		case level == "":
			msg = "DSNAME LEVEL is required"
		case vol != "" && !ok:
			msg = "Invalid VOLUME. Use NOTES, BASIC, ASMBLR, MAILSM, TOPICS, PASTES or blank"
		case opt == "":
			s.dslistView(level, v, view != "VOLUME", confirm == "YES")
		case opt == "V":
			s.dslistView(level, v, true, confirm == "YES")
		case opt == "P" || opt == "PV":
			d := document{Title: "Data sets " + level, Lines: []string{"DATA SETS BEGINNING WITH " + level, ""}}
			for _, x := range s.datasets(level, v) {
				l := fmt.Sprintf("%-62s %s", x.name, x.volume)
				if opt == "PV" {
					l += "\n" + s.vtoc(x)
				}
				d.Lines = append(d.Lines, strings.Split(l, "\n")...)
			}
			msg = s.print(d)
		default:
			msg = "Invalid option. Use blank, V, P, or PV"
		}
	}
}

// vtoc is the second line of an entry. A track of a 3380 holds 47476 bytes.
func (s *Session) vtoc(d dataset) string {
	const track, unit = 47476, 3120
	tracks := max(1, (d.size+track-1)/track)
	used := 100
	if d.size > 0 {
		used = int(min(100, (d.size*100+tracks*track-1)/(tracks*track)))
	}
	date := func(t store.Time) string { return s.local(t).Format("2006/01/02") }
	return fmt.Sprintf("%5d %3d   %d %s     %s   %s    %5d %5d %s ***NONE*** %s", tracks, used, 1, "3380", "PS", "VB", 255, unit, date(d.created), date(cmp.Or(d.updated, d.created)))
}

func (s *Session) dslistView(level, volume string, wide, confirm bool) {
	top, msg, last := 0, "", ""
	scroll := "PAGE"
	for {
		all := s.datasets(level, volume)
		p := s.panel()
		each := 1
		if wide {
			each = 3
		}
		size := (p.Rows - 8) / each
		top = min(max(top, 0), max(0, len(all)-size))
		show := all[top:min(len(all), top+size)]
		p.Text(0, 1, green, "DSLIST - DATA SETS BEGINNING WITH "+tn3270.Cut(level, 22))
		at := fmt.Sprintf(" ROW %d OF %d", min(top+1, len(all)), len(all))
		p.Text(0, 58, blue, strings.Repeat("-", 21-len(at))+at)
		p.Text(1, 1, green, "COMMAND ===>")
		input(p, "cmd", 1, 14, 41, "", turquoise)
		p.Text(1, 59, green, "SCROLL ===>")
		input(p, "scroll", 1, 71, 7, scroll, turquoise)
		p.Text(3, 1, yellow, "COMMAND      NAME                                      MESSAGE          VOLUME")
		dashes := strings.Repeat("-", 78)
		if wide {
			p.Text(4, 1, yellow, " TRACKS %   XT DEVICE  DSORG RECFM LRECL BLKSZ  CREATED    EXPIRES    REFERRED")
		} else {
			p.Text(4, 1, blue, dashes)
		}
		for i, d := range show {
			row := 5 + i*each
			input(p, "l"+strconv.Itoa(i), row, 1, 8, "", turquoise)
			p.Text(row, 10, turquoise, tn3270.Cut(d.name, 44))
			p.Text(row, 55, white, tn3270.Ellipsis(store.StripTags(d.message), 16))
			p.Text(row, 73, green, d.volume)
			if wide {
				p.Text(row+1, 1, turquoise, s.vtoc(d)).Text(row+2, 1, blue, dashes)
			}
		}
		p.Text(-3, 1, red, tn3270.Cut(msg, p.Cols-2))
		keys(p, blue, "F1=Help  F3=Exit  F7=Up  F8=Down  F10=Left  F11=Right")
		r := s.Show(p.CursorTo("cmd"))
		msg = ""
		scroll = scrollMode(field(r, "scroll"))
		step := max(1, scrollBy(scroll, size, (r.Row-5)/each))
		switch r.Key {
		case tn3270.F1:
			s.help()
			continue
		case tn3270.F3:
			return
		case tn3270.F7:
			top -= step
			continue
		case tn3270.F8:
			top += step
			continue
		case tn3270.F10:
			wide = false
			continue
		case tn3270.F11:
			wide = true
			continue
		case tn3270.KeyEnter:
		default:
			continue
		}
		if c := strings.ToUpper(field(r, "cmd")); c != "" {
			word, arg, _ := strings.Cut(c, " ")
			i := -1
			switch word {
			case "TOP":
				top = 0
			case "BOTTOM", "BOT":
				top = len(all)
			case "L", "LOC", "LOCATE", "F", "FIND":
				arg = strings.TrimSpace(arg)
				i = slices.IndexFunc(all, func(d dataset) bool {
					return arg != "" && (word[0] == 'F' && strings.Contains(d.name, arg) || word[0] == 'L' && d.name >= arg)
				})
				if top = i; i < 0 {
					top, msg = 0, "Not found: "+arg
				}
			case "END", "EXIT", "CAN", "CANCEL":
				return
			default:
				msg = "Unknown command: " + word
			}
			continue
		}
		for i, d := range show {
			c := strings.ToUpper(field(r, "l"+strconv.Itoa(i)))
			if c == "=" {
				c = last
			}
			if c == "" {
				continue
			}
			last = c
			switch c {
			case "B", "V":
				msg = s.browseDataset(d)
			case "E":
				msg = s.editDataset(d)
			case "D":
				msg = s.deleteDataset(p, d, confirm)
			case "S":
				msg = d.message
				if msg == "" {
					msg = fmt.Sprintf("%s: %d bytes, %s", d.name, d.size, s.local(d.created).Format("2006/01/02"))
				}
			case "I":
				msg = d.message
				if msg == "" {
					msg = fmt.Sprintf("%s: Type=%s Vol=%s Size=%d Created=%s", d.name, d.kind, d.volume, d.size, s.local(d.created).Format("2006/01/02"))
				}
			case "R":
				msg = s.renameDataset(d)
			case "P":
				msg = s.printDataset(d)
			case "C", "U", "F", "X", "M", "Z":
				msg = fmt.Sprintf("%s: %s has no effect on this data set", d.name, c)
			default:
				msg = "Unknown command: " + c
			}
		}
	}
}

func (s *Session) datasetText(d dataset) (string, error) {
	db, u := s.srv.DB, s.User()
	switch d.kind {
	case "note":
		n, err := db.Note(u.ID, d.id)
		if err != nil {
			return "", err
		}
		return n.Content, nil
	case "message":
		m, err := db.Message(u.ID, d.id)
		if err != nil {
			return "", err
		}
		return m.Text, nil
	case "basic", "assembler":
		b, err := os.ReadFile(s.datasetPath(d))
		return string(b), err
	case "topic":
		t, err := db.Topic(u, d.id)
		if err != nil {
			return "", err
		}
		return strings.Join(s.topicText(t), "\n"), nil
	}
	return "", errors.New("A shared file cannot be printed")
}

func (s *Session) datasetPath(d dataset) string {
	lib := s.library(d.ext)
	who := lib.User
	if d.community() {
		who = "community"
	}
	return filepath.Join(lib.Root, who, d.file)
}

func (s *Session) browseDataset(d dataset) string {
	db, u := s.srv.DB, s.User()
	switch d.kind {
	case "note":
		return s.viewNote(d.id)
	case "message":
		return s.viewMessage(d.id)
	case "topic":
		t, err := db.Topic(u, d.id)
		if err != nil {
			return "That topic no longer exists"
		}
		s.topicAt(t, 0)
	case "paste":
		f, err := db.Paste(d.id)
		if err != nil {
			return "That pasted file no longer exists"
		}
		s.pasteView(f)
	default:
		text, err := s.datasetText(d)
		if err != nil {
			return "Cannot read file: " + failed(err)
		}
		f := newSource(d.file, text)
		f.readOnly = true
		s.sourceEditor(f, s.library(d.ext))
	}
	return ""
}

func (s *Session) editDataset(d dataset) string {
	db, u := s.srv.DB, s.User()
	switch d.kind {
	case "topic":
		return "Topics cannot be edited from DSLIST"
	case "message":
		return "Messages cannot be edited"
	case "paste":
		return "Pasted files cannot be edited"
	case "note":
		n, err := db.Note(u.ID, d.id)
		if err != nil {
			return "That note no longer exists"
		}
		s.editNote(n)
		return ""
	}
	if d.community() && !u.Admin.On() {
		return "Community datasets can only be changed by an administrator"
	}
	text, err := s.datasetText(d)
	if err != nil {
		return "Cannot read file: " + failed(err)
	}
	f := newSource(d.file, text)
	lib := s.library(d.ext)
	f.bind(lib, strings.HasSuffix(strings.ToLower(d.file), ".list"))
	if d.community() {
		com := *lib
		com.User, f.fixed = "community", true
		f.save = func(name, text string) (string, error) {
			if d.ext == ".bas" {
				if err := basic.Editable(text); err != nil {
					return "", err
				}
			}
			return d.file, com.Store(d.file, []byte(text))
		}
	}
	s.sourceEditor(f, lib)
	return ""
}

func (s *Session) deleteDataset(p *Panel, d dataset, confirm bool) string {
	db, u := s.srv.DB, s.User()
	switch {
	case d.kind == "topic":
		return "Posts cannot be deleted from DSLIST"
	case d.kind == "message":
		return "Messages cannot be deleted from DSLIST"
	case d.community() && !u.Admin.On():
		return "Community datasets can only be changed by an administrator"
	}
	if confirm {
		p.Freeze()
		popup(p, 7, 23, 35, red, "|R Delete data set?", "", "|R "+tn3270.Cut(d.name, 31), "", "|R Press F9 to DELETE", "|R Press any other key to cancel")
		if s.Show(p).Key != tn3270.F9 {
			return "Delete cancelled"
		}
	}
	var err error
	switch d.kind {
	case "note":
		err = db.DeleteNote(u.ID, d.id)
	case "paste":
		f, e := db.Paste(d.id)
		if e != nil {
			return "That pasted file no longer exists"
		}
		msg, _ := s.deletePaste(f)
		return msg
	default:
		err = os.Remove(s.datasetPath(d))
	}
	if err != nil {
		return "Delete failed: " + failed(err)
	}
	return "Deleted: " + d.name
}

func (s *Session) renameDataset(d dataset) string {
	if d.kind != "basic" && d.kind != "assembler" || d.community() || strings.HasSuffix(strings.ToLower(d.file), ".list") {
		return "Only your own programs can be renamed here"
	}
	p := s.panel()
	popup(p, 7, 14, 52, green, "Rename "+d.file, "", "New name . :", "", "|BENTER=Rename  F3=Cancel")
	input(p, "name", 10, 29, 20, "", red)
	r := s.Show(p.CursorTo("name"))
	to := field(r, "name")
	if r.Key != tn3270.KeyEnter || to == "" {
		return "Rename cancelled"
	}
	if !strings.HasSuffix(strings.ToLower(to), d.ext) {
		to += d.ext
	}
	old, now, err := s.library(d.ext).Rename(d.file, to)
	if err != nil {
		return err.Error()
	}
	return "Renamed " + old + " to " + now
}

func (s *Session) printDataset(d dataset) string {
	text, err := s.datasetText(d)
	if err != nil {
		return failed(err)
	}
	doc := document{Title: d.name, Lines: strings.Split(strings.TrimRight(text, "\n"), "\n"), Wide: d.kind == "basic" || d.kind == "assembler"}
	if doc.Wide {
		for i, l := range doc.Lines {
			doc.Lines[i] = untag(l)
		}
	}
	return s.print(doc)
}
