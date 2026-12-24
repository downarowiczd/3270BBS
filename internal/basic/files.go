package basic

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	maxFiles   = 8
	maxFile    = 256 << 10
	maxIndexed = 2 << 20
)

var fileName = regexp.MustCompile(`^[A-Za-z0-9_]+\.(dat|idx)$`)

// file_ is an open file.
type file_ struct {
	name    string
	mode    string
	lines   []string // to read
	out     strings.Builder
	pending string // the open line of PRINT #n, ...;
	cost    int

	// an indexed file
	key     string
	records []record
	where   map[string]int // the record of each key
	changed bool
	last    *string // the key that was read last
	found   bool
	gone    bool
}

type record struct {
	fields  map[string]string
	deleted bool
}

func (p *parser) open() {
	c := p.c
	if p.atEnd() || p.isWord("FOR") {
		fail("EXPECTED FILENAME")
	}
	name := p.expr()
	if !p.word("FOR") {
		fail("EXPECTED FOR AFTER FILENAME")
	}
	if !p.isWord("INPUT", "OUTPUT", "APPEND", "INDEXED") {
		fail("EXPECTED INPUT, OUTPUT, APPEND, OR INDEXED")
	}
	mode := p.next().text
	if !p.word("AS") {
		fail("EXPECTED AS AFTER MODE")
	}
	p.want("#", "EXPECTED # AFTER AS")
	n := p.primary()
	key := expr(nil)
	if mode == "INDEXED" {
		if !p.word("KEY") {
			fail("EXPECTED KEY = AFTER FILE NUMBER FOR INDEXED MODE")
		}
		p.want("=", "EXPECTED = AFTER KEY")
		key = p.expr()
	}
	c.emit(func(m *vm) {
		k := ""
		if key != nil {
			if k = key(m).text(); k == "" {
				fail("EXPECTED STRING FOR KEY FIELD NAME")
			}
		}
		m.openFile(name(m).text(), mode, n(m), k)
	})
}

func number(v Value) int {
	n := toInt(v.num())
	if n < 1 || n > maxFiles {
		fail(fmt.Sprintf("BAD FILE NUMBER (MUST BE 1-%d)", maxFiles))
	}
	return int(n)
}

func (m *vm) openFile(name, mode string, at Value, key string) {
	n := number(at)
	if m.files[n] != nil {
		fail("FILE ALREADY OPEN")
	}
	if !fileName.MatchString(name) || len(name) > 32 {
		fail("ILLEGAL FILE NAME")
	}
	m.tick()
	f := &file_{name: name, mode: mode, key: key}
	var data []byte
	if mode != "OUTPUT" {
		var err error
		if data, err = m.host.Read(name); err != nil && mode == "INPUT" {
			fail("FILE NOT FOUND")
		}
	}
	size := maxFile
	if mode == "INDEXED" {
		size = maxIndexed
	}
	if len(data) > size {
		fail("FILE SIZE LIMIT EXCEEDED")
	}
	f.cost = len(data) * 2
	m.charge(f.cost)
	text := strings.ToValidUTF8(strings.ReplaceAll(string(data), "\r\n", "\n"), "?")
	switch mode {
	case "INPUT":
		if text != "" {
			f.lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		}
	case "APPEND":
		f.out.WriteString(text)
		if text != "" && !strings.HasSuffix(text, "\n") {
			f.out.WriteByte('\n')
		}
	case "INDEXED":
		f.load(text)
	}
	m.files[n] = f
}

func (p *parser) close() {
	var list []expr
	for !p.atEnd() {
		p.op("#")
		list = append(list, p.primary())
		if !p.op(",") {
			break
		}
	}
	p.c.emit(func(m *vm) {
		if len(list) == 0 {
			m.closeAll()
		}
		for _, x := range list {
			n := number(x(m))
			if m.files[n] == nil {
				fail("BAD FILE NUMBER")
			}
			m.closeFile(n)
		}
	})
}

func (m *vm) closeFile(n int) {
	f := m.files[n]
	m.files[n] = nil
	m.charge(-f.cost)
	var data string
	switch f.mode {
	case "INPUT":
		return
	case "INDEXED":
		if !f.changed {
			return
		}
		data = f.store()
	default:
		if f.pending != "" {
			f.out.WriteString(f.pending + "\n")
		}
		data = f.out.String()
	}
	if m.host.Write(f.name, []byte(data)) != nil {
		fail("FILE WRITE ERROR")
	}
}

func (m *vm) closeAll() {
	defer func() { recover() }()
	for n, f := range m.files {
		if f != nil {
			m.closeFile(n)
		}
	}
}

func (m *vm) file(v Value) *file_ {
	n := toInt(v.num())
	if n < 1 || n > maxFiles || m.files[n] == nil {
		fail("BAD FILE NUMBER")
	}
	return m.files[n]
}

func (m *vm) writable(v Value) *file_ {
	f := m.file(v)
	switch f.mode {
	case "INPUT":
		fail("FILE OPENED FOR INPUT")
	case "INDEXED":
		fail("BAD FILE NUMBER")
	}
	return f
}

func (f *file_) newline(m *vm) {
	if f.out.Len()+len(f.pending)+1 > maxFile {
		fail("FILE SIZE LIMIT EXCEEDED")
	}
	m.charge(len(f.pending) + 1)
	f.cost += len(f.pending) + 1
	f.out.WriteString(f.pending + "\n")
	f.pending = ""
}

