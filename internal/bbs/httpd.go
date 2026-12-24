package bbs

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
)

//go:embed assets
var assets embed.FS

var uploadPage = template.Must(template.ParseFS(assets, "assets/upload.html"))

// webState holds the logons of the web interface. They last until the BBS or
// the browser is closed, or a day without use.
type webState struct {
	mu       sync.Mutex
	sessions map[string]*webSession
	checked  time.Time // when the certificate was last examined
	valid    bool

	terminals map[string]int // open web terminals by address
}

type webSession struct {
	user int64
	used time.Time
}

func newWebState() *webState {
	return &webState{sessions: map[string]*webSession{}, terminals: map[string]int{}}
}

const (
	webCookie  = "forum3270-session"
	webTime    = 24 * time.Hour
	perPage    = 20
	webDay     = "Jan 02, 2006 3:04 PM"
	webPrivate = 100 // sessions of one user
)

func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// clientIP is the address of the browser. The header of a reverse proxy
// counts only when the configuration names that proxy.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	trusted := func(a netip.Addr) bool {
		return slices.ContainsFunc(s.Cfg().TrustedProxies, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	a = a.Unmap()
	if !trusted(a) {
		return a.String()
	}
	// The proxy nearest to this host wrote the last entry.
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for _, h := range slices.Backward(hops) {
		n, err := netip.ParseAddr(strings.TrimSpace(h))
		if err != nil {
			break
		}
		if a = n.Unmap(); !trusted(a) {
			break
		}
	}
	return a.String()
}

// admit turns banned addresses away and sets what every answer carries.
func (s *Server) admit(w http.ResponseWriter, r *http.Request) bool {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	if ip := s.clientIP(r); s.Wall.Banned(ip) {
		s.Wall.Failed(ip, "HTTP", "Dropped by Firewall", true)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return false
	}
	s.Service("HTTPD").used()
	return true
}

// sameOrigin refuses requests that a page of another site has caused.
func sameOrigin(r *http.Request) bool {
	return http.NewCrossOriginProtection().Check(r) == nil
}

func (s *Server) openHTTP(ports []int) (func(), error) {
	s.pastes.release()
	stop, err := s.webServers(ports, s.router())
	if err != nil {
		return nil, err
	}
	log.Printf("Starting HTTP server on port %d", ports[0])
	return stop, nil
}

// webServers listens on the plain port and, with a certificate, on the
// HTTPS port.
func (s *Server) webServers(ports []int, h http.Handler) (func(), error) {
	v := s.Service("HTTPD")
	var mu sync.Mutex
	open := map[net.Conn]bool{}
	state := func(c net.Conn, st http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch st {
		case http.StateNew:
			open[c] = true
			v.Conns.Add(1)
		case http.StateClosed, http.StateHijacked:
			if open[c] {
				delete(open, c)
				v.Conns.Add(-1)
			}
		}
	}
	var servers []*http.Server
	stop := func() {
		for _, x := range servers {
			x.Close()
		}
	}
	start := func(port int, t *tls.Config) error {
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			return portError(port, err)
		}
		if t != nil {
			l = tls.NewListener(l, t)
		}
		x := &http.Server{Handler: h, ConnState: state, ErrorLog: log.New(io.Discard, "", 0), ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 10 * time.Minute, WriteTimeout: 10 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
		servers = append(servers, x)
		go x.Serve(l)
		return nil
	}
	if err := start(ports[0], nil); err != nil {
		return nil, err
	}
	if s.Cfg().TLSCert == "" {
		return stop, nil
	}
	t, err := s.certificate()
	if err == nil {
		err = start(ports[1], t)
	}
	if err != nil {
		log.Printf("HTTPS server not started: %v", err)
	} else {
		log.Printf("Starting HTTPS server on port %d", ports[1])
	}
	return stop, nil
}

