package market

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestService(t *testing.T) {
	fail, calls := false, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case fail:
			http.Error(w, "no", 500)
		case r.URL.Path == "/v1/test/getcrumb":
			fmt.Fprintf(w, "key%d", calls)
		case r.URL.Path == "/v7/finance/quote" && r.FormValue("crumb") == "key1":
			http.Error(w, "old", 401)
		case r.URL.Path == "/v7/finance/quote":
			fmt.Fprint(w, `{"quoteResponse":{"result":[{"symbol":"IBM","longName":"Big Blue","regularMarketPrice":285.085,"marketState":"REGULAR"}]}}`)
		case r.URL.Path == "/stats/eurofxref/eurofxref-daily.xml":
			fmt.Fprint(w, `<e xmlns="x"><Cube><Cube time='2026-12-24'><Cube currency='USD' rate='1.07'/><Cube currency='JPY' rate='173.2'/></Cube></Cube></e>`)
		case r.URL.Path == "/v2/top-headlines":
			if r.Header.Get("X-Api-Key") != "k" {
				http.Error(w, `{"status":"error","code":"apiKeyInvalid","message":"wrong"}`, 401)
				return
			}
			fmt.Fprint(w, `{"status":"ok","articles":[{"source":{"name":"S"},"title":"A  b","publishedAt":"2026-12-24T10:00:00Z"},{"title":"[Removed]"}]}`)
		}
	}))
	defer srv.Close()
	s := &Service{Yahoo: srv.URL, ECB: srv.URL, News: srv.URL}
	ctx := context.Background()
	q, stale, err := s.Quotes(ctx, []string{"IBM", "NIX"}, time.Minute)
	if err != nil || stale || len(q) != 1 || q["IBM"].Name() != "Big Blue" || q["IBM"].Price != 285.085 {
		t.Fatal(q, stale, err)
	}
	fail = true
	if q, stale, err = s.Quotes(ctx, []string{"IBM"}, 0); err != nil || !stale || len(q) != 1 {
		t.Error(q, stale, err)
	}
	if _, _, err = s.Quotes(ctx, []string{"X"}, 0); err != ErrService {
		t.Error(err)
	}
	fail = false
	if r, err := s.Rates(ctx); err != nil || r.Date != "2026-12-24" || r.Euro["JPY"] != 173.2 {
		t.Error(r, err)
	}
	if l, err := s.Articles(ctx, "k", "us", "business", ""); err != nil || len(l) != 1 || l[0].Title != "A b" {
		t.Error(l, err)
	}
	if _, err := s.Articles(ctx, "bad", "us", "science", ""); err == nil || err.Error() != "NewsAPI error: apiKeyInvalid - wrong" {
		t.Error(err)
	}
}

func TestTrading(t *testing.T) {
	for at, want := range map[string]bool{"2026-12-23T15:00:00Z": true, "2026-12-23T14:00:00Z": false, "2026-12-26T16:00:00Z": false, "2026-07-01T13:31:00Z": true, "2026-07-01T20:00:00Z": false} {
		x, _ := time.Parse(time.RFC3339, at)
		if trading(x) != want {
			t.Error(at)
		}
	}
}
