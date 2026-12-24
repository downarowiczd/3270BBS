package bbs

import (
	"regexp"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// span is a piece of a line in one color.
type span struct {
	text  string
	color Color
	hl    tn3270.Highlight
}

var tagColors = map[string]Color{
	"red": red, "green": green, "blue": blue, "yellow": yellow, "turquoise": turquoise, "cyan": turquoise,
	"pink": pink, "magenta": pink, "white": white, "black": white,
}

var linkRE = regexp.MustCompile(`bbs://(?:sheet/[A-Za-z0-9._-]+/[A-Za-z0-9_-]+|[A-Za-z0-9]+)`)

// markup breaks a text into lines of at most width positions and interprets
// its color tags. A tag stays in effect until the next one.
func markup(text string, width int, start Color) [][]span {
	var out [][]span
	color, hl := start, tn3270.Highlight(0)
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		type cell struct {
			r rune
			c Color
			h tn3270.Highlight
		}
		var cells []cell
		for l != "" {
			if tag := store.TagAt(l); tag != "" {
				l = l[len(tag):]
				switch name := strings.ToLower(strings.Trim(tag, "<>")); {
				case name == "reverse":
					hl = reverse
				case name == "/reverse":
					hl = 0
				case tagColors[name] != 0:
					color, hl = tagColors[name], 0
				}
				continue
			}
			if m := linkRE.FindStringIndex(l); m != nil && m[0] == 0 {
				for _, r := range l[:m[1]] {
					cells = append(cells, cell{r, turquoise, 0})
				}
				l = l[m[1]:]
				continue
			}
			for i, r := range l {
				if i > 0 {
					l = l[i:]
					break
				}
				if r == '\t' {
					r = ' '
				}
				cells = append(cells, cell{r, color, hl})
				if len(string(r)) == len(l) {
					l = ""
				}
			}
		}
		for {
			n := len(cells)
			if n > width {
				n = width
				for i := width; i > 0; i-- {
					if cells[i].r == ' ' {
						n = i
						break
					}
				}
			}
			var line []span
			for _, c := range cells[:n] {
				if k := len(line); k > 0 && line[k-1].color == c.c && line[k-1].hl == c.h {
					line[k-1].text += string(c.r)
				} else {
					line = append(line, span{string(c.r), c.c, c.h})
				}
			}
			out = append(out, line)
			for cells = cells[n:]; len(cells) > 0 && cells[0].r == ' '; {
				cells = cells[1:]
			}
			if len(cells) == 0 {
				break
			}
		}
	}
	return out
}

// spans writes a line of markup.
func spans(p *Panel, row, col int, l []span) {
	for _, x := range l {
		p.Text(row, col, x.color, x.text, x.hl)
		col += tn3270.Width(x.text)
	}
}

// plain removes the color tags and folds the text.
func plain(text string, width int) []string {
	return fold(strings.Split(store.StripTags(strings.ReplaceAll(text, "\r", "")), "\n"), width)
}

// linkUnder finds the bbs:// link under the cursor of a panel.
func linkUnder(p *Panel, row, col int) string {
	if row < 0 || row >= p.Rows {
		return ""
	}
	r := make([]rune, p.Cols)
	for c := range r {
		if r[c] = p.Cells[row*p.Cols+c].R; r[c] < ' ' || r[c] > 126 {
			r[c] = ' '
		}
	}
	for _, m := range linkRE.FindAllStringIndex(string(r), -1) {
		if col >= m[0] && col < m[1] {
			return string(r)[m[0]:m[1]]
		}
	}
	return ""
}
