package bbs

import (
	"errors"
	"fmt"
	"log"
	"net"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/downarowiczd/3270BBS/internal/market"
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// Slots is the number of virtual sessions behind one terminal.
const Slots = 3

// errHangup ends the screen code of a slot when the line is gone.
var errHangup = errors.New("terminal disconnected")

// Station is one connected terminal with its virtual sessions. One goroutine,
// run, owns the terminal. The screens of each virtual session run in a
// goroutine of their own as plain sequential code: they hand run a panel and
// wait for the answer.
type Station struct {
	srv     *Server
	svc     *Service
	term    *tn3270.Term
	IP      string
	Port    int
	Via     string // NoTLS, TLS, Web or SSH
	Started time.Time

	user  atomic.Pointer[store.User]
	prefs atomic.Pointer[store.Prefs]

	mu     sync.Mutex
	slots  [Slots]*Session
	active int
	closed bool
	link   string        // the copied bbs:// link
	bell   chan struct{} // wakes the menus

	lastInput atomic.Int64
	lastKey   atomic.Int32
	inputs    atomic.Int64
	busy      atomic.Int64 // microseconds spent on answers, for the monitors
	asleep    atomic.Bool

	tickerQuotes atomic.Pointer[map[string]market.Quote]
	tickerBusy   atomic.Bool
	tickerRetry  atomic.Int64 // not before this time, after a failure
	away         atomic.Bool  // the terminal is connected with another host

	req     chan request
	kick    chan func() // work for run, such as a switch to another slot
	done    chan struct{}
	endOnce sync.Once

	// overlay belongs to run: a panel over all slots that handles its own keys.
	overlay *overlay
	matrix  *matrix    // the screen saver
	floats  []floating // its texts
	dash    *dashboard // the administrator's screen saver, while it runs
	queued  []byte     // a key that arrived while the slot prepared a refresh
}

type overlay struct {
	draw func() *tn3270.Panel
	key  func(tn3270.Response) bool // true closes the overlay
	now  *tn3270.Panel
}

// request is a panel that a slot wants to have shown.
type request struct {
	slot  *Session
	panel *tn3270.Panel
	every time.Duration
	until time.Time // when every has passed
	wake  <-chan struct{}
	run   func(*tn3270.Term) error // takes over the terminal instead of a panel
	reply chan reply
}

type reply struct {
	tn3270.Response
	tick bool // nobody pressed a key: time to refresh
	err  error
}

// Session is one virtual session.
type Session struct {
	*Station
	N int // 1 to 3

	pending   *request // the panel that waits for the user; owned by run
	ticked    bool     // the last answer was a refresh; owned by run
	where     atomic.Pointer[string]
	answered  time.Time // when the screen code got the last key; owned by run
	asked     string    // the screen that got it
	askedDB   int64     // and what the database had taken by then
	started   time.Time
	cancelled chan struct{}
	saver     bool // no screen saver over this panel

	greeting string   // green line for the first menu of the session
	welcome  bool     // show the window for new users
	recall   []string // commands typed on the menus, for F12
	menu     menuState
	board    *chessSettings
	njeRedo  []string // lines of the NJE screen, newest first
	njeAt    int      // the one that F12 brings next
	leave    bool     // go back to the main menu
	logoff   bool     // go back to the logon screen
	relogon  *string  // after TSO LOGON, with the name if one was typed
}

func newStation(s *Server, t *tn3270.Term, via string, port int) *Station {
	ip, _, err := net.SplitHostPort(t.RemoteAddr().String())
	if err != nil {
		ip = t.RemoteAddr().String()
	}
	st := &Station{srv: s, term: t, IP: ip, Port: port, Via: via, Started: time.Now(),
		req: make(chan request), kick: make(chan func(), 8), done: make(chan struct{}), bell: make(chan struct{}, 1)}
	st.lastInput.Store(time.Now().Unix())
	return st
}

// User is the user who has logged on, or nil.
func (st *Station) User() *store.User { return st.user.Load() }

// Prefs are the preferences of the user.
func (st *Station) Prefs() store.Prefs {
	if p := st.prefs.Load(); p != nil {
		return *p
	}
	return store.Prefs{Timeout: 4, EditorScroll: "CSR", Refresh: 5}
}

// Rows is the height of the screen.
func (st *Station) Rows() int { return st.term.Rows }

// panel starts an empty screen.
func (st *Station) panel() *tn3270.Panel { return tn3270.NewPanel(st.term.Rows, st.term.Cols) }

// fullPanel starts an empty screen of the terminal's own size.
func (st *Station) fullPanel() *tn3270.Panel {
	return tn3270.NewPanel(st.term.FullRows, st.term.FullCols)
}

// Hangup drops the line.
func (st *Station) Hangup() {
	st.endOnce.Do(func() {
		close(st.done)
		st.term.Close()
	})
}

// do runs f in the goroutine that owns the terminal.
func (st *Station) do(f func()) {
	select {
	case st.kick <- f:
	case <-st.done:
	}
}

// Notify shows a line of text to the user on the panel now on the screen.
func (st *Station) Notify(text string) {
	st.do(func() {
		s := st.current()
		if s == nil || s.pending == nil || s.pending.panel == nil {
			return
		}
		p := s.pending.panel.Clone()
		p.Text(-3, 0, tn3270.White, tn3270.Fit("", p.Cols))
		p.Text(-3, 1, tn3270.White, tn3270.Cut(text, p.Cols-2), tn3270.Reverse)
		p.Alarm = true
		st.term.Update(p, false)
	})
}

func (st *Station) current() *Session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.slots[st.active]
}

