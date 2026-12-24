package bbs

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// letter is a message to addresses on the Internet.
type letter struct {
	From, FromName string
	To, CC         []string
	Subject, Text  string
	HTML           string
	Files          []mailFile
}

type mailFile struct {
	Name, Type string
	Data       []byte
}

// sendGridURL is where outgoing mail is handed over.
var sendGridURL = "https://api.sendgrid.com/v3/mail/send"

// mailEnabled reports whether the BBS can send mail to the Internet.
func (s *Server) mailEnabled() bool { c := s.Cfg(); return c.SendGridKey != "" && c.SMTPDomain != "" }

// sendOut hands a letter to SendGrid.
func (s *Server) sendOut(l letter) error {
	c := s.Cfg()
	if !s.mailEnabled() {
		return errors.New("Email functionality not configured")
	}
	type addr struct {
		Email string `json:"email"`
		Name  string `json:"name,omitempty"`
	}
	addrs := func(l []string) []addr {
		var out []addr
		for _, a := range l {
			out = append(out, addr{Email: a})
		}
		return out
	}
	if l.From == "" {
		l.From = "noreply@" + c.SMTPDomain
	}
	if l.FromName == "" {
		l.FromName = c.BBSName
	}
	if l.Text == "" {
		l.Text = " "
	}
	person := map[string]any{"to": addrs(l.To)}
	if len(l.CC) > 0 {
		person["cc"] = addrs(l.CC)
	}
	m := map[string]any{
		"personalizations": []any{person}, "from": addr{l.From, l.FromName}, "subject": l.Subject,
		"content": []any{map[string]string{"type": "text/plain", "value": l.Text}},
	}
	if l.HTML != "" {
		m["content"] = append(m["content"].([]any), map[string]string{"type": "text/html", "value": l.HTML})
	}
	var files []any
	for _, f := range l.Files {
		files = append(files, map[string]string{"content": base64.StdEncoding.EncodeToString(f.Data), "filename": f.Name, "type": f.Type})
	}
	if files != nil {
		m["attachments"] = files
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", sendGridURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.SendGridKey)
	req.Header.Set("Content-Type", "application/json")
	r, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return errors.New("SendGrid did not answer")
	}
	defer r.Body.Close()
	if r.StatusCode >= 300 {
		text, _ := io.ReadAll(io.LimitReader(r.Body, 500))
		log.Printf("SendGrid %d: %s", r.StatusCode, text)
		return fmt.Errorf("SendGrid error %d", r.StatusCode)
	}
	return nil
}

// allowance counts the mail each user has sent to the Internet today.
var allowance struct {
	sync.Mutex
	day  string
	sent map[int64]int
}

// mayMail checks the limits for n more letters of a user, and counts them.
func (s *Server) mayMail(u *store.User, n int) error {
	c := s.Cfg()
	if !u.Admin.On() && store.Now()-u.Created < store.Time(c.NewUsersSendBan*86400) {
		return errors.New("INFO14D GENERAL ERROR")
	}
	limit := c.MaxEmailsPerDay
	if limit == 0 {
		limit = 4
	}
	a := &allowance
	a.Lock()
	defer a.Unlock()
	if d := time.Now().Format(time.DateOnly); a.day != d {
		a.day, a.sent = d, map[int64]int{}
	}
	if a.sent[u.ID]+n > limit {
		return fmt.Errorf("Max daily emails (%d) reached", limit)
	}
	a.sent[u.ID] += n
	return nil
}

// verifyEmail sends a code to a new user's address and asks for it.
func (s *Session) verifyEmail(addr string) bool {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return false
	}
	code := fmt.Sprintf("%06d", n)
	msg := ""
	if err := s.srv.sendOut(letter{To: []string{addr}, Subject: "Your verification code", Text: "Your verification code for " + s.srv.Cfg().BBSName + " is " + code}); err != nil {
		msg = "The code could not be sent: " + err.Error()
	}
	for tries := 0; tries < 5; {
		p := s.panel()
		title(p, "Verify Your Email Address")
		p.Text(3, 1, green, "A verification code has been sent to "+addr)
		p.Text(5, 1, green, "Code:")
		input(p, "code", 5, 8, 6, "", turquoise)
		message(p, msg)
		keys(p, blue, "F3=Cancel  Enter=Continue")
		r := s.Show(p.CursorTo("code"))
		if r.Key == tn3270.F3 {
			return false
		}
		if v := field(r, "code"); v == code {
			return true
		} else if v != "" {
			tries++
			msg = "That is not the code"
		}
	}
	return false
}

