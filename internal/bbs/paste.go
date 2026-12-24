package bbs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	pasteDir   = "pastefiles"
	pasteMB    = 49
	pasteMax   = pasteMB << 20
	pasteFiles = 50 // files one user may keep
	pasteText  = 60 // length of a description

	uploadTime = 3 * time.Minute
	viewTime   = 30 * time.Minute
)

// A ticket is one web address: to upload one file, or to look at one.
type ticket struct {
	token string
	user  *store.User
	view  int64 // the file, 0 for an upload
	until time.Time
	ring  func() // tells the terminal that something happened

	busy bool
	done *store.Paste
}

// pasteDesk hands out the web addresses of PASTEBIN.
type pasteDesk struct {
	srv *Server

	mu      sync.Mutex
	tickets map[string]*ticket
	misses  map[string][]time.Time // guesses by address
	temp    func()                 // stops the web server that serves only /pb/
}

func newPasteDesk(s *Server) *pasteDesk {
	return &pasteDesk{srv: s, tickets: map[string]*ticket{}, misses: map[string][]time.Time{}}
}

func pastePath(id int64) string {
	return filepath.Join(pasteDir, strconv.FormatInt(id, 10)+".bin")
}

// issue opens a new web address.
func (d *pasteDesk) issue(u *store.User, view int64, ring func()) *ticket {
	b := make([]byte, 16)
	rand.Read(b)
	t := &ticket{token: strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)), user: u, view: view, ring: ring}
	t.until = time.Now().Add(uploadTime)
	if view != 0 {
		t.until = time.Now().Add(viewTime)
	}
	d.mu.Lock()
	d.tickets[t.token] = t
	d.mu.Unlock()
	return t
}

// revoke closes an address. An upload that has begun may finish.
func (d *pasteDesk) revoke(t *ticket) {
	d.mu.Lock()
	if t != nil && !t.busy {
		delete(d.tickets, t.token)
	}
	d.mu.Unlock()
}

// state reports the progress of an upload.
func (d *pasteDesk) state(t *ticket) (busy, open bool, done *store.Paste) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return t.busy, d.tickets[t.token] == t && (t.busy || time.Now().Before(t.until)), t.done
}

// find returns the open ticket of a token, and refuses an address that keeps
// guessing for a quarter of an hour.
func (d *pasteDesk) find(token, ip string) *ticket {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	old := slices.DeleteFunc(d.misses[ip], func(t time.Time) bool { return now.Sub(t) > 15*time.Minute })
	if len(old) == 0 {
		delete(d.misses, ip)
	} else {
		d.misses[ip] = old
	}
	if len(old) >= 20 {
		return nil
	}
	t := d.tickets[token]
	if t == nil || now.After(t.until) {
		if len(d.misses) < 10000 {
			d.misses[ip] = append(old, now)
		}
		return nil
	}
	return t
}

// sweep forgets the addresses that have expired, and stops the temporary web
// server when none is left.
func (d *pasteDesk) sweep() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, t := range d.tickets {
		if !t.busy && time.Now().After(t.until) {
			delete(d.tickets, k)
		}
	}
	if len(d.tickets) == 0 && d.temp != nil {
		d.stopTemp()
	}
}

func (d *pasteDesk) stopTemp() {
	d.temp()
	d.temp = nil
	log.Printf("PASTEBIN: temporary web server stopped")
}

// release closes the temporary web server because HTTPD needs its port.
func (d *pasteDesk) release() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.temp != nil {
		d.stopTemp()
	}
}

func (d *pasteDesk) serving() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.temp != nil
}

