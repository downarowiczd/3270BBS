package bbs

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/market"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const (
	maxStocks = 15
	quoteAge  = 30 * time.Second // of the Stock Quotron
	alertMove = 5.0              // percent since the last refresh
)

// stocks is the watch list of the user.
func (st *Station) stocks() []string {
	var l []string
	for _, x := range strings.FieldsFunc(st.Prefs().Stocks, func(r rune) bool { return r == ',' || r == ' ' }) {
		if x = market.CleanSymbol(x); x != "" && len(l) < maxStocks {
			l = append(l, x)
		}
	}
	if l == nil {
		l = []string{"IBM"}
	}
	return l
}

func comma(f float64) string {
	s := fmt.Sprintf("%.2f", math.Abs(f))
	for i := len(s) - 6; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if f < 0 {
		s = "-" + s
	}
	return s
}

func upDown(f float64) Color {
	if f < 0 {
		return red
	}
	return green
}

// amount writes a large number in millions, billions or trillions.
func amount(f float64) string {
	switch {
	case f == 0:
		return "N/A"
	case f >= 1e12:
		return fmt.Sprintf("%.2fT", f/1e12)
	case f >= 1e9:
		return fmt.Sprintf("%.2fB", f/1e9)
	}
	return fmt.Sprintf("%.2fM", f/1e6)
}

func known(format string, f float64) string {
	if f == 0 {
		return "N/A"
	}
	return fmt.Sprintf(format, f)
}

// quotron is the Stock Quotron.
func (s *Session) quotron() {
	auto, msg := false, ""
	var quotes map[string]market.Quote
	var stale bool
	var asked time.Time
	wait := 2 * time.Minute
	if s.User().Admin.On() {
		wait = 6 * time.Second
	}
	var alert string
	load := func() {
		ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
		defer stop()
		before := quotes
		l := s.stocks()
		q, old, err := s.srv.market.Quotes(ctx, append([]string{"^DJI", "^IXIC"}, l...), quoteAge)
		asked, stale, msg = time.Now(), old, ""
		if err != nil {
			log.Printf("stock quotes: %v", err)
			msg = "Yahoo Finance unavailable - try again later"
			if auto {
				msg = "Yahoo Finance unavailable - auto-refresh paused"
				auto = false
			}
			return
		}
		quotes = q
		for _, x := range l {
			if a, b := before[x].Price, q[x].Price; a > 0 && b > 0 && math.Abs(b/a-1)*100 >= alertMove && alert == "" {
				alert = priceAlert(x, (b/a-1)*100)
			}
		}
	}
	load()
	for {
		s.at("stocks")
		p := s.quotronPanel(quotes, auto, stale, msg)
		if alert != "" {
			s.tell(p, 50, yellow, "|R"+middle("ABNORMAL PRICE CHANGE DETECTED", 48), "", "|T"+middle(alert, 48), "|B"+middle("Press ENTER to continue", 48))
			alert = ""
			continue
		}
		every := time.Duration(0)
		if auto {
			every = max(time.Until(asked.Add(2*time.Minute)), 100*time.Millisecond)
		}
		r, tick := s.ShowFor(p, every, nil)
		msg = ""
		if tick {
			if !s.srv.market.Open(time.Now()) {
				auto = false
			}
			load()
			continue
		}
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F4:
			if s.editStocks() {
				load()
			}
		case tn3270.F6:
			switch {
			case auto:
				auto = false
			case !s.srv.market.Open(time.Now()):
				msg = "Auto-refresh not enabled: Market is currently closed"
			default:
				auto = true
			}
		case tn3270.F7:
			if s.User().Admin.On() {
				alert = priceAlert(s.stocks()[0], 20)
			}
		case tn3270.F10:
			s.marketNews(p)
		case tn3270.KeyEnter:
			if left := time.Until(asked.Add(wait)); left > 0 {
				msg = fmt.Sprintf("Please wait %.0f seconds before refreshing again", math.Ceil(left.Seconds()))
				continue
			}
			load()
		}
	}
}

func priceAlert(symbol string, percent float64) string {
	how := "increase"
	if percent < 0 {
		how = "decrease"
	}
	return fmt.Sprintf("Stock %s has seen a %.2f%% %s", symbol, math.Abs(percent), how)
}

// middle centers a text in w columns.
func middle(t string, w int) string {
	return strings.Repeat(" ", max(0, (w-tn3270.Width(t))/2)) + t
}

