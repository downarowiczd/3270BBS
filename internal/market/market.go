// Package market fetches stock quotes, exchange rates and news headlines, and
// keeps them for a while so that many users cause few requests.
package market

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Quote is the price of a stock or the value of an index. Zero values are
// not known.
type Quote struct {
	Symbol        string  `json:"symbol"`
	ShortName     string  `json:"shortName"`
	LongName      string  `json:"longName"`
	Currency      string  `json:"currency"`
	State         string  `json:"marketState"`
	Price         float64 `json:"regularMarketPrice"`
	Change        float64 `json:"regularMarketChange"`
	Percent       float64 `json:"regularMarketChangePercent"`
	High          float64 `json:"regularMarketDayHigh"`
	Low           float64 `json:"regularMarketDayLow"`
	Volume        float64 `json:"regularMarketVolume"`
	YearHigh      float64 `json:"fiftyTwoWeekHigh"`
	YearLow       float64 `json:"fiftyTwoWeekLow"`
	PE            float64 `json:"trailingPE"`
	Cap           float64 `json:"marketCap"`
	Dividend      float64 `json:"dividendRate"`
	DividendYield float64 `json:"dividendYield"` // percent

	at time.Time
}

// Name is the full name of the company.
func (q Quote) Name() string {
	for _, n := range []string{q.LongName, q.ShortName} {
		if n != "" {
			return n
		}
	}
	return q.Symbol
}

var (
	ErrSlow    = errors.New("Yahoo Finance is not responding")
	ErrService = errors.New("Stock quote unavailable - Yahoo Finance error")
	errStatus  = errors.New("unexpected status")
)

// Service fetches and keeps market data. The zero value is ready to use.
type Service struct {
	Yahoo, ECB, News string // base addresses, for tests

	once   sync.Once
	client *http.Client
	mu     sync.Mutex
	quotes map[string]Quote
	crumb  string
	rates  *Rates
	news   map[string]*newsPage
	head   []string // market headlines
	headAt time.Time
}

func (s *Service) init() {
	jar, _ := cookiejar.New(nil)
	s.client = &http.Client{Jar: jar, Timeout: 10 * time.Second}
	s.quotes, s.news = map[string]Quote{}, map[string]*newsPage{}
	for p, v := range map[*string]string{&s.Yahoo: "https://query1.finance.yahoo.com", &s.ECB: "https://www.ecb.europa.eu", &s.News: "https://newsapi.org"} {
		if *p == "" {
			*p = v
		}
	}
}

func (s *Service) get(ctx context.Context, address string, head ...string) ([]byte, int, error) {
	s.once.Do(s.init)
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	for i := 0; i+1 < len(head); i += 2 {
		req.Header.Set(head[i], head[i+1])
	}
	r, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	return b, r.StatusCode, err
}

// CleanSymbol returns a ticker symbol in capitals, or "" if it cannot be one.
func CleanSymbol(t string) string {
	t = strings.ToUpper(strings.TrimSpace(t))
	if len(t) > 15 || strings.ContainsFunc(t, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("^.-=", r))
	}) {
		return ""
	}
	return t
}

// Quotes returns what is known about the symbols. Those that are not older
// than age come from the cache. When Yahoo does not answer, older ones are
// returned, and stale is set.
func (s *Service) Quotes(ctx context.Context, symbols []string, age time.Duration) (found map[string]Quote, stale bool, err error) {
	s.once.Do(s.init)
	found = map[string]Quote{}
	var ask []string
	s.mu.Lock()
	for _, x := range symbols {
		if q, ok := s.quotes[x]; ok && time.Since(q.at) < age {
			found[x] = q
		} else {
			ask = append(ask, x)
		}
	}
	s.mu.Unlock()
	if len(ask) == 0 {
		return found, false, nil
	}
	fresh, err := s.fetch(ctx, ask)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		for _, x := range ask {
			if q, ok := s.quotes[x]; ok {
				found[x], stale = q, true
			}
		}
		if stale {
			err = nil
		}
		return found, stale, err
	}
	if len(s.quotes) > 2000 {
		clear(s.quotes)
	}
	for _, q := range fresh {
		q.at = time.Now()
		s.quotes[q.Symbol], found[q.Symbol] = q, q
	}
	return found, false, nil
}

