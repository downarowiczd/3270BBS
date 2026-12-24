// Package ai asks the language models of OpenAI: it corrects, improves and
// translates texts, and answers questions.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// The models. The small one is quick enough for corrections while the user
// waits.
const (
	Quick   = "gpt-5.4-nano"
	Careful = "gpt-5.4-mini"
)

// Client holds a key of the service.
type Client struct {
	Base string // the address of the service, with the version
	Key  string
	HTTP *http.Client
	Sent atomic.Int64 // requests since the start
}

// New returns a client for a key. OPENAI_BASE_URL in the environment names
// another service with the same interface.
func New(key string) *Client {
	base := strings.TrimRight(os.Getenv("OPENAI_BASE_URL"), "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	return &Client{Base: base, Key: strings.TrimSpace(key), HTTP: &http.Client{}}
}

// HTTPError is a refusal of the service. Its text never holds what the
// service wrote, because that can repeat parts of the key.
type HTTPError struct {
	Status int
	Code   string
}

func (e *HTTPError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return fmt.Sprintf("HTTP %d %s", e.Status, e.Code)
}

// ErrAnswer is an answer that cannot be used.
var ErrAnswer = errors.New("unusable answer")

// Reason explains an error to a user.
func Reason(err error) string {
	var refused *HTTPError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "no answer in time"
	case errors.As(err, &refused):
		return "service error " + refused.Error()
	case errors.Is(err, ErrAnswer):
		return "unusable answer"
	}
	return "service not reachable"
}

// Message is a part of a conversation. The role is user or assistant.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Schema is the form of an answer in JSON.
type Schema struct {
	Name   string
	Schema json.RawMessage
}

type format struct {
	Type   string          `json:"type"`
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

type request struct {
	Model        string            `json:"model"`
	Instructions string            `json:"instructions,omitempty"`
	Input        any               `json:"input"`
	Max          int               `json:"max_output_tokens"`
	Reasoning    map[string]string `json:"reasoning"`
	Text         struct {
		Verbosity string  `json:"verbosity"`
		Format    *format `json:"format,omitempty"`
	} `json:"text"`
	Store bool                `json:"store"`
	Tools []map[string]string `json:"tools,omitempty"`
}

func newRequest(model, instructions string, input any, most int) request {
	r := request{Model: model, Instructions: instructions, Input: input, Max: most}
	r.Reasoning = map[string]string{"effort": "none"}
	if model == Careful {
		r.Reasoning["effort"] = "low"
	}
	r.Text.Verbosity = "low"
	return r
}

// Complete answers a single input. With a schema, the answer is JSON.
func (c *Client) Complete(ctx context.Context, model, instructions, input string, schema *Schema, most int) (string, error) {
	r := newRequest(model, instructions, input, most)
	if schema != nil {
		r.Text.Format = &format{"json_schema", schema.Name, true, schema.Schema}
	}
	return c.send(ctx, r)
}

// Converse answers the last message of a conversation. The model may search
// the web for it.
func (c *Client) Converse(ctx context.Context, model, instructions string, talk []Message, most int) (string, error) {
	r := newRequest(model, instructions, talk, most)
	r.Tools = []map[string]string{{"type": "web_search"}}
	return c.send(ctx, r)
}

const answerLimit = 1 << 20

func (c *Client) send(ctx context.Context, r request) (string, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	c.Sent.Add(1)
	q, err := http.NewRequestWithContext(ctx, "POST", c.Base+"/responses", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	q.Header.Set("Authorization", "Bearer "+c.Key)
	q.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(q)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, answerLimit))
	if err != nil {
		return "", err
	}
	var a struct {
		Status string
		Output []struct {
			Type    string
			Content []struct{ Type, Text string }
		}
		Error *struct{ Code string }
	}
	err = json.Unmarshal(b, &a)
	if resp.StatusCode != http.StatusOK {
		e := &HTTPError{Status: resp.StatusCode}
		if err == nil && a.Error != nil {
			e.Code = word(a.Error.Code)
		}
		return "", e
	}
	if err != nil || a.Status != "completed" {
		return "", ErrAnswer
	}
	var out strings.Builder
	for _, o := range a.Output {
		if o.Type != "message" {
			continue
		}
		for _, x := range o.Content {
			if x.Type != "output_text" {
				return "", ErrAnswer // a refusal
			}
			out.WriteString(x.Text)
		}
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", ErrAnswer
	}
	return out.String(), nil
}

// word keeps an error code only when it looks like one.
func word(s string) string {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return ""
		}
	}
	return s[:min(len(s), 40)]
}

// Check asks whether the key may use a model. The answer is empty when it may.
func (c *Client) Check(ctx context.Context, model string) string {
	q, err := http.NewRequestWithContext(ctx, "GET", c.Base+"/models/"+url.PathEscape(model), nil)
	if err != nil {
		return "bad request"
	}
	q.Header.Set("Authorization", "Bearer "+c.Key)
	resp, err := c.HTTP.Do(q)
	if err != nil {
		var n net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout() {
			return "timeout"
		}
		return "network error"
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return ""
	}
	e := &HTTPError{Status: resp.StatusCode}
	var a struct{ Error *struct{ Code string } }
	if json.NewDecoder(io.LimitReader(resp.Body, answerLimit)).Decode(&a) == nil && a.Error != nil {
		e.Code = word(a.Error.Code)
	}
	return e.Error()
}

// The limits on the time a user waits.
const (
	ChatTime    = 2700 * time.Millisecond
	CorrectTime = 3 * time.Second
	RewriteTime = 40 * time.Second
	AnswerTime  = 45 * time.Second
)
