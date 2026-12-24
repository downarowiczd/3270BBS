package nje

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	forwardDir = ".forward"
	maxHops    = 16
	maxQueued  = 200 // files for one node
)

// Job is a file that this node sends or passes on. It is kept in the forward
// spool until the next node has it.
type Job struct {
	ID       int
	Name     string // NOTE to MAINT@ZVM, or the job name
	Dest     string
	DestUser string
	From     string // user@node
	Arrived  string // the node it came from, empty for a file of this node
	Held     string // why it is not sent
	Stored   time.Time
	Records  int
	Bytes    int

	file    *File // nil while it is only on disk
	sending bool
	deleted bool
	done    func(error)
}

type jobFile struct {
	Job
	File                             File
	JobHeader, SetHeader, JobTrailer []byte
}

// Received is a file for this node, as stored in the inbox.
type Received struct {
	ID   int
	Path string
	Size int64
	When time.Time
	Meta [][2]string
}

// Get returns a value of the .meta file.
func (r *Received) Get(key string) string {
	for _, m := range r.Meta {
		if m[0] == key {
			return m[1]
		}
	}
	return ""
}

func (n *Node) spoolPath(id int, ext string) string {
	return filepath.Join(n.inbox, forwardDir, fmt.Sprintf("fwd-%06d%s", id, ext))
}

func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.part")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// nextID numbers the files of the spool; the number survives a restart.
func (n *Node) nextID() int {
	n.idMu.Lock()
	defer n.idMu.Unlock()
	path := filepath.Join(n.inbox, ".spoolseq")
	if n.inbox != "" && n.lastID == 0 {
		b, _ := os.ReadFile(path)
		n.lastID, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	n.lastID++
	if n.inbox != "" {
		if err := writeFile(path, []byte(strconv.Itoa(n.lastID)+"\n")); err != nil {
			n.logf("%v", err)
		}
	}
	return n.lastID
}

func packRecords(recs [][]byte) []byte {
	var b []byte
	for _, r := range recs {
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(r))), r...)
	}
	return b
}

func unpackRecords(b []byte) ([][]byte, error) {
	var out [][]byte
	for len(b) > 0 {
		if len(b) < 4 || int64(be32(b)) > int64(len(b)-4) {
			return nil, errors.New("damaged records")
		}
		n := int(be32(b))
		out = append(out, b[4:4+n:4+n])
		b = b[4+n:]
	}
	return out, nil
}

func (n *Node) saveJob(j *Job, f *File) error {
	d := jobFile{Job: *j, File: *f, JobHeader: f.jobHeader, SetHeader: f.setHeader, JobTrailer: f.trailer}
	d.File.Records = nil
	b, err := json.Marshal(d)
	if err == nil {
		err = os.MkdirAll(filepath.Join(n.inbox, forwardDir), 0o755)
	}
	if err == nil {
		err = writeFile(n.spoolPath(j.ID, ".rec"), packRecords(f.Records))
	}
	if err == nil {
		err = writeFile(n.spoolPath(j.ID, ".json"), b)
	}
	return err
}

func (n *Node) readJob(id int) (*jobFile, error) {
	var d jobFile
	b, err := os.ReadFile(n.spoolPath(id, ".json"))
	if err == nil {
		err = json.Unmarshal(b, &d)
	}
	if err != nil {
		return nil, err
	}
	if held, err := os.ReadFile(n.spoolPath(id, ".state")); err == nil {
		d.Held = strings.TrimSpace(string(held))
	}
	d.File.jobHeader, d.File.setHeader, d.File.trailer = d.JobHeader, d.SetHeader, d.JobTrailer
	return &d, nil
}

func (n *Node) load(j *Job) (*File, error) {
	if j.file != nil {
		return j.file, nil
	}
	d, err := n.readJob(j.ID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(n.spoolPath(j.ID, ".rec"))
	if err != nil {
		return nil, err
	}
	f := d.File
	f.Records, err = unpackRecords(b)
	return &f, err
}

func (n *Node) removeJob(id int) {
	if n.inbox == "" {
		return
	}
	for _, ext := range []string{".json", ".rec", ".state"} {
		os.Remove(n.spoolPath(id, ext))
	}
}

// recover puts the files of the forward spool back into the queue.
func (n *Node) recover() {
	files, _ := filepath.Glob(filepath.Join(n.inbox, forwardDir, "fwd-*.json"))
	slices.Sort(files)
	for _, f := range files {
		id, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "fwd-"), ".json"))
		if err != nil {
			continue
		}
		d, err := n.readJob(id)
		if err != nil {
			n.logf("forward spool %s: %v", filepath.Base(f), err)
			continue
		}
		j := d.Job
		n.jobs = append(n.jobs, &j)
		n.logf("forward spool: file %s for %s queued again", j.Name, j.Dest)
	}
}

