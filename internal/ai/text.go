package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// protected matches what the models must not touch: quotations, color tags
// and links of the BBS.
var protected = regexp.MustCompile(`"[^"\n]+"|<</?[A-Za-z]+>>|bbs://\S+`)

// placeholder stands for a protected piece of text.
var placeholder = regexp.MustCompile(`⟦(\d+)⟧`)

// vault keeps the protected pieces of a request.
type vault []string

// hide replaces the protected pieces of a text by numbers. ok is false for a
// text that already holds the marks of the placeholders.
func (v *vault) hide(s string, quotes bool) (out string, ids []int, ok bool) {
	if strings.ContainsAny(s, "⟦⟧") {
		return s, nil, false
	}
	out = protected.ReplaceAllStringFunc(s, func(x string) string {
		if x[0] == '"' && !quotes {
			return x
		}
		*v = append(*v, x)
		ids = append(ids, len(*v)-1)
		return fmt.Sprintf("⟦%d⟧", len(*v)-1)
	})
	return out, ids, true
}

// restore puts the pieces back. It fails unless every number of ids is there
// once, and, without anyOrder, in the same order.
func (v vault) restore(s string, ids []int, anyOrder bool) (string, bool) {
	var seen []int
	out := placeholder.ReplaceAllStringFunc(s, func(x string) string {
		n, err := strconv.Atoi(strings.Trim(x, "⟦⟧"))
		if err != nil || n >= len(v) {
			n = -1
		}
		seen = append(seen, n)
		if n < 0 {
			return ""
		}
		return v[n]
	})
	want := ids
	if anyOrder {
		slices.Sort(seen)
		want = slices.Sorted(slices.Values(ids))
	}
	return out, slices.Equal(seen, want) && !strings.ContainsAny(placeholder.ReplaceAllString(s, ""), "⟦⟧")
}

var plain = strings.NewReplacer("‘", "'", "’", "'", "‚", "'", "“", `"`, "”", `"`, "„", `"`, "–", "-", "—", "-", "‑", "-", "−", "-", "…", "...", "\u00a0", " ", "\u202f", " ")

// tidy turns the typographic characters of an answer to plain ones, and
// refuses an answer with line breaks or with characters that a terminal would
// not show and the original did not have.
func tidy(out, original string) (string, bool) {
	out = strings.TrimSpace(out)
	if !strings.ContainsAny(original, "‘’“”–—…") {
		out = plain.Replace(out)
	}
	for _, r := range out {
		if r < ' ' || r > 0xff && r != '⟦' && r != '⟧' && !strings.ContainsRune(original, r) {
			return "", false
		}
	}
	return out, out != ""
}

const proofreader = `Correct only spelling mistakes, typos and obvious grammar slips (wrong verb form, doubled word, missing article)`

const chatLine = "You are a proofreader. " + proofreader + `.
Do not reword, rephrase, shorten or extend anything. Do not change tone, punctuation style, capitalisation style, slang, names, usernames, abbreviations, numbers or URLs.
Tokens of the form ⟦n⟧ (n is a number) are protected placeholders: copy each one exactly once, unchanged, in the same order and position.
Use plain ASCII characters only: straight quotes, no typographic dashes or ellipses.
If the text has no errors, return it unchanged. Return only the corrected text, with no commentary and no quotation marks around it.`

// CorrectLine corrects one line.
func (c *Client) CorrectLine(ctx context.Context, line string) (string, error) {
	core := strings.TrimSpace(line)
	var v vault
	hidden, ids, ok := v.hide(core, false)
	if core == "" || !ok {
		return line, nil
	}
	out, err := c.Complete(ctx, Quick, chatLine, hidden, nil, 300)
	if err != nil {
		return "", err
	}
	if out, ok = tidy(out, core); ok {
		if out, ok = v.restore(out, ids, false); ok {
			return strings.Replace(line, core, out, 1), nil
		}
	}
	return "", ErrAnswer
}

const lineList = `You are a proofreader. The input is JSON: {"lines": [...]}, one string per line of a document.
` + proofreader + ` within each line.
Do not reword, rephrase, shorten or extend anything. Do not change tone, punctuation style, capitalisation style, slang, names, usernames, abbreviations, numbers or URLs.
Never merge, split, add, drop or reorder lines: return exactly as many lines as you were given, line n corrected in position n. A word broken across two lines stays broken.
Tokens of the form ⟦n⟧ (n is a number) are protected placeholders: copy each one exactly once, unchanged, in the same line, order and position.
Use plain ASCII characters only: straight quotes, no typographic dashes or ellipses.
A line with no errors is returned unchanged.`

