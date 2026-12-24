package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/downarowiczd/3270BBS/internal/bbs"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// consoleView shows the log in a frame on the terminal from which the BBS was
// started.
type consoleView struct {
	title   string
	syslog  *bbs.Syslog
	started time.Time
	saved   *term.State

	mu    sync.Mutex
	first int // the line on top while the view is scrolled back, or -1
	size  int // rows of the body
	drawn string
	ended bool
	stop  chan struct{}
}

func openView(title string, l *bbs.Syslog, s *bbs.Server) (*consoleView, error) {
	saved, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return nil, err
	}
	v := &consoleView{title: title + " BBS — Console View", syslog: l, started: s.Started, saved: saved, first: -1, stop: make(chan struct{})}
	l.Echo(nil)
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l")
	go v.keys(s)
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			v.draw()
			select {
			case <-t.C:
			case <-v.stop:
				return
			}
		}
	}()
	return v, nil
}

// close gives the terminal back.
func (v *consoleView) close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ended {
		return
	}
	v.ended = true
	close(v.stop)
	os.Stdout.WriteString("\x1b[?25h\x1b[?1049l")
	term.Restore(int(os.Stdin.Fd()), v.saved)
	v.syslog.Echo(os.Stderr)
}

// keys reads the terminal: the arrows and page keys scroll, Ctrl+C ends the BBS.
func (v *consoleView) keys(s *bbs.Server) {
	buf := make([]byte, 64)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		b := buf[:n]
		if bytes.IndexByte(b, 3) >= 0 {
			log.Print("Console View: Ctrl+C - shutting down")
			s.Stop(0)
			return
		}
		v.mu.Lock()
		page := v.size
		v.mu.Unlock()
		for code, by := range map[string]int{"\x1b[A": -1, "\x1bOA": -1, "\x1b[B": 1, "\x1bOB": 1, "\x1b[5~": -page, "\x1b[6~": page} {
			if k := bytes.Count(b, []byte(code)); k > 0 {
				v.scroll(k * by)
			}
		}
		v.draw()
	}
}

func (v *consoleView) scroll(by int) {
	n := len(v.syslog.Lines())
	v.mu.Lock()
	defer v.mu.Unlock()
	last := max(0, n-v.size)
	at := v.first
	if at < 0 {
		at = last
	}
	if v.first = max(0, at+by); v.first >= last {
		v.first = -1 // follow the newest lines again
	}
}

func (v *consoleView) draw() {
	cols, rows, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		cols, rows = 80, 24
	}
	lines := v.syslog.Lines()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ended {
		return
	}
	text := v.frame(lines, max(cols, 80), max(rows, 20), time.Since(v.started))
	if text != v.drawn {
		v.drawn = text
		os.Stdout.WriteString("\x1b[H" + strings.ReplaceAll(text, "\n", "\r\n"))
	}
}

// frame composes the view, which is as wide and high as the terminal.
func (v *consoleView) frame(lines []string, cols, rows int, up time.Duration) string {
	w := cols - 2
	v.size = rows - 6
	first := v.first
	if first < 0 {
		first = max(0, len(lines)-v.size)
	}
	end := min(len(lines), first+v.size)
	out := []string{"╔" + strings.Repeat("═", w) + "╗"}
	title := tn3270.Cut(v.title, w)
	left := (w - tn3270.Width(title)) / 2
	out = append(out, "║"+tn3270.Fit(strings.Repeat(" ", left)+title, w)+"║", "╠"+strings.Repeat("═", w)+"╣")
	for i := range v.size {
		l, mark := "", " "
		if first+i < end {
			l = lines[first+i]
		}
		switch {
		case i == 0 && first > 0:
			mark = "▲"
		case i == v.size-1 && end < len(lines):
			mark = "▼"
		}
		out = append(out, "║ "+tn3270.Fit(tn3270.Cut(l, w-2), w-2)+mark+"║")
	}
	hint := "↑↓/PgUp/PgDn: Scroll"
	if v.first >= 0 {
		hint = fmt.Sprintf("[Line %d/%d]", first+1, len(lines))
	}
	state := fmt.Sprintf(" v%s Up: %-5s Msgs: %-4d %s", bbs.FullVersion, uptime(up), len(lines), hint)
	stop := "Ctrl+C: Shut down "
	out = append(out, "╟"+strings.Repeat("─", w)+"╢", "║"+tn3270.Fit(state, w-tn3270.Width(stop))+stop+"║", "╚"+strings.Repeat("═", w)+"╝")
	return strings.Join(out, "\n")
}

func uptime(d time.Duration) string {
	m := int(d.Minutes())
	switch {
	case m >= 24*60:
		return fmt.Sprintf("%dd%dh", m/1440, m/60%24)
	case m >= 60:
		return fmt.Sprintf("%dh%dm", m/60, m%60)
	}
	return fmt.Sprintf("%dm", m)
}