func (s *Session) quotronPanel(quotes map[string]market.Quote, auto, stale bool, msg string) *Panel {
	p := s.panel()
	now := time.Now()
	zone := func(name string) time.Time {
		if l, err := time.LoadLocation(name); err == nil {
			return now.In(l)
		}
		return now.UTC()
	}
	p.Text(0, 34, white, "Quote Terminal")
	p.Text(1, 2, green, "NY Time:").Text(1, 11, white, zone("America/New_York").Format("15:04:05 MST"))
	p.Text(1, 26, green, "Market:").Text(1, 46, blue, "Auto-refresh:")
	open := s.srv.market.Open(now)
	if open {
		p.Text(1, 34, green, "OPEN")
	} else {
		p.Text(1, 34, red, "CLOSED")
	}
	if auto {
		p.Text(1, 60, green, "ON (120s)")
	} else {
		p.Text(1, 60, red, "OFF")
	}
	for i, x := range []string{"^DJI", "^IXIC"} {
		c, q := 2+39*i, quotes[x]
		p.Text(2, c, green, []string{"Dow Jones", "NASDAQ"}[i]).Text(2, []int{12, 48}[i], upDown(q.Change), tn3270.Cut(comma(q.Price), 7))
		p.Text(2, []int{20, 56}[i], upDown(q.Change), fmt.Sprintf("%+.2f (%+.2f%%)", q.Change, q.Percent))
	}
	p.Text(3, 2, turquoise, "Symbol  Price     Change          Div.  High   Low   Volume   52W H/L")
	p.Text(4, 2, blue, strings.Repeat("*", 77))
	for i, x := range s.stocks() {
		q, r := quotes[x], 5+i
		div := "-"
		if q.DividendYield > 0 {
			div = fmt.Sprintf("%.1f%%", q.DividendYield)
		}
		volume := "0"
		switch {
		case q.Volume >= 1e9:
			volume = fmt.Sprintf("%.1fB", q.Volume/1e9)
		case q.Volume >= 1e6:
			volume = fmt.Sprintf("%.1fM", q.Volume/1e6)
		case q.Volume >= 1e3:
			volume = fmt.Sprintf("%.1fK", q.Volume/1e3)
		case q.Volume > 0:
			volume = fmt.Sprintf("%.0f", q.Volume)
		}
		c := upDown(q.Change)
		p.Text(r, 2, white, tn3270.Cut(x, 7)).Text(r, 10, c, fmt.Sprintf("%9s", tn3270.Cut(comma(q.Price), 9)))
		p.Text(r, 20, c, tn3270.Cut(fmt.Sprintf("%+.2f (%+.2f%%)", q.Change, q.Percent), 15))
		p.Text(r, 36, white, div).Text(r, 42, white, tn3270.Cut(fmt.Sprintf("%.2f", q.High), 6)).Text(r, 49, white, tn3270.Cut(fmt.Sprintf("%.2f", q.Low), 5))
		p.Text(r, 55, white, volume).Text(r, 64, white, tn3270.Cut(fmt.Sprintf("%.1f/%.1f", q.YearHigh, q.YearLow), 15))
	}
	p.Text(-3, 3, green, fmt.Sprintf("UTC: %s  London: %s  Berlin: %s  Tel Aviv: %s  Tokyo: %s", now.UTC().Format("15:04"), zone("Europe/London").Format("15:04"),
		zone("Europe/Berlin").Format("15:04"), zone("Asia/Jerusalem").Format("15:04"), zone("Asia/Tokyo").Format("15:04")))
	switch {
	case msg != "":
		p.Text(-2, 1, red, tn3270.Cut(msg, 78))
	case stale:
		p.Text(-2, 1, yellow, "* = Cached data (API temporarily unavailable)")
	case !open && len(quotes) > 0:
		p.Text(-2, 1, yellow, "*** Showing Previous Closing Data ***")
	}
	keys(p, blue, "  F3=Cancel     F4=Add Stocks    F6=Toggle Auto-refresh F10=News")
	return p.Cursor(p.Rows-1, 0)
}

