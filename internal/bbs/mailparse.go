package bbs

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"unicode"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// internetMail is a message as the mailbox of a user shows it.
type internetMail struct {
	from, subject, cc, text string
	files                   []mailFile // left out of the text

	plain, page string // the original, for .FORWARD
}

const mailText = 30000 // the longest text that is kept

var words = mime.WordDecoder{CharsetReader: func(name string, r io.Reader) (io.Reader, error) { return charset.NewReaderLabel(name, r) }}

// readMail takes the text out of a message.
func readMail(raw string) (*internetMail, error) {
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return nil, err
	}
	x := &internetMail{subject: tn3270.Cut(mailHeader(m.Header.Get("Subject")), 100)}
	if x.subject == "" {
		x.subject = "(no subject)"
	}
	if a, err := mail.ParseAddress(m.Header.Get("From")); err == nil {
		x.from = a.Address
	}
	if l, err := m.Header.AddressList("Cc"); err == nil {
		var cc []string
		for _, a := range l {
			cc = append(cc, a.Address)
		}
		x.cc = tn3270.Cut(strings.Join(cc, ", "), 200)
	}
	x.part(m.Header.Get("Content-Type"), m.Header.Get("Content-Transfer-Encoding"), "", m.Body, 0)
	plain := x.plain
	if strings.TrimSpace(plain) == "" {
		plain = htmlText(x.page)
	}
	x.text = tidyMail(plain)
	switch n := len(x.files); {
	case n == 1:
		x.text += "\n\n[Note: 1 attachment was dropped from this message]"
	case n > 1:
		x.text += fmt.Sprintf("\n\n[Note: %d attachments were dropped from this message]", n)
	}
	return x, nil
}

// mailHeader decodes a header and keeps it on one line.
func mailHeader(v string) string {
	if d, err := words.DecodeHeader(v); err == nil {
		v = d
	}
	return strings.Join(strings.FieldsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

func (x *internetMail) part(kind, coding, disposition string, body io.Reader, depth int) {
	t, params, err := mime.ParseMediaType(kind)
	if kind == "" || err != nil {
		t = "text/plain"
	}
	if strings.HasPrefix(t, "multipart/") {
		if depth > 5 || params["boundary"] == "" {
			return
		}
		r := multipart.NewReader(body, params["boundary"])
		for range 50 {
			p, err := r.NextRawPart()
			if err != nil {
				return
			}
			x.part(p.Header.Get("Content-Type"), p.Header.Get("Content-Transfer-Encoding"), p.Header.Get("Content-Disposition"), p, depth+1)
		}
		return
	}
	switch strings.ToLower(strings.TrimSpace(coding)) {
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	}
	b, _ := io.ReadAll(body)
	if d, p, _ := mime.ParseMediaType(disposition); d == "attachment" || t != "text/plain" && t != "text/html" {
		name := mailHeader(cmp.Or(p["filename"], params["name"], "attachment"))
		x.files = append(x.files, mailFile{name, t, b})
		return
	}
	if r, err := charset.NewReaderLabel(params["charset"], bytes.NewReader(b)); err == nil && params["charset"] != "" {
		if u, err := io.ReadAll(r); err == nil {
			b = u
		}
	}
	text := strings.ToValidUTF8(string(b), "?")
	if t == "text/html" {
		x.page += text
	} else {
		x.plain += text + "\n"
	}
}

// htmlText turns a page into text.
func htmlText(page string) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(page))
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.TextToken:
			if skip == 0 {
				t := strings.Join(strings.Fields(string(z.Text())), " ")
				if t != "" {
					if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, " ") {
						b.WriteByte(' ')
					}
					b.WriteString(t)
				}
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			t := z.Token()
			switch t.Data {
			case "script", "style", "head", "title":
				if t.Type == html.StartTagToken {
					skip++
				} else if t.Type == html.EndTagToken && skip > 0 {
					skip--
				}
			case "li":
				if t.Type == html.StartTagToken {
					b.WriteString("\n- ")
				}
			case "p", "h1", "h2", "h3", "h4", "table":
				b.WriteString("\n\n")
			case "br", "div", "tr", "ul", "ol", "hr", "blockquote":
				b.WriteString("\n")
			}
		}
	}
}

var (
	longLink   = regexp.MustCompile(`https?://\S{70,}`)
	blankLines = regexp.MustCompile(`\n{3,}`)
)

// tidyMail makes a text fit for a 3270: no control characters, no long links,
// no color tags, and lines of at most 76 characters.
func tidyMail(t string) string {
	t = html.UnescapeString(strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", "    ").Replace(t))
	t = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == 0xA0:
			return ' '
		case unicode.IsControl(r) || r >= 0x200B && r <= 0x200F || r == 0xFEFF || r == 0xAD:
			return -1
		}
		return r
	}, store.StripTags(t))
	t = longLink.ReplaceAllString(t, "[URL]")
	lines := strings.Split(t, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	t = strings.Join(fold(lines, 76), "\n")
	return tn3270.Cut(strings.TrimSpace(blankLines.ReplaceAllString(t, "\n\n")), mailText)
}