var linesSchema = &Schema{"lines", json.RawMessage(`{"type":"object","properties":{"lines":{"type":"array","items":{"type":"string"}}},"required":["lines"],"additionalProperties":false}`)}

// CorrectLines corrects the lines of a text one by one. A line whose answer
// cannot be used is returned as it was.
func (c *Client) CorrectLines(ctx context.Context, lines []string) ([]string, error) {
	out := slices.Clone(lines)
	var v vault
	var send []string
	var at []int
	var ids [][]int
	for i, l := range lines {
		core := strings.TrimSpace(l)
		hidden, n, ok := v.hide(core, true)
		if core == "" || !ok || strings.TrimSpace(placeholder.ReplaceAllString(hidden, "")) == "" {
			continue
		}
		send, at, ids = append(send, hidden), append(at, i), append(ids, n)
	}
	if len(send) == 0 {
		return out, nil
	}
	in, err := encode(map[string][]string{"lines": send})
	if err != nil {
		return nil, err
	}
	answer, err := c.Complete(ctx, Quick, lineList, in, linesSchema, 4000)
	if err != nil {
		return nil, err
	}
	var a struct{ Lines []string }
	if json.Unmarshal([]byte(answer), &a) != nil || len(a.Lines) != len(send) {
		return nil, ErrAnswer
	}
	for i, l := range a.Lines {
		old := lines[at[i]]
		if t, ok := tidy(l, old); ok {
			if t, ok = v.restore(t, ids[i], false); ok {
				out[at[i]] = strings.Replace(old, strings.TrimSpace(old), t, 1)
			}
		}
	}
	return out, nil
}

// encode writes JSON without escapes for <, > and &.
func encode(v any) (string, error) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return strings.TrimSpace(b.String()), err
}

// Rewrite is a way to rewrite the paragraphs of a text.
type Rewrite struct {
	instructions string
	schema       *Schema
	anyOrder     bool
}

// Improve betters grammar and style.
var Improve = &Rewrite{instructions: `You are a careful copy editor. The input is JSON: {"paragraphs": [...]}, one string per paragraph of a message a user wrote on a bulletin board.
Improve grammar, spelling, punctuation, clarity and flow. Keep the author's meaning, facts, voice, person and level of formality; keep it about the same length. Do not add new content, greetings, headings or conclusions.
Return exactly as many paragraphs as you were given, in the same order: never merge, split, add or drop one.
Tokens of the form ⟦n⟧ (n is a number) are protected placeholders for quotations, links and formatting: copy each one exactly once, unchanged, in its paragraph and in the same order relative to the other placeholders.
Plain text only: no Markdown, no bullet characters you were not given, no line breaks inside a paragraph. Use plain ASCII characters only: straight quotes, no typographic dashes or ellipses.`,
	schema: &Schema{"paragraphs", json.RawMessage(`{"type":"object","properties":{"paragraphs":{"type":"array","items":{"type":"string"}}},"required":["paragraphs"],"additionalProperties":false}`)}}

// Translate turns other languages into English.
var Translate = &Rewrite{instructions: `You are a translator for a bulletin board about IT and IBM mainframes. The input is JSON: {"paragraphs": [...]}, one string per paragraph of a message a user wrote.
For each paragraph decide whether it contains text in any language other than English.
If it does, set "foreign" to true and give in "text" the whole paragraph in English: translate every non-English part, keep any English parts as they are.
If the paragraph is entirely in English, set "foreign" to false and set "text" to "" (empty). Never translate English into another language.
Loanwords, Latin abbreviations and names commonly used in English text (for example ad hoc, per se, deja vu, e.g., usernames) count as English.
Translate faithfully: keep the meaning, facts, tone and level of formality. Do not add commentary, explanations, notes, greetings or headings, and do not improve style beyond what the translation needs.
Use general IT vocabulary and the established English IBM mainframe terms. Keep product names, commands, code, identifiers, usernames, numbers and URLs as they are, and keep terms such as z/OS, MVS, JCL, CICS, TSO, ISPF, VTAM, RACF, JES2, DASD, IPL, LPAR, sysplex, SYSOUT, spool and dataset untranslated. Where the context is a mainframe, use the mainframe word: for example German "Datei" is a "dataset", "Platte" or "Festplatte" is "DASD" or "disk", "Stapelverarbeitung" is "batch".
Return exactly as many paragraphs as you were given, in the same order: never merge, split, add or drop one.
Tokens of the form ⟦n⟧ (n is a number) are protected placeholders for quotations, links and formatting: copy each one exactly once, unchanged, in its paragraph; you may move it where English word order needs it.
Plain text only: no Markdown, no line breaks inside a paragraph. Use plain ASCII characters only: straight quotes, no typographic dashes or ellipses.`,
	anyOrder: true,
	schema:   &Schema{"translation", json.RawMessage(`{"type":"object","properties":{"paragraphs":{"type":"array","items":{"type":"object","properties":{"foreign":{"type":"boolean"},"text":{"type":"string"}},"required":["foreign","text"],"additionalProperties":false}}},"required":["paragraphs"],"additionalProperties":false}`)}}

