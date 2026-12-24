package nje

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

// Times and limits of a session.
const (
	handshakeWait = 10 * time.Second
	signonWait    = 30 * time.Second
	permitWait    = 2 * time.Minute
	doneWait      = 30 * time.Second
	writeWait     = time.Minute
	maxNMRs       = 1000 // waiting on one line
)

// Counters are the statistics of a line.
type Counters struct {
	KeepIn, KeepOut, BlocksIn, BlocksOut, BytesIn, BytesOut int64
	MsgsIn, MsgsOut, CmdsIn, CmdsOut, AnswersIn, AnswersOut int64
	FilesIn, FilesOut, FileBytesIn, FileBytesOut            int64
	RecordsIn, RecordsOut, Rejected, BCBErrors, NAKs        int64
	LastKeep, LastBlock                                     time.Time
}

type waitingNMR struct {
	m    *NMR
	done func(error)
}

// session is one signed-on connection with another node.
type session struct {
	node *Node
	line *line
	cfg  Line // as it was when the connection was made
	conn net.Conn
	br   *bufio.Reader

	framed      bool // buffers begin with DLE STX
	sentI, gotJ bool
	pending     [][]byte
	limit       int
	peerBuf     int

	outSeq, inSeq byte
	peerFCS       [2]byte
	last          []byte // the last buffer, for a repetition
	lastSend      time.Time

	replies []record // permissions and acknowledgements to send
	out     *sending
	in      map[byte]*receiving
	refused map[byte]bool // streams that wait for room here
	checked time.Time

	mu     sync.Mutex // guards what follows
	nmrs   []waitingNMR
	closed bool

	kick  chan struct{}
	ctl   chan string // "drain", "undrain", "signoff", "drop"
	stats Counters    // under node.mu

	draining bool
	quiet    time.Time // no file before this time after a refusal
}

type phase int

const (
	asking phase = iota
	heading
	datasets
	body
	trailing
	ending
	finishing
)

type sending struct {
	rcb   byte
	phase phase
	job   *Job
	file  *File
	next  int
	pend  []record
	since time.Time
}

type receiving struct {
	job      *File
	hasJob   bool
	sets     []*File
	hdr, dsh assembler
	span     []byte
	total    int
	spanning bool
	bytes    int
	rejected bool
}

func newSession(n *Node, l *line, cfg Line, conn net.Conn, framed bool) *session {
	return &session{
		node: n, line: l, cfg: cfg, conn: conn, br: bufio.NewReaderSize(conn, 1<<16),
		framed: framed, limit: 300, in: map[byte]*receiving{}, refused: map[byte]bool{},
		peerFCS: allStreams, inSeq: 0xFF,
		kick: make(chan struct{}, 1), ctl: make(chan string, 4),
	}
}

func (s *session) logf(format string, a ...any) { s.node.logLine(s.cfg, fmt.Sprintf(format, a...)) }

func (s *session) count(f func(*Counters)) {
	s.node.mu.Lock()
	f(&s.stats)
	f(&s.line.total)
	s.node.mu.Unlock()
}

// sendRaw sends one record in a block of its own.
func (s *session) sendRaw(b []byte) error {
	block, err := encodeBlock(b)
	if err != nil {
		return err
	}
	s.conn.SetWriteDeadline(time.Now().Add(writeWait))
	s.lastSend = time.Now()
	s.count(func(c *Counters) { c.BlocksOut++; c.BytesOut += int64(len(block)) })
	_, err = s.conn.Write(block)
	return err
}

func (s *session) sendBuffer(records ...record) error {
	b := buffer{bcb: 0x80 | s.outSeq, fcs: allStreams, records: records}
	s.outSeq = (s.outSeq + 1) & 0xF
	if len(records) == 0 {
		s.count(func(c *Counters) { c.KeepOut++ })
	}
	s.last = b.encode(s.framed)
	return s.sendRaw(s.last)
}

// readRecord returns the next record of the connection.
func (s *session) readRecord() ([]byte, error) {
	for len(s.pending) == 0 {
		recs, err := readBlock(s.br)
		if err != nil {
			return nil, err
		}
		if len(recs) == 0 { // an empty block keeps the connection open
			return nil, nil
		}
		s.pending = recs
	}
	r := s.pending[0]
	s.pending = s.pending[1:]
	return r, nil
}

