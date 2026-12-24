package bbs

import (
	"cmp"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const wordleGuesses = 6

// wordleTexts is what the game says in one language.
type wordleTexts struct {
	file                                   string
	title, subtitle, enter, yours, left    string
	won, lost, notCounted, again           string
	suggestions, none                      string
	empty, length, invalid                 string
	keys, legend, explanation, unavailable string
	common                                 []string // proposals before the first guess
}

var wordleLanguages = []wordleTexts{
	{
		file:  "wordle.dict",
		title: "WORDLE in English!", subtitle: "Guess the 5-letter word!",
		enter: "Enter your guess:", yours: "Your Guesses:", left: "Remaining attempts: %d",
		won: "Congratulations! You won!", lost: "Game Over! The word was: %s",
		notCounted: "Statistics not updated due to AI usage", again: "Press Enter for new game",
		suggestions: "AI Suggestions:", none: "No suggestions found",
		empty: "Please enter a guess", length: "Guess must be exactly %d letters", invalid: "Not a valid word",
		keys:   "F3=Games Menu  F5=AI  F10=Statistics  F12=German  Enter=Submit Guess",
		legend: "Color Legend:", explanation: "Green=Correct  Yellow=Wrong Position  Red=Not in Word  White=Unused",
		unavailable: "Error loading word list",
		common:      []string{"AROSE", "STEAL", "ABOUT", "PRICE", "PLANT"},
	},
	{
		file:  "wordle.german.dict",
		title: "WORDLE auf Deutsch!", subtitle: "Umlautworte sind nicht im Bestand",
		enter: "Gib dein Wort ein", yours: "Deine Worte:", left: "Verbleibende Versuche: %d",
		won: "Glueckwunsch! Du hast gewonnen!", lost: "Spiel vorbei! Das Wort war: %s",
		notCounted: "Statistiken aufgrund von KI-Nutzung nicht aktualisiert", again: "Druecke Enter fuer neues Spiel",
		suggestions: "KI-Vorschlaege:", none: "Keine Vorschlaege gefunden",
		empty: "Bitte gib ein Wort ein", length: "Wort muss genau %d Buchstaben haben", invalid: "Kein gueltiges Wort",
		keys:   "F3=Spielemenu F5=KI F10=Statistiken F12=Italienisch Enter=Verarbeiten",
		legend: "Farblegende:", explanation: "Gruen=Richtig  Gelb=Falsche Position  Rot=Nicht im Wort  Weiss=Unbenutzt",
		unavailable: "Die Wortliste kann nicht geladen werden",
		common:      []string{"STEIN", "KRAFT", "WAGEN", "WEISE", "PLATZ"},
	},
	{
		file:  "wordle.italian.dict",
		title: "WORDLE in Italiano!", subtitle: "Indovina la parola di 5 lettere!",
		enter: "La tua parola:", yours: "Le tue parole:", left: "Tentativi rimanenti: %d",
		won: "Congratulazioni! Hai vinto!", lost: "Hai perso La parola era: %s",
		notCounted: "Statistiche non aggiornate per uso dell'IA", again: "Premi invio per nuovo gioco",
		suggestions: "Suggerimenti IA:", none: "Nessun suggerimento trovato",
		empty: "Inserisci una parola", length: "La parola deve avere esattamente %d lettere", invalid: "Parola non valida",
		keys:   "F3=Menu   F5=IA  F10=Statistiche  F12=Inglese  Enter=Invia",
		legend: "Legenda Colori:", explanation: "Verde=Corretto  Giallo=Posizione errata  Rosso=Non compare  Bianco=Non Usato",
		unavailable: "Impossibile caricare l'elenco delle parole",
		common:      []string{"AMORE", "PONTE", "CARTE", "TEMPO", "MONDO"},
	},
}

var wordleWords = struct {
	sync.Mutex
	m map[string][]string
}{m: map[string][]string{}}

// wordleList reads a dictionary, one word of five letters on each line.
func wordleList(file string) []string {
	wordleWords.Lock()
	defer wordleWords.Unlock()
	if w := wordleWords.m[file]; w != nil {
		return w
	}
	data, err := os.ReadFile(file)
	if err != nil {
		log.Printf("Wordle: %v", err)
		return nil
	}
	var out []string
	for _, w := range strings.Fields(strings.ToUpper(string(data))) {
		if isWord(w) {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	wordleWords.m[file] = out
	return out
}

func isWord(w string) bool {
	return len(w) == 5 && !strings.ContainsFunc(w, func(r rune) bool { return r < 'A' || r > 'Z' })
}

// judge colours the letters of a guess: green in place, yellow elsewhere in
// the word, red not in the word. A letter counts as often as the word has it.
func judge(secret, guess string) [5]Color {
	var out [5]Color
	var free [26]int
	for i := range out {
		if guess[i] == secret[i] {
			out[i] = green
		} else {
			free[secret[i]-'A']++
		}
	}
	for i := range out {
		if out[i] == green {
			continue
		}
		out[i] = red
		if c := guess[i] - 'A'; free[c] > 0 {
			free[c]--
			out[i] = yellow
		}
	}
	return out
}

// wordleStats is a user's line in the statistics file.
type wordleStats struct {
	user         string
	played, won  int
	streak, best int
	guesses      [wordleGuesses]int
}

func (x *wordleStats) rate() float64 { return 100 * float64(x.won) / float64(max(1, x.played)) }

func readWordle() []wordleStats {
	data, err := os.ReadFile(wordleRecords)
	if err != nil {
		return nil
	}
	var list []wordleStats
	for l := range strings.Lines(string(data)) {
		f := strings.Split(strings.TrimSpace(l), ",")
		if len(f) != 5+wordleGuesses || f[0] == "" {
			continue
		}
		var n [4 + wordleGuesses]int
		bad := false
		for i := range n {
			n[i], err = strconv.Atoi(strings.TrimSpace(f[i+1]))
			bad = bad || err != nil
		}
		if !bad {
			list = append(list, wordleStats{f[0], n[0], n[1], n[2], n[3], [wordleGuesses]int(n[4:])})
		}
	}
	return list
}

func wordleRecord(list []wordleStats, user string) *wordleStats {
	for i := range list {
		if strings.EqualFold(list[i].user, user) {
			return &list[i]
		}
	}
	return nil
}

// countWordle enters a finished game; guesses is 0 when it was lost.
func countWordle(user string, guesses int) error {
	scoreLock.Lock()
	defer scoreLock.Unlock()
	list := readWordle()
	x := wordleRecord(list, user)
	if x == nil {
		list = append(list, wordleStats{user: user})
		x = &list[len(list)-1]
	}
	x.played++
	if guesses > 0 {
		x.won++
		x.streak++
		x.best = max(x.best, x.streak)
		x.guesses[guesses-1]++
	} else {
		x.streak = 0
	}
	var b strings.Builder
	for _, x := range list {
		fmt.Fprintf(&b, "%s,%d,%d,%d,%d", x.user, x.played, x.won, x.streak, x.best)
		for _, n := range x.guesses {
			fmt.Fprintf(&b, ",%d", n)
		}
		b.WriteByte('\n')
	}
	return replaceFile(wordleRecords, []byte(b.String()))
}

// wordleGame is one word to guess.
type wordleGame struct {
	secret    string
	guesses   []string
	colors    [][5]Color
	letters   map[byte]Color
	proposals []string
	helped    bool // the machine has made proposals
	over, won bool
}

func newWordleGame(words []string) *wordleGame {
	g := &wordleGame{letters: map[byte]Color{}}
	if len(words) > 0 {
		g.secret = words[rand.IntN(len(words))]
	}
	return g
}

func (g *wordleGame) guess(w string) {
	c := judge(g.secret, w)
	g.guesses, g.colors, g.proposals = append(g.guesses, w), append(g.colors, c), nil
	rank := map[Color]int{red: 1, yellow: 2, green: 3}
	for i := range c {
		if rank[c[i]] > rank[g.letters[w[i]]] {
			g.letters[w[i]] = c[i]
		}
	}
	g.won = w == g.secret
	g.over = g.won || len(g.guesses) == wordleGuesses
}

// propose finds up to five words that agree with every guess so far.
func (g *wordleGame) propose(words, common []string) []string {
	if len(g.guesses) == 0 {
		return common
	}
	var fit []string
	for _, w := range words {
		ok := true
		for i, old := range g.guesses {
			ok = ok && w != old && judge(w, old) == g.colors[i]
		}
		if ok {
			fit = append(fit, w)
		}
	}
	rand.Shuffle(len(fit), func(i, j int) { fit[i], fit[j] = fit[j], fit[i] })
	return fit[:min(5, len(fit))]
}

func (g *wordleGame) panel(s *Session, t *wordleTexts, bad string) *Panel {
	p := s.panel()
	p.Text(0, 26, white, t.title).Text(1, 21, green, t.subtitle)
	p.Text(3, 6, white, t.enter)
	input(p, "wordleGuess", 3, 24, 5, "", green)
	p.Text(4, 2, red, bad).Text(5, 26, blue, t.yours)
	for i, w := range g.guesses {
		for j := range w {
			p.Text(6+i, 26+2*j, g.colors[i][j], w[j:j+1])
		}
	}
	p.Text(12, 6, turquoise, fmt.Sprintf(t.left, wordleGuesses-len(g.guesses)))
	for i, row := range []string{"QWERTYUIOP", "ASDFGHJKL", "ZXCVBNM"} {
		for j := range row {
			c, ok := g.letters[row[j]]
			if !ok {
				c = white
			}
			p.Text(14+i, []int{28, 29, 31}[i]+2*j, c, row[j:j+1])
		}
	}
	p.Text(18, 2, pink, t.legend).Text(19, 2, white, t.explanation)
	if g.proposals != nil {
		p.Text(3, 52, turquoise, t.suggestions)
		if len(g.proposals) == 0 {
			p.Text(4, 52, white, t.none)
		}
		for i, w := range g.proposals {
			p.Text(4+i, 52, white, fmt.Sprintf("%d. %s", i+1, w))
		}
	}
	if g.over {
		if g.won {
			p.Text(20, 16, green, t.won)
		} else {
			p.Text(20, 16, red, fmt.Sprintf(t.lost, g.secret))
		}
		if g.helped {
			p.Text(21, 16, yellow, t.notCounted)
		}
		p.Text(22, 21, white, t.again)
	}
	p.Text(-1, 2, blue, t.keys)
	return p.CursorTo("wordleGuess")
}

func (s *Session) wordle() {
	s.at("wordle")
	lang := 0
	words := wordleList(wordleLanguages[lang].file)
	g, bad := newWordleGame(words), ""
	for {
		t := &wordleLanguages[lang]
		if len(words) == 0 {
			bad = t.unavailable
		}
		r := s.Show(g.panel(s, t, bad))
		bad = ""
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F5:
			if !g.over && g.secret != "" {
				g.proposals, g.helped = g.propose(words, t.common), true
			}
		case tn3270.F10:
			s.wordleTop()
		case tn3270.F12:
			lang = (lang + 1) % len(wordleLanguages)
			words = wordleList(wordleLanguages[lang].file)
			g = newWordleGame(words)
		case tn3270.KeyEnter:
			w := strings.ToUpper(field(r, "wordleGuess"))
			switch {
			case g.over:
				g = newWordleGame(words)
			case g.secret == "":
			case w == "":
				bad = t.empty
			case len([]rune(w)) != 5:
				bad = fmt.Sprintf(t.length, 5)
			case !slices.Contains(words, w):
				bad = t.invalid
			default:
				g.guess(w)
				if g.over && !g.helped {
					n := 0
					if g.won {
						n = len(g.guesses)
					}
					if err := countWordle(s.User().Name, n); err != nil {
						log.Printf("Wordle statistics: %v", err)
					}
				}
			}
		}
	}
}

// wordleTop shows the user's statistics and the best players.
func (s *Session) wordleTop() {
	scoreLock.Lock()
	list := readWordle()
	scoreLock.Unlock()
	p := s.panel()
	p.Text(0, 26, white, "WORDLE STATISTICS")
	if x := wordleRecord(list, s.User().Name); x == nil || x.played == 0 {
		p.Text(1, 6, red, "You haven't played any games yet!")
	} else {
		p.Text(1, 3, green, fmt.Sprintf("Your Statistics (%s):", x.user))
		p.Text(2, 3, white, fmt.Sprintf("%-14s : %8d", "Games Played", x.played))
		p.Text(3, 3, white, fmt.Sprintf("%-14s : %8d", "Games Won", x.won))
		p.Text(4, 3, turquoise, fmt.Sprintf("%-14s : %8.1f%%", "Win Rate", x.rate()))
		p.Text(5, 3, yellow, fmt.Sprintf("%-14s : %8d", "Current Streak", x.streak))
		p.Text(6, 3, yellow, fmt.Sprintf("%-14s : %8d", "Max Streak", x.best))
		p.Text(8, 3, blue, "Guess Distribution:")
		most := max(1, slices.Max(x.guesses[:]))
		for i, n := range x.guesses {
			word := "guesses"
			if i == 0 {
				word = "guess"
			}
			p.Text(9+i, 3, white, fmt.Sprintf("  %d %-7s: %-25s (%d)", i+1, word, strings.Repeat("*", (25*n+most-1)/most), n))
		}
	}
	// The table holds those who have played at least half as often as the average.
	total, players := 0, 0
	for _, x := range list {
		if x.played > 0 {
			total, players = total+x.played, players+1
		}
	}
	if players > 0 {
		avg := float64(total) / float64(players)
		least := max(1, int(avg/2))
		var top []wordleStats
		for _, x := range list {
			if x.played >= least {
				top = append(top, x)
			}
		}
		slices.SortStableFunc(top, func(a, b wordleStats) int {
			return cmp.Or(cmp.Compare(b.rate(), a.rate()), cmp.Compare(b.played, a.played), cmp.Compare(a.user, b.user))
		})
		p.Text(15, 3, green, fmt.Sprintf("Leaderboard (min %d games, avg %.1f):", least, avg))
		if len(top) < players {
			p.Text(15, 45, turquoise, fmt.Sprintf("(%d of %d players qualify)", len(top), players))
		}
		for i, x := range top[:min(len(top), p.Rows-18)] {
			p.Text(16+i, 3, yellow, fmt.Sprintf("%2d. %-15s %5.1f%% (%2d)", i+1, tn3270.Cut(x.user, 15), x.rate(), x.played))
		}
	}
	p.Text(-1, 2, blue, "F3=Back to Game  Enter=Back to Game")
	for {
		if r := s.Show(p); r.Key == tn3270.F3 || r.Key == tn3270.KeyEnter {
			return
		}
	}
}
