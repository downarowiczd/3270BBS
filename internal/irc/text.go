package irc

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// decode reads a line of the network: UTF-8, or else Latin-1.
func decode(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

var plainer = map[rune]string{'€': "EUR", '‘': "'", '’': "'", '‚': "'", '‛': "'", '′': "'", '“': `"`, '”': `"`, '„': `"`, '″': `"`,
	'–': "-", '—': "-", '‐': "-", '‑': "-", '−': "-", '―': "-", '…': "...", '•': "*", '™': "(tm)", 'ı': "i", 'ł': "l", 'Ł': "L", 'đ': "d", 'Đ': "D",
	'œ': "oe", 'Œ': "OE", '‹': "<", '›': ">", '→': "->", '←': "<-", '\u00a0': " ", '\u202f': " ", '\u2009': " "}

// Clean removes colors and control characters and replaces what a terminal
// cannot show.
func Clean(s string) string {
	var b strings.Builder
	r := []rune(s)
	digits := func(i, n int) int {
		for n > 0 && i < len(r) && r[i] >= '0' && r[i] <= '9' {
			i++
			n--
		}
		return i
	}
	for i := 0; i < len(r); i++ {
		switch c := r[i]; {
		case c == 3: // a color: up to two numbers
			j := digits(i+1, 2)
			if j > i+1 && j+1 < len(r) && r[j] == ',' && r[j+1] >= '0' && r[j+1] <= '9' {
				j = digits(j+1, 2)
			}
			i = j - 1
		case c == 4: // a color in hexadecimal
			for n := 0; n < 6 && i+1 < len(r) && strings.ContainsRune("0123456789abcdefABCDEF", r[i+1]); n++ {
				i++
			}
		case c == '\t':
			b.WriteByte(' ')
		case c < 32 || c >= 127 && c < 160 || c == 0xad || unicode.In(c, unicode.Mn, unicode.Cf):
		case c < 256:
			b.WriteRune(c)
		case plainer[c] != "":
			b.WriteString(plainer[c])
		default:
			if d := []rune(norm.NFD.String(string(c))); len(d) > 1 && d[0] < 256 {
				b.WriteRune(d[0])
			} else {
				b.WriteByte('?')
			}
		}
	}
	return b.String()
}

const nickSigns = "[]\\`_^{|}"

const nickLen = 16

func letter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func nickByte(c byte) bool {
	return letter(c) || c >= '0' && c <= '9' || c == '-' || strings.IndexByte(nickSigns, c) >= 0
}

// ValidNick checks a nick that the user has typed.
func ValidNick(s string) bool {
	if s == "" || len(s) > nickLen || s[0] >= '0' && s[0] <= '9' || s[0] == '-' {
		return false
	}
	for i := range len(s) {
		if !nickByte(s[i]) {
			return false
		}
	}
	return true
}

// Nick makes a nick of a user name.
func Nick(name string) string {
	b := []byte{}
	for i := range len(name) {
		if c := name[i]; c == ' ' || c == '.' {
			b = append(b, '_')
		} else if nickByte(c) {
			b = append(b, c)
		}
	}
	if len(b) == 0 || b[0] >= '0' && b[0] <= '9' || b[0] == '-' {
		b = append([]byte{'_'}, b...)
	}
	if len(b) > nickLen {
		b = b[:nickLen]
	}
	return string(b)
}

type message struct {
	from string // the nick, or the name of the server
	mask string // user@host
	cmd  string
	args []string
}

func parse(line string) message {
	var m message
	line = strings.TrimRight(line, "\r\n")
	if strings.HasPrefix(line, "@") {
		_, line, _ = strings.Cut(line, " ")
	}
	if strings.HasPrefix(line, ":") {
		var from string
		from, line, _ = strings.Cut(line[1:], " ")
		m.from, m.mask, _ = strings.Cut(from, "!")
	}
	for line = strings.TrimLeft(line, " "); line != ""; line = strings.TrimLeft(line, " ") {
		if strings.HasPrefix(line, ":") && m.cmd != "" {
			m.args = append(m.args, line[1:])
			break
		}
		var w string
		w, line, _ = strings.Cut(line, " ")
		if m.cmd == "" {
			m.cmd = strings.ToUpper(w)
		} else {
			m.args = append(m.args, w)
		}
	}
	return m
}

func (m message) arg(i int) string {
	if i < len(m.args) {
		return m.args[i]
	}
	return ""
}

// mentions tells if a text contains the nick as a word.
func mentions(text, nick string) bool {
	text, nick = strings.ToLower(text), strings.ToLower(nick)
	for at := 0; nick != ""; {
		i := strings.Index(text[at:], nick)
		if i < 0 {
			break
		}
		i += at
		end := i + len(nick)
		if (i == 0 || !nickByte(text[i-1])) && (end == len(text) || !nickByte(text[end])) {
			return true
		}
		at = i + 1
	}
	return false
}
