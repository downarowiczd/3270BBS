package bbs

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/ai"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// undo is the text as it was before the last change by a language model.
type undo struct {
	lines []string
	// part is set after a change of the selected text only. The new text then
	// runs from one spot up to but not including another.
	part     bool
	from, to spot
}

// takeBack is the command UNDO.
func (e *contentEditor) takeBack() string {
	u := e.undo
	if u == nil {
		return "Nothing to undo"
	}
	e.undo, e.doubt, e.changed = nil, nil, true
	if !u.part {
		e.lines, e.selected, e.marking = u.lines, false, false
		return "Undone"
	}
	for len(e.lines) <= u.to.line {
		e.lines = append(e.lines, "")
	}
	was := e.selected && e.from == u.from
	before, _ := cutAt(e.lines[u.from.line], u.from.col)
	_, after := cutAt(e.lines[u.to.line], u.to.col)
	end := e.put(u.from.line, u.to.line, joinEnds(before, u.lines, after), after)
	if was {
		e.selectTo(u.from, end)
	}
	return "Undone in the selection"
}

func cutAt(s string, col int) (string, string) {
	r := []rune(s)
	col = min(max(col, 0), len(r))
	return string(r[:col]), string(r[col:])
}

// joinEnds puts text before the first and after the last of some lines.
func joinEnds(before string, lines []string, after string) []string {
	out := slices.Clone(lines)
	out[0] = before + out[0]
	out[len(out)-1] += after
	return out
}

// put replaces the lines a to b by others, which are folded where they are
// too long. The result is the end of the new text, which after follows.
func (e *contentEditor) put(a, b int, with []string, after string) spot {
	with = fold(with, editWidth-1)
	e.lines = append(append(slices.Clone(e.lines[:a]), with...), e.lines[b+1:]...)
	// Walk back over the text behind; folding may have moved it.
	rest := len([]rune(strings.Join(strings.Fields(after), "")))
	end := spot{a + len(with) - 1, tn3270.Width(with[len(with)-1])}
	for {
		l := []rune(e.lines[end.line])
		for end.col = min(end.col, len(l)); end.col > 0 && rest > 0; end.col-- {
			if l[end.col-1] != ' ' {
				rest--
			}
		}
		if rest == 0 || end.line == a {
			for n := len(after) - len(strings.TrimLeft(after, " ")); n > 0 && end.col > 0 && l[end.col-1] == ' '; n-- {
				end.col--
			}
			return end
		}
		end.line--
		end.col = editWidth
	}
}

func (e *contentEditor) selectTo(from, end spot) {
	e.from, e.to = from, spot{end.line, max(end.col-1, 0)}
	e.selected, e.marking = true, false
}

var boxRule = regexp.MustCompile(`^\s*\+-+\+\s*$`)

// boxed finds the lines that belong to the boxes of F11, F13 and F15.
func boxed(lines []string) map[int]bool {
	out := map[int]bool{}
	for i := 0; i < len(lines); i++ {
		if !boxRule.MatchString(lines[i]) {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if boxRule.MatchString(lines[j]) {
				for k := i; k <= j; k++ {
					out[k] = true
				}
				i = j
				break
			}
			if t := strings.TrimSpace(lines[j]); !strings.HasPrefix(t, "|") || !strings.HasSuffix(t, "|") {
				break
			}
		}
	}
	return out
}

// pieces returns the lines from first to last as far as they are selected.
func (e *contentEditor) pieces(first, last int) []string {
	var out []string
	for n := first; n <= last; n++ {
		l := e.lines[n]
		if e.selected {
			a, b, _ := e.selection(n)
			l, _ = cutAt(l, b)
			_, l = cutAt(l, a)
		}
		out = append(out, l)
	}
	return out
}

// correct lets the quick model correct the lines on the screen or the
// selection. The result is a message when something was corrected.
func (e *contentEditor) correct() string {
	a := e.s.srv.ai
	first, last := e.top, min(e.top+e.size, len(e.lines))-1
	if e.selected {
		first, last = e.from.line, min(e.to.line, len(e.lines)-1)
	}
	if !a.quick || first > last {
		return ""
	}
	old := e.pieces(first, last)
	send := slices.Clone(old)
	box := boxed(e.lines)
	for i := range send {
		if box[first+i] {
			send[i] = ""
		}
	}
	ctx, stop := context.WithTimeout(context.Background(), ai.CorrectTime)
	defer stop()
	answer, err := a.client.CorrectLines(ctx, send)
	if err != nil {
		log.Printf("\x1b[33mOpenAI: F2 in the editor: %s\x1b[0m", ai.Reason(err))
		return ""
	}
	u := &undo{lines: slices.Clone(e.lines)}
	n := 0
	end := spot{}
	for i, l := range answer {
		line := first + i
		before, after := "", ""
		if e.selected {
			from, to, _ := e.selection(line)
			before, _ = cutAt(e.lines[line], from)
			_, after = cutAt(e.lines[line], to)
		}
		if l != send[i] && !box[line] && tn3270.Width(before+l+after) <= editWidth {
			e.lines[line] = before + l + after
			n++
		}
		end = spot{line, tn3270.Width(e.lines[line]) - tn3270.Width(after)}
	}
	if n == 0 {
		return ""
	}
	e.changed, e.undo = true, u
	if e.selected {
		*u = undo{lines: old, part: true, from: e.from, to: end}
		e.selectTo(e.from, end)
		return fmt.Sprintf("AI corrected the selection (%s). UNDO restores", plural(n, "line"))
	}
	return fmt.Sprintf("AI corrected %s. UNDO restores", plural(n, "line"))
}