func hexText(b []byte) string {
	switch {
	case bytes.Equal(b, soh):
		return "SOH ENQ"
	case bytes.Equal(b, ack0):
		return "DLE ACK0"
	case bytes.Equal(b, synNAK):
		return "SYN NAK"
	}
	return fmt.Sprintf("% X", b[:min(len(b), 16)])
}

// signOn runs the signon after the connection was opened. The node that made
// the call is the primary: it sends the initial signon, the other the response.
func (s *session) signOn(primary bool) error {
	s.conn.SetReadDeadline(time.Now().Add(signonWait))
	defer s.conn.SetReadDeadline(time.Time{})
	if primary {
		if err := s.sendRaw(soh); err != nil {
			return err
		}
		for naks := 0; ; {
			b, err := s.readRecord()
			if err != nil {
				return fmt.Errorf("waiting for DLE ACK0: %w", err)
			}
			if bytes.Equal(b, ack0) {
				return s.initial()
			}
			if bytes.Equal(b, soh) { // both began: let the other node be the primary
				if err := s.sendRaw(ack0); err != nil {
					return err
				}
				return s.response()
			}
			if bytes.Equal(b, synNAK) && naks < 5 {
				naks++
				time.Sleep(500 * time.Millisecond)
				if err := s.sendRaw(soh); err != nil {
					return err
				}
				continue
			}
			if b != nil {
				return fmt.Errorf("expected DLE ACK0 after SOH ENQ, got %s", hexText(b))
			}
		}
	}
	for {
		b, err := s.readRecord()
		if err != nil {
			return fmt.Errorf("waiting for SOH ENQ: %w", err)
		}
		if bytes.Equal(b, soh) {
			if err := s.sendRaw(ack0); err != nil {
				return err
			}
			return s.response()
		}
		if b != nil && !bytes.Equal(b, synNAK) {
			return fmt.Errorf("expected SOH ENQ or SYN NAK, got %s", hexText(b))
		}
	}
}

func (s *session) ours(response bool) record {
	so := signon{node: s.node.Local(), bufSize: s.cfg.BufSize, linePW: s.cfg.Password, nodePW: s.cfg.Password, response: response}
	return so.record()
}

func (s *session) initial() error {
	if err := s.sendBuffer(s.ours(false)); err != nil {
		return err
	}
	s.sentI = true
	r, err := s.awaitSignon(srcbResponse)
	if err != nil {
		return err
	}
	s.gotJ = true
	return s.signedOn(r, "primary")
}

func (s *session) response() error {
	r, err := s.awaitSignon(srcbInitial)
	if err != nil {
		if errors.Is(err, errYielded) {
			return s.initial()
		}
		return err
	}
	if err := s.sendBuffer(s.ours(true)); err != nil {
		return err
	}
	return s.signedOn(r, "secondary")
}

var errYielded = errors.New("the other node yields too")

func (s *session) awaitSignon(want byte) (*signon, error) {
	for {
		b, err := s.readRecord()
		if err != nil {
			return nil, fmt.Errorf("waiting for signon: %w", err)
		}
		if bytes.Equal(b, ack0) && want == srcbInitial {
			return nil, errYielded
		}
		if b == nil || bytes.Equal(b, ack0) || bytes.Equal(b, soh) {
			continue
		}
		buf, err := decodeBuffer(b)
		if err != nil || len(buf.records) == 0 {
			return nil, fmt.Errorf("expected signon buffer, got %s", hexText(b))
		}
		r := buf.records[0]
		if r.rcb == rcbControl && r.srcb == srcbSignoff {
			return nil, errors.New("signed off by the other node")
		}
		so, err := parseSignon(r)
		if err != nil {
			return nil, err
		}
		if r.srcb != want {
			return nil, errors.New("signon records crossed")
		}
		if so.node != s.cfg.Node {
			return nil, fmt.Errorf("signon from node %s, expected %s", so.node, s.cfg.Node)
		}
		if p := strings.ToUpper(s.cfg.Password); p != "" && so.nodePW != p && so.linePW != p {
			return nil, errPassword
		}
		if want == srcbInitial { // answer in the framing of the caller
			s.framed = bytes.HasPrefix(b, dleSTX)
		}
		s.inSeq, s.peerFCS = buf.bcb&0xF, buf.fcs
		return so, nil
	}
}

var errPassword = errors.New("bad password")

func (s *session) signedOn(so *signon, role string) error {
	s.peerBuf = so.bufSize
	n := s.cfg.BufSize
	if so.bufSize >= 300 {
		n = min(n, so.bufSize)
	}
	s.limit = n - 32
	s.role(role, n)
	return nil
}

