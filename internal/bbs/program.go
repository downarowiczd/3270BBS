package bbs

import (
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/downarowiczd/3270BBS/internal/basic"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// programScreen is the terminal of BASIC and the assembler: output scrolls up
// and the user types below it. What was typed is carried out by a worker, so
// that a program can be stopped while it runs.
type programScreen struct {
	s    *Session
	name string // BASIC or ASM

	mu    sync.Mutex
	rows  []outRow
	part  *outRow // an unfinished line
	log   []string
	dirty chan struct{}

	typed []string
	back  int

	calls   chan func() // work for the session, such as an editor
	running atomic.Bool
	stop    atomic.Bool
	stopped chan struct{} // closed to interrupt a wait
	paging  []outRow      // what waits for Enter
	page    int           // rows until the next stop
	job     int

	morePrompt string // below a list that goes on
}

// outRow is a row of output. Colors has a letter for each byte of code.
type outRow struct {
	col    int
	text   string
	color  Color
	hl     tn3270.Highlight
	colors []byte
}

const keptRows = 1000

func newProgramScreen(s *Session, name string) *programScreen {
	return &programScreen{s: s, name: name, dirty: make(chan struct{}, 1), calls: make(chan func()), stopped: make(chan struct{}),
		morePrompt: "-- Press ENTER for more --"}
}

func (t *programScreen) wake() {
	select {
	case t.dirty <- struct{}{}:
	default:
	}
}

func (t *programScreen) add(r ...outRow) {
	t.mu.Lock()
	t.part = nil
	t.rows = append(t.rows, r...)
	if n := len(t.rows) - keptRows; n > 0 {
		t.rows = append(t.rows[:0:0], t.rows[n:]...)
	}
	if len(t.log) < keptLines {
		for _, x := range r {
			t.log = append(t.log, x.text)
		}
	}
	t.mu.Unlock()
	t.wake()
}

func (t *programScreen) say(lines ...string) {
	for _, l := range lines {
		t.add(outRow{col: 1, text: l, color: turquoise})
	}
}

// clear empties the screen.
func (t *programScreen) clear() {
	t.mu.Lock()
	t.rows, t.part = nil, nil
	t.mu.Unlock()
	t.wake()
}

// pager shows a list; it stops after each screen.
func (t *programScreen) pager(rows []outRow) {
	t.paging = rows
	t.page = max(4, t.s.Rows()-3)
	t.more()
}

// more shows the next part of the list. It reports whether there was one.
func (t *programScreen) more() bool {
	if t.paging == nil {
		return false
	}
	n := min(len(t.paging), t.page)
	show, rest := t.paging[:n], t.paging[n:]
	if t.paging = nil; len(rest) > 0 {
		t.paging = rest
	}
	t.add(show...)
	if len(rest) > 0 {
		t.say(t.morePrompt)
	}
	return true
}

// panel draws the last rows, and below them the prompt if there is one.
func (t *programScreen) panel(prompt, value string, ask bool) *Panel {
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.s.panel()
	size := p.Rows - 1
	rows := t.rows
	if t.part != nil {
		rows = append(rows[:len(rows):len(rows)], *t.part)
	}
	rows = rows[max(0, len(rows)-size):]
	for i, r := range rows {
		if r.colors == nil {
			p.Text(i, r.col, r.color, tn3270.Cut(r.text, p.Cols-r.col), r.hl)
			continue
		}
		for from := 0; from < len(r.text); {
			to := from
			for to < len(r.text) && r.colors[to] == r.colors[from] {
				to++
			}
			if r.col+from >= p.Cols {
				break
			}
			p.Text(i, r.col+from, colorOf(r.colors[from]), tn3270.Cut(r.text[from:to], p.Cols-r.col-from))
			from = to
		}
	}
	row := len(rows)
	if !ask {
		p.Cursor(row, 1)
		return p
	}
	prompt = tn3270.Cut(prompt, p.Cols-12)
	p.Text(row, 1, green, prompt)
	col := 2 + tn3270.Width(prompt)
	p.Field("line", row, col, p.Cols-col, value, green)
	return p.CursorAfter("line")
}

// read waits for a line at the prompt. It handles the keys that bring back
// what was typed before.
func (t *programScreen) read(prompt string, history bool) (string, tn3270.AID) {
	value := ""
	for {
		r := t.s.Show(t.panel(prompt, value, true))
		text := strings.TrimRight(r.Values["line"], " ")
		if r.Key != tn3270.F11 && r.Key != tn3270.F12 || !history {
			if history && text != "" && (len(t.typed) == 0 || t.typed[len(t.typed)-1] != text) {
				if t.typed = append(t.typed, text); len(t.typed) > 50 {
					t.typed = t.typed[1:]
				}
			}
			t.back = 0
			return text, r.Key
		}
		if r.Key == tn3270.F12 {
			t.back = min(t.back+1, len(t.typed))
		} else {
			t.back = max(t.back-1, 0)
		}
		value = ""
		if t.back > 0 {
			value = t.typed[len(t.typed)-t.back]
		}
	}
}

// onSession runs f on the goroutine of the session and waits for it. The
// worker uses it for everything that shows a screen of its own.
func (t *programScreen) onSession(f func()) error {
	done := make(chan struct{})
	select {
	case t.calls <- func() { defer close(done); f() }:
	case <-t.s.done:
		return errHangup
	case <-t.s.cancelled:
		return errHangup
	}
	select {
	case <-done:
		return nil
	case <-t.s.done:
		return errHangup
	case <-t.s.cancelled:
		return errHangup
	}
}

// work carries out f in the background and shows the output meanwhile. PA1,
// PA2 and Clear stop a program.
func (t *programScreen) work(f func()) {
	t.stop.Store(false)
	t.stopped = make(chan struct{})
	halt := func() {
		if !t.stop.Swap(true) {
			close(t.stopped)
		}
	}
	defer halt()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if e := recover(); e != nil && e != errHangup {
				t.say("?INTERNAL ERROR")
				log.Printf("%s of %s failed: %v", t.name, t.s.User().Name, e)
			}
		}()
		f()
	}()
	// Most commands end at once; a screen in between would only flicker.
	wait := time.NewTimer(150 * time.Millisecond)
	defer wait.Stop()
	for early := true; early; {
		select {
		case <-done:
			return
		case call := <-t.calls:
			call()
		case <-wait.C:
			early = false
		}
	}
	tick := make(chan struct{}, 1)
	quit := make(chan struct{})
	defer close(quit)
	pending := make(chan func(), 1)
	go func() {
		poke := func() {
			select {
			case tick <- struct{}{}:
			default:
			}
		}
		for {
			select {
			case <-quit:
				return
			case <-done:
				poke()
				return
			case call := <-t.calls:
				pending <- call
				poke()
			case <-t.dirty:
				poke()
				select {
				case <-time.After(300 * time.Millisecond):
				case call := <-t.calls:
					pending <- call
					poke()
				case <-quit:
					return
				case <-done:
				}
			}
		}
	}()
	for {
		select {
		case <-done:
			return
		case call := <-pending:
			call()
			continue
		default:
		}
		r, ticked := t.s.ShowFor(t.panel("", "", false), 0, tick)
		if ticked {
			continue
		}
		switch r.Key {
		case tn3270.PA1, tn3270.PA2, tn3270.KeyClear:
			halt()
		}
	}
}