// Sessions returns the virtual sessions; ended ones are nil.
func (st *Station) Sessions() [Slots]*Session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.slots
}

// Active is the number, from 1, of the virtual session on the screen.
func (st *Station) Active() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.active + 1
}

// start runs the screens f in slot i and brings the slot to the screen.
func (st *Station) start(i int, f func(*Session)) *Session {
	s := &Session{Station: st, N: i + 1, started: time.Now(), cancelled: make(chan struct{})}
	s.at("logon")
	st.mu.Lock()
	st.slots[i], st.active = s, i
	st.mu.Unlock()
	go func() {
		defer func() {
			if e := recover(); e != nil && e != errHangup {
				log.Printf("panic in %s of %s: %v\n%s", s.At(), s.name(), e, debug.Stack())
			}
			st.do(func() { st.ended(s) })
		}()
		f(s)
	}()
	return s
}

func (s *Session) name() string {
	if u := s.User(); u != nil {
		return u.Name
	}
	return s.IP
}

// ended removes a slot. The line is dropped with the last one.
func (st *Station) ended(s *Session) {
	st.mu.Lock()
	if st.slots[s.N-1] == s {
		st.slots[s.N-1] = nil
	}
	next := -1
	for i, o := range st.slots {
		if o != nil && (next < 0 || i == st.active) {
			next = i
		}
	}
	if next >= 0 {
		st.active = next
	}
	st.mu.Unlock()
	if next < 0 {
		st.Hangup()
		return
	}
	st.repaint()
}

func (st *Station) repaint() {
	if st.overlay != nil {
		st.overlay.now = st.overlay.draw()
		st.term.Paint(st.overlay.now)
		return
	}
	if s := st.current(); s != nil && s.pending != nil && s.pending.panel != nil {
		st.term.Paint(s.pending.panel)
	}
}

// switchTo brings another virtual session to the screen.
func (st *Station) switchTo(i int) {
	st.mu.Lock()
	ok := i >= 0 && i < Slots && st.slots[i] != nil
	if ok {
		st.active = i
	}
	st.mu.Unlock()
	if ok {
		st.queued = nil
		st.term.Forget()
		st.repaint()
	}
}