// rewriting is a command that rewrites the text.
type rewriting struct {
	name, busy, nothing, same string
	how                       *ai.Rewrite
	done                      func(n int, part bool) string
}

var improve = &rewriting{"IMPROVE", "Improving text, please wait...", "Nothing to improve", "IMPROVE found nothing to change", ai.Improve,
	func(n int, part bool) string {
		if part {
			return "AI improved the selection. UNDO restores"
		}
		return "Text improved by AI. UNDO restores"
	}}

var translate = &rewriting{"TRANSLATE", "Translating...pls wait", "Nothing to translate", "TRANSLATE: text is already in English", ai.Translate,
	func(n int, part bool) string {
		if part {
			return fmt.Sprintf("Translated the selection (%s). UNDO restores", plural(n, "paragraph"))
		}
		return fmt.Sprintf("Translated %s to English. UNDO restores", plural(n, "paragraph"))
	}}

// rewriteLimit is the number of characters that can be rewritten at once.
const rewriteLimit = 8000

// paragraph is a run of lines that belong together.
type paragraph struct {
	first, last int
	lead, text  string
}

var listItem = regexp.MustCompile(`^(\s|([-*+o]|\d{1,3}[.)])\s)`)

// paragraphs divides lines. Empty lines and boxes belong to none.
func paragraphs(lines []string, box func(i int) bool) []paragraph {
	var out []paragraph
	open := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || box(i) {
			open = false
			continue
		}
		if !open || listItem.MatchString(l) {
			lead := l[:strings.Index(l, t)]
			out = append(out, paragraph{i, i, lead, t})
			open = true
			continue
		}
		p := &out[len(out)-1]
		p.last = i
		p.text += " " + t
	}
	return out
}

// rewrite runs IMPROVE or TRANSLATE on the text or on the selection.
func (e *contentEditor) rewrite(w *rewriting) {
	a := e.s.srv.ai
	if !a.careful {
		e.msg = w.name + " is not available on this BBS"
		return
	}
	first, last := 0, len(e.lines)-1
	if e.selected {
		first, last = e.from.line, min(e.to.line, last)
	}
	if first > last {
		e.msg = w.nothing
		return
	}
	old := e.pieces(first, last)
	box := boxed(e.lines)
	parts := paragraphs(old, func(i int) bool { return box[first+i] })
	texts := make([]string, len(parts))
	size := 0
	for i, p := range parts {
		texts[i] = p.text
		size += len([]rune(p.text))
	}
	switch {
	case size == 0:
		e.msg = w.nothing
		return
	case size > rewriteLimit:
		e.msg = fmt.Sprintf("Text too long for %s (max %d characters)", w.name, rewriteLimit)
		return
	}
	e.msg = w.busy
	p := e.panel()
	p.Busy = true
	e.s.do(func() { e.s.term.Paint(p) })
	ctx, stop := context.WithTimeout(context.Background(), ai.RewriteTime)
	defer stop()
	answer, err := w.how.Do(ctx, a.client, texts)
	if err != nil {
		e.msg = w.name + " failed: " + ai.Reason(err)
		log.Printf("\x1b[33mOpenAI: %s\x1b[0m", e.msg)
		return
	}
	if len(answer) == 0 {
		e.msg = w.same
		return
	}
	// The text around the selection stays on the first and the last line.
	before, after := "", ""
	if e.selected {
		from, _, _ := e.selection(first)
		_, to, _ := e.selection(last)
		before, _ = cutAt(e.lines[first], from)
		_, after = cutAt(e.lines[last], to)
	}
	var out []string
	next := 0
	for i, q := range parts {
		out = append(out, old[next:q.first]...)
		next = q.last + 1
		t, changed := answer[i]
		if !changed {
			out = append(out, old[q.first:next]...)
			continue
		}
		if q.last == len(old)-1 && strings.HasSuffix(old[q.last], " ") && after != "" {
			t += " "
		}
		out = append(out, q.lead+t)
	}
	out = append(out, old[next:]...)
	u := &undo{lines: slices.Clone(e.lines)}
	from, part := e.from, e.selected
	end := e.put(first, last, joinEnds(before, out, after), after)
	if part {
		*u = undo{lines: old, part: true, from: from, to: end}
		e.selectTo(from, end)
	} else if e.marking {
		e.marking = false
	}
	e.undo, e.doubt, e.changed = u, nil, true
	e.msg = w.done(len(answer), part)
}