// ready makes sure that a web server answers the addresses. The text says
// why it cannot.
func (d *pasteDesk) ready() string {
	s := d.srv
	if _, err := os.Stat(pasteDir); err != nil {
		return "PASTEBIN is not available on this system"
	}
	if s.Cfg().DNSName == "" {
		return "PASTEBIN needs dns_name in the BBS configuration"
	}
	v := s.Service("HTTPD")
	if v.Running() {
		return ""
	}
	if !s.Cfg().PasteTempHTTP {
		return "PASTEBIN needs the web server (HTTPD), which is not running"
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.temp != nil {
		return ""
	}
	stop, err := s.webServers(v.Ports, http.HandlerFunc(s.pasteOnly))
	if err != nil {
		log.Printf("PASTEBIN: temp web: %v", err)
		return "PASTEBIN cannot start its web server: the web port is in use"
	}
	d.temp = stop
	log.Printf("PASTEBIN: temporary web server on port %d started", v.Ports[0])
	return ""
}

// url is the address that a user types into the browser.
func (s *Session) pasteURL(t *ticket) string {
	c := s.srv.Cfg()
	host := c.DNSName
	if isLocal(s.IP) {
		host = "127.0.0.1"
	}
	v := s.srv.Service("HTTPD")
	scheme, port, std := "http", v.Ports[0], 80
	if host != "127.0.0.1" && s.srv.trusted(host) {
		scheme, port, std = "https", v.Ports[1], 443
	}
	if port != std {
		host += ":" + strconv.Itoa(port)
	}
	return scheme + "://" + host + "/pb/" + t.token
}

const gonePaste = "This link has expired or does not exist. Ask the BBS for a new one."

func (s *Server) pasteOnly(w http.ResponseWriter, r *http.Request) {
	if !s.admit(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/pb/") {
		s.pasteWeb(w, r)
		return
	}
	http.NotFound(w, r)
}

// pasteWeb answers everything below /pb/.
func (s *Server) pasteWeb(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	token := strings.TrimPrefix(r.URL.Path, "/pb/")
	switch token {
	case "_/upload.css", "_/upload.js":
		name := strings.TrimPrefix(token, "_/")
		h.Set("Content-Type", map[string]string{"upload.css": "text/css; charset=utf-8", "upload.js": "text/javascript; charset=utf-8"}[name])
		b, _ := assets.ReadFile("assets/" + name)
		w.Write(b)
		return
	}
	t := s.pastes.find(token, s.clientIP(r))
	switch {
	case t == nil:
		http.Error(w, gonePaste, http.StatusNotFound)
	case t.view != 0 && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.sendPaste(w, r, t.view)
	case t.view == 0 && r.Method == http.MethodGet:
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src blob:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Type", "text/html; charset=utf-8")
		uploadPage.Execute(w, map[string]any{"BBS": s.Cfg().BBSName, "Max": pasteMax, "MB": pasteMB})
	case t.view == 0 && r.Method == http.MethodPost:
		s.receivePaste(w, r, t)
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// sendPaste delivers a file to the browser. Only pictures and plain text are
// shown there: a file of another kind could act on the pages of the BBS.
func (s *Server) sendPaste(w http.ResponseWriter, r *http.Request, id int64) {
	p, err := s.DB.Paste(id)
	if err != nil {
		http.Error(w, "This file no longer exists", http.StatusNotFound)
		return
	}
	f, err := os.Open(pastePath(id))
	if err != nil {
		s.lostPaste(p)
		http.Error(w, "This file no longer exists", http.StatusNotFound)
		return
	}
	defer f.Close()
	h := w.Header()
	kind, mime := "attachment", "application/octet-stream"
	if shown(p.Mime) {
		kind, mime = "inline", p.Mime
	}
	plain := strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, p.Name)
	h.Set("Content-Type", mime)
	h.Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, kind, plain, percent(p.Name)))
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; style-src 'unsafe-inline'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", p.Created.In(time.UTC), f)
}

