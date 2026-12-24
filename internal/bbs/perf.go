package bbs

import (
	"cmp"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// metric is a figure with its range since the start of the BBS.
type metric struct {
	now, low, high float64
	seen           bool
}

func (m *metric) set(v float64) {
	if !m.seen {
		m.low, m.high, m.seen = v, v, true
	}
	m.now, m.low, m.high = v, min(m.low, v), max(m.high, v)
}

// rel is the position of the reading within the range, from 0 to 1.
func (m metric) rel() float64 {
	if m.high <= m.low {
		return 0
	}
	return (m.now - m.low) / (m.high - m.low)
}

// Numbers of the readings, in the order of DELTAMON.
const (
	cpuLoad = iota
	memory
	tasks
	interrupts
	gcPause
	pageIns
	pageOuts
	threads
	connections
	heapObjects
	metricCount
)

var metricNames = [metricCount]string{"CPU %", "MEM MB", "TCB", "IRQ/s", "GC ms", "PageIns/s", "PageOuts/s", "Threads", "Connections", "HeapObjects"}

// limits are the readings that DELTAMON calls a warning and critical.
var limits = [metricCount][2]float64{cpuLoad: {75, 90}, memory: {1024, 4096}, tasks: {5000, 20000}, interrupts: {50000, 200000},
	gcPause: {50, 250}, pageIns: {500, 2000}, pageOuts: {500, 2000}, threads: {5000, 20000}, connections: {500, 1000}, heapObjects: {5e6, 2e7}}

// minute holds the database activity of one minute.
type minute struct {
	reads, writes float64
	ms            float64
}

func (m minute) total() float64 { return m.reads + m.writes }

// perf measures the load every two seconds.
type perf struct {
	mu        sync.Mutex
	metrics   [metricCount]metric
	users     map[string]*metric // processor use of users and services
	db        minute             // the last minute
	dbMax     minute
	hist      []minute // one entry for each minute, up to an hour
	processes int

	at                    time.Time
	busy, idle            float64
	irq, in, out          float64
	work                  map[*Station]int64
	reads, writes, micros int64
	snaps                 []snap
	lastMinute            time.Time
	average               [metricCount][]float64
}

type snap struct {
	at                    time.Time
	reads, writes, micros int64
}

const samplePeriod = 2 * time.Second

func (p *perf) run(s *Server) {
	for t := time.NewTicker(samplePeriod); ; <-t.C {
		p.sample(s)
	}
}

func procFields(file, key string) []float64 {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) > 1 && f[0] == key {
			var out []float64
			for _, v := range f[1:] {
				n, _ := strconv.ParseFloat(v, 64)
				out = append(out, n)
			}
			return out
		}
	}
	return nil
}

