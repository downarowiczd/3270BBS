package bbs

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
	"github.com/racingmars/go3270"
)

const (
	webTerminals   = 50 // in all
	webTerminalsIP = 5  // for one address
)

const webTerminalPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'"

// webTerminal serves the page of the browser terminal.
func (s *Server) webTerminal(w http.ResponseWriter, r *http.Request) {
	if !s.Service("WEB3270").Running() {
		http.Error(w, "web3270 service is not running", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Security-Policy", webTerminalPolicy)
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, "static/web3270/index.html")
}

func (s *Server) webTerminalFile(w http.ResponseWriter, r *http.Request) {
	switch name := r.PathValue("file"); name {
	case "web3270.js", "web3270.css":
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, "static/web3270/"+name)
	case "config.js":
		// The browser gets the same character tables that the BBS uses.
		plain, graphic := go3270.Codepage1047(), make([]string, 256)
		cp := make([]string, 256)
		for i := range cp {
			cp[i], graphic[i] = "\x00", "\x00"
			if i >= 0x40 && i < 0xff {
				cp[i], graphic[i] = plain.Decode([]byte{byte(i)}), plain.Decode([]byte{0x08, byte(i)})
			}
		}
		list := func(l []string) string {
			for i := range l {
				l[i] = jsonText(l[i])
			}
			return "[" + strings.Join(l, ",") + "]"
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		fmt.Fprintf(w, "window.WEB3270 = {name: %s, cp: %s, ge: %s};\n", jsonText(s.Cfg().BBSName), list(cp), list(graphic))
	default:
		http.NotFound(w, r)
	}
}

// lineFrom is the BBS end of a line whose terminal is somewhere else.
type lineFrom struct {
	net.Conn
	addr net.Addr
}

func (c lineFrom) RemoteAddr() net.Addr { return c.addr }

// webTerminalLine joins a browser to a new terminal session. It leads nowhere
// but to this BBS.
func (s *Server) webTerminalLine(w http.ResponseWriter, r *http.Request) {
	v, ip := s.Service("WEB3270"), s.clientIP(r)
	refuse := func(code int, text string) {
		log.Printf("web3270 connection rejected (%s) from %s", text, ip)
		http.Error(w, text, code)
	}
	model := r.URL.Query().Get("model")
	if model != "2" && model != "3" && model != "4" {
		refuse(http.StatusBadRequest, "invalid model")
		return
	}
	if !v.Running() {
		refuse(http.StatusServiceUnavailable, "web3270 service is not running")
		return
	}
	s.web.mu.Lock()
	all := 0
	for _, n := range s.web.terminals {
		all += n
	}
	mine := s.web.terminals[ip]
	if all < webTerminals && mine < webTerminalsIP {
		s.web.terminals[ip]++
	}
	s.web.mu.Unlock()
	switch {
	case all >= webTerminals:
		refuse(http.StatusServiceUnavailable, "Too many web3270 connections")
		return
	case mine >= webTerminalsIP:
		refuse(http.StatusTooManyRequests, "Too many web3270 connections from this IP")
		return
	}
	defer func() {
		s.web.mu.Lock()
		if s.web.terminals[ip]--; s.web.terminals[ip] <= 0 {
			delete(s.web.terminals, ip)
		}
		s.web.mu.Unlock()
	}()

	ws, err := websocket.Accept(w, r, nil) // checks the origin
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 << 10)
	far, near, err := localLine()
	if err != nil {
		ws.Close(websocket.StatusInternalError, "no line")
		return
	}
	defer far.Close()
	v.Conns.Add(1)
	v.used()
	defer v.Conns.Add(-1)
	log.Printf("web3270 OPEN %s active=%d", ip, v.Conns.Load())
	defer func() { log.Printf("web3270 CLOSE %s active=%d", ip, v.Conns.Load()-1) }()

	d := s.Service("TN3270D")
	d.Conns.Add(1)
	go func() {
		defer func() {
			if e := recover(); e != nil {
				log.Printf("panic in WEB3270: %v", e)
			}
			near.Close()
			d.Conns.Add(-1)
		}()
		s.terminal(d, lineFrom{near, &net.TCPAddr{IP: net.ParseIP(ip)}}, "Web", d.Ports[0])
	}()

	host := tn3270.NewHost(far, "IBM-3279-"+model+"-E")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		defer cancel()
		for {
			rec, err := host.Read()
			if err != nil {
				ws.Close(websocket.StatusNormalClosure, "session ended")
				return
			}
			if len(rec) == 0 {
				continue
			}
			c, stop := context.WithTimeout(ctx, 30*time.Second)
			err = ws.Write(c, websocket.MessageBinary, rec)
			stop()
			if err != nil {
				far.Close()
				return
			}
		}
	}()
	go func() { // finds browsers that are gone
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				c, stop := context.WithTimeout(ctx, 20*time.Second)
				if ws.Ping(c) != nil {
					far.Close()
				}
				stop()
			}
		}
	}()
	for {
		_, rec, err := ws.Read(ctx)
		if err != nil {
			return
		}
		if len(rec) > 0 && host.Write(rec) != nil {
			return
		}
	}
}

// localLine is a pair of connected sockets within the host.
func localLine() (a, b net.Conn, err error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	defer l.Close()
	if a, err = net.Dial("tcp", l.Addr().String()); err != nil {
		return nil, nil, err
	}
	for {
		if b, err = l.Accept(); err != nil {
			a.Close()
			return nil, nil, err
		}
		if b.RemoteAddr().String() == a.LocalAddr().String() {
			return a, b, nil
		}
		b.Close() // someone else on this host
	}
}
