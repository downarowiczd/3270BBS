package bbs

import (
	"fmt"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// itemKind completes the type of an advertisement from its first letter.
func itemKind(v string) string {
	for _, k := range []string{"Selling", "Wanted", "Buying"} {
		if v != "" && strings.EqualFold(v[:1], k[:1]) {
			return k
		}
	}
	return ""
}

// market lists the advertisements.
func (s *Session) market() {
	db := s.srv.DB
	kind, msg := "", ""
	t := &table{first: 6, keep: 4, sel: green}
	for !s.leave {
		s.at("marketplace")
		l, err := db.Items(kind)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 32, white, "Marketplace")
			p.Text(1, 1, green, "Showing "+map[bool]string{true: "All", false: kind}[kind == ""]+" items").Text(1, 61, green, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(2, 1, green, "Type D to delete or E to edit your own items")
			p.Text(4, 1, green, "S").Text(4, 4, white, "Type").Text(4, 13, white, "Title").Text(4, 51, white, "Price").Text(4, 61, white, "User").Text(4, 70, white, "Posted")
			rule(p, 5)
			p.Text(-4, 2, green, "Filter by: A=All  S=Selling  W=Wanted  B=Buying").Text(-4, 56, blue, fmt.Sprintf("Total items: %d", len(l)))
			p.Text(-3, 2, green, "Command:")
			input(p, "cmd", p.Rows-3, 11, 1, "", green)
			p.Text(-2, 1, red, msg)
			p.Text(-1, 2, blue, "F3=Main Menu  F5=Post Item  F7=Prev Page  F8=Next Page")
		}
		t.row = func(p *Panel, row, i int) {
			x := l[i]
			p.Text(row, 4, green, tn3270.Cut(x.Kind, 7)).Text(row, 13, green, tn3270.Ellipsis(x.Title, 36)).Text(row, 51, green, tn3270.Cut(x.Price, 9)).
				Text(row, 61, red, tn3270.Cut(x.Author, 8)).Text(row, 70, blue, s.day(x.Created))
		}
		r, marks, _ := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3:
			return
		case tn3270.F5:
			if k, m := s.editItem(&store.Item{UserID: s.User().ID}); m != "" {
				if msg = m; k != "" {
					kind, t.page = k, 0
				}
			}
		case tn3270.KeyEnter:
			cmd := strings.ToUpper(field(r, "cmd"))
			switch {
			case len(marks) > 1:
				msg = "Please select only one item at a time"
			case len(marks) == 1:
				x := l[marks[0].i]
				own := x.UserID == s.User().ID || s.User().Admin.On()
				switch marks[0].ch {
				case "D":
					if msg = "You can only delete your own listings"; own {
						msg = s.deleteItem(&x)
					}
				case "E":
					if msg = "You can only edit your own listings"; own {
						_, msg = s.editItem(&x)
					}
				default:
					msg = s.itemView(&x)
				}
			case cmd == "A":
				kind, t.page = "", 0
			case itemKind(cmd) != "":
				kind, t.page = itemKind(cmd), 0
			case cmd != "":
				msg = "Invalid filter. Enter A, S, W or B."
			}
		}
	}
}

// itemView shows one advertisement.
func (s *Session) itemView(i *store.Item) string {
	msg, top := "", 0
	for {
		s.at("marketplace")
		p := s.panel()
		own := i.UserID == s.User().ID
		p.Text(0, 31, white, "Marketplace Item View").Text(2, 1, green, fmt.Sprintf("%s Item #%d", i.Kind, i.ID))
		for n, x := range []string{"Title:", "Posted by:", "Price:", "Posted:"} {
			p.Text(4+n, 1, blue, x)
		}
		p.Text(4, 17, green, i.Title).Text(5, 17, red, i.Author).Text(5, 18+max(7, tn3270.Width(i.Author)), red, points(i.Karma))
		p.Text(6, 17, green, i.Price).Text(7, 17, blue, s.local(i.Created).Format("01-02-06"))
		p.Text(9, 1, blue, "Description:")
		size := p.Rows - 14
		lines := fold(strings.Split(strings.TrimRight(store.StripTags(i.Content), "\n "), "\n"), p.Cols-3)
		top = min(max(top, 0), max(0, len(lines)-size))
		end := min(top+size, len(lines))
		for n, x := range lines[top:end] {
			p.Text(10+n, 1, white, x)
		}
		if len(lines) > size {
			p.Text(9, 40, turquoise, fmt.Sprintf("Lines %d-%d of %d (F7/F8)", top+1, end, len(lines)))
		}
		if own {
			p.Text(-4, 1, yellow, "This is your listing. Press F5 to delete it.")
		}
		p.Text(-3, 1, red, msg)
		keys(p, blue, "F3=Back  F4=Contact Poster  F7=Up  F8=Down")
		r := s.Show(p.Cursor(p.Rows-1, 0))
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F3, tn3270.KeyEnter:
			return ""
		case tn3270.F4:
			msg = s.compose(&draft{to: [3]string{i.Author}, subject: tn3270.Cut(fmt.Sprintf("RE: Marketplace item #%d - %s", i.ID, i.Title), 58)})
		case tn3270.F5:
			if !own {
				msg = "You can only delete your own listings"
				break
			}
			if m := s.deleteItem(i); m != "" {
				return "Item deleted"
			}
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			if msg = "Already at the end of the description"; end < len(lines) {
				msg, top = "", top+size
			}
		case tn3270.F22:
			if l := linkUnder(p, r.Row, r.Col); l != "" {
				msg = s.follow(l)
			} else {
				msg = s.copyLink("item", i.Title, i.ID)
			}
		}
		if s.leave {
			return ""
		}
	}
}