func (s *Service) fetch(ctx context.Context, symbols []string) ([]Quote, error) {
	for try := 0; ; try++ {
		s.mu.Lock()
		crumb := s.crumb
		s.mu.Unlock()
		if crumb == "" {
			// Yahoo hands out a cookie first and then a key that belongs to it.
			if s.Yahoo == "https://query1.finance.yahoo.com" {
				if _, _, err := s.get(ctx, "https://fc.yahoo.com/"); err != nil {
					return nil, service(ctx, err)
				}
			}
			b, code, err := s.get(ctx, s.Yahoo+"/v1/test/getcrumb")
			if err != nil || code != 200 || len(b) == 0 || len(b) > 64 {
				return nil, service(ctx, err)
			}
			crumb = string(b)
			s.mu.Lock()
			s.crumb = crumb
			s.mu.Unlock()
		}
		b, code, err := s.get(ctx, s.Yahoo+"/v7/finance/quote?"+url.Values{"symbols": {strings.Join(symbols, ",")}, "crumb": {crumb}}.Encode())
		if (code == 401 || code == 403) && try == 0 {
			s.mu.Lock()
			s.crumb = ""
			s.mu.Unlock()
			continue
		}
		var v struct {
			QuoteResponse struct{ Result []Quote }
		}
		if err != nil || code != 200 || json.Unmarshal(b, &v) != nil {
			return nil, service(ctx, err)
		}
		return v.QuoteResponse.Result, nil
	}
}

func service(ctx context.Context, err error) error {
	var t interface{ Timeout() bool }
	if ctx.Err() != nil || errors.As(err, &t) && t.Timeout() {
		return ErrSlow
	}
	return ErrService
}

// Open tells if the New York Stock Exchange is trading. The state that comes
// with a quote knows the holidays; without one the clock has to do.
func (s *Service) Open(now time.Time) bool {
	s.once.Do(s.init)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range []string{"^DJI", "^IXIC"} {
		if q, ok := s.quotes[x]; ok && now.Sub(q.at) < 10*time.Minute && q.State != "" {
			return q.State == "REGULAR"
		}
	}
	return trading(now)
}

func trading(now time.Time) bool {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		return false
	}
	now = now.In(ny)
	m := now.Hour()*60 + now.Minute()
	return now.Weekday() != time.Saturday && now.Weekday() != time.Sunday && m >= 9*60+30 && m < 16*60
}

// Rates are the reference rates of the European Central Bank: what one euro
// is worth.
type Rates struct {
	Date string
	Euro map[string]float64
	at   time.Time
}

// Rates returns the exchange rates of today.
func (s *Service) Rates(ctx context.Context) (*Rates, error) {
	s.once.Do(s.init)
	s.mu.Lock()
	r := s.rates
	s.mu.Unlock()
	if r != nil && time.Since(r.at) < time.Hour {
		return r, nil
	}
	b, code, err := s.get(ctx, s.ECB+"/stats/eurofxref/eurofxref-daily.xml")
	if err != nil || code != 200 {
		if r != nil {
			return r, nil
		}
		return nil, errors.New("ECB exchange rates unavailable - try again later")
	}
	var v struct {
		Cube struct {
			Cube struct {
				Time string `xml:"time,attr"`
				Cube []struct {
					Currency string `xml:"currency,attr"`
					Rate     string `xml:"rate,attr"`
				}
			}
		}
	}
	r = &Rates{Euro: map[string]float64{"EUR": 1}, at: time.Now()}
	if xml.Unmarshal(b, &v) != nil || len(v.Cube.Cube.Cube) == 0 {
		return nil, errors.New("Error processing exchange rates - try again later")
	}
	r.Date = v.Cube.Cube.Time
	for _, c := range v.Cube.Cube.Cube {
		if f, err := strconv.ParseFloat(c.Rate, 64); err == nil && f > 0 {
			r.Euro[c.Currency] = f
		}
	}
	s.mu.Lock()
	s.rates = r
	s.mu.Unlock()
	return r, nil
}

// Headlines returns the latest news about the markets.
func (s *Service) Headlines(ctx context.Context) ([]string, error) {
	s.once.Do(s.init)
	s.mu.Lock()
	l, at := s.head, s.headAt
	s.mu.Unlock()
	if len(l) > 0 && time.Since(at) < 10*time.Minute {
		return l, nil
	}
	base := s.Yahoo
	if base == "https://query1.finance.yahoo.com" {
		base = "https://feeds.finance.yahoo.com"
	}
	b, code, err := s.get(ctx, base+"/rss/2.0/headline?s=%5EGSPC,SPY&region=US&lang=en-US")
	if err == nil && code != 200 {
		err = fmt.Errorf("%w %d", errStatus, code)
	}
	var v struct {
		Channel struct {
			Item []struct {
				Title string `xml:"title"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err == nil {
		err = xml.Unmarshal(b, &v)
	}
	if err != nil {
		if len(l) > 0 {
			return l, nil
		}
		return nil, err
	}
	l = nil
	for _, i := range v.Channel.Item {
		if t := strings.Join(strings.Fields(i.Title), " "); t != "" {
			l = append(l, t)
		}
	}
	s.mu.Lock()
	s.head, s.headAt = l, time.Now()
	s.mu.Unlock()
	return l, nil
}