// trusted tells whether browsers accept the certificate for a name. It is
// examined at most once an hour.
func (s *Server) trusted(host string) bool {
	w := s.web
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.checked) < time.Hour {
		return w.valid
	}
	w.checked, w.valid = time.Now(), false
	t, err := s.certificate()
	if err != nil {
		return false
	}
	var leaf *x509.Certificate
	pool := x509.NewCertPool()
	for i, der := range t.Certificates[0].Certificate {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return false
		}
		if i == 0 {
			leaf = c
		} else {
			pool.AddCert(c)
		}
	}
	if _, err = leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: pool}); err != nil {
		log.Printf("PASTEBIN: TLS cert not valid for %s: %v; using http", host, err)
		return false
	}
	w.valid = true
	return true
}

func (s *Server) router() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/conferences", http.StatusSeeOther) })
	m.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { s.page(w, "login", nil, nil) })
	m.HandleFunc("POST /login", s.webLogin)
	m.HandleFunc("GET /logout", s.webLogout)
	m.Handle("GET /static/css/", http.StripPrefix("/static/", plainFiles(http.FileServer(http.Dir("static")))))
	m.HandleFunc("/pb/", s.pasteWeb)
	m.HandleFunc("GET /web3270", s.webTerminal)
	m.HandleFunc("GET /web3270/{file}", s.webTerminalFile)
	m.HandleFunc("GET /web3270/ws", s.webTerminalLine)

	type handler = func(w http.ResponseWriter, r *http.Request, u *store.User)
	user := func(pattern string, h handler) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			u := s.webUser(r)
			if u == nil {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			h(w, r, u)
		})
	}
	admin := func(pattern string, h handler) {
		user(pattern, func(w http.ResponseWriter, r *http.Request, u *store.User) {
			if !u.Admin.On() {
				http.Error(w, "Unauthorized: Admin access required", http.StatusForbidden)
				return
			}
			h(w, r, u)
		})
	}
	user("GET /conferences", s.webConferences)
	user("GET /conferences/{name}/topics", s.webTopics)
	user("GET /topics/{id}", s.webTopic)
	user("GET /notes", s.webNotes)
	user("GET /notes/new", func(w http.ResponseWriter, r *http.Request, u *store.User) { s.page(w, "note_new", u, nil) })
	user("POST /notes/new", s.webSaveNote)
	user("GET /notes/{id}", func(w http.ResponseWriter, r *http.Request, u *store.User) { s.webNote(w, r, u, "note_view") })
	user("GET /notes/{id}/edit", func(w http.ResponseWriter, r *http.Request, u *store.User) { s.webNote(w, r, u, "note_edit") })
	user("POST /notes/{id}/edit", s.webSaveNote)
	user("POST /notes/{id}/delete", func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if err := s.DB.DeleteNote(u.ID, pathID(r)); err != nil {
			http.Error(w, "Error deleting note", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "/notes", http.StatusSeeOther)
	})
	admin("GET /admin/system", s.webSystem)
	admin("POST /admin/system/control", s.webControl)
	admin("GET /admin/topics", s.webAdminTopics)
	admin("GET /admin/topics/new", func(w http.ResponseWriter, r *http.Request, u *store.User) { s.page(w, "admin_topic_new", u, nil) })
	admin("POST /admin/topics/new", s.webNewTopic)
	admin("GET /admin/topics/{id}", s.webAdminTopic)
	admin("GET /admin/topics/{id}/edit", func(w http.ResponseWriter, r *http.Request, u *store.User) { s.webEditTopic(w, r, u) })
	admin("POST /admin/topics/{id}/edit", s.webEditTopic)
	admin("POST /admin/topics/{id}/delete", func(w http.ResponseWriter, r *http.Request, u *store.User) {
		if err := s.DB.DeleteTopic(pathID(r)); err != nil {
			http.Error(w, "Error deleting topic", http.StatusInternalServerError)
			return
		}
		log.Printf("TOPIC %d DELETED BY %s (web)", pathID(r), u.Name)
		http.Redirect(w, r, "/admin/topics", http.StatusSeeOther)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if e := recover(); e != nil {
				log.Printf("panic in HTTPD: %v", e)
			}
		}()
		if !s.admit(w, r) {
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/pb/") {
			if !sameOrigin(r) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		m.ServeHTTP(w, r)
	})
}

