package bbs

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/market"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

var newsKinds = []struct {
	col         int
	field, name string
	category    string
}{{1, "business", "Business", "business"}, {12, "tech", "Tech", "technology"}, {19, "general", "General", "general"}, {29, "sports", "Sports", "sports"},
	{38, "health", "Health", "health"}, {47, "science", "Science", "science"}, {57, "us", "US", ""}, {62, "il", "IL", ""}}

// newsScreen shows the headlines of newsapi.org.
func (s *Session) newsScreen() {
	marks, topic, top := map[string]bool{"us": true}, "", 0
	var list []market.Article
	msg := ""
	var at time.Time
	load := func() {
		at = time.Now()
		list, msg = nil, ""
		key := s.srv.Cfg().NewsAPIKey
		if key == "" {
			msg = "News API key not configured in 3270bbs.cnf. Add: newsapikey=YOUR_KEY"
			return
		}
		country := "us"
		if marks["il"] && !marks["us"] {
			country = market.Israel
		}
		category := ""
		for _, k := range newsKinds {
			if marks[k.field] && k.category != "" {
				category = k.category
				break
			}
		}
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		l, err := s.srv.market.Articles(ctx, key, country, category, topic)
		switch {
		case err != nil:
			msg = err.Error()
			log.Printf("news: %v", err)
		case len(l) == 0:
			msg = "No news articles available. Press Enter to refresh."
		}
		list = l
	}
	load()
	for {
		s.at("news")
		p := s.panel()
		p.Text(0, 1, green, "NEWS HEADLINES - Refreshes every 10 minutes").Text(0, 61, blue, s.now().Format("02Jan06 15:04"))
		for _, k := range newsKinds {
			v := "_"
			if marks[k.field] {
				v = "/"
			}
			input(p, k.field, 1, k.col, 1, v, turquoise)
			p.Text(1, k.col+2, yellow, k.name)
		}
		p.Text(2, 1, green, "Topics:").Text(2, 53, blue, "Updated: "+s.local2(at).Format("15:04:05"))
		input(p, "topic", 2, 9, 41, topic, turquoise)
		size := p.Rows - 5
		top = max(0, min(top, len(list)-size))
		for i, a := range list[min(top, len(list)):min(len(list), top+size)] {
			p.Text(3+i, 1, blue, s.local2(a.PublishedAt).Format("15:04")).Text(3+i, 7, turquoise, tn3270.Cut(asciiText(a.Source.Name), 12))
			p.Text(3+i, 20, green, tn3270.Ellipsis(asciiText(a.Title), p.Cols-21))
		}
		if msg != "" {
			p.Text(3, 1, yellow, tn3270.Cut(msg, 78))
		}
		legend := "F1=Help  F3=Exit  Enter=Refresh"
		if len(list) > size {
			legend = "F1=Help  F3=Exit  F7=Up  F8=Down  Enter=Refresh or open the headline"
		}
		keys(p, blue, legend)
		r, tick := s.ShowFor(p.CursorTo("topic"), max(time.Until(at.Add(market.NewsAge)), time.Second), nil)
		if tick {
			load()
			continue
		}
		switch r.Key {
		case tn3270.F1:
			s.newsHelp(p)
		case tn3270.F3:
			return
		case tn3270.F7:
			top -= size
		case tn3270.F8:
			top += size
		case tn3270.KeyEnter:
			if i := top + r.Row - 3; r.Row >= 3 && r.Row < 3+size && i < len(list) {
				s.newsArticle(p, list[i])
				continue
			}
			for _, k := range newsKinds {
				v := field(r, k.field)
				marks[k.field] = v != "" && v != "_"
			}
			topic = field(r, "topic")
			load()
		}
	}
}

func (s *Session) newsHelp(p *Panel) {
	s.tell(p, 57, turquoise, "|T NEWS SCREEN HELP", "", " CATEGORY SELECTORS:", "   Type any character (like / or s) in the selector", "   field next to a category to select it.",
		"   Clear the field to deselect.", "", " TOPIC SEARCH:", "   If you enter text in the Topic field, the news", "   will search ALL categories for that keyword.",
		"   Category selectors are ignored when Topic is set.", "", " Press ENTER to refresh with your selections.", " The screen auto-refreshes every 10 minutes.", "",
		" Position cursor on a headline and press ENTER to", " view the full article in a popup window.", "", " F1 = Toggle this help", " F3 = Return to the menu")
}

func (s *Session) newsArticle(p *Panel, a market.Article) {
	const w = 74
	var lines []string
	add := func(color, text string) {
		for _, l := range fold([]string{asciiText(text)}, w-4) {
			lines = append(lines, color+l)
		}
	}
	add("|Y", a.Title)
	add("|T", fmt.Sprintf("Source: %s  |  %s", a.Source.Name, s.local2(a.PublishedAt).Format("02 Jan 2006 15:04")))
	lines = append(lines, "|B"+strings.Repeat("-", w-4))
	add("|G", a.Description)
	if c, _, _ := strings.Cut(a.Content, " [+"); c != "" && !strings.HasPrefix(a.Description, strings.TrimSuffix(c, "…")) {
		lines = append(lines, "")
		add("|G", c)
	}
	if n := p.Rows - 6; len(lines) > n {
		lines = append(lines[:n-1], "|G...")
	}
	lines = append(lines, "", "|BPress any key to close")
	s.tell(p, w, turquoise, lines...)
}

// newsCommand is NEWS on the menus.
func (s *Session) newsCommand() {
	if s.srv.Cfg().NewsAPIKey == "" {
		s.menu.msg = "News feature not configured"
		return
	}
	s.newsScreen()
}
