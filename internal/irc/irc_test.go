package irc

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestText(t *testing.T) {
	for in, want := range map[string]string{"\x02bold\x02 \x0304,12red\x03 5": "bold red 5", "\x031,x": ",x", "\x04ff00ffhi": "hi", "“a”…€ łó č 日": `"a"...EUR ló c ?`} {
		if got := Clean(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	m := parse("@tag=1 :nick!u@h PRIVMSG  #c :hello  world\r\n")
	if m.from != "nick" || m.mask != "u@h" || m.cmd != "PRIVMSG" || m.arg(0) != "#c" || m.arg(1) != "hello  world" {
		t.Errorf("%+v", m)
	}
	if !mentions("Hey Bob, hi", "bob") || mentions("bobby", "bob") {
		t.Error("mentions")
	}
	for in, want := range map[string]string{"John Doe": "John_Doe", "3com": "_3com", "é": "_"} {
		if got := Nick(in); got != want || !ValidNick(got) {
			t.Error(in, got)
		}
	}
}

// TestConn talks to a server that knows a few commands.
func TestConn(t *testing.T) {
	near, far := net.Pipe()
	defer far.Close()
	go func() {
		r := bufio.NewScanner(far)
		taken := true
		for r.Scan() {
			switch cmd, arg, _ := strings.Cut(r.Text(), " "); cmd {
			case "NICK":
				if taken {
					taken = false
					fmt.Fprintf(far, ":srv 433 * %s :in use\r\n", arg)
				} else {
					fmt.Fprintf(far, ":srv 001 %s :Welcome\r\n:srv 005 %s PREFIX=(ohv)@%%+ :supported\r\n", arg, arg)
				}
			case "JOIN":
				fmt.Fprintf(far, ":bob_!u@h JOIN %s\r\n:srv 353 bob_ = %s :@ann bob_ +cat dan\r\n:srv 366 bob_ %s :End\r\n", arg, arg, arg)
				fmt.Fprintf(far, ":ann!u@h MODE %s +o-v dan cat\r\n:cat!u@h QUIT :bye\r\n:dan!u@h PRIVMSG %s :hey bob_!\r\n", arg, arg)
			}
		}
	}()
	c := New("srv", 6667, "bob", "bob")
	go c.Run(func(context.Context) (net.Conn, string, error) { return near, "1.2.3.4", nil }, func(error) string { return "" })
	until := func(what string, ok func(View) bool) View {
		for range 200 {
			if v := c.View(); ok(v) {
				return v
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %s: %+v", what, c.View())
		return View{}
	}
	until("registration", func(v View) bool { return v.Note == "Registered as bob_ - /join #channel to start" })
	c.Enter("/j tst")
	v := until("message", func(v View) bool { return len(v.Lines) > 0 && v.Lines[len(v.Lines)-1].Text == "hey bob_!" })
	if l := v.Lines[len(v.Lines)-1]; !l.Mention || l.From != "dan" || v.Head != "IRC srv bob_  [2:#tst] 3u" {
		t.Errorf("%+v %q", l, v.Head)
	}
	if ch, names, _ := c.Names(); ch != "#tst" || strings.Join(names, " ") != "@ann @dan bob_" {
		t.Error(ch, names)
	}
	c.Enter("/win 1")
	c.Enter("hello")
	if v := c.View(); !v.Bad || v.Window != "status" {
		t.Errorf("%+v", v)
	}
	c.Enter("/quit")
	if why, _, over := c.Closed(); !over || why != "IRC: DISCONNECTED FROM srv" {
		t.Error(why, over)
	}
}