// Send puts a file into the queue for its node. The function done, which may
// be nil, is called when the next node has it or it cannot be sent.
func (n *Node) Send(what string, f *File, done func(error)) (*Job, error) {
	if _, err := n.route(f.To, ""); err != nil {
		return nil, err
	}
	return n.enqueue(what, f, "", done)
}

func (n *Node) enqueue(what string, f *File, arrived string, done func(error)) (*Job, error) {
	n.mu.Lock()
	same := 0
	for _, j := range n.jobs {
		if j.Dest == f.To {
			same++
		}
	}
	n.mu.Unlock()
	if same >= maxQueued {
		return nil, fmt.Errorf("%d files already queued for %s", same, f.To)
	}
	j := &Job{
		ID: n.nextID(), Name: what, Dest: f.To, DestUser: f.ToUser, From: f.FromUser + "@" + f.From,
		Arrived: arrived, Stored: time.Now().UTC(), Records: len(f.Records), Bytes: f.Bytes(), done: done,
	}
	if n.inbox == "" {
		j.file = f
	} else if err := n.saveJob(j, f); err != nil {
		n.removeJob(j.ID)
		return nil, fmt.Errorf("forward spool: %w", err)
	}
	n.mu.Lock()
	n.jobs = append(n.jobs, j)
	n.mu.Unlock()
	n.wakeAll()
	return j, nil
}

// nextJob takes the oldest file that goes through a line.
func (n *Node) nextJob(via string) (*Job, *File) {
	for {
		n.mu.Lock()
		var j *Job
		for _, k := range n.jobs {
			if k.Held == "" && !k.sending {
				if v, err := n.routeLocked(k.Dest, k.Arrived); err == nil && v == via {
					j = k
					break
				}
			}
		}
		if j == nil {
			n.mu.Unlock()
			return nil, nil
		}
		j.sending = true
		n.mu.Unlock()
		f, err := n.load(j)
		if err == nil {
			return j, f
		}
		n.jobBack(j, err.Error())
	}
}

func (n *Node) forget(j *Job) {
	n.mu.Lock()
	n.jobs = slices.DeleteFunc(n.jobs, func(k *Job) bool { return k == j })
	n.mu.Unlock()
	n.removeJob(j.ID)
}

func (n *Node) jobDone(j *Job) {
	n.forget(j)
	if j.done != nil {
		j.done(nil)
	}
}

// jobBack returns a file to the queue; with a reason it is held.
func (n *Node) jobBack(j *Job, why string) {
	n.mu.Lock()
	j.sending = false
	deleted := j.deleted
	if why != "" {
		j.Held = why
	}
	n.mu.Unlock()
	switch {
	case deleted:
		n.forget(j)
	case why != "":
		if n.inbox != "" {
			if err := writeFile(n.spoolPath(j.ID, ".state"), []byte(why+"\n")); err != nil {
				n.logf("%v", err)
			}
		}
		n.logf("file %s for %s held: %s", j.Name, j.Dest, why)
		if j.done != nil {
			j.done(errors.New(why))
			j.done = nil
		}
	}
}

// Queued is a job with the line it goes through.
type Queued struct {
	Job
	Via     string
	Up      bool // the line is up
	Sending bool
}

// Queue lists the files that wait to be sent.
func (n *Node) Queue() []Queued {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []Queued
	for _, j := range n.jobs {
		q := Queued{Job: *j, Sending: j.sending}
		if v, err := n.routeLocked(j.Dest, j.Arrived); err == nil {
			q.Via, q.Up = v, n.lines[v].state == Up
		}
		out = append(out, q)
	}
	return out
}