func (s *session) role(role string, n int) {
	s.node.mu.Lock()
	s.line.role, s.line.agreed = role, n
	s.node.mu.Unlock()
	s.logf("signon %s, buf %d", role, n)
}

var (
	errSignoff = errors.New("signoff received")
	errDrained = errors.New("drain complete")
	errDropped = errors.New("dropped")
	errLeaving = errors.New("signed off")
)

// run handles the signed-on session until it ends.
func (s *session) run() (err error) {
	blocks := make(chan []byte, 256)
	broken := make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			b, err := s.readRecord()
			if err != nil {
				broken <- err
				return
			}
			select {
			case blocks <- b:
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		if p := recover(); p != nil {
			s.node.logLine(s.cfg, fmt.Sprintf("panic in session: %v\n%s", p, debug.Stack()))
			err = fmt.Errorf("internal error: %v", p)
		}
		s.conn.Close()
		s.abandon(err)
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		more, err := s.pump()
		if err != nil {
			return fmt.Errorf("connection lost: %w", err)
		}
		if s.draining && s.out == nil && len(s.in) == 0 && len(s.replies) == 0 {
			s.sendBuffer(record{rcb: rcbControl, srcb: srcbSignoff, data: []byte{3}})
			s.logf("drain complete: signing off")
			return errDrained
		}
		var ready chan struct{}
		if more {
			ready = make(chan struct{})
			close(ready)
		}
		select {
		case b := <-blocks:
			err = s.receive(b)
		case err = <-broken:
			for { // what arrived before the end still counts
				select {
				case b := <-blocks:
					if e := s.receive(b); e != nil {
						return e
					}
					continue
				default:
				}
				break
			}
			if errors.Is(err, io.EOF) {
				return errors.New("closed by peer")
			}
			return fmt.Errorf("connection lost: %w", err)
		case <-s.kick:
		case <-tick.C:
			err = s.tick()
		case c := <-s.ctl:
			switch c {
			case "drain":
				s.draining = true
			case "undrain":
				s.draining = false
			case "signoff":
				s.sendBuffer(record{rcb: rcbControl, srcb: srcbSignoff, data: []byte{3}})
				return errLeaving
			default:
				return errDropped
			}
		case <-ready:
		}
		if err != nil {
			return err
		}
	}
}

// abandon ends the transfers and messages of a session that is over.
func (s *session) abandon(err error) {
	s.mu.Lock()
	left := s.nmrs
	s.nmrs, s.closed = nil, true
	s.mu.Unlock()
	for _, w := range left {
		if w.done != nil {
			w.done(fmt.Errorf("not delivered (link down): %w", err))
		}
	}
	if s.out != nil {
		s.node.jobBack(s.out.job, "")
		s.out = nil
	}
}

func (s *session) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *session) queueNMR(m *NMR, done func(error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("the link is down")
	}
	if len(s.nmrs) >= maxNMRs {
		return errors.New("the link is busy")
	}
	s.nmrs = append(s.nmrs, waitingNMR{m, done})
	s.wake()
	return nil
}

func (s *session) waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.nmrs)
}

func (s *session) tick() error {
	now := time.Now()
	if now.Sub(s.lastSend) >= time.Duration(s.cfg.Keepalive)*time.Second {
		if err := s.sendBuffer(); err != nil {
			return fmt.Errorf("connection lost: %w", err)
		}
	}
	if len(s.refused) > 0 && now.Sub(s.checked) > 10*time.Second {
		s.checked = now
		if s.node.accept() == nil {
			for rcb := range s.refused {
				s.reply(rcbReady, rcb)
				s.logf("%s: room again, ready (D0) sent", streamName(rcb))
			}
			clear(s.refused)
		}
	}
	if o := s.out; o != nil {
		switch age := now.Sub(o.since); {
		case o.phase == asking && len(o.pend) == 0 && age > permitWait:
			s.fail("timeout waiting for permission", true)
		case o.phase == finishing && age > doneWait:
			s.logf("no EOF acknowledgement (C0) for %s within %s: counted as sent", o.job.Name, doneWait)
			s.sent()
		}
	}
	return nil
}

func (s *session) reply(rcb, stream byte) {
	if len(s.replies) < 1000 {
		s.replies = append(s.replies, record{rcb: rcb, srcb: stream})
	}
}

