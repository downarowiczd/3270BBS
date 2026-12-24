package nje

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCompress(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 2000 {
		d := make([]byte, r.IntN(400))
		for j := range d {
			d[j] = []byte{0x40, 0, 0xC1, byte(r.Uint32())}[r.IntN(4)]
			if j > 0 && r.IntN(3) > 0 {
				d[j] = d[j-1]
			}
		}
		got, rest, aborted, err := expand(append(compress(d), 0xAA))
		if err != nil || aborted || len(rest) != 1 || !bytes.Equal(got, d) {
			t.Fatalf("%d: % X -> % X (%v)", i, d, got, err)
		}
	}
	if got := compress(Encode("AB     CCCCC")); !bytes.Equal(got, []byte{0xC2, 0xC1, 0xC2, 0x85, 0xA5, 0xC3, 0}) {
		t.Errorf("% X", got)
	}
}

func TestRecordsOnTheWire(t *testing.T) {
	m := NewMessage("A", "ANN", "B", "BOB", "hi").record()
	want := append([]byte{0x20, 0x77, 0x0C, 10}, Encode("B       ")...)
	want = append(append(append(want, 1), Encode("BOB     A       ")...), 1)
	want = append(want, Encode("ANN     hi")...)
	if !bytes.Equal(m.data, want) {
		t.Errorf("message % X\nwant    % X", m.data, want)
	}
	s := (&signon{node: "MOSHIX", bufSize: 8192}).record()
	b := (&buffer{bcb: 0x80, fcs: allStreams, records: []record{s}}).encode(true)
	if len(b) != 5+0x29 || !bytes.HasPrefix(b, []byte{0x10, 0x02, 0x80, 0x8F, 0xCF, 0xF0, 0xC9, 0x29}) || b[len(b)-1] != 0 {
		t.Errorf("signon % X", b)
	}
	c := control{Type: "OPEN", RHost: "A", RIP: net.IPv4(1, 2, 3, 4), OHost: "B", OIP: net.IPv4(5, 6, 7, 8)}
	back, err := readControl(bytes.NewReader(c.encode()))
	if err != nil || back.RHost != "A" || back.OHost != "B" || back.OIP.String() != "5.6.7.8" {
		t.Errorf("%+v %v", back, err)
	}
}

func TestNetData(t *testing.T) {
	d := &NetData{From: "A", FromUser: "ANN", To: "B", ToUser: "BOB", Time: time.Now(), DSName: "ANN.TEXT.DATA", RecFM: 0x4000, LRECL: 255}
	for i := range 40 {
		d.Records = append(d.Records, bytes.Repeat([]byte{byte(i)}, i*17))
	}
	recs := EncodeNetData(d)
	for _, r := range recs {
		if len(r) != 80 {
			t.Fatal("not card images")
		}
	}
	got, err := ParseNetData(recs)
	if err != nil || !IsNetData(recs) || got.DSName != d.DSName || got.ToUser != "BOB" || got.LRECL != 255 {
		t.Fatalf("%+v %v", got, err)
	}
	if !slices.EqualFunc(got.Records, d.Records, bytes.Equal) {
		t.Error("records differ")
	}
}

type peer struct {
	*Node
	mu    sync.Mutex
	log   []string
	msgs  []string
	files []*Arrival
}

func (p *peer) wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 1500 {
		p.mu.Lock()
		done := ok()
		p.mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t.Fatalf("%s: %s\n%s", p.Local(), what, strings.Join(p.log, "\n"))
}