func (p *perf) sample(s *Server) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	cpu, irq := procFields("/proc/stat", "cpu"), procFields("/proc/stat", "intr")
	in, out := procFields("/proc/vmstat", "pgpgin"), procFields("/proc/vmstat", "pgpgout")
	load, _ := os.ReadFile("/proc/loadavg")
	procs, _ := filepath.Glob("/proc/[0-9]*")
	var conns float64
	for _, v := range s.services {
		conns += float64(v.Conns.Load())
	}
	db := &s.DB.Stats
	stations := s.Stations()

	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	secs := now.Sub(p.at).Seconds()
	first := p.at.IsZero()
	p.at = now
	m := &p.metrics
	m[memory].set(float64(mem.Sys-mem.HeapReleased) / (1 << 20))
	m[tasks].set(float64(runtime.NumGoroutine()))
	m[gcPause].set(float64(mem.PauseNs[(mem.NumGC+255)%256]) / 1e6)
	m[heapObjects].set(float64(mem.HeapObjects))
	m[connections].set(conns)
	p.processes = len(procs)
	if f := strings.Fields(string(load)); len(f) > 3 {
		_, all, _ := strings.Cut(f[3], "/")
		if n, err := strconv.ParseFloat(all, 64); err == nil {
			m[threads].set(n)
		}
	}
	if len(cpu) > 4 {
		var sum float64
		for _, v := range cpu {
			sum += v
		}
		idle := cpu[3] + cpu[4]
		if !first && sum > p.busy+p.idle {
			m[cpuLoad].set(100 * (sum - idle - p.busy) / (sum - p.busy - p.idle))
		}
		p.busy, p.idle = sum-idle, idle
	}
	for _, r := range []struct {
		v    []float64
		last *float64
		m    int
	}{{irq, &p.irq, interrupts}, {in, &p.in, pageIns}, {out, &p.out, pageOuts}} {
		if len(r.v) > 0 {
			if !first {
				m[r.m].set((r.v[0] - *r.last) / secs)
			}
			*r.last = r.v[0]
		}
	}
	for i := range m {
		if p.average[i] = append(p.average[i], m[i].now); len(p.average[i]) > int(2*time.Minute/samplePeriod) {
			p.average[i] = p.average[i][1:]
		}
	}

	// The time each session spends on its answers stands for its processor use.
	if p.users == nil {
		p.users = map[string]*metric{}
	}
	work, use := map[*Station]int64{}, map[string]float64{}
	for _, st := range stations {
		if u := st.User(); u != nil {
			work[st] = st.busy.Load()
			use[u.Name] += 0
			if last, ok := p.work[st]; ok && !first {
				use[u.Name] += float64(work[st]-last) / 1e4 / secs
			}
		}
	}
	p.work = work
	for name := range p.users {
		if _, ok := use[name]; !ok {
			delete(p.users, name)
		}
	}
	for name, v := range use {
		if p.users[name] == nil {
			p.users[name] = &metric{}
		}
		p.users[name].set(min(v, 100))
	}

	// Database activity, over the last minute.
	n := snap{now, db.Reads.Load(), db.Writes.Load(), db.Micros.Load()}
	p.snaps = append(p.snaps, n)
	for len(p.snaps) > 2 && now.Sub(p.snaps[1].at) >= time.Minute {
		p.snaps = p.snaps[1:]
	}
	o := p.snaps[0]
	p.db = minute{reads: float64(n.reads - o.reads), writes: float64(n.writes - o.writes)}
	if t := p.db.total(); t > 0 {
		p.db.ms = float64(n.micros-o.micros) / 1000 / t
	}
	p.dbMax = minute{max(p.dbMax.reads, p.db.reads), max(p.dbMax.writes, p.db.writes), max(p.dbMax.ms, p.db.ms)}
	if now.Sub(p.lastMinute) >= time.Minute {
		p.lastMinute = now
		if p.hist = append(p.hist, p.db); len(p.hist) > 60 {
			p.hist = p.hist[1:]
		}
	}
}

// reading is a copy of the figures for a screen.
type reading struct {
	m         [metricCount]metric
	avg       [metricCount]float64
	db, dbMax minute
	hist      []minute
	users     map[string]metric
	processes int
}

func (p *perf) read() reading {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := reading{m: p.metrics, db: p.db, dbMax: p.dbMax, hist: slices.Clone(p.hist), users: map[string]metric{}, processes: p.processes}
	for i, l := range p.average {
		for _, v := range l {
			r.avg[i] += v / float64(len(l))
		}
	}
	for n, m := range p.users {
		r.users[n] = *m
	}
	return r
}

// perHour is the number of database transactions in an hour at the average
// rate since the start.
func (s *Server) perHour() float64 {
	n := float64(s.DB.Stats.Reads.Load() + s.DB.Stats.Writes.Load())
	return n / max(time.Since(s.Started).Hours(), 1.0/60)
}

// short abbreviates a number to at most five places.
func short(v float64) string {
	switch {
	case v >= 1e6:
		return strconv.FormatFloat(v/1e6, 'f', 1, 64) + "M"
	case v >= 1000:
		return strconv.FormatFloat(v/1000, 'f', 1, 64) + "K"
	}
	return strconv.FormatFloat(math.Round(v), 'f', 0, 64)
}

// loginEntry is one logon since the BBS was started.
type loginEntry struct {
	st       *Station
	User, IP string
	Model    string
	Via      string
	In, Out  time.Time
}

func (e loginEntry) length() time.Duration {
	if e.Out.IsZero() {
		return time.Since(e.In)
	}
	return e.Out.Sub(e.In)
}

// loginLog is the login history. It is kept in storage only.
type loginLog struct {
	mu sync.Mutex
	l  []loginEntry
}

