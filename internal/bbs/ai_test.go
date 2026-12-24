package bbs

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestQuestion(t *testing.T) {
	for in, want := range map[string]string{"@ai hello": "hello", " @AI-bot, hello": "hello", "@ai: what is a 3270?": "what is a 3270?", "@ai": ""} {
		if got, ok := question(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"@aiden hi", "ask @ai", "@ai-bots", ""} {
		if got, ok := question(in); ok {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestAskLimit(t *testing.T) {
	a := &assistant{asks: map[int64][]time.Time{}}
	now := time.Now()
	for i := range askLimit {
		if d := a.allow(1, now.Add(time.Duration(i)*time.Minute)); d != 0 {
			t.Fatal(i, d)
		}
	}
	if d := a.allow(1, now.Add(9*time.Minute)); d != time.Minute {
		t.Error(d)
	}
	if a.allow(2, now) != 0 || a.allow(1, now.Add(10*time.Minute)) != 0 {
		t.Error("refused")
	}
}

func TestParagraphs(t *testing.T) {
	lines := []string{"one", "two", "", "- a", "b", "  c", "+---+", "| x |", "+---+", "end"}
	b := boxed(lines)
	var got []string
	for _, p := range paragraphs(lines, func(i int) bool { return b[i] }) {
		got = append(got, p.lead+p.text)
	}
	if want := []string{"one two", "- a b", "  c", "end"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

// The selection is replaced, then another line is inserted above, then the
// change is taken back.
func TestUndoSelection(t *testing.T) {
	e := &contentEditor{lines: []string{"first abc xyz", "def tail"}, size: 20}
	e.from, e.to, e.selected = spot{0, 6}, spot{1, 2}, true
	old := e.pieces(0, 1)
	if want := []string{"abc xyz", "def"}; !reflect.DeepEqual(old, want) {
		t.Fatalf("%q", old)
	}
	long := strings.Repeat("word ", 20) + "END"
	end := e.put(0, 1, []string{"first " + long + " tail"}, " tail")
	e.undo = &undo{lines: old, part: true, from: e.from, to: end}
	e.selectTo(e.from, end)
	last := []rune(e.lines[end.line])
	if string(last[end.col-3:end.col]) != "END" {
		t.Fatalf("%q %v", e.lines, end)
	}
	e.replace(0, 0, "new")
	if got := e.takeBack(); got != "Undone in the selection" {
		t.Error(got)
	}
	if want := []string{"new", "first abc xyz", "def tail"}; !slices.Equal(e.lines, want) {
		t.Errorf("%q", e.lines)
	}
	if !e.selected || e.from != (spot{1, 6}) || e.to != (spot{2, 2}) {
		t.Error(e.from, e.to, e.selected)
	}
	if got := e.takeBack(); got != "Nothing to undo" {
		t.Error(got)
	}
}
