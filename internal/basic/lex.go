// Package basic is the Timesharing BASIC of the BBS: an interpreter for
// programs with line numbers or labels, and the commands around it.
package basic

import (
	"fmt"
	"strconv"
	"strings"
)

const maxLine = 255

type kind int

const (
	tEnd     kind = iota
	tNumber       // number
	tString       // "text"
	tName         // a name or keyword, in upper case, with its type suffix
	tData         // $UserInfo and the like, in upper case without the $
	tOp           // operator or punctuation
	tComment      // REM or ', and the rest of the line
)

type token struct {
	kind kind
	text string
	num  float64
	at   int // byte offset in the line
}

// Error is an error of a program.
type Error string

func (e Error) Error() string { return string(e) }

const errSyntax = Error("SYNTAX ERROR")

func isLetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

// badChar finds a character that a line cannot hold. Anything may stand in a
// string or a comment, except what is not ASCII.
func badChar(line string) int {
	for i := range len(line) {
		if c := line[i]; c >= 127 || c < 32 && c != '\t' {
			return i + 1
		}
	}
	return 0
}

// scan splits a line without its number into tokens.
func scan(s string) ([]token, error) {
	var out []token
	for i := 0; i < len(s); {
		c := s[i]
		start := i
		switch {
		case c == ' ' || c == '\t':
			i++
			continue
		case c == '\'':
			return append(out, token{kind: tComment, text: s[i:], at: i}, token{at: len(s)}), nil
		case c == '"':
			end := strings.IndexByte(s[i+1:], '"')
			if end < 0 {
				out = append(out, token{kind: tString, text: s[i+1:], at: i})
				i = len(s)
				continue
			}
			i += end + 2
			out = append(out, token{kind: tString, text: s[start+1 : i-1], at: start})
		case isDigit(c) || c == '.' && i+1 < len(s) && isDigit(s[i+1]):
			whole := true
			for i < len(s) && (isDigit(s[i]) || s[i] == '.') {
				whole = whole && s[i] != '.'
				i++
			}
			if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
				whole = false
				if i++; i < len(s) && (s[i] == '+' || s[i] == '-') {
					i++
				}
				for i < len(s) && isDigit(s[i]) {
					i++
				}
			}
			n, err := strconv.ParseFloat(s[start:i], 64)
			if err != nil || i < len(s) && (isLetter(s[i]) || s[i] == '_') {
				return out, errSyntax
			}
			if i < len(s) && strings.IndexByte("%!#", s[i]) >= 0 {
				if s[i] == '%' && !whole || strings.HasPrefix(s[i:], "!=") {
					return out, errSyntax
				}
				i++
			}
			out = append(out, token{kind: tNumber, text: s[start:i], num: n, at: start})
		case isLetter(c) || c == '_' || c == '$' && i+1 < len(s) && isLetter(s[i+1]):
			k := tName
			if c == '$' {
				k = tData
				i++
			}
			for i < len(s) && (isLetter(s[i]) || isDigit(s[i]) || s[i] == '_') {
				i++
			}
			if k == tData {
				out = append(out, token{kind: k, text: strings.ToUpper(s[start+1 : i]), at: start})
				continue
			}
			if i < len(s) && strings.IndexByte("$%!#", s[i]) >= 0 {
				if strings.HasPrefix(s[i:], "!=") {
					return out, errSyntax
				}
				i++
			}
			name := strings.ToUpper(s[start:i])
			if name == "REM" {
				return append(out, token{kind: tComment, text: s[start:], at: start}, token{at: len(s)}), nil
			}
			out = append(out, token{kind: tName, text: name, at: start})
		default:
			op := s[i : i+1]
			if i+1 < len(s) {
				if two := s[i : i+2]; two == "<>" || two == "<=" || two == ">=" {
					op = two
				}
			}
			if strings.IndexByte("+-*/^=<>(){},;:#?", c) < 0 {
				return out, errSyntax
			}
			i += len(op)
			out = append(out, token{kind: tOp, text: op, at: start})
		}
	}
	return append(out, token{at: len(s)}), nil
}

// Line is a line of a program.
type Line struct {
	Num  int
	Text string // without the number
}

// splitNumber separates the number in front of a line.
func splitNumber(s string) (num int, text string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	n, err := strconv.Atoi(s[:i])
	if i == 0 || err != nil || n > 999999 {
		return 0, s, false
	}
	return n, strings.TrimPrefix(s[i:], " "), true
}

// Program is a source program: numbered lines in order, or lines with labels
// that are numbered 1, 2, 3 and so on.
type Program struct {
	Name   string // as in a file name, without the extension
	Lines  []Line
	Labels bool
}

// Parse reads the text of a program. Lines that cannot be used are left out
// and named in the warnings.
func Parse(name, text string) (*Program, []string) {
	p := &Program{Name: name}
	var warn []string
	src := strings.Split(strings.TrimRight(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n"), "\n")
	for _, l := range src {
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '\'' || strings.EqualFold(t, "REM") || len(t) > 3 && strings.EqualFold(t[:4], "REM ") {
			continue
		}
		p.Labels = !isDigit(t[0])
		break
	}
	for i, l := range src {
		where := strconv.Itoa(i + 1)
		n, t := i+1, strings.TrimRight(l, " \t")
		if !p.Labels {
			if strings.TrimSpace(l) == "" {
				continue
			}
			var ok bool
			if n, t, ok = splitNumber(t); !ok {
				warn = append(warn, fmt.Sprintf("?WARNING: EXPECTED LINE NUMBER IN LINE %s (SKIPPED)", where))
				continue
			}
			where = strconv.Itoa(n)
		}
		switch bad := badChar(t); {
		case len(t) > maxLine:
			warn = append(warn, fmt.Sprintf("?WARNING: LINE TOO LONG (MAX 255) IN LINE %s (SKIPPED)", where))
			continue
		case bad > 0:
			warn = append(warn, fmt.Sprintf("?WARNING: INVALID CHARACTER AT POSITION %d IN LINE %s (SKIPPED)", bad, where))
			continue
		}
		p.Set(n, t)
	}
	return p, warn
}

// Set stores a line; an empty text deletes it.
func (p *Program) Set(num int, text string) (found bool) {
	i := 0
	for i < len(p.Lines) && p.Lines[i].Num < num {
		i++
	}
	found = i < len(p.Lines) && p.Lines[i].Num == num
	switch empty := !p.Labels && strings.TrimSpace(text) == ""; {
	case empty && found:
		p.Lines = append(p.Lines[:i:i], p.Lines[i+1:]...)
	case empty:
	case found:
		p.Lines[i].Text = text
	default:
		p.Lines = append(p.Lines[:i:i], append([]Line{{num, text}}, p.Lines[i:]...)...)
	}
	return found
}

// Text is the source as a file holds it.
func (p *Program) Text() string {
	var b strings.Builder
	for _, l := range p.Lines {
		if !p.Labels {
			fmt.Fprintf(&b, "%d ", l.Num)
		}
		b.WriteString(l.Text + "\n")
	}
	return b.String()
}