func (t *programScreen) wait(d time.Duration) error {
	c := time.NewTimer(d)
	defer c.Stop()
	select {
	case <-c.C:
		return t.check()
	case <-t.stopped:
		return t.check()
	case <-t.s.done:
		return errHangup
	case <-t.s.cancelled:
		return errHangup
	}
}

// check reports why a program must end.
func (t *programScreen) check() error {
	select {
	case <-t.s.done:
		return errHangup
	case <-t.s.cancelled:
		return errHangup
	default:
	}
	if t.stop.Load() {
		return basic.ErrBreak
	}
	return nil
}

// ask is the INPUT of a program.
func (t *programScreen) ask(prompt string) (string, error) {
	var text string
	var key tn3270.AID
	err := t.onSession(func() {
		text, key = t.read(prompt, false)
		t.add(outRow{col: 1, text: prompt + text, color: turquoise})
	})
	switch {
	case err != nil:
		return "", err
	case key == tn3270.PA1 || key == tn3270.PA2 || key == tn3270.KeyClear:
		return "", basic.ErrBreak
	}
	return text, nil
}

// edit runs the source editor for the worker.
func (t *programScreen) edit(lib *basic.Library, file, text string, readOnly bool) (name, stored string, saved bool) {
	t.onSession(func() {
		f := newSource(file, text)
		f.bind(lib, readOnly)
		t.s.sourceEditor(f, lib)
		name, stored, saved = f.name, f.text, f.stored
	})
	return
}

// started writes the job log when a program begins.
func (t *programScreen) started() {
	t.job = nextJob()
	log.Printf("JOB %5d  $HASP373 %-8s STARTED - INIT 1 - CLASS A - SYS MVS5", t.job, strings.ToUpper(t.s.User().Name))
}

// ended writes the end of the job log, and the output to the held queue if
// the user wants that.
func (t *programScreen) ended(program string, rc int) {
	log.Printf("JOB %5d  %-8s Q1 RUN %-5s RC=%04d/0000", t.job, strings.ToUpper(t.s.User().Name), t.name, rc)
	t.mu.Lock()
	out := t.log
	t.log = nil
	t.mu.Unlock()
	if !t.s.Prefs().ProgramLog || len(out) == 0 {
		return
	}
	if _, err := hold(t.s.User().Name, document{Title: program, Kind: "SRC", Program: t.name, RC: rc, Lines: out}); err != nil {
		log.Printf("Output of %s not held: %v", t.name, err)
	}
}
