package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// service answers every request with what reply makes of its input.
func service(t *testing.T, reply func(in string) string) *Client {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"code":"invalid_api_key","message":"your key k"}}`)
			return
		}
		if r.Method == "GET" {
			io.WriteString(w, `{}`)
			return
		}
		var q struct{ Input any }
		json.NewDecoder(r.Body).Decode(&q)
		in, ok := q.Input.(string)
		if !ok {
			b, _ := json.Marshal(q.Input)
			in = string(b)
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "reasoning"},
			map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": reply(in)}}}}})
	}))
	t.Cleanup(s.Close)
	c := New("k")
	c.Base = s.URL
	return c
}

func TestCorrect(t *testing.T) {
	fix := strings.NewReplacer("teh", "the", "it's", "it’s")
	c := service(t, fix.Replace)
	got, err := c.CorrectLine(t.Context(), `  teh <<red>>teh<</red>> bbs://teh `)
	if err != nil || got != `  the <<red>>the<</red>> bbs://teh ` {
		t.Errorf("%q %v", got, err)
	}
	lines, err := c.CorrectLines(t.Context(), []string{` teh "teh"`, "", "it's teh"})
	if want := []string{` the "teh"`, "", "it's the"}; err != nil || !reflect.DeepEqual(lines, want) {
		t.Errorf("%q %v", lines, err)
	}
	// Lost placeholders, a wrong number of lines, line breaks.
	c = service(t, func(string) string { return "gone\nnow" })
	if _, err := c.CorrectLine(t.Context(), "see bbs://topic1"); !errors.Is(err, ErrAnswer) {
		t.Error(err)
	}
	if _, err := c.CorrectLines(t.Context(), []string{"a b"}); !errors.Is(err, ErrAnswer) {
		t.Error(err)
	}
}

func TestRewrite(t *testing.T) {
	c := service(t, func(in string) string {
		if !strings.Contains(in, "Hallo ⟦0⟧ und ⟦1⟧") {
			t.Error(in)
		}
		return `{"paragraphs":[{"foreign":true,"text":"⟦1⟧ and hello ⟦0⟧"},{"foreign":false,"text":""}]}`
	})
	got, err := Translate.Do(t.Context(), c, []string{`Hallo "Welt" und bbs://topic1`, "plain & English"})
	if want := map[int]string{0: `bbs://topic1 and hello "Welt"`}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
	// IMPROVE must keep the order.
	c = service(t, func(string) string { return `{"paragraphs":["⟦1⟧ ⟦0⟧"]}` })
	if _, err := Improve.Do(t.Context(), c, []string{`say "a" and "b"`}); !errors.Is(err, ErrAnswer) {
		t.Error(err)
	}
}

func TestErrors(t *testing.T) {
	c := service(t, func(string) string { return "x" })
	if got := c.Check(t.Context(), Quick); got != "" {
		t.Error(got)
	}
	c.Key = "bad"
	if got := c.Check(t.Context(), Quick); got != "HTTP 401 invalid_api_key" {
		t.Error(got)
	}
	_, err := c.Converse(t.Context(), Careful, "", nil, 1)
	if got := Reason(err); got != "service error HTTP 401 invalid_api_key" {
		t.Error(got)
	}
	ctx, stop := context.WithTimeout(t.Context(), 0)
	defer stop()
	_, err = c.Converse(ctx, Careful, "", nil, 1)
	if got := Reason(err); got != "no answer in time" {
		t.Error(got)
	}
}

func TestSentence(t *testing.T) {
	got := Sentence("**Es** ist  “schön”\nin Köln – 5 °C ([wetter.de](https://wetter.de/x)). \U0001F600")
	if want := `Es ist "schoen" in Koeln - 5 degC wetter.de.`; got != want {
		t.Errorf("%q", got)
	}
	if got := Break("aaa bbb ccc ddd eee", 7, 2); !reflect.DeepEqual(got, []string{"aaa bbb", "ccc..."}) {
		t.Errorf("%q", got)
	}
	if got := Break("aaa bbb", 7, 2); !reflect.DeepEqual(got, []string{"aaa bbb"}) {
		t.Errorf("%q", got)
	}
}