func (m *vm) readLine(v Value) string {
	f := m.file(v)
	if f.mode != "INPUT" {
		fail("FILE NOT OPENED FOR INPUT")
	}
	if len(f.lines) == 0 {
		fail("INPUT PAST END")
	}
	l := f.lines[0]
	f.lines = f.lines[1:]
	return l
}

func (f *file_) atEnd() bool {
	switch f.mode {
	case "INPUT":
		return len(f.lines) == 0
	case "INDEXED":
		return f.nextKey() == nil
	}
	return true
}

// An indexed file holds one record in each line: field=value, separated by
// tabs. A line that begins with a DEL character is a deleted record.

func (f *file_) load(text string) {
	f.where = map[string]int{}
	for _, l := range strings.Split(text, "\n") {
		if l == "" {
			continue
		}
		r := record{fields: map[string]string{}}
		l, r.deleted = strings.CutPrefix(l, "\x7f")
		for _, x := range strings.Split(l, "\t") {
			if k, v, ok := strings.Cut(x, "="); ok {
				r.fields[k] = v
			}
		}
		f.records = append(f.records, r)
		if !r.deleted {
			f.where[r.fields[f.key]] = len(f.records) - 1
		}
	}
}

var oneLine = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")

func (f *file_) store() string {
	var b strings.Builder
	for _, r := range f.records {
		if r.deleted {
			b.WriteByte(0x7f)
		}
		b.WriteString(f.key + "=" + oneLine.Replace(r.fields[f.key]))
		var keys []string
		for k := range r.fields {
			if k != f.key {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			b.WriteString("\t" + oneLine.Replace(k) + "=" + oneLine.Replace(r.fields[k]))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (f *file_) nextKey() *string {
	var next *string
	for k := range f.where {
		if (f.last == nil || k > *f.last) && (next == nil || k < *next) {
			next = &k
		}
	}
	return next
}

func (m *vm) indexed(v Value) *file_ {
	f := m.file(v)
	if f.mode != "INDEXED" {
		fail("FILE NOT OPENED FOR INDEXED")
	}
	return f
}

func (p *parser) records(verb string) {
	c := p.c
	p.want("#", "EXPECTED # AFTER "+verb)
	n := p.level(4)
	if verb == "RESET" {
		c.emit(func(m *vm) { m.indexed(n(m)).last = nil })
		return
	}
	p.want(",", "EXPECTED , AFTER FILE NUMBER")
	name := ""
	if verb != "DELETE" {
		t := p.next()
		if t.kind != tName {
			fail("EXPECTED ARRAY NAME")
		}
		name = variable(t)
		p.want("{", "EXPECTED { AFTER ARRAY NAME")
		p.want("}", "EXPECTED } AFTER {")
	}
	if verb == "PUT" {
		c.emit(func(m *vm) { m.put(m.indexed(n(m)), name) })
		return
	}
	if verb == "GET" {
		p.want(",", "EXPECTED , AFTER ARRAY")
		if p.word("NEXT") {
			c.emit(func(m *vm) {
				m.tick()
				f := m.indexed(n(m))
				if k := f.nextKey(); k != nil {
					m.got(f, name, f.where[*k])
				} else {
					f.found, f.gone = false, false
				}
			})
			return
		}
	}
	if !p.isWord("KEY", "REC") {
		fail(map[string]string{"GET": "EXPECTED KEY, REC, OR NEXT", "DELETE": "EXPECTED KEY OR REC"}[verb])
	}
	by := p.next().text
	p.want("=", "EXPECTED = AFTER "+by)
	if p.atEnd() {
		fail("EXPECTED EXPRESSION AFTER " + by + " =")
	}
	x := p.expr()
	c.emit(func(m *vm) {
		m.tick()
		f := m.indexed(n(m))
		at := -1
		if by == "KEY" {
			if i, ok := f.where[x(m).text()]; ok {
				at = i
			}
		} else if i := toInt(x(m).num()); i >= 1 && i <= int64(len(f.records)) {
			at = int(i - 1)
		}
		switch {
		case verb == "GET" && at >= 0:
			m.got(f, name, at)
		case verb == "GET":
			f.found, f.gone = false, false
		case at >= 0 && !f.records[at].deleted:
			f.records[at].deleted, f.changed = true, true
			delete(f.where, f.records[at].fields[f.key])
		}
	})
}

func (m *vm) got(f *file_, name string, at int) {
	r := f.records[at]
	k := r.fields[f.key]
	f.last, f.found, f.gone = &k, true, r.deleted
	m.fill(name, r.fields, false)
}

func (m *vm) put(f *file_, name string) {
	t := m.tables[name]
	if t == nil {
		fail("ARRAY NOT DEFINED: " + name)
	}
	fields := map[string]string{}
	size := 1
	for k, v := range t.m {
		if t.anyCase && strings.EqualFold(k, f.key) {
			k = f.key
		}
		fields[k] = v.text()
		size += len(k) + len(fields[k]) + 2
	}
	k := fields[f.key]
	if k == "" {
		fail("KEY FIELD '" + f.key + "' NOT SET")
	}
	if size > 32<<10 {
		fail(fmt.Sprintf("RECORD TOO LONG (LEN = %d)", size))
	}
	if f.cost+size > maxIndexed {
		fail(fmt.Sprintf("INDEXED FILE FULL (MAX %dMB)", maxIndexed>>20))
	}
	m.charge(size)
	f.cost += size
	if at, ok := f.where[k]; ok {
		f.records[at].fields = fields
	} else {
		f.where[k] = len(f.records)
		f.records = append(f.records, record{fields: fields})
	}
	f.changed = true
	m.dimTable(name)
}