// pump sends one buffer when there is something to send, and tells whether
// there may be more.
func (s *session) pump() (bool, error) {
	if s.peerFCS[0]&0xC0 == 0xC0 && s.peerFCS[1]&0x80 != 0 { // wait a bit
		return false, nil
	}
	var recs []record
	size := 6
	fits := func(r record) bool {
		n := len(r.encode())
		if len(recs) > 0 && size+n > s.limit {
			return false
		}
		size += n
		recs = append(recs, r)
		return true
	}
	for len(s.replies) > 0 && fits(s.replies[0]) {
		s.replies = s.replies[1:]
	}
	var done []func(error)
	if streamOpen(s.peerFCS, rcbNMR) {
		s.mu.Lock()
		for len(s.nmrs) > 0 && fits(s.nmrs[0].m.record()) {
			w := s.nmrs[0]
			s.nmrs = s.nmrs[1:]
			if w.done != nil {
				done = append(done, w.done)
			}
			s.mu.Unlock()
			s.count(func(c *Counters) {
				switch {
				case w.m.Command:
					c.CmdsOut++
				case w.m.Reply():
					c.AnswersOut++
				default:
					c.MsgsOut++
				}
			})
			s.mu.Lock()
		}
		s.mu.Unlock()
	}
	for size < s.limit && s.step() {
		if !fits(s.out.pend[0]) {
			break
		}
		s.out.pend = s.out.pend[1:]
	}
	if len(recs) == 0 {
		return false, nil
	}
	err := s.sendBuffer(recs...)
	for _, f := range done {
		f(err)
	}
	return true, err
}

// step makes the next record of the file that is being sent, or begins with
// the next file. It reports false when there is nothing to send now.
func (s *session) step() bool {
	const rcb = 0x99
	o := s.out
	if o == nil {
		if s.draining || time.Now().Before(s.quiet) || !streamOpen(s.peerFCS, rcb) {
			return false
		}
		job, file := s.node.nextJob(s.cfg.Node)
		if job == nil {
			return false
		}
		o = &sending{rcb: rcb, job: job, file: file, since: time.Now()}
		o.pend = []record{{rcb: rcbRequest, srcb: rcb}}
		s.out = o
		s.logf("sending %s to %s/%s (%d records)", job.Name, file.To, file.ToUser, len(file.Records))
		return true
	}
	if len(o.pend) > 0 {
		return true
	}
	if !streamOpen(s.peerFCS, rcb) {
		return false
	}
	switch o.phase {
	case heading:
		o.pend = headerRecords(rcb, srcbJobHeader, o.file.encodeJobHeader())
		o.phase = datasets
	case datasets:
		o.pend = headerRecords(rcb, srcbSetHeader, o.file.encodeSetHeader())
		o.phase = body
	case body:
		if o.next < len(o.file.Records) {
			o.pend = o.file.dataRecords(rcb, o.file.Records[o.next], s.limit)
			o.next++
			break
		}
		o.phase = trailing
		fallthrough
	case trailing:
		o.pend = headerRecords(rcb, srcbTrailer, o.file.encodeTrailer())
		o.phase = ending
	case ending:
		o.pend = []record{{rcb: rcb, srcb: 0x80}}
		o.phase, o.since = finishing, time.Now()
	default:
		return false
	}
	return true
}

func (s *session) sent() {
	o := s.out
	s.out = nil
	s.count(func(c *Counters) {
		c.FilesOut++
		c.FileBytesOut += int64(o.file.Bytes())
		c.RecordsOut += int64(len(o.file.Records))
	})
	s.logf("%s sent to %s/%s", o.job.Name, o.file.To, o.file.ToUser)
	s.node.jobDone(o.job)
}

// fail ends the current transfer. The file is sent again later, or held when
// the other node rejected it.
func (s *session) fail(why string, again bool) {
	o := s.out
	s.out = nil
	s.logf("file %s failed: %s", o.job.Name, why)
	s.quiet = time.Now().Add(time.Minute)
	if again {
		why = ""
	}
	s.node.jobBack(o.job, why)
}