// run serves the terminal until the line drops.
func (st *Station) run() {
	defer func() {
		st.Hangup()
		st.mu.Lock()
		st.closed = true
		st.mu.Unlock()
	}()
	idle := time.NewTicker(5 * time.Second)
	defer idle.Stop()
	for {
		s := st.current()
		var tick <-chan time.Time
		var wake <-chan struct{}
		var timer *time.Timer
		var frame <-chan time.Time
		if st.asleep.Load() {
			frame = time.After(saverStep)
		}
		if s != nil && s.pending != nil && !st.asleep.Load() && st.overlay == nil {
			if s.pending.every > 0 {
				timer = time.NewTimer(time.Until(s.pending.until))
				tick = timer.C
			}
			wake = s.pending.wake
		}
		select {
		case <-st.done:
			return
		case f := <-st.kick:
			f()
		case r := <-st.req:
			st.accept(r)
		case rec, ok := <-st.term.Records():
			if !ok {
				return
			}
			st.input(rec)
		case <-tick:
			s.answer(reply{tick: true})
		case <-frame:
			st.term.Paint(st.srv.saverPanel(st))
		case <-wake:
			s.answer(reply{tick: true})
		case <-idle.C:
			st.idle()
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// accept takes a request of a slot.
func (st *Station) accept(r request) {
	s := r.slot
	if !s.answered.IsZero() {
		d := time.Since(s.answered)
		st.busy.Add(d.Microseconds())
		if u := st.User(); u != nil && !s.ticked {
			// The other users' calls count as well, so this is an upper limit.
			db := time.Duration(st.srv.DB.Stats.Micros.Load()-s.askedDB) * time.Microsecond
			st.srv.screens.add(s.asked, u.Name, d, min(d, db))
		}
	}
	if r.run != nil {
		s.pending = &r
		if st.current() != s {
			st.switchTo(s.N - 1)
		}
		st.away.Store(true)
		err := r.run(st.term)
		st.away.Store(false)
		st.term.Forget()
		s.answer(reply{err: err})
		return
	}
	r.until = time.Now().Add(r.every)
	s.pending = &r
	if st.current() != s || st.asleep.Load() || st.overlay != nil {
		return
	}
	st.term.Update(r.panel, !s.ticked)
	if rec := st.queued; rec != nil {
		st.queued = nil
		st.input(rec)
	}
}

// answer resumes the screen code of a slot.
func (s *Session) answer(r reply) {
	p := s.pending
	if p == nil {
		return
	}
	s.pending, s.ticked = nil, r.tick
	s.answered, s.asked, s.askedDB = time.Now(), s.At(), s.srv.DB.Stats.Micros.Load()
	p.reply <- r
}

// input handles a record from the terminal.
func (st *Station) input(rec []byte) {
	if s := st.current(); s != nil && s.pending != nil && s.pending.panel != nil {
		// The answer to RequestBuffer is nothing the user has done.
		if r, ok := st.term.DecodeBuffer(s.pending.panel, rec); ok {
			if !st.asleep.Load() && st.overlay == nil {
				s.merge(r)
			}
			return
		}
	}
	st.lastInput.Store(time.Now().Unix())
	st.inputs.Add(1)
	s := st.current()
	if st.asleep.Swap(false) {
		st.term.Forget()
		st.repaint()
		return
	}
	if o := st.overlay; o != nil {
		if r, ok := st.term.Decode(o.now, rec); ok {
			if o.key(r) {
				st.overlay = nil
				st.term.Forget()
			}
			st.repaint()
		}
		return
	}
	if s == nil {
		return
	}
	if s.pending == nil {
		st.queued = rec
		return
	}
	p := s.pending.panel
	if p == nil {
		return
	}
	r, ok := st.term.Decode(p, rec)
	if !ok {
		return
	}
	st.lastKey.Store(int32(r.Key))
	switch r.Key {
	case tn3270.KeyClear, tn3270.PA1, tn3270.PA2, tn3270.PA3:
		// These keys send no text. CLEAR has erased the screen.
		if r.Key != tn3270.PA1 && !(p.Attention && r.Key != tn3270.KeyClear) {
			st.term.Paint(p)
			return
		}
		for _, in := range p.Inputs {
			r.Values[in.Name] = in.Value
		}
	case tn3270.F23, tn3270.F24:
		if st.User() != nil {
			s.merge(r)
			st.virtual(r.Key)
			return
		}
	}
	s.answer(reply{Response: r})
}

// merge stores typed text in the waiting panel, so that it is there again when
// the user comes back.
func (s *Session) merge(r tn3270.Response) {
	p := s.pending.panel
	for _, in := range p.Inputs {
		if v, ok := r.Values[in.Name]; ok {
			in.Value = v
		}
	}
	if r.Row != 0 || r.Col != 0 {
		p.CRow, p.CCol = r.Row, r.Col
	}
}

// idle runs every few seconds.
func (st *Station) idle() {
	u := st.User()
	since := time.Since(time.Unix(st.lastInput.Load(), 0))
	if u == nil {
		if since > 10*time.Minute {
			st.Hangup()
		}
		return
	}
	if st.asleep.Load() {
		return
	}
	p := st.Prefs()
	if !p.Screensaver || since < time.Duration(p.Timeout)*time.Minute {
		return
	}
	s := st.current()
	if s == nil || s.pending == nil || s.pending.panel == nil || s.saver {
		return
	}
	st.dash = nil
	if u.Admin.On() && (s.At() == "main_menu" || s.At() == "extended_menu") {
		st.dash = &dashboard{}
	}
	if !st.asleep.Swap(true) {
		// Ask for what has been typed; the answer comes as the next record and
		// is merged before the first saver picture goes out.
		st.term.RequestBuffer()
		select {
		case rec, ok := <-st.term.Records():
			if r, is := st.term.DecodeBuffer(s.pending.panel, rec); ok && is {
				s.merge(r)
			}
		case <-time.After(2 * time.Second):
		}
	}
	st.term.Paint(st.srv.saverPanel(st))
}

// Show puts a panel on the screen and waits for a key.
func (s *Session) Show(p *tn3270.Panel) tn3270.Response {
	r, _ := s.ShowFor(p, 0, nil)
	return r
}

// ShowFor is Show with a limit: it returns true when every has passed, or
// something has arrived on wake, before the user pressed a key. Text the user
// has typed stays on the screen when the next panel has the same fields.
func (s *Session) ShowFor(p *tn3270.Panel, every time.Duration, wake <-chan struct{}) (tn3270.Response, bool) {
	r := s.ask(request{slot: s, panel: p, every: every, wake: wake})
	return r.Response, r.tick
}

// Takeover gives f the terminal.
func (s *Session) Takeover(f func(*tn3270.Term) error) error {
	return s.ask(request{slot: s, run: f}).err
}

func (s *Session) ask(q request) reply {
	q.reply = make(chan reply, 1)
	select {
	case s.req <- q:
	case <-s.done:
		panic(errHangup)
	case <-s.cancelled:
		panic(errHangup)
	}
	select {
	case r := <-q.reply:
		return r
	case <-s.done:
		panic(errHangup)
	case <-s.cancelled:
		panic(errHangup)
	}
}

// at records which screen the user is on.
func (s *Session) at(name string) {
	if o := s.where.Load(); o != nil && *o == name {
		return
	}
	s.where.Store(&name)
	if u := s.User(); u != nil {
		s.srv.DB.Seen(u.ID, name, s.N)
	}
}

// At names the screen the user is on.
func (s *Session) At() string {
	if w := s.where.Load(); w != nil {
		return *w
	}
	return ""
}

// local converts a stored time to the user's time zone.
func (st *Station) local(t store.Time) time.Time {
	if u := st.User(); u != nil {
		return t.In(u.Location())
	}
	return t.In(time.UTC)
}

// local2 converts any time to the user's time zone.
func (st *Station) local2(t time.Time) time.Time { return st.local(store.Time(t.Unix())) }

// now is the time of day at the user's place.
func (st *Station) now() time.Time { return st.local(store.Now()) }

// day formats a stored date like 24Dec26.
func (st *Station) day(t store.Time) string {
	if t == 0 {
		return ""
	}
	return st.local(t).Format("02Jan06")
}

// clock formats a time of day by the user's units.
func (st *Station) clock(t time.Time) string {
	if u := st.User(); u != nil && u.Units == "metric" {
		return t.Format("15:04")
	}
	return strings.TrimSuffix(t.Format("3:04pm"), "m")
}

func plural(n int, what string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// ring refreshes the menu, so that news appear at once.
func (st *Station) ring() {
	select {
	case st.bell <- struct{}{}:
	default:
	}
}

// wake is the channel that ring uses.
func (st *Station) wake() <-chan struct{} { return st.bell }