// percent encodes a name for a header (RFC 5987).
func percent(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$&+-.^_`|~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// shown tells whether the browser displays a type.
func shown(mime string) bool {
	return slices.Contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp", "text/plain; charset=utf-8"}, mime)
}

// receivePaste takes one file.
func (s *Server) receivePaste(w http.ResponseWriter, r *http.Request, t *ticket) {
	refuse := func(code int, text string) { http.Error(w, text, code) }
	if r.Header.Get("Content-Type") != "application/octet-stream" {
		refuse(http.StatusUnsupportedMediaType, "Send the file as application/octet-stream")
		return
	}
	if !sameOrigin(r) {
		refuse(http.StatusForbidden, "Cross-site upload refused")
		return
	}
	if r.ContentLength > pasteMax {
		refuse(http.StatusRequestEntityTooLarge, fmt.Sprintf("The file is too big: at most %d MB", pasteMB))
		return
	}
	if r.ContentLength == 0 {
		refuse(http.StatusBadRequest, "The file is empty")
		return
	}
	d := s.pastes
	d.mu.Lock()
	uploads, mine := 0, false
	for _, o := range d.tickets {
		if o.busy {
			uploads++
			mine = mine || o.user.ID == t.user.ID
		}
	}
	switch {
	case t.busy || mine:
		d.mu.Unlock()
		refuse(http.StatusConflict, "Another file of yours is still arriving; wait until it has")
		return
	case uploads >= 8:
		d.mu.Unlock()
		refuse(http.StatusServiceUnavailable, "The BBS is busy with other uploads; try again shortly")
		return
	}
	t.busy = true
	d.mu.Unlock()
	t.ring()
	defer func() {
		d.mu.Lock()
		t.busy = false
		d.mu.Unlock()
		t.ring()
	}()

	if l, err := s.DB.Pastes(t.user.ID); err != nil || len(l) >= pasteFiles {
		refuse(http.StatusConflict, fmt.Sprintf("You already have %d files; delete one on PASTEBIN first", pasteFiles))
		return
	}
	p, err := s.storePaste(r, t.user)
	if err != nil {
		var limit *http.MaxBytesError
		switch {
		case errors.As(err, &limit):
			refuse(http.StatusRequestEntityTooLarge, fmt.Sprintf("The file is too big: at most %d MB", pasteMB))
		case errors.Is(err, errEmpty):
			refuse(http.StatusBadRequest, "The file is empty")
		case errors.Is(err, errPartial):
			refuse(http.StatusBadRequest, "The upload did not complete; try again")
		default:
			log.Printf("PASTEBIN: commit failed: %v", err)
			refuse(http.StatusInternalServerError, "The file could not be stored")
		}
		return
	}
	d.mu.Lock()
	t.done = p
	delete(d.tickets, t.token)
	d.mu.Unlock()
	log.Print(pasteLog(t.user.Name, "uploaded", p))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	fmt.Fprintf(w, `{"link":%q,"filename":%s,"size":%d}`+"\n", p.Link, jsonText(p.Name), p.Size)
}

var errEmpty, errPartial = errors.New("empty file"), errors.New("incomplete upload")

func (s *Server) storePaste(r *http.Request, u *store.User) (*store.Paste, error) {
	p := &store.Paste{UserID: u.ID, User: u.Name, Name: cleanName(header(r, "X-Paste-Filename")),
		Description: cleanDescription(header(r, "X-Paste-Description")), Keep: store.B(u.IsMod())}
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(9e9))
		if err != nil {
			return nil, err
		}
		p.ID = n.Int64() + 1e9
		if _, err := os.Stat(pastePath(p.ID)); err != nil {
			break
		}
	}
	tmp := pastePath(p.ID) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), http.MaxBytesReader(nil, r.Body, pasteMax))
	var limit *http.MaxBytesError
	switch {
	case errors.As(err, &limit):
		return nil, err
	case err != nil || r.ContentLength > 0 && n != r.ContentLength:
		return nil, errPartial
	case n == 0:
		return nil, errEmpty
	}
	head := make([]byte, 512)
	k, _ := f.ReadAt(head, 0)
	p.Size, p.SHA256, p.Mime = n, hex.EncodeToString(sum.Sum(nil)), http.DetectContentType(head[:k])
	p.Link, p.Created = linkTo("paste", p.Name, p.ID), store.Now()
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, pastePath(p.ID)); err != nil {
		return nil, err
	}
	if err := s.DB.AddPaste(*p, s.clientIP(r)); err != nil {
		os.Remove(pastePath(p.ID))
		return nil, err
	}
	return p, nil
}

func cleanName(s string) string {
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	s = strings.Trim(strings.TrimSpace(s), ".")
	if s == "" {
		return "paste"
	}
	return tn3270.Cut(s, 100)
}

func cleanDescription(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r > 126 {
			return -1
		}
		return r
	}, s)
	return tn3270.Cut(strings.TrimSpace(s), pasteText)
}

func pasteLog(who, verb string, p *store.Paste) string {
	return fmt.Sprintf("PASTEBIN: %s %s %s (%s)", who, verb, tn3270.Ellipsis(ascii(p.Name), 40), size(p.Size))
}

// removePaste deletes a file and its record, and closes its addresses.
func (s *Server) removePaste(id int64) error {
	if err := s.DB.DeletePaste(id); err != nil {
		return err
	}
	s.closePaste(id)
	if err := os.Remove(pastePath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Server) closePaste(id int64) {
	s.pastes.mu.Lock()
	for k, t := range s.pastes.tickets {
		if t.view == id {
			delete(s.pastes.tickets, k)
		}
	}
	s.pastes.mu.Unlock()
}

// lostPaste drops the record of a file that someone, such as a virus
// scanner, has removed from the disk.
func (s *Server) lostPaste(p *store.Paste) bool {
	if _, err := os.Stat(pastePath(p.ID)); !errors.Is(err, os.ErrNotExist) || s.pastesNew {
		return false
	}
	log.Printf("PASTEBIN: file missing, removed from the list: %s", tn3270.Ellipsis(ascii(p.Name), 40))
	s.DB.DeletePaste(p.ID)
	return true
}

// openPastes creates the directory of the files at startup.
func (s *Server) openPastes() {
	l, err := s.DB.Pastes(0)
	if err != nil {
		log.Printf("PASTEBIN is not available: %v", err)
		return
	}
	if _, err := os.Stat(pasteDir); err != nil {
		if err := os.Mkdir(pasteDir, 0o700); err != nil {
			log.Printf("PASTEBIN is not available: %v", err)
			return
		}
		if s.pastesNew = len(l) > 0; s.pastesNew {
			log.Printf("PASTEBIN: ./%s is new, table lists %s", pasteDir, plural(len(l), "paste"))
		}
	}
	missing := 0
	for _, p := range l {
		if _, err := os.Stat(pastePath(p.ID)); err != nil {
			missing++
		}
	}
	if missing > 0 {
		log.Printf("PASTEBIN: %s without a file here", plural(missing, "paste"))
	}
}

// expirePastes deletes what has expired, and files without a record.
func (s *Server) expirePastes() {
	l, err := s.DB.Pastes(0)
	if err != nil {
		return
	}
	known := map[string]bool{}
	n := 0
	for i := range l {
		p := &l[i]
		if at := p.Expires(); at != 0 && at < store.Now() {
			if s.removePaste(p.ID) == nil {
				n++
				log.Printf("PASTEBIN: %s expired", tn3270.Ellipsis(ascii(p.Name), 40))
			}
			continue
		}
		known[filepath.Base(pastePath(p.ID))] = true
	}
	files, _ := os.ReadDir(pasteDir)
	stray := 0
	for _, f := range files {
		base := strings.TrimSuffix(strings.TrimSuffix(f.Name(), ".tmp"), ".bin")
		if _, err := strconv.ParseInt(base, 10, 64); err != nil || known[f.Name()] {
			continue
		}
		if i, err := f.Info(); err == nil && time.Since(i.ModTime()) > time.Hour && os.Remove(filepath.Join(pasteDir, f.Name())) == nil {
			stray++
		}
	}
	if stray > 0 {
		log.Printf("PASTEBIN: %s without a record deleted", plural(stray, "file"))
	}
}

// pastebin is the PASTEBIN screen: a web address for one upload, and the
// list of the user's files.
func (s *Session) pastebin() {
	d := s.srv.pastes
	if msg := d.ready(); msg != "" {
		s.menu.msg = msg
		return
	}
	u := s.User()
	msg, bad := "", false
	var got *store.Paste
	var t *ticket
	defer func() { d.revoke(t) }()
	renew := func() {
		d.revoke(t)
		t, got = nil, nil
		if l, _ := s.srv.DB.Pastes(u.ID); len(l) >= pasteFiles {
			return
		}
		if m := d.ready(); m != "" {
			msg, bad = m, true
			return
		}
		t = d.issue(u, 0, s.ring)
	}
	renew()
	cancelled := false
	tab := &table{first: 9, keep: 3, height: 2, sel: green, every: 5 * time.Second, wake: s.wake()}
	for !s.leave {
		s.at("pastebin")
		l, err := s.srv.DB.Pastes(u.ID)
		if err != nil {
			s.menu.msg = "Your files could not be listed"
			return
		}
		l = slices.DeleteFunc(l, func(p store.Paste) bool { return s.srv.lostPaste(&p) })
		busy, open := false, false
		if t != nil {
			var done *store.Paste
			if busy, open, done = d.state(t); done != nil {
				got, t = done, nil
				s.setClip(got.Link)
				msg, bad = "File received; its link is copied - F22 pastes it in chat or the editor", false
			}
		}
		tab.n = len(l)
		tab.draw = func(p *Panel, _, _ int) {
			p.Text(0, 37, white, "PASTEBIN").Text(0, 66, turquoise, fmt.Sprintf("%d of %d files", len(l), pasteFiles))
			p.Text(2, 1, green, fmt.Sprintf("Share a picture, a document or any other file of up to %d MB.", pasteMB))
			status, c := "NO UPLOAD URL - F5 for one", yellow
			switch {
			case got != nil:
				status, c = fmt.Sprintf("RECEIVED %s (%s)", tn3270.Ellipsis(ascii(got.Name), 45), size(got.Size)), green
				p.Text(6, 1, green, "Link:").Text(6, 9, turquoise, got.Link)
				if s.clip() == got.Link {
					p.Text(6, 10+len(got.Link), green, "(copied - F22 pastes it)")
				}
			case busy:
				status = "RECEIVING FILE..."
			case open:
				p.Text(2, 1, green, fmt.Sprintf("Open this URL in a web browser to upload a file of up to %d MB (until %s):", pasteMB, s.clock24(t.until)))
				p.Text(3, 1, white, s.pasteURL(t))
				status = "WAITING FOR UPLOAD"
			case cancelled:
				status = "URL CANCELLED - F5 for a new upload URL"
			case t != nil:
				status, c = "URL EXPIRED - F5 for a new upload URL", red
			case len(l) >= pasteFiles:
				status, c = fmt.Sprintf("LIMIT OF %d FILES REACHED - delete one first", pasteFiles), red
			}
			p.Text(5, 1, green, "Status:").Text(5, 9, c, status)
			p.Text(8, 1, blue, "S File                                Size  Uploaded    Expires")
			if len(l) == 0 {
				p.Text(9, 3, white, "You have no files yet.")
			}
			if msg != "" {
				c := green
				if bad {
					c = red
				}
				p.Text(-3, 1, c, msg)
			}
			if len(l) > 0 {
				p.Text(-2, 1, green, "S: D=Delete C=Copy link V=View. Type over a description to change it. Enter")
			}
			keys(p, blue, "F1=Help F3=Return F5=NewURL F7=Up F8=Down F12=CancelURL F22=CopyLink")
		}
		tab.row = func(p *Panel, row, i int) {
			f := l[i]
			p.Text(row, 3, turquoise, fmt.Sprintf("%-30s %9s  %-10s  %-10s", tn3270.Ellipsis(ascii(f.Name), 29), size(f.Size), s.date(f.Created), s.expiry(&f)))
			input(p, "d"+strconv.Itoa(i), row+1, 4, pasteText, f.Description, white)
		}
		r, marks, under := s.table(tab)
		if r.Key == tn3270.KeyNone {
			continue
		}
		msg, bad = "", false
		switch r.Key {
		case tn3270.F1:
			s.helpPage("PASTEBIN HELP", pastebinHelp...)
		case tn3270.F3:
			return
		case tn3270.F5:
			cancelled = false
			renew()
		case tn3270.F12:
			if t != nil {
				d.revoke(t)
				cancelled = true
			}
		case tn3270.F22:
			switch {
			case under >= 0:
				msg = s.copyLink("paste", l[under].Name, l[under].ID)
			case got != nil:
				msg = s.copyLink("paste", got.Name, got.ID)
			default:
				msg, bad = "Put the cursor on a file and press F22", true
			}
		case tn3270.KeyEnter:
			msg, bad = s.describePastes(l, r)
			if len(marks) == 0 {
				break
			}
			f := &l[marks[0].i]
			switch marks[0].ch {
			case "C":
				msg, bad = s.copyLink("paste", f.Name, f.ID), false
			case "V":
				s.pasteView(f)
			case "D":
				msg = fmt.Sprintf("Delete %s? F11=Delete, any other key keeps it", tn3270.Ellipsis(ascii(f.Name), 34))
				bad = true
				p := s.frozen(tab)
				msg, bad = "File kept", false
				if s.Show(p).Key == tn3270.F11 {
					msg, bad = s.deletePaste(f)
				}
			default:
				msg, bad = "Unknown selection "+marks[0].ch+" - use D, C or V", true
			}
		}
	}
}

// describePastes stores the descriptions that were typed over.
func (s *Session) describePastes(l []store.Paste, r Response) (string, bool) {
	n := 0
	for i, f := range l {
		v, ok := r.Values["d"+strconv.Itoa(i)]
		if v = cleanDescription(v); !ok || v == f.Description {
			continue
		}
		if s.srv.DB.DescribePaste(s.User().ID, f.ID, v) != nil {
			return "A description could not be saved", true
		}
		n++
	}
	switch n {
	case 0:
		return "", false
	case 1:
		return "Description saved", false
	}
	return fmt.Sprintf("%d descriptions saved", n), false
}

func (s *Session) deletePaste(f *store.Paste) (string, bool) {
	if err := s.srv.removePaste(f.ID); err != nil {
		return failed(err), true
	}
	log.Print(pasteLog(s.User().Name, "deleted", f))
	return "Deleted " + tn3270.Ellipsis(ascii(f.Name), 40), false
}

func (s *Session) date(t store.Time) string { return s.local(t).Format("2006-01-02") }

func (s *Session) clock24(t time.Time) string {
	return s.local(store.Time(t.Unix())).Format("15:04")
}

func (s *Session) expiry(f *store.Paste) string {
	if f.Expires() == 0 {
		return "Never"
	}
	return s.date(f.Expires())
}

// mayDelete tells whether the user may remove a shared file.
func (s *Session) mayDelete(f *store.Paste) bool {
	u := s.User()
	if u.ID == f.UserID || u.Admin.On() {
		return true
	}
	return u.IsMod() && !s.srv.adminOwns(f)
}

func (s *Server) adminOwns(f *store.Paste) bool {
	o, err := s.DB.UserByID(f.UserID)
	return err == nil && o.Admin.On()
}

// pasteView shows a shared file and a web address to open it.
func (s *Session) pasteView(f *store.Paste) {
	d, msg := s.srv.pastes, ""
	if s.srv.lostPaste(f) {
		s.menu.msg = "That file no longer exists"
		return
	}
	var t *ticket
	renew := func() {
		if msg = d.ready(); msg == "" {
			d.revoke(t)
			t = d.issue(s.User(), f.ID, func() {})
		}
	}
	renew()
	for sure := false; !s.leave; {
		s.at("paste_view")
		p := s.panel()
		p.Text(0, 1, green, "PASTE VIEW")
		about := f.Description
		if about == "" {
			about = "(none)"
		}
		for i, l := range [][2]string{{"File:", ascii(f.Name)}, {"Descr:", about}, {"Type:", f.Mime}, {"Size:", fmt.Sprintf("%s (%d bytes)", size(f.Size), f.Size)},
			{"Uploaded:", s.local(f.Created).Format("2006-01-02 15:04") + " by"}, {"Expires:", s.expiry(f)}} {
			p.Text(2+i, 1, green, l[0]).Text(2+i, 11, white, tn3270.Ellipsis(l[1], 66))
		}
		p.Text(6, 31, red, f.User)
		p.Text(8, 1, green, "Link:").Text(8, 11, turquoise, linkTo("paste", f.Name, f.ID))
		if t != nil {
			p.Text(10, 1, green, "Open this URL in a web browser (it is yours and works until "+s.clock24(t.until)+"):")
			p.Text(11, 1, white, s.pasteURL(t))
			if shown(f.Mime) {
				p.Text(14, 1, green, "Your browser shows this file.")
			} else {
				p.Text(14, 1, green, "Your browser downloads this file; open it from there.")
			}
		}
		k := "F1=Help F3=Return F5=NewURL F22=CopyLink"
		if s.mayDelete(f) {
			k += " F11=Delete"
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, k)
		r := s.Show(p)
		if sure {
			sure, msg = false, ""
			if r.Key == tn3270.F11 {
				if m, bad := s.deletePaste(f); bad {
					msg = m
				} else {
					return
				}
			}
			continue
		}
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.helpPage("PASTE VIEW HELP", pasteViewHelp...)
		case tn3270.F3:
			return
		case tn3270.F5:
			renew()
		case tn3270.F11:
			if s.mayDelete(f) {
				sure, msg = true, "Press F11 again to delete this file for everyone; any other key keeps it"
			}
		case tn3270.F22:
			msg = s.copyLink("paste", f.Name, f.ID)
		}
	}
}

// shortSize gives a size in four characters.
func shortSize(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%dB", n)
	}
	v := float64(n)
	for _, u := range "KMG" {
		if v /= 1024; v < 9.95 {
			return fmt.Sprintf("%.1f%c", v, u)
		} else if v < 999.5 {
			return fmt.Sprintf("%.0f%c", v, u)
		}
	}
	return "big"
}

// adminFiles lists the shared files of all users.
func (s *Session) adminFiles() {
	if _, err := os.Stat(pasteDir); err != nil {
		s.menu.msg = "Shared files are not available (PASTEBIN is off)"
		return
	}
	who, page, msg, note, help := "", 0, "", "", ""
	const letters = "Mark files: D=Delete E=Expire now A=Add 180 days R=Read description"
	for s.allowed(false) {
		s.at("admin_files")
		all, err := s.srv.DB.Pastes(0)
		if err != nil {
			msg = failed(err)
		}
		admin := s.User().Admin.On()
		l := all[:0:0]
		for _, f := range all {
			if at := f.Expires(); at != 0 && at < store.Now() || !strings.HasPrefix(strings.ToLower(f.User), strings.ToLower(who)) ||
				!admin && s.srv.adminOwns(&f) || s.srv.lostPaste(&f) {
				continue
			}
			l = append(l, f)
		}
		t := &table{n: len(l), first: 4, keep: 3, page: page, sel: turquoise, cursor: "who"}
		t.draw = func(p *Panel, at, count int) {
			head := "Files Management"
			if who != "" {
				head = "Files by '" + who + "'"
			}
			first, last, _ := pages(len(l), p.Rows-7, &page)
			p.Text(0, 1, yellow, fmt.Sprintf("Shown %d of %d", last-first, len(l)))
			p.Text(0, 31, red, head, reverse).Text(0, 61, white, fmt.Sprintf("Page %d/%d", at, count))
			p.Text(1, 1, blue, "Uploader:")
			input(p, "who", 1, 11, 8, who, turquoise)
			p.Text(2, 1, green, "S File             Description                    Size Upload  Expires User")
			rule(p, 3)
			if help == "" {
				p.Text(-3, 1, white, letters)
			} else {
				p.Text(-3, 1, white, help)
			}
			if msg != "" {
				p.Text(-2, 1, red, tn3270.Cut(msg, 78))
			} else {
				p.Text(-2, 1, green, tn3270.Cut(note, 78))
			}
			keys(p, blue, "F3=Return F5=Refresh F7=Up F8=Down F11=RevealURL ENTER=Search/Process")
		}
		t.row = func(p *Panel, row, i int) {
			f := l[i]
			c, e := white, s.day(f.Expires())
			if f.Expires() == 0 {
				c, e = green, "Never"
			}
			p.Text(row, 3, turquoise, tn3270.Ellipsis(ascii(f.Name), 16)).Text(row, 20, green, tn3270.Ellipsis(f.Description, 30)).
				Text(row, 51, green, fmt.Sprintf("%4s", shortSize(f.Size))).Text(row, 56, green, s.day(f.Created)).Text(row, 64, c, e).Text(row, 72, red, tn3270.Cut(f.User, 7))
		}
		r, marks, under := s.table(t)
		page, msg, note, help = t.page, "", "", ""
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F11:
			if under < 0 {
				msg = "Put the cursor on a file's row and press F11"
			} else if m := s.srv.pastes.ready(); m != "" {
				msg = "No URL could be made for this file right now"
			} else {
				k := s.srv.pastes.issue(s.User(), l[under].ID, func() {})
				help = fmt.Sprintf("URL of %s, valid until %s:", tn3270.Ellipsis(ascii(l[under].Name), 40), s.clock24(k.until))
				note = s.pasteURL(k)
			}
		case tn3270.KeyEnter:
			if v := field(r, "who"); !strings.EqualFold(v, who) {
				who, page = v, 0
				continue
			}
			msg, note = s.markedPastes(l, marks)
		}
	}
}

func (s *Session) markedPastes(l []store.Paste, marks []mark) (msg, note string) {
	reads := 0
	for _, m := range marks {
		if !strings.Contains("DEAR", m.ch) {
			return "Invalid selection '" + m.ch + "': use D, E, A or R", ""
		}
		if m.ch == "R" {
			reads++
		}
	}
	if reads > 1 {
		return "Mark only one file with R", ""
	}
	count := map[string]int{}
	var last error
	read, never, bad := "", 0, 0
	for _, m := range marks {
		f := &l[m.i]
		var err error
		switch m.ch {
		case "R":
			read = "Description: " + f.Description
			continue
		case "D":
			err = s.srv.removePaste(f.ID)
		case "E":
			if err = s.srv.DB.ExpirePaste(f.ID, store.Now()-1); err == nil {
				s.srv.closePaste(f.ID)
			}
		case "A":
			if f.Expires() == 0 {
				never++
				continue
			}
			err = s.srv.DB.ExpirePaste(f.ID, f.Expires()+store.PasteDays*86400)
		}
		if err != nil {
			bad++
			last = err
			continue
		}
		count[m.ch]++
		log.Print(pasteLog(s.User().Name, map[string]string{"D": "deleted", "E": "expired", "A": "extended"}[m.ch], f))
	}
	var parts []string
	for _, k := range [][2]string{{"D", "Deleted"}, {"E", "Expired"}, {"A", "Extended 180 days:"}} {
		if n := count[k[0]]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", k[1], n))
		}
	}
	if never > 0 {
		parts = append(parts, fmt.Sprintf("%d never expire (A skipped)", never))
	}
	if read != "" {
		parts = append(parts, read)
	}
	if bad > 0 {
		return strings.Join(append(parts, fmt.Sprintf("%d failed: %s", bad, failed(last))), "; "), ""
	}
	return "", strings.Join(parts, "; ")
}

// header reads a header that carries percent-encoded text.
func header(r *http.Request, name string) string {
	v, err := url.PathUnescape(r.Header.Get(name))
	if err != nil {
		return ""
	}
	return strings.ToValidUTF8(v, "")
}