// document is something to print.
type document struct {
	Title, Kind string
	Lines       []string // with color tags
	Program     string   // BAS, ASM or SRC for output of the programming environments
	RC          int
	Wide        bool // a listing on green-bar paper
}

// print puts a document into held output or mails it, as the user prefers.
func (s *Session) print(d document) string {
	if s.Prefs().PrintHeld {
		if _, err := hold(s.User().Name, d); err != nil {
			return "Print to held failed: " + err.Error()
		}
		return "Printed to HELD output"
	}
	if err := s.srv.mailDocument(s.User(), d); err != nil {
		return err.Error()
	}
	return "Emailed to " + s.User().Email
}

func (s *Server) mailDocument(u *store.User, d document) error {
	if !s.mailEnabled() {
		return errors.New("Email functionality not configured")
	}
	if err := s.mayMail(u, 1); err != nil {
		return err
	}
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, d.Title)
	return s.sendOut(letter{To: []string{u.Email}, Subject: d.Title, Text: "The document you printed on " + s.Cfg().BBSName + " is attached.",
		Files: []mailFile{{tn3270.Cut(name, 40) + ".pdf", "application/pdf", pdf(d)}}})
}

// pdf sets a document in Courier. Color tags become colors; wide listings
// get green bars.
func pdf(d document) []byte {
	width, height, size, lead, perPage, cols := 595.0, 842.0, 10.0, 12.0, 60, 80
	if d.Wide {
		width, height, size, lead, cols = 842, 595, 8, 9, 132
	}
	var lines [][]span
	for _, l := range markup(strings.Join(d.Lines, "\n"), cols, white) {
		lines = append(lines, l)
	}
	rgb := map[Color]string{blue: "0 0 .8", red: ".8 0 0", pink: ".8 0 .6", green: "0 .45 0", turquoise: "0 .5 .5", yellow: ".6 .45 0", white: "0 0 0"}
	var out bytes.Buffer
	var offsets []int
	object := func(s string) int {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), s)
		return len(offsets)
	}
	escape := strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)")
	latin := func(s string) string {
		b := make([]byte, 0, len(s))
		for _, r := range s {
			switch {
			case r < 256:
				b = append(b, byte(r))
			case r >= 0x2500 && r < 0x2580:
				b = append(b, map[rune]byte{'─': '-', '│': '|'}[r])
				if b[len(b)-1] == 0 {
					b[len(b)-1] = '+'
				}
			default:
				b = append(b, '?')
			}
		}
		return escape.Replace(string(b))
	}
	out.WriteString("%PDF-1.4\n")
	font := object("<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>")
	count := max(1, (len(lines)+perPage-1)/perPage)
	tree := 2 + 2*count
	var kids []string
	for n := range count {
		var c strings.Builder
		if d.Wide {
			c.WriteString(".85 1 .85 rg\n")
			for i := 0; i < perPage; i += 6 {
				fmt.Fprintf(&c, "30 %.1f %.1f %.1f re f\n", height-40-float64(i+3)*lead, width-60, 3*lead)
			}
			c.WriteString(".8 g\n")
			for y := 20.0; y < height; y += 36 {
				fmt.Fprintf(&c, "10 %.1f 8 8 re f %.1f %.1f 8 8 re f\n", y, width-18, y)
			}
		} else {
			fmt.Fprintf(&c, "0 .3 .3 rg 40 %.1f %.1f 20 re f 1 g BT /F1 11 Tf 46 %.1f Td (%s) Tj ET\n", height-50, width-80, height-44, latin(tn3270.Cut(d.Title, 60)))
		}
		top := height - 40 - lead + 2
		if !d.Wide {
			top = height - 70
		}
		fmt.Fprintf(&c, "BT /F1 %.1f Tf %.1f TL 40 %.1f Td\n", size, lead, top)
		for _, l := range lines[n*perPage : min(len(lines), (n+1)*perPage)] {
			for _, x := range l {
				fmt.Fprintf(&c, "%s rg (%s) Tj ", rgb[x.color], latin(x.text))
			}
			c.WriteString("T*\n")
		}
		fmt.Fprintf(&c, "ET BT 0 g /F1 8 Tf %.1f 20 Td (Page %d of %d) Tj ET", width/2-30, n+1, count)
		body := object(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", c.Len(), c.String()))
		k := object(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %.0f %.0f] /Contents %d 0 R /Resources << /Font << /F1 %d 0 R >> >> >>", tree, width, height, body, font))
		kids = append(kids, fmt.Sprintf("%d 0 R", k))
	}
	object(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), count))
	root := object(fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", tree))
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, root, xref)
	return out.Bytes()
}