// receive handles one record of the connection.
func (s *session) receive(b []byte) error {
	now := time.Now()
	s.count(func(c *Counters) {
		c.BlocksIn++
		c.BytesIn += int64(len(b)) + 16
		c.LastBlock = now
	})
	alive := func() { s.count(func(c *Counters) { c.KeepIn++; c.LastKeep = now }) }
	switch {
	case b == nil || bytes.Equal(b, ack0):
		alive()
		return nil
	case bytes.Equal(b, synNAK):
		s.count(func(c *Counters) { c.NAKs++ })
		if s.last != nil {
			return s.sendRaw(s.last)
		}
		return nil
	case bytes.Equal(b, soh):
		s.logf("SOH ENQ after signon ignored")
		return nil
	}
	buf, err := decodeBuffer(b)
	if err != nil {
		s.logf("bad buffer from peer: %v", err)
		if buf == nil {
			return nil
		}
	}
	s.peerFCS = buf.fcs
	if !s.sequence(buf.bcb) {
		return nil
	}
	if len(buf.records) == 0 {
		alive()
	}
	for _, r := range buf.records {
		if err := s.dispatch(r); err != nil {
			return err
		}
	}
	return nil
}

// sequence checks the block sequence and reports whether to use the block.
func (s *session) sequence(bcb byte) bool {
	got := bcb & 0xF
	switch bcb & 0xF0 {
	case 0x80:
		want := (s.inSeq + 1) & 0xF
		if got == s.inSeq {
			s.count(func(c *Counters) { c.BCBErrors++ })
			s.logf("duplicate BCB %X: block discarded", got)
			return false
		}
		if got != want {
			s.count(func(c *Counters) { c.BCBErrors++ })
			s.logf("BCB sequence: got %X, expected %X (resynchronising)", got, want)
		}
		s.inSeq = got
	case 0x90: // do not check
	case 0xA0: // begin again with this number
		s.inSeq = got
	default:
		s.logf("invalid BCB %02X ignored", bcb)
	}
	return true
}

func (s *session) dispatch(r record) error {
	switch {
	case r.rcb == rcbControl:
		if r.srcb == srcbSignoff {
			return errSignoff
		}
	case r.rcb == rcbNMR:
		m, err := parseNMR(r.data)
		if err != nil {
			s.logf("%v", err)
			return nil
		}
		s.count(func(c *Counters) {
			switch {
			case m.Command:
				c.CmdsIn++
			case m.Reply():
				c.AnswersIn++
			default:
				c.MsgsIn++
			}
		})
		s.node.received(s, m)
	case r.rcb == rcbRequest:
		s.request(r.srcb)
	case r.rcb == rcbPermit:
		if s.out != nil && s.out.rcb == r.srcb && s.out.phase == asking {
			s.out.phase, s.out.since = heading, time.Now()
		}
	case r.rcb == rcbDeny:
		if o := s.out; o != nil && o.rcb == r.srcb {
			asked := o.phase == asking
			if asked {
				s.logf("%s refused %s; it stays queued", s.cfg.Node, o.job.Name)
			}
			s.fail("rejected by "+s.cfg.Node, asked)
		}
	case r.rcb == rcbDone:
		if s.out != nil && s.out.rcb == r.srcb && s.out.phase == finishing {
			s.sent()
		}
	case r.rcb == rcbReady:
		s.quiet = time.Time{}
	case r.rcb == rcbBCB:
		s.logf("peer reports BCB sequence error, expected %X: adopting it", r.srcb&0xF)
		s.outSeq = r.srcb & 0xF
	case isStream(r.rcb):
		s.stream(r)
	default:
		s.logf("unexpected RCB %02X ignored", r.rcb)
	}
	return nil
}

// request answers the request of the other node to begin a stream.
func (s *session) request(rcb byte) {
	name := streamName(rcb)
	if !isStream(rcb) {
		s.reply(rcbDeny, rcb)
		return
	}
	if s.in[rcb] != nil {
		s.logf("request %s denied (already active)", name)
		s.reply(rcbDeny, rcb)
		return
	}
	if s.draining {
		s.logf("request %s refused (draining)", name)
		s.reply(rcbDeny, rcb)
		return
	}
	if err := s.node.accept(); err != nil {
		s.logf("request %s refused: %v", name, err)
		s.reply(rcbDeny, rcb)
		s.refused[rcb] = true
		s.count(func(c *Counters) { c.Rejected++ })
		return
	}
	s.in[rcb] = &receiving{job: &File{}}
	s.reply(rcbPermit, rcb)
}

func (s *session) reject(rcb byte, x *receiving, why string) {
	if x.rejected {
		return
	}
	s.logf("%s: %s, rejected", streamName(rcb), why)
	x.rejected, x.sets, x.span = true, nil, nil
	s.reply(rcbDeny, rcb)
	s.count(func(c *Counters) { c.Rejected++ })
}