// plainFiles serves files but no lists of directories.
func plainFiles(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func pathID(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n
}

// webUser finds the user of a session cookie.
func (s *Server) webUser(r *http.Request) *store.User {
	c, err := r.Cookie(webCookie)
	if err != nil {
		return nil
	}
	s.web.mu.Lock()
	ss := s.web.sessions[c.Value]
	if ss != nil && time.Since(ss.used) > webTime {
		delete(s.web.sessions, c.Value)
		ss = nil
	}
	var id int64
	if ss != nil {
		ss.used = time.Now()
		id = ss.user
	}
	s.web.mu.Unlock()
	if ss == nil {
		return nil
	}
	u, err := s.DB.UserByID(id)
	if err != nil || u.Closed.On() {
		return nil
	}
	return u
}

func (s *Server) webLogin(w http.ResponseWriter, r *http.Request) {
	refuse := func(code int, text string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
		s.page(w, "login", nil, map[string]any{"Error": text})
	}
	if s.stopping.Load() {
		refuse(http.StatusServiceUnavailable, s.stopText)
		return
	}
	id, err := s.Login(strings.TrimSpace(r.PostFormValue("username")), r.PostFormValue("password"), s.clientIP(r), "HTTP")
	if err != nil {
		refuse(http.StatusUnauthorized, err.Error())
		return
	}
	token := rand.Text()
	s.web.mu.Lock()
	n := 0
	for k, ss := range s.web.sessions {
		if time.Since(ss.used) > webTime {
			delete(s.web.sessions, k)
		} else if ss.user == id {
			n++
		}
	}
	if n < webPrivate {
		s.web.sessions[token] = &webSession{user: id, used: time.Now()}
	}
	s.web.mu.Unlock()
	if n >= webPrivate {
		refuse(http.StatusTooManyRequests, "Could not start a session, please try again")
		return
	}
	s.DB.LogActivity(id, "http_login", s.clientIP(r), 0)
	http.SetCookie(w, &http.Cookie{Name: webCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil})
	http.Redirect(w, r, "/conferences", http.StatusSeeOther)
}

func (s *Server) webLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(webCookie); err == nil {
		s.web.mu.Lock()
		delete(s.web.sessions, c.Value)
		s.web.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: webCookie, Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// The templates in templates/ use the names of these fields.
type (
	webUserData struct {
		Username string
		IsAdmin  bool
	}
	webConference struct {
		Name, Description, LatestTopicTitle, LatestTopicDate string
		TopicsCount                                          int64
		AdminOnly, ModeratorOnly                             bool
	}
	webTopicData struct {
		ID                              int64
		Title, Username, ConferenceName string
		CreatedAt                       time.Time
		PostCount, ViewCount, Likes     int64
	}
	webPost struct {
		ID                int64
		Username, Content string
		CreatedAt         time.Time
		Likes, Dislikes   int
	}
	webNoteData struct {
		ID               int64
		Subject, Content string
		UpdatedAt        time.Time
	}
)

func topicData(u *store.User, t *store.Topic) webTopicData {
	return webTopicData{t.ID, t.Title, t.Author, t.ConfName, t.Created.In(u.Location()), t.Posts, t.Views, t.Likes}
}

func noteData(u *store.User, n *store.Note) webNoteData {
	return webNoteData{n.ID, n.Subject, n.Content, n.Updated.In(u.Location())}
}

var webFuncs = template.FuncMap{
	"formatTime": func(t time.Time) string { return t.Format(webDay) },
	"subtract":   func(a, b int) int { return a - b },
	"add":        func(a, b int) int { return a + b },
	"sequence": func(n int) []int {
		return slices.Collect(func(yield func(int) bool) {
			for i := 0; i < n && yield(i); i++ {
			}
		})
	},
	"split":     strings.Split,
	"timeSince": func(t time.Time) string { return fmt.Sprintf("%03dm", int(time.Since(t).Minutes())) },
}

// page renders one of the templates in the layout.
func (s *Server) page(w http.ResponseWriter, name string, u *store.User, data map[string]any) {
	t, err := template.New("layout").Funcs(webFuncs).ParseFiles("templates/layout.html", "templates/"+name+".html")
	if err != nil {
		log.Printf("Template error: %v", err)
		http.Error(w, "Template error", http.StatusInternalServerError)
		return
	}
	all := map[string]any{"BBSName": s.Cfg().BBSName, "CurrentYear": time.Now().Year(), "User": nil, "Error": "", "Success": ""}
	if u != nil {
		all["User"] = webUserData{u.Name, u.Admin.On()}
	}
	for k, v := range data {
		all[k] = v
	}
	var b strings.Builder
	if err := t.ExecuteTemplate(&b, "layout", all); err != nil {
		log.Printf("Template execution error: %v", err)
		http.Error(w, "Template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, b.String())
}

// paged cuts one page out of a list and describes it for the templates.
func paged[T any](r *http.Request, l []T) ([]T, map[string]any) {
	at, _ := strconv.Atoi(r.URL.Query().Get("page"))
	at--
	first, last, count := pages(len(l), perPage, &at)
	return l[first:last], map[string]any{"CurrentPage": at + 1, "TotalPages": count}
}

func (s *Server) webConferences(w http.ResponseWriter, r *http.Request, u *store.User) {
	l, err := s.DB.Conferences(u)
	if err != nil {
		http.Error(w, "Error retrieving conferences", http.StatusInternalServerError)
		return
	}
	by, order := r.URL.Query().Get("sort"), r.URL.Query().Get("order")
	if !slices.Contains([]string{"latest_topic", "latest_post", "topics_count", "name"}, by) {
		by = "latest_topic"
	}
	if order != "asc" && order != "desc" {
		order = map[bool]string{true: "asc", false: "desc"}[by == "name"]
	}
	topics, _ := s.DB.Topics(u, 0, "")
	made := map[int64]store.Time{}
	for _, t := range topics {
		made[t.Conf] = max(made[t.Conf], t.Created)
	}
	slices.SortStableFunc(l, func(a, b store.Conference) int {
		n := 0
		switch by {
		case "name":
			n = byText(a.Name, b.Name)
		case "topics_count":
			n = int(a.Topics - b.Topics)
		case "latest_post":
			n = int(a.LatestTime - b.LatestTime)
		default:
			n = int(made[a.ID] - made[b.ID])
		}
		if order == "desc" {
			n = -n
		}
		return n
	})
	var out []webConference
	for _, c := range l {
		x := webConference{Name: c.Name, Description: c.Description, LatestTopicTitle: "No topics", TopicsCount: c.Topics, AdminOnly: c.AdminOnly.On(), ModeratorOnly: c.ModOnly.On()}
		if c.Topics > 0 {
			x.LatestTopicTitle, x.LatestTopicDate = c.Latest, made[c.ID].In(u.Location()).Format(webDay)
		}
		out = append(out, x)
	}
	s.page(w, "conferences_list", u, map[string]any{"Conferences": out, "SortBy": by, "SortOrder": order})
}

func (s *Server) webTopics(w http.ResponseWriter, r *http.Request, u *store.User) {
	all, _ := s.DB.AllConferences(u.ID)
	i := slices.IndexFunc(all, func(c store.Conference) bool { return strings.EqualFold(c.Name, r.PathValue("name")) })
	switch {
	case i < 0:
		http.Error(w, "Conference not found", http.StatusNotFound)
		return
	case !all[i].Allows(u):
		http.Error(w, "Access denied", http.StatusForbidden)
		return
	}
	l, err := s.DB.Topics(u, all[i].ID, "")
	if err != nil {
		http.Error(w, "Error retrieving topics", http.StatusInternalServerError)
		return
	}
	part, data := paged(r, l)
	data["Topics"] = topicList(u, part)
	data["ConferenceName"], data["ConferenceDescription"] = all[i].Name, all[i].Description
	s.page(w, "conference_topics", u, data)
}

func topicList(u *store.User, l []store.Topic) (out []webTopicData) {
	for i := range l {
		out = append(out, topicData(u, &l[i]))
	}
	return out
}

func (s *Server) webPosts(u *store.User, r *http.Request, t *store.Topic) (map[string]any, error) {
	l, err := s.DB.Posts(t.ID)
	if err != nil {
		return nil, err
	}
	part, data := paged(r, l)
	likes := s.DB.Reactions(t.ID)
	var out []webPost
	for _, p := range part {
		k := likes[p.ID]
		out = append(out, webPost{p.ID, p.Author, store.StripTags(p.Content), p.Created.In(u.Location()), k[0], k[1]})
	}
	if len(part) > 0 {
		if err := s.DB.MarkTopicRead(u.ID, t.ID, part[len(part)-1].ID); err != nil {
			log.Printf("ERROR marking topic %d as read: %v", t.ID, err)
		}
	}
	data["Posts"], data["Topic"] = out, topicData(u, t)
	return data, nil
}

func (s *Server) webTopic(w http.ResponseWriter, r *http.Request, u *store.User) {
	t, err := s.DB.Topic(u, pathID(r))
	if err != nil {
		http.Error(w, "Topic not found", http.StatusNotFound)
		return
	}
	data, err := s.webPosts(u, r, t)
	if err != nil {
		http.Error(w, "Error retrieving posts", http.StatusInternalServerError)
		return
	}
	s.DB.Viewed(t.ID)
	s.page(w, "topic_view", u, data)
}

func (s *Server) webNotes(w http.ResponseWriter, r *http.Request, u *store.User) {
	l, err := s.DB.Notes(u.ID, "")
	if err != nil {
		http.Error(w, "Error retrieving notes", http.StatusInternalServerError)
		return
	}
	part, data := paged(r, l)
	var out []webNoteData
	for i := range part {
		out = append(out, noteData(u, &part[i]))
	}
	data["Notes"] = out
	s.page(w, "notes_list", u, data)
}

func (s *Server) webNote(w http.ResponseWriter, r *http.Request, u *store.User, page string) {
	n, err := s.DB.Note(u.ID, pathID(r))
	if err != nil {
		http.Error(w, "Note not found", http.StatusNotFound)
		return
	}
	s.page(w, page, u, map[string]any{"Note": noteData(u, n)})
}

func (s *Server) webSaveNote(w http.ResponseWriter, r *http.Request, u *store.User) {
	n, page := &store.Note{UserID: u.ID}, "note_new"
	if id := pathID(r); id != 0 {
		var err error
		if n, err = s.DB.Note(u.ID, id); err != nil {
			http.Error(w, "Note not found", http.StatusNotFound)
			return
		}
		page = "note_edit"
	}
	n.Subject = strings.TrimSpace(r.PostFormValue("subject"))
	n.Content = strings.ReplaceAll(strings.ReplaceAll(r.PostFormValue("content"), "\r\n", "\n"), "\r", "\n")
	err := error(nil)
	if n.Subject == "" {
		err = errors.New("Subject cannot be empty")
	} else {
		n.ID, err = s.DB.SaveNote(*n)
	}
	if err != nil {
		s.page(w, page, u, map[string]any{"Note": noteData(u, n), "Error": err.Error()})
		return
	}
	if page == "note_new" {
		http.Redirect(w, r, "/notes", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/notes/%d", n.ID), http.StatusSeeOther)
}

func (s *Server) webAdminTopics(w http.ResponseWriter, r *http.Request, u *store.User) {
	l, err := s.DB.Topics(u, 0, "")
	if err != nil {
		http.Error(w, "Error retrieving topics", http.StatusInternalServerError)
		return
	}
	part, data := paged(r, l)
	data["Topics"] = topicList(u, part)
	s.page(w, "admin_topics_list", u, data)
}

func (s *Server) webAdminTopic(w http.ResponseWriter, r *http.Request, u *store.User) {
	t, err := s.DB.Topic(u, pathID(r))
	if err != nil {
		http.Error(w, "Topic not found", http.StatusNotFound)
		return
	}
	data, err := s.webPosts(u, r, t)
	if err != nil {
		http.Error(w, "Error retrieving posts", http.StatusInternalServerError)
		return
	}
	s.page(w, "admin_topic_view", u, data)
}

// webNewTopic makes a topic in General. The page asks only for a title, so
// the title is also the first post.
func (s *Server) webNewTopic(w http.ResponseWriter, r *http.Request, u *store.User) {
	name := strings.TrimSpace(r.PostFormValue("title"))
	err := error(nil)
	if name == "" {
		err = errors.New("Title cannot be empty")
	} else {
		l, _ := s.DB.Conferences(u)
		i := max(0, slices.IndexFunc(l, func(c store.Conference) bool { return strings.EqualFold(c.Name, "General") }))
		if len(l) == 0 {
			err = errors.New("There is no conference")
		} else {
			_, err = s.newTopic(u, l[i].ID, name, name)
		}
	}
	if err != nil {
		s.page(w, "admin_topic_new", u, map[string]any{"Error": err.Error(), "Topic": webTopicData{Title: name}})
		return
	}
	http.Redirect(w, r, "/admin/topics", http.StatusSeeOther)
}

func (s *Server) webEditTopic(w http.ResponseWriter, r *http.Request, u *store.User) {
	t, err := s.DB.Topic(u, pathID(r))
	if err != nil {
		http.Error(w, "Topic not found", http.StatusNotFound)
		return
	}
	data := map[string]any{"Topic": topicData(u, t)}
	if r.Method == http.MethodPost {
		name := strings.TrimSpace(r.PostFormValue("title"))
		if posts, err := s.DB.Posts(t.ID); name == "" {
			data["Error"] = "Title cannot be empty"
		} else if err == nil && len(posts) > 0 {
			err = s.DB.EditTopic(t.ID, t.Conf, name, posts[0].Content)
			if err == nil {
				http.Redirect(w, r, fmt.Sprintf("/admin/topics/%d", t.ID), http.StatusSeeOther)
				return
			}
			data["Error"] = failed(err)
		}
	}
	s.page(w, "admin_topic_edit", u, data)
}

// The services that the administrator's page controls.
var webServices = []string{"HTTPD", "FTPD", "TN3270D", "TN3270TS", "PROX3270"}

func (s *Server) webSystem(w http.ResponseWriter, r *http.Request, u *store.User) {
	type metrics struct{ Success, Failures, LastAct, Connected string }
	type active struct {
		Username, ActivityType string
		LastActivity           time.Time
		LastLogin              struct {
			Time  time.Time
			Valid bool
		}
		PostsCount, TopicsCount, LoginsCount int
	}
	state, each := map[string]string{}, map[string]metrics{}
	for _, name := range webServices {
		v := s.Service(name)
		state[name] = v.State()
		m := metrics{"-", "-", "-", strconv.FormatInt(v.Conns.Load(), 10)}
		if t := v.Last.Load(); t != 0 {
			m.LastAct = ago(time.Since(time.Unix(t, 0)))
		}
		if name != "HTTPD" {
			m.Success = strconv.FormatInt(v.Good.Load(), 10)
			if name != "PROX3270" {
				m.Failures = strconv.FormatInt(v.Bad.Load(), 10)
			}
		}
		each[name] = m
	}
	users, _ := s.DB.Users("", false)
	var out []active
	for _, o := range users {
		at, kind, err := s.DB.LastSeen(o.ID)
		if err != nil || at < store.Now()-3*3600 {
			continue
		}
		a := active{Username: o.Name, ActivityType: webActivity(kind), LastActivity: at.In(u.Location())}
		a.LastLogin.Time, a.LastLogin.Valid = o.LastLogin.In(u.Location()), o.LastLogin != 0
		a.TopicsCount, a.PostsCount = s.DB.UserCounts(o.ID)
		a.LoginsCount = s.DB.LogonsSince(o.ID, 0)
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b active) int { return b.LastActivity.Compare(a.LastActivity) })
	p := s.perf.read()
	up := time.Since(s.Started)
	uptime := hms(up % (24 * time.Hour))
	if d := int(up.Hours()) / 24; d > 0 {
		uptime = fmt.Sprintf("%dd %s", d, uptime)
	}
	s.page(w, "admin_system", u, map[string]any{"AdminData": map[string]any{
		"Message": r.URL.Query().Get("message"), "Servers": state, "ServerMetrics": each, "ActiveUsers": out,
		"SystemMetrics": map[string]any{"Goroutines": int(p.m[tasks].now), "Memory": fmt.Sprintf("%.1f MB", p.m[memory].now), "CPU": fmt.Sprintf("%.2f%%", p.m[cpuLoad].now),
			"ActivityPer": s.DB.CountSince("activity", "timestamp", store.Now()-3600), "Uptime": uptime}}})
}

// webActivity turns a recorded activity into the name that the page knows.
func webActivity(kind string) string {
	switch {
	case kind == "logout":
		return "ActivityCommandLogoff"
	case kind == "login":
		return "ActivityLogin"
	case kind == "main_menu" || kind == "extended_menu":
		return "ActivityMainMenu"
	case kind == "chat":
		return "ActivityChat"
	case strings.HasPrefix(kind, "mail"):
		return "ActivityMessages"
	case strings.HasPrefix(kind, "topic"):
		return "ActivityTopics"
	case kind == "market":
		return "ActivityMarketplace"
	case kind == "profile":
		return "ActivityProfile"
	case kind == "tso":
		return "ActivityCommandLine"
	case kind == "sdsf":
		return "ActivitySystemSpool"
	case strings.HasPrefix(kind, "note"):
		return "ActivityNotes"
	}
	return strings.ToUpper(strings.ReplaceAll(kind, "_", " "))
}

func (s *Server) webControl(w http.ResponseWriter, r *http.Request, u *store.User) {
	name, op := r.PostFormValue("server"), r.PostFormValue("action")
	text := "Invalid server or action"
	if v := s.Service(name); slices.Contains(webServices, name) && (op == "start" || op == "stop") {
		err := error(nil)
		if text = v.Name + " server started"; op == "start" {
			err = v.Start()
		} else {
			text = v.Name + " server stopped"
			if name == "HTTPD" {
				// The answer still has to go out by this server.
				go func() { time.Sleep(500 * time.Millisecond); v.Stop() }()
			} else {
				err = v.Stop()
			}
		}
		if err != nil {
			text = v.Name + ": " + err.Error()
		}
		log.Printf("%s SERVER %s BY %s (web)", v.Name, strings.ToUpper(op), u.Name)
		s.DB.LogActivity(u.ID, "ADMIN_SYSTEM_CONTROL", s.clientIP(r), 0)
	}
	http.Redirect(w, r, "/admin/system?message="+template.URLQueryEscaper(text), http.StatusSeeOther)
}