func (s *Session) deleteItem(i *store.Item) string {
	for {
		p := s.panel()
		p.Text(0, 32, red, "Delete Item")
		p.Text(3, 11, green, "Are you sure you want to delete this marketplace item?")
		p.Text(5, 11, green, tn3270.Cut(fmt.Sprintf("Item #%d: %s", i.ID, i.Title), 66)).Text(6, 11, green, "Type: "+i.Kind).Text(7, 11, green, "Price: "+i.Price)
		p.Text(9, 11, green, tn3270.Ellipsis("Description: "+strings.Join(strings.Fields(store.StripTags(i.Content)), " "), 66))
		p.Text(11, 11, red, "WARNING: This action cannot be undone.")
		p.Text(-1, 2, blue, "F3=Cancel  F9=Confirm Delete")
		switch s.Show(p.Cursor(p.Rows-1, 0)).Key {
		case tn3270.F3:
			return ""
		case tn3270.F9:
			if err := s.srv.DB.DeleteItem(i.UserID, i.ID); err != nil {
				return failed(err)
			}
			return "Item successfully deleted"
		}
		if s.leave {
			return ""
		}
	}
}

// editItem asks for the fields and the description of an advertisement. It
// returns the kind of the item and the line that says what was done.
func (s *Session) editItem(i *store.Item) (kind, msg string) {
	x, err := *i, ""
	for {
		s.at("marketplace")
		p := s.panel()
		word := "entering"
		if x.ID == 0 {
			p.Text(0, 27, white, "Post Marketplace Item").Text(2, 1, green, "Please enter the basic information:")
		} else {
			word = "updating"
			p.Text(0, 27, white, "Edit Marketplace Item").Text(2, 1, green, fmt.Sprintf("Editing item #%d:", x.ID))
		}
		p.Text(4, 3, green, "Type:").Text(4, 9, green, "Selling / Buying / Wanted")
		input(p, "type", 4, 36, 8, x.Kind, green)
		p.Text(6, 3, green, "Item:")
		input(p, "title", 6, 11, 49, x.Title, green)
		p.Text(8, 3, green, "Price:")
		input(p, "price", 8, 11, 19, x.Price, green)
		p.Text(10, 3, green, "After "+word+" the information above, press ENTER to continue to").Text(11, 3, green, "the description editor.")
		p.Text(-3, 1, red, err)
		p.Text(-1, 2, blue, "F3=Cancel  ENTER=Continue")
		r := s.Show(p.CursorTo("type"))
		if r.Key == tn3270.F3 || s.leave {
			return "", ""
		}
		x.Kind, x.Title, x.Price, err = field(r, "type"), field(r, "title"), field(r, "price"), ""
		if r.Key != tn3270.KeyEnter {
			continue
		}
		k := itemKind(x.Kind)
		switch {
		case k == "":
			err = "Invalid item type. Please enter S for Selling, W for Wanted, or B for Buying."
			continue
		case x.Title == "":
			err = "Please enter a title"
			continue
		case x.Price == "":
			err = "Please enter a price"
			continue
		}
		x.Kind = k
		done := s.edit(tn3270.Cut(fmt.Sprintf("%s Item: %s - %s", map[bool]string{true: "New " + k, false: "Edit " + k}[x.ID == 0], x.Title, x.Price), 70), x.Content, func(text string) string {
			if strings.TrimSpace(text) == "" {
				return "Please enter a description"
			}
			x.Content = text
			if err := s.srv.DB.SaveItem(x); err != nil {
				return failed(err)
			}
			return ""
		})
		if !done {
			return "", ""
		}
		if x.ID == 0 {
			return k, "Item posted successfully"
		}
		return k, "Item updated"
	}
}
