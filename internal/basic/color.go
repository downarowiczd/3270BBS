package basic

import "strings"

// Paint colors a line of a program for the listing and the editor: a color
// letter for each byte.
func Paint(line string, numbered bool) []byte {
	out := []byte(strings.Repeat("T", len(line)))
	from := 0
	if numbered {
		from = len(line) - len(strings.TrimLeft(line, " "))
		for from < len(line) && isDigit(line[from]) {
			out[from] = 'R'
			from++
		}
	}
	src := line[from:]
	toks, _ := scan(src)
	for _, t := range toks {
		c := byte('T')
		n := len(t.text)
		switch t.kind {
		case tEnd:
			continue
		case tNumber:
			c = 'R'
		case tString:
			c = 'R'
			n = min(n+2, len(src)-t.at)
		case tComment:
			c = 'B'
		case tOp:
			if strings.Contains("+-*/^=<>", t.text[:1]) {
				c = 'G'
			}
		case tName:
			if _, ok := functions[t.text]; ok || strings.HasPrefix(t.text, "FN") && len(t.text) > 2 {
				c = 'W'
			} else if isKeyword(t.text) || t.text == "SLEEP" {
				c = 'Y'
			}
		case tData:
			n++
		}
		for i := range n {
			out[from+t.at+i] = c
		}
	}
	return out
}