// Release sends a held file again.
func (n *Node) Release(id int) (Queued, error) {
	for _, q := range n.Queue() {
		if q.ID != id {
			continue
		}
		if q.Held == "" {
			return q, fmt.Errorf("spool #%d is not held (it is being forwarded via %s)", id, q.Via)
		}
		n.mu.Lock()
		for _, j := range n.jobs {
			if j.ID == id {
				j.Held = ""
			}
		}
		n.mu.Unlock()
		if n.inbox != "" {
			os.Remove(n.spoolPath(id, ".state"))
		}
		n.wakeAll()
		return q, nil
	}
	return Queued{}, fmt.Errorf("no forward spool file #%d", id)
}

// Delete removes a file from the spool: one that waits, or a received one.
func (n *Node) Delete(id int) error {
	n.mu.Lock()
	for _, j := range n.jobs {
		if j.ID != id {
			continue
		}
		if j.sending {
			n.mu.Unlock()
			return fmt.Errorf("spool #%d is being sent now", id)
		}
		j.deleted = true
		n.mu.Unlock()
		n.forget(j)
		if j.done != nil {
			j.done(ErrDeleted)
		}
		return nil
	}
	n.mu.Unlock()
	for _, r := range n.Received() {
		if r.ID == id {
			err := os.Remove(r.Path)
			if e := os.Remove(r.Path + ".meta"); err == nil {
				err = e
			}
			return err
		}
	}
	return fmt.Errorf("no spool file #%d", id)
}

// ErrDeleted tells the sender of a file that an administrator deleted it.
var ErrDeleted = errors.New("deleted by an admin")