func (l *loginLog) in(st *Station, name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.l = append(l.l, loginEntry{st: st, User: name, IP: st.IP, Model: "Mod" + st.term.Model()[:1], Via: st.Via, In: time.Now()})
	if len(l.l) > 2000 {
		l.l = l.l[1:]
	}
}

func (l *loginLog) out(st *Station) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.l {
		if l.l[i].st == st {
			l.l[i].Out, l.l[i].st = time.Now(), nil
		}
	}
}

// list returns the logons, the latest first.
func (l *loginLog) list() []loginEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := slices.Clone(l.l)
	slices.Reverse(out)
	return out
}

// left lists the users who have gone within the given time, the latest first.
func (s *Server) left(within time.Duration) []loginEntry {
	seen := map[string]bool{}
	for _, st := range s.Online() {
		seen[st.User().Name] = true
	}
	var out []loginEntry
	for _, e := range s.logins.list() {
		if !seen[e.User] && !e.Out.IsZero() && time.Since(e.Out) < within {
			seen[e.User] = true
			out = append(out, e)
		}
	}
	return out
}

// screenTimes measures how long the screens take to answer.
type screenTimes struct {
	mu sync.Mutex
	m  map[[2]string]*[60]times // by screen and user
}

type times struct {
	minute       int64
	count        int
	total, worst time.Duration
}

func (t *times) add(o times) {
	t.count += o.count
	t.total += o.total
	t.worst = max(t.worst, o.worst)
}

func (t *screenTimes) add(screen, user string, d time.Duration) {
	now := time.Now().Unix() / 60
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[[2]string]*[60]times{}
	}
	k := [2]string{screen, user}
	if t.m[k] == nil {
		t.m[k] = new([60]times)
	}
	c := &t.m[k][now%60]
	if c.minute != now {
		*c = times{minute: now}
	}
	c.add(times{count: 1, total: d, worst: d})
}

// summary is a line of the response time analysis.
type summary struct {
	name  string
	all   times
	parts [12]times // of five minutes each, the oldest first
}

// summarize adds up the last hour by screen, or by user; only is the user or
// the screen that counts, or empty.
func (t *screenTimes) summarize(byUser bool, only string) []summary {
	now := time.Now().Unix() / 60
	t.mu.Lock()
	defer t.mu.Unlock()
	m := map[string]*summary{}
	for k, minutes := range t.m {
		name, other := screenName(k[0]), k[1]
		if byUser {
			name, other = other, name
		}
		if only != "" && other != only {
			continue
		}
		for _, c := range minutes {
			age := now - c.minute
			if c.count == 0 || age >= 60 {
				continue
			}
			s := m[name]
			if s == nil {
				s = &summary{name: name}
				m[name] = s
			}
			s.all.add(c)
			s.parts[11-age/5].add(c)
		}
	}
	var out []summary
	for _, s := range m {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b summary) int {
		return cmp.Or(cmp.Compare(b.all.total, a.all.total), strings.Compare(a.name, b.name))
	})
	return out
}

// activity is the short name of a screen in lists of users.
func activity(at string) string {
	if n := activities[at]; n != "" {
		return n
	}
	at, _, _ = strings.Cut(strings.ToUpper(at), "_")
	return cutText(at, 8)
}

var activities = map[string]string{"main_menu": "MENU", "extended_menu": "MENU", "games": "GAMES", "about_user": "ROLODEX",
	"conferences": "CONF", "topics": "CONF", "topic_view": "TOPIC", "mail_view": "MAIL", "purge_mail": "MAIL", "spam_list": "MAIL",
	"direct_messages": "DM", "note_view": "NOTES", "new_note": "NOTES", "poll_view": "POLLS", "poll_comments": "POLLS", "password_reset": "LOGON"}

var screenNames = map[string]string{"dm": "Direct Message", "oneliners": "One Liners", "tso": "Command Line", "sdsf": "SDSF", "ispf": "ISPF Editor",
	"rolodex": "User Rolodex", "dslist": "DSLIST", "dbmon": "DBMON", "deltamon": "DELTAMON", "basic": "BASIC", "assembler": "Assembler", "infocom": "Infocom"}