// editStocks changes the watch list. It returns true if it was saved.
func (s *Session) editStocks() bool {
	value, msg := strings.Join(s.stocks(), ","), ""
	for {
		p := s.panel()
		p.Text(0, 24, white, "Add or Edit Stock Symbols")
		p.Text(2, 2, green, "Enter stock symbols separated by commas (e.g. AAPL,MSFT,TSLA)")
		p.Text(4, 2, green, ">")
		input(p, "stocks", 4, 4, 75, value, red)
		p.Text(6, 4, blue, "Examples: AAPL (Apple), MSFT (Microsoft), AMZN (Amazon), GOOGL (Google)")
		message(p, msg)
		keys(p, blue, "  F3=Cancel     ENTER=Save")
		r := s.Show(p.CursorTo("stocks"))
		value, msg = field(r, "stocks"), ""
		switch r.Key {
		case tn3270.F3:
			return false
		case tn3270.KeyEnter:
			var l []string
			for _, x := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
				c := market.CleanSymbol(x)
				if c == "" {
					msg = "Not a stock symbol: " + x
				}
				l = append(l, c)
			}
			if len(l) > maxStocks {
				msg = fmt.Sprintf("Too many symbols. Maximum allowed is %d.", maxStocks)
			}
			if msg != "" {
				continue
			}
			pr := s.Prefs()
			pr.Stocks = strings.Join(l, ",")
			s.savePrefs(pr)
			return true
		}
	}
}

func (s *Session) marketNews(p *Panel) {
	ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	news, err := s.srv.market.Headlines(ctx)
	lines := []string{"|Y" + middle("Latest Market News", 66), ""}
	n := p.Rows - 11
	switch {
	case err != nil:
		log.Printf("market news: %v", err)
		lines = append(lines, "|RMarket news is not available - try again later")
	case len(news) == 0:
		lines = append(lines, "|WNo market news available at this time.")
	}
	for i := 0; i < min(n, len(news)); i++ {
		lines = append(lines, "|W - "+tn3270.Ellipsis(asciiText(news[i]), 62))
	}
	for len(lines) < n+2 {
		lines = append(lines, "")
	}
	s.tell(p, 70, yellow, append(lines, "|B"+middle("Press ENTER to return", 66))...)
}

// asciiText replaces quotes and dashes that few terminals have.
func asciiText(t string) string {
	return strings.NewReplacer("‘", "'", "’", "'", "“", `"`, "”", `"`, "–", "-", "—", "-", "…", "...", "\u00a0", " ").Replace(t)
}

