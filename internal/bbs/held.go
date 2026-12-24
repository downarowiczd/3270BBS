package bbs

import (
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// Held output is kept in temp, one compressed file for each job. The name
// holds what the list shows: USER_YYYYMMDD_HHMMSS, then _SRC_type for
// a source, _RCnnnn_type or _SRC_type_RCnnnn for output, and _Jnnnnn.

// heldJob is an entry of the held output queue.
type heldJob struct {
	path, user string
	created    time.Time
	number     int
	form, fcb  string // SRC or STD; BAS, ASM or stars
	rc         string
	lines      int
	log        bool // a system log of an earlier run
}

var (
	heldName = regexp.MustCompile(`^(.+)_(\d{8}_\d{6})(?:_(SRC|STD|RC\d+))?(?:_(BASIC|BAS|ASM|TXT))?(?:_RC(\d+))?_J(\d+)\.prtjob\.gz$`)
	jobLock  sync.Mutex
)

func nextJob() int {
	jobLock.Lock()
	defer jobLock.Unlock()
	path := filepath.Join("temp", ".jnum")
	b, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	n = n%99999 + 1
	os.WriteFile(path, []byte(strconv.Itoa(n)), 0o600)
	return n
}

// hold puts a document into the held output of a user and returns the path.
func hold(user string, d document) (string, error) {
	if err := os.MkdirAll("temp", 0o700); err != nil {
		return "", err
	}
	name := user + "_" + time.Now().Format("20060102_150405")
	switch {
	case d.Program == "":
	case d.Kind == "SRC":
		name += "_SRC_" + d.Program
		if len(d.Program) == 5 { // the output of a run, not a source
			name += fmt.Sprintf("_RC%04d", d.RC)
		}
	default:
		name += fmt.Sprintf("_RC%04d_%s", d.RC, d.Program)
	}
	path := filepath.Join("temp", fmt.Sprintf("%s_J%05d.prtjob.gz", name, nextJob()))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	z := gzip.NewWriter(f)
	for _, l := range d.Lines {
		if d.Program == "" {
			l = store.StripTags(l)
		}
		fmt.Fprintln(z, l)
	}
	return path, errors.Join(z.Close(), f.Close())
}

// heldJobs lists the jobs of a user, or all jobs and system logs for *.
func (s *Server) heldJobs(user string) []heldJob {
	files, _ := os.ReadDir("temp")
	var out []heldJob
	for _, f := range files {
		path := filepath.Join("temp", f.Name())
		if user == "*" && strings.HasPrefix(f.Name(), "syslog_") && path != s.Log.Path() {
			if t, err := time.ParseInLocation("syslog_20060102_150405.log", f.Name(), time.Local); err == nil {
				out = append(out, heldJob{path: path, user: "SYSLOG", created: t, form: "STD", fcb: "****", rc: "-", log: true})
			}
			continue
		}
		m := heldName.FindStringSubmatch(f.Name())
		if m == nil || user != "*" && !strings.EqualFold(m[1], user) {
			continue
		}
		t, _ := time.ParseInLocation("20060102_150405", m[2], time.Local)
		j := heldJob{path: path, user: m[1], created: t, form: "STD", fcb: "****", rc: "-"}
		j.number, _ = strconv.Atoi(m[6])
		if m[4] != "" {
			j.fcb = m[4][:3]
		}
		if m[5] != "" {
			j.rc = m[5]
		}
		if m[3] == "SRC" && m[5] == "" {
			j.form = "SRC"
		} else if rc, ok := strings.CutPrefix(m[3], "RC"); ok {
			j.rc = rc
		}
		out = append(out, j)
	}
	slices.SortStableFunc(out, func(a, b heldJob) int { return a.created.Compare(b.created) })
	n := 0
	for i := range out {
		if out[i].log {
			n++
			out[i].number = n
		}
		out[i].lines = countLines(out[i].path)
	}
	return out
}

var lineCounts sync.Map // path to number of lines; the files never change

func countLines(path string) int {
	if n, ok := lineCounts.Load(path); ok {
		return n.(int)
	}
	n := 0
	readLines(path, func(string) bool { n++; return true })
	lineCounts.Store(path, n)
	return n
}

func readLines(path string, f func(string) bool) error {
	r, err := os.Open(path)
	if err != nil {
		return err
	}
	defer r.Close()
	var in io.Reader = r
	if strings.HasSuffix(path, ".gz") {
		z, err := gzip.NewReader(r)
		if err != nil {
			return err
		}
		in = z
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() && f(sc.Text()) {
	}
	return sc.Err()
}

func (j heldJob) read() []string {
	var out []string
	readLines(j.path, func(l string) bool { out = append(out, l); return len(out) < 200000 })
	return out
}

func (j heldJob) kind() string {
	if j.log {
		return "STC"
	}
	return "JOB"
}

// held shows the held output queue. arg is empty for the user's own jobs, or
// a user name or * for an administrator.
func (s *Session) held(arg string) {
	s.at("held_output")
	admin := s.User().Admin.On()
	whose := s.User().Name
	if arg != "" && admin {
		whose = arg
	}
	page, msg, mode, note := 0, "", "HALF", ""
	for {
		l := s.srv.heldJobs(whose)
		t := &table{n: len(l), first: 3, keep: 3, page: page, cursor: "cmd"}
		t.draw = func(p *Panel, _, _ int) {
			head := "SDSF HELD OUTPUT DISPLAY FOR USER " + strings.ToUpper(whose)
			if whose == "*" {
				head = "SDSF HELD OUTPUT DISPLAY ALL CLASSES"
			}
			from := min(len(l), page*(p.Rows-6)+1)
			p.Text(0, 2, white, head).Text(0, 46, white, fmt.Sprintf("%d LINES LINE %d-%d (%d)", len(l), from, min(len(l), page*(p.Rows-6)+p.Rows-6), len(l)))
			p.Text(1, 2, white, "COMMAND INPUT ===>")
			p.Field("cmd", 1, 21, 29, "", red)
			p.Text(1, 57, white, "SCROLL ===>")
			input(p, "scroll", 1, 69, 4, tn3270.Cut(mode, 4), red)
			p.Text(2, 1, blue, "NP JOBNAME  TYPE JNUM  DN CRDATE  C FORM FCB  DEST    RC      TOT-REC RNUM")
			if msg != "" {
				p.Text(-2, 1, red, tn3270.Cut(msg, 78))
			} else {
				p.Text(-2, 1, green, tn3270.Cut(note, 78))
			}
			keys(p, blue, " F3=Return  F7=Up  F8=Down  S=Select  P=Purge  O=Email")
		}
		type field1 struct {
			name string
			job  heldJob
		}
		var shown []field1
		t.row = func(p *Panel, row, i int) {
			j := l[i]
			name := "j" + strconv.Itoa(j.number) + j.kind()
			input(p, name, row, 1, 1, "", blue)
			shown = append(shown, field1{name, j})
			dest := tn3270.Cut(strings.ToUpper(j.user), 8)
			if j.log {
				dest = "SYS"
			}
			p.Text(row, 4, blue, fmt.Sprintf("%-8s %-3s %5d  1 %s  X %-3s  %-4s %-8s%-6s %9d", tn3270.Cut(strings.ToUpper(j.user), 8), j.kind(), j.number,
				j.created.In(s.User().Location()).Format("02Jan06"), j.form, j.fcb, dest, j.rc, j.lines))
		}
		r, _, _ := s.table(t)
		page = t.page
		msg, note = "", ""
		if r.Key == tn3270.F3 {
			return
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		mode = scrollMode(field(r, "scroll"))
		verb, a, _ := strings.Cut(strings.ToUpper(field(r, "cmd")), " ")
		switch {
		case verb == "":
		case verb == "DA":
			return
		case verb == "LOG" && admin:
			s.logScreen()
			continue
		case strings.HasPrefix("HELD", verb):
			if a != "" && !admin {
				msg = "Admins only"
				continue
			}
			whose, page = s.User().Name, 0
			if a != "" {
				whose = a
			}
			continue
		case verb == "LOG":
			msg = "Admins only"
			continue
		default:
			msg = "Invalid command: " + tn3270.Cut(verb, 20)
			continue
		}
		purged, mailed := 0, 0
		for _, x := range shown {
			c, j := strings.ToUpper(field(r, x.name)), x.job
			if c != "" && !admin && (j.log || !strings.EqualFold(j.user, s.User().Name)) {
				msg = "Admins only action"
				continue
			}
			switch c {
			case "S":
				s.heldView(j)
			case "P":
				if err := os.Remove(j.path); err != nil {
					msg = failed(err)
					break
				}
				purged++
			case "O":
				d := document{Title: fmt.Sprintf("%s %s %05d", strings.ToUpper(j.user), j.kind(), j.number), Lines: j.read(), Wide: true}
				for i := range d.Lines {
					d.Lines[i] = strings.ReplaceAll(d.Lines[i], "<", "<\u200b")
				}
				if err := s.srv.mailDocument(s.User(), d); err != nil {
					msg = err.Error()
					break
				}
				mailed++
			case "":
			default:
				msg = "Invalid action: " + c
			}
		}
		if purged > 0 {
			note = fmt.Sprintf("Purged %d job(s)", purged)
		}
		if mailed > 0 {
			note = fmt.Sprintf("Emailed %d job(s) to %s", mailed, s.User().Email)
		}
	}
}

// heldView displays one job.
func (s *Session) heldView(j heldJob) {
	s.at("held_view")
	head := fmt.Sprintf("SDSF OUTPUT DISPLAY %-8s %s %5d DSID   101", tn3270.Cut(strings.ToUpper(j.user), 8), j.kind(), j.number)
	s.browse(head, "TOP OF DATA", "BOTTOM OF DATA", j.read())
}

// browse is the viewer for listings. Line 0 is the marker above the text.
func (s *Session) browse(head, topMark, endMark string, lines []string) {
	top, left, mode, msg := 0, 0, "HALF", ""
	star := func(t string) string {
		n := (78 - len(t) - 2) / 2
		return strings.Repeat("*", n) + " " + t + " " + strings.Repeat("*", 76-len(t)-n)
	}
	for {
		p := s.panel()
		size := p.Rows - 4
		top = min(max(top, 0), max(0, len(lines)+2-size))
		p.Text(0, 1, white, tn3270.Cut(fmt.Sprintf("%s LINE %7d COLUMNS %02d-%3d", head, top, left+2, left+79), 79))
		p.Text(1, 1, white, "COMMAND INPUT ===>")
		p.Field("cmd", 1, 20, 35, "", green)
		p.Text(1, 58, white, "SCROLL ===>")
		input(p, "scroll", 1, 70, 4, tn3270.Cut(mode, 4), red)
		for i := 0; i < size && top+i < len(lines)+2; i++ {
			switch k := top + i; k {
			case 0:
				p.Text(2+i, 1, blue, star(topMark))
			case len(lines) + 1:
				p.Text(2+i, 1, blue, star(endMark))
			default:
				if t := []rune(lines[k-1]); left < len(t) {
					p.Text(2+i, 1, blue, tn3270.Cut(string(t[left:]), 78))
				}
			}
		}
		if msg != "" {
			p.Text(-2, 1, red, msg)
		}
		keys(p, blue, " F3=Return  F7=Up  F8=Down  F10=Left  F11=Right")
		p.CursorTo("cmd")
		r := s.Show(p)
		mode, msg = scrollMode(field(r, "scroll")), ""
		c := strings.ToUpper(field(r, "cmd"))
		step := scrollBy(mode, size, r.Row-2)
		if c == "M" || c == "MAX" {
			step = 1 << 20
		}
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F7:
			top -= step
		case tn3270.F8:
			top += step
		case tn3270.F10:
			left = max(0, left-40)
		case tn3270.F11:
			if left < 200 {
				left += 40
			}
		case tn3270.KeyEnter:
			verb, arg, _ := strings.Cut(c, " ")
			n, _ := strconv.Atoi(arg)
			switch verb {
			case "":
			case "TOP":
				top = 0
			case "BOTTOM", "BOT":
				top = 1 << 30
			case "UP":
				top -= max(n, 1)
			case "DOWN":
				top += max(n, 1)
			case "DA", "END", "RETURN":
				return
			case "F", "FIND":
				i := top + 1
				for ; i < len(lines); i++ {
					if strings.Contains(strings.ToUpper(lines[i]), arg) {
						break
					}
				}
				if msg = "Not found: " + arg; i < len(lines) {
					top, msg = i+1, ""
				}
			default:
				msg = "Invalid command"
			}
		}
	}
}