func readMeta(path string) [][2]string {
	b, _ := os.ReadFile(path)
	var out [][2]string
	for l := range strings.Lines(string(b)) {
		if k, v, ok := strings.Cut(strings.TrimRight(l, "\r\n"), "="); ok {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

// Received lists the files in the inbox, the oldest first.
func (n *Node) Received() []Received {
	return ReceivedFiles(n.inbox)
}

// ReceivedFiles lists the files in an inbox, the oldest first.
func ReceivedFiles(inbox string) []Received {
	if inbox == "" {
		return nil
	}
	list, _ := os.ReadDir(inbox)
	var out []Received
	for _, e := range list {
		base, ok := strings.CutSuffix(e.Name(), ".meta")
		if !ok || strings.HasPrefix(base, ".") {
			continue
		}
		path := filepath.Join(inbox, base)
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		r := Received{Path: path, Size: st.Size(), When: st.ModTime(), Meta: readMeta(path + ".meta")}
		r.ID, _ = strconv.Atoi(r.Get("id"))
		if t, err := time.Parse(time.RFC3339, r.Get("received")); err == nil {
			r.When = t
		}
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b Received) int {
		if c := a.When.Compare(b.When); c != 0 {
			return c
		}
		return a.ID - b.ID
	})
	return out
}

// Usage returns the number of files in the inbox and the bytes that they and
// the forward spool take.
func Usage(inbox string) (files int, size int64) {
	if inbox == "" {
		return 0, 0
	}
	for _, dir := range []string{inbox, filepath.Join(inbox, forwardDir)} {
		list, _ := os.ReadDir(dir)
		for _, e := range list {
			i, err := e.Info()
			if err != nil || !i.Mode().IsRegular() {
				continue
			}
			size += i.Size()
			if dir == inbox && e.Name() != framingFile && !strings.HasPrefix(e.Name(), ".") && !strings.HasSuffix(e.Name(), ".meta") {
				files++
			}
		}
	}
	return files, size
}

// AddMeta appends a line to the .meta file of a received file.
func AddMeta(path, key, value string) error {
	f, err := os.OpenFile(path+".meta", os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s=%s\n", key, value)
	return errors.Join(err, f.Close())
}

func fileName(s, none string, size int) string {
	var b strings.Builder
	for _, c := range strings.ToUpper(s) {
		if c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("@#$-_", c) || c == '.' && size > 8 {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	t := strings.Trim(b.String(), "._")
	if t == "" {
		return none
	}
	return t[:min(len(t), size)]
}

// isText tells whether records hold EBCDIC text.
func isText(recs [][]byte) bool {
	all, good := 0, 0
	for _, r := range recs {
		for _, c := range r {
			if all++; c >= 0x40 && c != 0xFF || c == 0x05 || c == 0x25 || c == 0x0C {
				good++
			}
		}
	}
	return good*100 >= all*98
}

// Lines returns records as text.
func Lines(recs [][]byte) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = strings.TrimRight(Decode(r), " ")
	}
	return out
}

func withoutControl(cc byte, recs [][]byte) [][]byte {
	if cc != 1 && cc != 2 {
		return recs
	}
	out := make([][]byte, len(recs))
	for i, r := range recs {
		out[i] = r[min(1, len(r)):]
	}
	return out
}

// store writes a received file and its description into the inbox.
func (n *Node) store(from string, f *File) (*Arrival, error) {
	a := &Arrival{Line: from, File: f, Records: f.Records, DSName: f.DSName}
	kind := ""
	var more [][2]string
	if IsNetData(f.Records) {
		if d, err := ParseNetData(f.Records); err != nil {
			more = append(more, [2]string{"netdata", "invalid (" + err.Error() + ")"})
			n.logf("NETDATA could not be decoded, saved raw: %v", err)
			kind = "bin"
		} else {
			a.Net, a.Records = d, d.Records
			if d.DSName != "" {
				a.DSName = d.DSName
			}
			more = append(more, [2]string{"netdata", "yes"}, [2]string{"original_dsname", d.DSName})
		}
	}
	recs := a.Records
	if a.Net == nil {
		recs = withoutControl(f.CC, recs)
	}
	a.Text = kind == "" && isText(recs)
	ext, data := "bin", []byte(nil)
	if a.Text {
		ext = "txt"
		a.Lines = Lines(recs)
		data = []byte(strings.Join(a.Lines, "\n") + "\n")
	} else {
		for _, r := range recs {
			data = append(data, r...)
		}
	}
	if n.inbox == "" {
		return a, nil
	}
	now := time.Now().UTC()
	if err := os.MkdirAll(n.inbox, 0o755); err != nil {
		return nil, err
	}
	base := strings.Join([]string{fileName(f.From, "NONODE", 8), fileName(f.Job, "NOJOB", 8),
		fileName(a.DSName, "NONAME", 44), now.Format("20060102150405")}, ".")
	path := filepath.Join(n.inbox, base+"."+ext)
	for i := 1; ; i++ {
		if _, err := os.Lstat(path); err != nil {
			break
		}
		path = filepath.Join(n.inbox, fmt.Sprintf("%s-%d.%s", base, i, ext))
	}
	recfm := "?"
	switch {
	case f.RecFM&0xC0 == 0xC0:
		recfm = "U"
	case f.RecFM&recfmFixed != 0:
		recfm = "F"
	case f.RecFM&recfmVar != 0:
		recfm = "V"
	}
	what := "binary"
	if a.Text {
		what = "text"
	}
	meta := append([][2]string{
		{"id", strconv.Itoa(n.nextID())}, {"received", now.Format(time.RFC3339)}, {"link", from},
		{"from_node", f.From}, {"from_user", f.FromUser}, {"jobname", f.Job}, {"jobid", strconv.Itoa(f.JobID)},
		{"to_node", f.To}, {"to_user", f.ToUser}, {"dsname", a.DSName}, {"class", Decode([]byte{f.Class})},
		{"form", f.Form}, {"recfm", recfm}, {"lrecl", strconv.Itoa(f.LRECL)},
		{"records", strconv.Itoa(len(recs))}, {"bytes", strconv.Itoa(len(data))}, {"kind", what},
		{"cc", [...]string{"none", "machine", "asa", "page"}[f.CC&3]},
	}, more...)
	var b strings.Builder
	for _, m := range meta {
		v := strings.Map(func(r rune) rune {
			if r < ' ' {
				return ' '
			}
			return r
		}, m[1])
		fmt.Fprintf(&b, "%s=%s\n", m[0], strings.TrimSpace(v))
	}
	if err := writeFile(path, data); err != nil {
		return nil, err
	}
	if err := writeFile(path+".meta", []byte(b.String())); err != nil {
		os.Remove(path)
		return nil, err
	}
	a.Path = path
	return a, nil
}

// Arrival is a file for this node.
type Arrival struct {
	Line    string // the node from which it came directly
	File    *File
	Net     *NetData // nil unless the file is in NETDATA format
	DSName  string
	Records [][]byte
	Lines   []string // when Text
	Text    bool
	Path    string
}