// stream handles a record of a file.
func (s *session) stream(r record) {
	x := s.in[r.rcb]
	if x == nil {
		return // the rest of a rejected or unknown file
	}
	end := r.srcb&0xCC == 0x80 && len(r.data) == 0
	switch {
	case r.aborted || r.srcb == srcbCancel:
		s.logf("%s cancelled by sender", streamName(r.rcb))
		delete(s.in, r.rcb)
	case end:
		delete(s.in, r.rcb)
		if x.rejected {
			return
		}
		if err := s.complete(r.rcb, x); err != nil {
			s.logf("%s: %v, rejected", streamName(r.rcb), err)
			s.reply(rcbDeny, r.rcb)
			return
		}
		s.reply(rcbDone, r.rcb)
	case x.rejected:
	case r.srcb == srcbJobHeader || r.srcb == srcbTrailer:
		h, err := x.hdr.add(r.data)
		if err != nil {
			s.reject(r.rcb, x, err.Error())
			return
		}
		if h == nil {
			return
		}
		if r.srcb == srcbTrailer {
			x.job.trailer = h
			return
		}
		if err := x.job.readJobHeader(h); err != nil {
			s.reject(r.rcb, x, err.Error())
			return
		}
		x.hasJob = true
		s.logf("receiving job %s (%d) from %s/%s", x.job.Job, x.job.JobID, x.job.From, x.job.FromUser)
	case r.srcb == srcbSetHeader:
		h, err := x.dsh.add(r.data)
		if err != nil {
			s.reject(r.rcb, x, err.Error())
			return
		}
		if h != nil {
			f := *x.job
			f.Records = nil
			if err := f.readSetHeader(h); err != nil {
				s.reject(r.rcb, x, err.Error())
				return
			}
			if len(x.sets) >= 100 {
				s.reject(r.rcb, x, "over 100 data sets")
				return
			}
			x.sets = append(x.sets, &f)
		}
	case r.srcb&0xC0 == 0x80:
		s.data(r, x)
	}
}

func (s *session) data(r record, x *receiving) {
	if len(x.sets) == 0 { // a job, or data without a header
		f := *x.job
		x.sets = append(x.sets, &f)
	}
	f := x.sets[len(x.sets)-1]
	d, span := r.data, r.srcb>>2&3
	if r.rcb&0xF == 9 {
		if cc := r.srcb >> 4 & 3; cc != 0 {
			f.CC = cc
		}
	} else {
		span = 0
	}
	x.bytes += len(d) + 32
	if x.bytes > s.node.maxFile() {
		s.reject(r.rcb, x, fmt.Sprintf("job larger than %d bytes", s.node.maxFile()))
		return
	}
	// The first byte is the length of the record without trailing blanks.
	take := func(head int) []byte {
		n, t := 0, []byte{}
		if len(d) >= head {
			n, t = int(d[0]), d[head:]
		} else if len(d) > 0 {
			n = int(d[0])
		}
		if len(t) > n {
			return t[:n]
		}
		for len(t) < n {
			t = append(t[:len(t):len(t)], 0x40)
		}
		return t
	}
	switch span {
	case 0:
		if len(d) > 0 {
			f.Records = append(f.Records, take(1))
		}
	case 2:
		if len(d) < 3 {
			return
		}
		x.total, x.spanning = be16(d[1:]), true
		x.span = append([]byte(nil), take(3)...)
	default:
		if !x.spanning || len(d) == 0 {
			return
		}
		x.span = append(x.span, take(1)...)
		if span == 3 {
			for len(x.span) < min(x.total, maxRecord) {
				x.span = append(x.span, 0x40)
			}
			f.Records = append(f.Records, x.span)
			x.span, x.spanning = nil, false
		}
	}
}

func (s *session) complete(rcb byte, x *receiving) error {
	if !x.hasJob {
		return errors.New("file without a job header")
	}
	if rcb&0xF == 8 && len(x.sets) > 0 && x.sets[0].setHeader == nil {
		g, _ := general(x.job.jobHeader, "job header", generalLen)
		x.sets[0].To, x.sets[0].ToUser = name(g[0x50:0x58]), name(g[0x58:0x60])
	}
	for _, f := range x.sets {
		f.trailer = x.job.trailer
		if err := s.node.arrived(s, f); err != nil {
			return err
		}
		s.count(func(c *Counters) {
			c.FilesIn++
			c.FileBytesIn += int64(f.Bytes())
			c.RecordsIn += int64(len(f.Records))
		})
	}
	return nil
}