func begin(t *testing.T, c Config) *peer {
	t.Helper()
	p := &peer{}
	c.Listen, c.InboxMax, c.MaxFile = "127.0.0.1", 100, 4
	if c.Inbox == "" {
		c.Inbox = filepath.Join(t.TempDir(), "inbox")
	}
	for i := range c.Lines {
		if err := c.Lines[i].Check(c.Local); err != nil {
			t.Fatal(err)
		}
	}
	n, err := Start(c, Events{
		Log: func(l Line, text string) {
			p.mu.Lock()
			p.log = append(p.log, "["+l.Node+"] "+text)
			p.mu.Unlock()
		},
		Message: func(from string, m *NMR, own bool) {
			p.mu.Lock()
			p.msgs = append(p.msgs, fmt.Sprintf("%s/%s->%s %v %s", m.From, m.FromUser, m.ToUser, m.Reply(), m.Text))
			p.mu.Unlock()
		},
		Answer: func(m *NMR) []string { return []string{"answer to " + m.FromUser, m.Text} },
		Arrived: func(a *Arrival) {
			p.mu.Lock()
			p.files = append(p.files, a)
			p.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Node = n
	t.Cleanup(n.Stop)
	return p
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func state(p *peer, node string) State {
	for _, l := range p.Lines() {
		if l.Node == node {
			return l.State
		}
	}
	return -1
}

func TestNetwork(t *testing.T) {
	pa, pb, pc := freePort(t), freePort(t), freePort(t)
	b := begin(t, Config{Local: "BBB", Port: pb, Lines: []Line{{Number: 1, Node: "AAA"}, {Number: 2, Node: "CCC", Addr: "127.0.0.1", Port: pc, BufSize: 1000}}})
	c := begin(t, Config{Local: "CCC", Port: pc, Lines: []Line{{Number: 1, Node: "BBB"}}, Default: "BBB"})
	inbox := filepath.Join(t.TempDir(), "in")
	aCfg := Config{Local: "AAA", Port: pa, Inbox: inbox, Lines: []Line{{Number: 1, Node: "BBB", Addr: "127.0.0.1", Port: pb}}, Routes: []Route{{Dest: "CCC", Via: "BBB"}}}
	a := begin(t, aCfg)
	a.wait(t, "up", func() bool { return state(a, "BBB") == Up })
	b.wait(t, "up", func() bool { return state(b, "CCC") == Up })

	if err := a.Post(NewMessage("AAA", "ANN", "CCC", "CAT", "Hello, World"), nil); err != nil {
		t.Fatal(err)
	}
	c.wait(t, "message", func() bool { return slices.Contains(c.msgs, "AAA/ANN->CAT false Hello, World") })
	if err := a.Post(NewCommand("AAA", "ANN", "CCC", "CPQ N"), nil); err != nil {
		t.Fatal(err)
	}
	a.wait(t, "answer", func() bool {
		return slices.Equal(a.msgs, []string{"CCC/->ANN true answer to ANN", "CCC/->ANN true CPQ N"})
	})
	if err := a.Post(NewMessage("AAA", "ANN", "XXX", "CAT", "?"), nil); err == nil {
		t.Error("a node without a route was accepted")
	}

	// A file with short, long and empty records, over two lines.
	f := &File{From: "AAA", FromUser: "ANN", To: "CCC", ToUser: "CAT", Job: "TEST", DSName: "DATA", LRECL: 4000, RecFM: recfmVar}
	for i := range 300 {
		f.Records = append(f.Records, bytes.Repeat([]byte{byte(i), 0x40}, i*i/90))
	}
	sent := make(chan error, 1)
	if _, err := a.Send("TEST", f, func(err error) { sent <- err }); err != nil {
		t.Fatal(err)
	}
	c.wait(t, "file", func() bool { return len(c.files) == 1 })
	got := c.files[0]
	if !slices.EqualFunc(got.Records, f.Records, bytes.Equal) || got.File.ToUser != "CAT" || got.File.From != "AAA" || got.File.Hops != 1 {
		t.Errorf("file differs: %d records, %+v", len(got.Records), got.File.Hops)
	}
	if err := <-sent; err != nil {
		t.Error(err)
	}
	if r := c.Received(); len(r) != 1 || r[0].Get("from_user") != "ANN" || r[0].Get("kind") != "binary" {
		t.Errorf("%+v", r)
	}

	// A stopped line refuses calls; the file waits and survives a restart.
	if err := b.StopLine("AAA"); err != nil {
		t.Fatal(err)
	}
	a.wait(t, "down", func() bool { return state(a, "BBB") == Down })
	g := &File{From: "AAA", FromUser: "ANN", To: "CCC", ToUser: "CAT", Job: "TEXT", Records: [][]byte{Encode("line 1"), Encode("line 2")}}
	if _, err := a.Send("TEXT", g, nil); err != nil {
		t.Fatal(err)
	}
	a.wait(t, "refusal", func() bool {
		return slices.ContainsFunc(a.log, func(s string) bool { return strings.Contains(s, "NAK 01") })
	})
	a.Stop()
	if _, err := b.Connect("AAA"); err != nil {
		t.Fatal(err)
	}
	a2 := begin(t, aCfg)
	c.wait(t, "second file", func() bool { return len(c.files) == 2 })
	if l := c.files[1].Lines; !slices.Equal(l, []string{"line 1", "line 2"}) {
		t.Errorf("%q", l)
	}
	if len(a2.Queue()) != 0 {
		a2.wait(t, "queue", func() bool { return len(a2.Queue()) == 0 })
	}

	// Drain signs off and leaves the line stopped.
	if err := b.Drain("CCC"); err != nil {
		t.Fatal(err)
	}
	c.wait(t, "drained", func() bool { return state(c, "BBB") == Down })
	b.wait(t, "stopped", func() bool { return b.Lines()[1].Stopped })
}

// Two nodes that do not agree about DLE STX find each other all the same, and
// a password must match.
func TestFramingAndPassword(t *testing.T) {
	pb := freePort(t)
	b := begin(t, Config{Local: "BBB", Port: pb, Lines: []Line{{Number: 1, Node: "AAA", Password: "secret"}}})
	b.lines["AAA"].plain = true
	a := begin(t, Config{Local: "AAA", Port: freePort(t), Lines: []Line{{Number: 1, Node: "BBB", Addr: "127.0.0.1", Port: pb, Password: "wrong"}}})
	a.wait(t, "refused", func() bool { return len(a.Lines()) == 1 && a.Lines()[0].Failures > 0 })
	l := a.Lines()[0].Line
	l.Password = "secret"
	if err := a.Change(l); err != nil {
		t.Fatal(err)
	}
	a.wait(t, "up", func() bool { return state(a, "BBB") == Up })
}