// Do rewrites paragraphs. The result holds nothing for a paragraph that stays
// as it is.
func (w *Rewrite) Do(ctx context.Context, c *Client, paragraphs []string) (map[int]string, error) {
	var v vault
	var send []string
	var at []int
	var ids [][]int
	for i, p := range paragraphs {
		hidden, n, ok := v.hide(p, true)
		if !ok || strings.TrimSpace(placeholder.ReplaceAllString(hidden, "")) == "" {
			continue
		}
		send, at, ids = append(send, hidden), append(at, i), append(ids, n)
	}
	out := map[int]string{}
	if len(send) == 0 {
		return out, nil
	}
	in, err := encode(map[string][]string{"paragraphs": send})
	if err != nil {
		return nil, err
	}
	answer, err := c.Complete(ctx, Careful, w.instructions, in, w.schema, 16000)
	if err != nil {
		return nil, err
	}
	var texts []string
	if w == Translate {
		var a struct {
			Paragraphs []struct {
				Foreign bool
				Text    string
			}
		}
		err = json.Unmarshal([]byte(answer), &a)
		for i, x := range a.Paragraphs {
			if !x.Foreign && i < len(send) {
				x.Text = send[i]
			}
			texts = append(texts, x.Text)
		}
	} else {
		var a struct{ Paragraphs []string }
		err = json.Unmarshal([]byte(answer), &a)
		texts = a.Paragraphs
	}
	if err != nil || len(texts) != len(send) {
		return nil, ErrAnswer
	}
	for i, t := range texts {
		old := paragraphs[at[i]]
		t, ok := tidy(t, old)
		if ok {
			t, ok = v.restore(t, ids[i], w.anyOrder)
		}
		if !ok {
			return nil, ErrAnswer
		}
		if t != old {
			out[at[i]] = t
		}
	}
	return out, nil
}

var (
	citation = regexp.MustCompile(`\s*\(?\[([^\]]*)\]\((?:https?://)[^)\s]*\)\)?`)
	markdown = strings.NewReplacer("**", "", "__", "", "`", "", "ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue")
	accents  = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "å", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e", "í", "i", "ì", "i", "î", "i", "ï", "i",
		"ñ", "n", "ó", "o", "ò", "o", "ô", "o", "õ", "o", "ú", "u", "ù", "u", "û", "u", "É", "E", "À", "A", "Ñ", "N", "Ç", "C", "°", " deg", "€", "EUR", "£", "GBP", "×", "x")
)

// Sentence makes an answer fit for a line of chat: no markup, no links to
// sources, and only characters that every terminal has.
func Sentence(s string) string {
	s = citation.ReplaceAllString(s, " $1")
	s = accents.Replace(markdown.Replace(plain.Replace(s)))
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case r < ' ' || r > '~':
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Break puts an answer in at most n lines of width characters. An answer that
// is longer ends with three dots.
func Break(s string, width, n int) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		for len(w) > width {
			if cur != "" {
				lines, cur = append(lines, cur), ""
			}
			lines, w = append(lines, w[:width]), w[width:]
		}
		switch {
		case cur == "":
			cur = w
		case len(cur)+1+len(w) <= width:
			cur += " " + w
		default:
			lines, cur = append(lines, cur), w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) <= n {
		return lines
	}
	last := lines[n-1]
	if len(last) > width-3 {
		last = last[:width-3]
		if i := strings.LastIndexByte(last, ' '); i > 0 {
			last = last[:i]
		}
	}
	lines[n-1] = strings.TrimRight(last, " ,;:-") + "..."
	return lines[:n]
}