// stockCommand is STOCK on the menus.
func (s *Session) stockCommand(arg string) {
	m := &s.menu
	if arg == "" {
		m.msg = "Usage: STOCK <symbol>"
		return
	}
	symbol := market.CleanSymbol(arg)
	if symbol == "" {
		m.msg = "No quote found for " + tn3270.Cut(strings.ToUpper(arg), 20)
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	l, _, err := s.srv.market.Quotes(ctx, []string{symbol}, 10*time.Minute)
	if err != nil {
		m.msg = err.Error()
		return
	}
	q, ok := l[symbol]
	if !ok {
		m.msg = "No quote found for " + symbol
		return
	}
	m.quote, m.window = &q, "stock"
}

func stockWindow(p *Panel, q *market.Quote) {
	const w = 68
	row, col := 6, 7
	blank := make([]string, 9)
	popup(p, row, col, w, green, blank...)
	name := tn3270.Ellipsis(asciiText(q.Name()), w-8-len(q.Symbol)) + " (" + q.Symbol + ")"
	p.Text(row+1, col+2, green, name)
	put := func(r, c int, label, value string) {
		p.Text(row+r, col+c, green, label).Text(row+r, col+c+13, white, value)
	}
	price := strings.TrimSpace(comma(q.Price) + " " + q.Currency)
	put(3, 2, "Price. . . :", price)
	p.Text(row+3, col+18+len(price), upDown(q.Percent), fmt.Sprintf("%+.2f%%", q.Percent))
	volume := "N/A"
	if q.Volume > 0 {
		volume = fmt.Sprintf("%.2fM", q.Volume/1e6)
	}
	put(4, 2, "Volume . . :", volume)
	put(4, 32, "P/E (ttm). :", known("%.2f", q.PE))
	put(5, 2, "Market cap :", amount(q.Cap))
	div := "N/A"
	switch {
	case q.Dividend > 0 && q.DividendYield > 0:
		div = fmt.Sprintf("%.2f (%.2f%%)", q.Dividend, q.DividendYield)
	case q.Dividend > 0:
		div = fmt.Sprintf("%.2f", q.Dividend)
	case q.DividendYield > 0:
		div = fmt.Sprintf("(%.2f%%)", q.DividendYield)
	}
	put(5, 32, "Fwd div/yld:", div)
	year := "N/A"
	if q.YearLow > 0 && q.YearHigh > 0 {
		year = comma(q.YearLow) + " - " + comma(q.YearHigh)
	}
	put(6, 2, "52-wk range:", year)
	p.Text(row+8, col+2, yellow, "Press any key to close")
}

var currencies = []string{"USD", "EUR", "CHF", "CAD", "AUD", "GBP", "PLN", "JPY"}

// forex shows what the most important currencies are worth in each other.
func (s *Session) forex() {
	s.at("forex")
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	rates, err := s.srv.market.Rates(ctx)
	p := s.panel()
	if err != nil {
		p.Text(2, 23, white, "Cross Rates Table")
		p.Text(5, 4, red, err.Error())
	} else {
		p.Text(2, 23, white, "Cross Rates Table, Date: "+rates.Date)
		for i, c := range currencies {
			p.Text(4, 10+8*i, white, c).Text(6+i, 4, turquoise, c)
			if rates.Euro[c] == 0 {
				p.Text(15, 4, red, "Missing exchange rate for "+c)
				continue
			}
			for j, d := range currencies {
				if rates.Euro[d] > 0 {
					p.Text(6+i, 10+8*j, white, fmt.Sprintf("%.4f", rates.Euro[d]/rates.Euro[c]))
				}
			}
		}
		p.Text(16, 4, green, "Note: Cross rates are calculated from EUR base rates").Text(17, 4, green, "Source: European Central Bank daily reference rates")
	}
	p.Text(-2, 3, blue, "F3/Enter=Return to Extended Menu")
	for p.Cursor(p.Rows-1, 0); ; {
		if r := s.Show(p); r.Key == tn3270.F3 || r.Key == tn3270.KeyEnter {
			return
		}
	}
}

// tickerText is the running text about the user's stocks. The colors belong
// to its characters.
func (st *Station) tickerText() ([]rune, []Color) {
	symbols := append([]string{"^DJI", "^IXIC"}, st.stocks()...)
	if time.Now().Unix() > st.tickerRetry.Load() && st.tickerBusy.CompareAndSwap(false, true) {
		go func() {
			defer st.tickerBusy.Store(false)
			ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			if l, _, err := st.srv.market.Quotes(ctx, symbols, 2*time.Minute); err == nil {
				st.tickerQuotes.Store(&l)
			} else {
				st.tickerRetry.Store(time.Now().Add(time.Minute).Unix())
			}
		}()
	}
	quotes := st.tickerQuotes.Load()
	if quotes == nil {
		return nil, nil
	}
	var text []rune
	var colors []Color
	add := func(c Color, t string) {
		for _, r := range t {
			text, colors = append(text, r), append(colors, c)
		}
	}
	for _, x := range symbols {
		q, ok := (*quotes)[x]
		if !ok {
			continue
		}
		name := map[string]string{"^DJI": "DOW", "^IXIC": "NASDAQ"}[x]
		if name == "" {
			name = x
		}
		add(white, "   "+name+" ")
		add(upDown(q.Percent), fmt.Sprintf("%s %+.2f%%", comma(q.Price), q.Percent))
	}
	return text, colors
}

const tickerStep = 125 * time.Millisecond

// drawTicker puts the running text on a row, moved on by the time of day.
func (st *Station) drawTicker(p *Panel, row int, text []rune, colors []Color) {
	if len(text) == 0 {
		return
	}
	at := int(time.Now().UnixMilli() / tickerStep.Milliseconds() % int64(len(text)))
	p.Text(row, 0, white, strings.Repeat(" ", p.Cols-1))
	for c := range p.Cols - 1 {
		i := (at + c) % len(text)
		p.Text(row, c, colors[i], string(text[i]))
	}
}

// showMenu shows a menu, with the ticker on it while the market is open.
func (s *Session) showMenu(p *Panel, every time.Duration, ticker bool) (Response, bool) {
	if !ticker || !s.Prefs().Ticker || !s.srv.market.Open(time.Now()) {
		return s.ShowFor(p, every, s.wake())
	}
	var text []rune
	var colors []Color
	var fresh time.Time
	for end := time.Now().Add(every); ; {
		if time.Since(fresh) > 5*time.Second {
			fresh = time.Now()
			if t, c := s.tickerText(); t != nil {
				text, colors = t, c
			}
		}
		q := p.Clone()
		s.drawTicker(q, -2, text, colors)
		start := time.Now()
		r, tick := s.ShowFor(q, tickerStep, s.wake())
		if !tick || time.Now().After(end) || time.Since(start) < tickerStep/2 {
			return r, tick
		}
	}
}
