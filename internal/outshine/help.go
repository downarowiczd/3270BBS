package outshine

import (
	"strings"
	"time"
)

// FunctionHelp explains a function.
type FunctionHelp struct {
	Name, Category, Syntax, Desc, Example string
	Args                                  [][2]string // names and what they are
	Notes                                 []string
}

// Categories are the groups of functions.
func Categories() []string { return categories[:] }

// Functions are the names of a category's functions.
func Functions(category string) []string {
	var out []string
	for _, f := range catalogue {
		if categories[f.cat] == category {
			out = append(out, f.name)
		}
	}
	return out
}

// Help explains a function by its name.
func Help(name string) (FunctionHelp, bool) {
	f := functions[strings.ToUpper(name)]
	if f == nil {
		return FunctionHelp{}, false
	}
	h := FunctionHelp{f.name, categories[f.cat], f.syntax, f.desc, f.example, nil, f.notes}
	for _, a := range f.args {
		h.Args = append(h.Args, [2]string{a.name, a.desc})
	}
	return h, true
}

// ExampleResult is what a formula gives, or "" when it needs cells or gives
// something else each time.
func ExampleResult(formula string) string {
	toks, serr := tokenize(formula)
	if serr != nil {
		return ""
	}
	for _, t := range toks {
		if t.kind == tokRef || t.call && (t.text == "NOW" || t.text == "TODAY" || strings.HasPrefix(t.text, "RAND")) {
			return ""
		}
	}
	s := New(MonthFirst, time.Now)
	if s.Set(0, 0, formula) != nil {
		return ""
	}
	c := s.Cell(0, 0)
	if c.value.Kind == Text {
		return `"` + c.value.Str + `"`
	}
	t, e := c.value.text()
	if e != noErr {
		return e.String()
	}
	return t
}

// FunctionAt is the function whose name or arguments are at a place of a
// formula, the place counted in characters from 0.
func FunctionAt(formula string, at int) string {
	name := ""
	r := []rune(formula)
	for i := 0; i < len(r); {
		if !isNameRune(r[i]) {
			i++
			continue
		}
		j := i
		for j < len(r) && isNameRune(r[j]) {
			j++
		}
		w := strings.ToUpper(string(r[i:j]))
		if functions[w] != nil && (name == "" || i <= at) {
			name = w
		}
		if functions[w] != nil && at >= i && at < j {
			return w
		}
		i = j
	}
	return name
}

func isNameRune(r rune) bool {
	return r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}
