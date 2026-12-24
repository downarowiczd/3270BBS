package bbs

import (
	"strings"
	"testing"
)

func TestReadMail(t *testing.T) {
	raw := strings.ReplaceAll(`From: =?utf-8?q?J=C3=BCrgen?= <jo@example.org>
Subject: =?iso-8859-1?q?Gr=FC=DFe?=
Cc: a@example.org, "B" <b@example.org>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=X

--X
Content-Type: multipart/alternative; boundary=Y

--Y
Content-Type: text/html; charset=utf-8

<html><head><style>p{}</style></head><body><p>Hello <b>world</b> &amp; more</p><ul><li>one<li>two</ul></body></html>
--Y--
--X
Content-Type: application/pdf; name=a.pdf
Content-Transfer-Encoding: base64

SGVsbG8=
--X--
`, "\n", "\r\n")
	m, err := readMail(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := "Hello world & more\n\n- one\n- two\n\n[Note: 1 attachment was dropped from this message]"
	if m.from != "jo@example.org" || m.subject != "Grüße" || m.cc != "a@example.org, b@example.org" || m.text != want {
		t.Errorf("%q %q %q\n%q", m.from, m.subject, m.cc, m.text)
	}
	if len(m.files) != 1 || string(m.files[0].Data) != "Hello" || m.files[0].Name != "a.pdf" {
		t.Errorf("%+v", m.files)
	}
	m, err = readMail("Subject: x\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nLine=20one =\r\ngoes on https://a.example/" + strings.Repeat("x", 100) + "\r\n")
	if err != nil || m.text != "Line one goes on [URL]" {
		t.Errorf("%v %q", err, m.text)
	}
}
