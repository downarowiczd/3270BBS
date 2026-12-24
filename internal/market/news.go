package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Article is a news item of newsapi.org.
type Article struct {
	Source      struct{ Name string }
	Title       string
	Description string
	Content     string
	URL         string
	PublishedAt time.Time
}

type newsPage struct {
	at       time.Time
	articles []Article
}

// Israel has no top headlines at newsapi.org, only a search.
const Israel = "il"

// NewsAge is how long headlines are kept. The free key allows few requests.
const NewsAge = 10 * time.Minute

// Articles returns the headlines of a country and a category, or everything
// about a topic.
func (s *Service) Articles(ctx context.Context, key, country, category, topic string) ([]Article, error) {
	s.once.Do(s.init)
	from := time.Now().AddDate(0, 0, -7).UTC().Format("2006-01-02")
	path, q := "/v2/top-headlines?", url.Values{"country": {country}}
	switch {
	case topic != "" || country == Israel:
		path = "/v2/everything?"
		if topic == "" {
			topic = "Israel"
			if category != "" && category != "general" {
				topic += " AND " + category
			}
		}
		q = url.Values{"q": {topic}, "from": {from}, "sortBy": {"publishedAt"}, "language": {"en"}}
	case category != "":
		q.Set("category", category)
	}
	name := path + q.Encode()
	s.mu.Lock()
	p := s.news[name]
	if len(s.news) > 200 {
		clear(s.news)
	}
	s.mu.Unlock()
	if p != nil && time.Since(p.at) < NewsAge {
		return p.articles, nil
	}
	b, code, err := s.get(ctx, s.News+name, "X-Api-Key", key)
	if err != nil {
		return nil, errors.New("News service not available - try again later")
	}
	var v struct {
		Status, Code, Message string
		Articles              []Article
	}
	if err := json.Unmarshal(b, &v); err != nil || code != 200 || v.Status != "ok" {
		if v.Code == "" {
			return nil, fmt.Errorf("NewsAPI error: status %d", code)
		}
		return nil, fmt.Errorf("NewsAPI error: %s - %s", v.Code, v.Message)
	}
	var l []Article
	for _, a := range v.Articles {
		if a.Title != "" && a.Title != "[Removed]" {
			a.Title = strings.Join(strings.Fields(a.Title), " ")
			l = append(l, a)
		}
	}
	s.mu.Lock()
	s.news[name] = &newsPage{time.Now(), l}
	s.mu.Unlock()
	return l, nil
}
