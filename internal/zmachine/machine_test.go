package zmachine

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var errEnd = errors.New("no more input")

// script is a screen that types prepared lines.
type script struct {
	blind
	out    strings.Builder
	in     []string
	saved  []byte
	status string
}

func (s *script) Print(t string, _ Style) { s.out.WriteString(t) }
func (s *script) Status(a, b string)      { s.status = a + "|" + b }
func (s *script) next() (string, error) {
	if len(s.in) == 0 {
		return "", errEnd
	}
	t := s.in[0]
	s.in = s.in[1:]
	s.out.WriteString("[" + t + "]\n")
	return t, nil
}
func (s *script) ReadLine(string, int, time.Duration) (string, bool, error) {
	t, err := s.next()
	return t, false, err
}
func (s *script) ReadKey(time.Duration) (byte, bool, error) {
	t, err := s.next()
	if t == "" {
		t = "\r"
	}
	return t[0], false, err
}
func (s *script) Save(b []byte) bool { s.saved = b; return true }
func (s *script) Restore() []byte    { return s.saved }

func play(t *testing.T, file string, lines ...string) (*script, *Machine) {
	t.Helper()
	data, err := os.ReadFile("../../infocom/" + file)
	if err != nil {
		t.Skip("no story")
	}
	s := &script{in: lines}
	m, err := New(data, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Seed(1)
	if err := m.Run(); err != nil && !errors.Is(err, errEnd) {
		t.Errorf("%s: %v", file, err)
	}
	return s, m
}

// Every story must start, and take a few turns.
func TestStories(t *testing.T) {
	files, _ := filepath.Glob("../../infocom/*.z[34578]")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			s, _ := play(t, filepath.Base(f), "", "", "", "begin", "", "n", "", "look", "", "inventory", "", "verify", "$verify")
			if testing.Verbose() {
				t.Log("\n" + s.out.String())
			}
			if len(s.in) > 0 {
				t.Errorf("%d lines were not read", len(s.in))
			}
		})
	}
}

func has(t *testing.T, s *script, want ...string) {
	t.Helper()
	text := s.out.String()
	for _, w := range want {
		i := strings.Index(text, w)
		if i < 0 {
			t.Errorf("%q is missing in\n%s", w, s.out.String())
			return
		}
		text = text[i+len(w):]
	}
}

// The first treasures of Zork I, with a position saved and restored.
func TestZork(t *testing.T) {
	s, m := play(t, "zork1.z3", "$verify", "open mailbox", "read leaflet", "s", "e", "open window", "in", "w", "take lamp",
		"move rug", "save", "open trap door", "look", "restore", "look", "open trap door", "turn on lamp", "d", "inventory", "score")
	has(t, s, "isk", "WELCOME TO ZORK", "Behind House", "Kitchen", "Living Room", "Taken.", "reveal a rickety staircase",
		"beside an open trap door", "Ok.", "closed trap door", "Cellar", "A brass lantern (providing light)", "Your score is 35")
	if !strings.HasPrefix(s.status, "Cellar|Score: 35") {
		t.Errorf("status %q", s.status)
	}
	if place, right := Where(m.story, s.saved); place != "Living Room" || right != "Score: 10  Moves: 10" {
		t.Errorf("saved in %q, %q", place, right)
	}
	r := &script{in: []string{"look"}}
	n, err := New(m.story, r, s.saved)
	if err == nil {
		err = n.Run()
	}
	if !errors.Is(err, errEnd) {
		t.Error(err)
	}
	has(t, r, "Living Room", "closed trap door")
	if _, err := New(m.story[:40], r, nil); err == nil {
		t.Error("a short file is accepted")
	}
	for _, bad := range [][]byte{{}, []byte("FORM"), s.saved[:100], append([]byte("FORX"), s.saved[4:]...)} {
		n, _ := New(m.story, r, bad)
		if n.resume = bad; n.Run() == nil {
			t.Errorf("%d bytes are accepted as a position", len(bad))
		}
	}
}
