package bbs

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
	"github.com/downarowiczd/3270BBS/internal/zmachine"
)

const (
	storyDir = "infocom"
	savedDir = "infocom_saves"
)

// story is a story file that can be played.
type story struct {
	id    string // of its saved positions
	title string
	path  string
}

// Titles by release and serial number.
var storyTitles = map[string]string{
	"77/850814":                   "A Mind Forever Voyaging",
	"99/861014":                   "Ballyhoo",
	"57/871221":                   "Beyond Zork: The Coconut of Quendor",
	"9/871008":                    "Border Zone",
	"116/870602":                  "Bureaucracy",
	"160/880521":                  "Bureaucracy",
	"23/840809":                   "Cutthroats",
	"22/820809":                   "Deadline",
	"10/830810":                   "Enchanter",
	"59/851108":                   "The Hitchhiker's Guide to the Galaxy",
	"37/861215":                   "Hollywood Hijinx",
	"22/830916":                   "Infidel",
	"0/\xc2\xec\xef\xf7\xee\xa1":  "Leather Goddesses of Phobos",
	"221/870918":                  "The Lurking Horror",
	"4/860918":                    "Moonmist",
	"19/870722":                   "Nord and Bert Couldn't Make Head or Tail of It",
	"20/830708":                   "Planetfall",
	"26/\xa0\xa0\xa0\xa0\xa0\xa0": "Plundered Hearts",
	"86/840320":                   "Seastalker",
	"26/880127":                   "Sherlock: The Riddle of the Crown Jewels",
	"15/851108":                   "Sorcerer",
	"87/860904":                   "Spellbreaker",
	"18/830114":                   "Starcross",
	"107/870430":                  "Stationfall",
	"14/000000":                   "Suspect",
	"8/840521":                    "Suspended",
	"12/860926":                   "Trinity",
	"68/850501":                   "Wishbringer",
	"18/830910":                   "The Witness",
	"88/840726":                   "Zork I: The Great Underground Empire",
	"48/840904":                   "Zork II: The Wizard of Frobozz",
	"17/840727":                   "Zork III: The Dungeon Master",
}

var (
	idPattern   = regexp.MustCompile(`[^a-z0-9_-]+`)
	saveUser    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,6}$`)
	savePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]{0,31})_(\d{8}-\d{6})(?:-(\d+))?\.sav$`)
)

// stories lists what lies in the directory of the stories.
func stories() []story {
	files, _ := os.ReadDir(storyDir)
	var out []story
	release := map[string]int{}
	for _, f := range files {
		path := filepath.Join(storyDir, f.Name())
		if i, err := f.Info(); err != nil || !i.Mode().IsRegular() || i.Size() > 1<<20 {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		h, err := zmachine.Inspect(data)
		if err != nil {
			continue
		}
		base := strings.TrimSuffix(f.Name(), filepath.Ext(f.Name()))
		x := story{path: path, title: storyTitles[fmt.Sprintf("%d/%s", h.Release, h.Serial)]}
		if x.title == "" {
			x.title = strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ", ".", " ").Replace(base))
			x.title = strings.ToUpper(x.title[:min(1, len(x.title))]) + x.title[min(1, len(x.title)):]
		}
		x.id = strings.Trim(idPattern.ReplaceAllString(strings.ToLower(base), "-"), "-_")
		x.id = x.id[:min(32, len(x.id))]
		for n, id := 2, x.id; x.id == "" || slices.ContainsFunc(out, func(o story) bool { return o.id == x.id }); n++ {
			x.id = fmt.Sprintf("%s-%d", id[:min(28, len(id))], n)
		}
		release[x.id] = h.Release
		out = append(out, x)
	}
	count := map[string]int{}
	for _, x := range out {
		count[x.title]++
	}
	for i, x := range out {
		if count[x.title] > 1 {
			out[i].title += fmt.Sprintf(" (release %d)", release[x.id])
		}
	}
	slices.SortFunc(out, func(a, b story) int { return strings.Compare(strings.ToLower(a.title), strings.ToLower(b.title)) })
	return out
}

// savedGame is a position of a user.
type savedGame struct {
	file string
	game string
	at   time.Time
	n    int
}

// savedGames lists the positions of a user, the newest first.
func savedGames(user, game string) []savedGame {
	files, _ := os.ReadDir(savedDir)
	var out []savedGame
	for _, f := range files {
		rest, ok := strings.CutPrefix(f.Name(), strings.ToLower(user)+".")
		m := savePattern.FindStringSubmatch(rest)
		if !ok || m == nil || game != "" && m[1] != game {
			continue
		}
		at, err := time.ParseInLocation("20060102-150405", m[2], time.Local)
		if err != nil {
			continue
		}
		n, _ := strconv.Atoi(m[3])
		out = append(out, savedGame{f.Name(), m[1], at, n})
	}
	slices.SortStableFunc(out, func(a, b savedGame) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return b.n - a.n
	})
	return out
}

func saveGame(user, game string, data []byte) (string, error) {
	if err := os.MkdirAll(savedDir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s.%s_%s", strings.ToLower(user), game, time.Now().Format("20060102-150405"))
	for n := 1; ; n++ {
		file := name + ".sav"
		if n > 1 {
			file = fmt.Sprintf("%s-%d.sav", name, n)
		}
		f, err := os.OpenFile(filepath.Join(savedDir, file), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) && n < 1000 {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		return file, errors.Join(err, f.Close())
	}
}

// infocom is the list of the stories.
func (s *Session) infocom() {
	list := stories()
	switch {
	case len(list) == 0:
		s.menu.msg = "No Infocom games installed"
		return
	case !saveUser.MatchString(strings.ToLower(s.User().Name)):
		s.menu.msg = "Your user name cannot be used for Infocom saves"
		return
	}
	page, msg := 0, ""
	for !s.leave {
		s.at("infocom")
		p := s.panel()
		size := p.Rows - 8
		n := (len(list) + size - 1) / size
		page = min(max(page, 0), n-1)
		p.Text(0, 28, white, "INFOCOM Text Adventures").Right(0, turquoise, fmt.Sprintf("%d games", len(list)))
		p.Text(1, 0, green, "User:").Text(1, 6, red, s.User().Name).Text(1, 7+len(s.User().Name), green, points(s.User().Karma))
		p.Right(1, turquoise, fmt.Sprintf("Page %d/%d", page+1, n))
		for i, x := range list[page*size : min(len(list), (page+1)*size)] {
			p.Text(3+i, 0, green, fmt.Sprintf("%3d. %s", page*size+i+1, x.title))
		}
		p.Text(-4, 0, white, "Game number ===>")
		input(p, "in", p.Rows-4, 18, 5, "", white)
		p.Text(-3, 0, red, msg)
		p.Text(-1, 0, blue, "F1=Help  F2=My Games  F3=Exit  F7=Back  F8=Forward")
		r := s.Show(p.CursorTo("in"))
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.tell(p, 75, blue, infocomHelp...)
		case tn3270.F2:
			s.myGames(list)
		case tn3270.F3:
			return
		case tn3270.F7:
			page--
		case tn3270.F8:
			page++
		case tn3270.KeyEnter:
			in := field(r, "in")
			if in == "" {
				continue
			}
			i, err := strconv.Atoi(in)
			if err != nil || i < 1 || i > len(list) {
				msg = fmt.Sprintf("Please enter a game number from 1 to %d.", len(list))
				continue
			}
			s.playStory(list[i-1], nil)
		}
	}
}

var infocomHelp = []string{
	"|W                             INFOCOM Help",
	"",
	"|TChoosing a game",
	"|W  Type the number of a game at Game number ===> and press ENTER.",
	"|W  F7/F8 page through the list. F3 returns to the menu you came from.",
	"",
	"|TSaving and resuming",
	"|W  In a game, type SAVE to save your position and RESTORE to load one.",
	"|W  F2=My Games lists all your saved positions: type any character next",
	"|W  to one and press ENTER to resume it.",
	"",
	"|TKeys inside a game",
	"|W  F1     Help",
	"|W  F3     Quit to the game list (asks first)",
	"|W  F7/F8  Scroll back/forward once there is more than a screenful",
	"",
	"|WPress any key to return to the game list.",
}

var storyHelp = []string{
	"|W                             INFOCOM Help",
	"",
	"|WType your commands on the bottom line and press ENTER.",
	"",
	"|W  ENTER        Send the command (or continue at a [MORE] prompt)",
	"|W  F1           This help",
	"|W  F3           Quit to the game list (asks first)",
	"|W  F7 / F8      Scroll back/forward once there is more than a screenful",
	"|W  CLEAR, PA1   Redraw the screen",
	"",
	"|WGame commands: SAVE and RESTORE use your personal save files,",
	"|WRESTART starts over, QUIT ends the game, SCORE shows your score.",
	"|WMost games understand abbreviations such as N, S, E, W, U, D,",
	"|WL (look), I (inventory), X (examine), Z (wait) and G (again).",
	"",
	"|WPress any key to return to the game.",
}

// myGames lists the saved positions of all stories.
func (s *Session) myGames(list []story) {
	type entry struct {
		savedGame
		story
		where string
	}
	page := 0
	for {
		var all []entry
		files := map[string][]byte{}
		for _, g := range savedGames(s.User().Name, "") {
			i := slices.IndexFunc(list, func(x story) bool { return x.id == g.game })
			if i < 0 {
				continue
			}
			if files[g.game] == nil {
				files[g.game], _ = os.ReadFile(list[i].path)
			}
			e := entry{g, list[i], ""}
			if data, err := os.ReadFile(filepath.Join(savedDir, g.file)); err == nil {
				if place, score := zmachine.Where(files[g.game], data); place != "" {
					e.where = score + "  " + place
				}
			}
			all = append(all, e)
		}
		p := s.panel()
		size := p.Rows - 4
		n := max(1, (len(all)+size-1)/size)
		page = min(max(page, 0), n-1)
		p.Text(0, 31, white, "INFOCOM My Games").Right(0, turquoise, fmt.Sprintf("Page %d/%d", page+1, n))
		saves := "saves"
		if len(all) == 1 {
			saves = "save"
		}
		p.Text(1, 0, green, fmt.Sprintf("%d %s. Type any character next to a save and press ENTER to resume it.", len(all), saves))
		p.Text(2, 0, green, tn3270.Fit(fmt.Sprintf(" S %-22s %-16s  %s", "Game", "Saved", "Score / Location"), 79), reverse)
		show := all[page*size : min(len(all), (page+1)*size)]
		for i, e := range show {
			title := e.title
			if len(title) > 22 {
				title = title[:21] + "."
			}
			input(p, fmt.Sprint("sel", i), 3+i, 1, 1, "", white)
			p.Text(3+i, 3, green, tn3270.Cut(fmt.Sprintf("%-22s %s  %s", title, e.at.In(s.now().Location()).Format("2006-01-02 15:04"), e.where), 76))
		}
		if len(all) == 0 {
			p.Text(3, 0, green, "   You have no saved games yet.")
		}
		p.Text(-1, 0, blue, "ENTER=Resume marked save  F7=Back  F8=Forward  F3=Exit")
		r := s.Show(p)
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F7:
			page--
		case tn3270.F8:
			page++
		case tn3270.KeyEnter:
			for i, e := range show {
				if field(r, fmt.Sprint("sel", i)) != "" {
					s.playStory(e.story, &e.savedGame)
					return
				}
			}
		}
	}
}

var errQuit = errors.New("the user has left the story")

// playStory runs a story, from a saved position if there is one.
func (s *Session) playStory(x story, from *savedGame) {
	name := s.User().Name
	data, err := os.ReadFile(x.path)
	t := &storyScreen{s: s, story: x}
	t.rows, t.cols = s.Rows(), 80
	var position []byte
	if err == nil && from != nil {
		position, err = os.ReadFile(filepath.Join(savedDir, from.file))
	}
	var m *zmachine.Machine
	if err == nil {
		m, err = zmachine.New(data, t, position)
	}
	if err != nil {
		log.Printf("Infocom: %s: %s: %v", name, x.id, err)
		s.tell(s.panel(), 60, red, "Cannot read the story file.")
		return
	}
	log.Printf("INFOCOM %s STARTED %s", strings.ToUpper(name), x.id)
	if from != nil {
		t.note("[Restored " + from.file + "]")
		t.note("[Type LOOK to see where you are.]")
	}
	switch err = m.Run(); {
	case errors.Is(err, errQuit):
	case err != nil:
		log.Printf("Infocom: %s: %s: %v", name, x.id, err)
		t.note("[" + err.Error() + "]")
		t.finish()
	default:
		t.finish()
	}
	log.Printf("INFOCOM %s ENDED %s", strings.ToUpper(name), x.id)
}

type storyCell struct {
	r     rune
	style zmachine.Style
	color Color // 0 for text of the story
}

const (
	storyWidth = 79
	storyLines = 2000 // that can be scrolled back
)

// storyScreen shows a story: a line or a window at the top, and the text that
// scrolls up from the bottom, where the user types.
type storyScreen struct {
	s          *Session
	story      story
	rows, cols int

	upper    [][]storyCell
	window   int
	row, col int // in the upper window, from 1

	lines [][]storyCell // the last one is not finished
	seen  int           // lines the user had time to read
	first int           // the first line since the screen was cleared

	line, right string // the status line
	status      bool
	keys        []byte // typed ahead for ReadKey
}

func (t *storyScreen) Size() (int, int) { return t.rows, t.cols }

func (t *storyScreen) note(text string) {
	t.fresh()
	for _, r := range text {
		t.put(storyCell{r: r, color: white})
	}
	t.newline()
}

// fresh begins a new line if the last one holds text.
func (t *storyScreen) fresh() {
	if len(t.lines) == 0 {
		t.lines = [][]storyCell{nil}
	}
	if len(t.lines[len(t.lines)-1]) > 0 {
		t.newline()
	}
}

func (t *storyScreen) newline() {
	t.lines = append(t.lines, nil)
	if n := len(t.lines) - storyLines; n > 0 {
		t.lines = append(t.lines[:0:0], t.lines[n:]...)
		t.seen, t.first = max(0, t.seen-n), max(0, t.first-n)
	}
}

// put adds a character to the text and wraps the line.
func (t *storyScreen) put(c storyCell) {
	if len(t.lines) == 0 {
		t.lines = [][]storyCell{nil}
	}
	if c.r == '\n' {
		t.newline()
		return
	}
	n := len(t.lines) - 1
	line := append(t.lines[n], c)
	t.lines[n] = line
	if len(line) <= storyWidth {
		return
	}
	if c.r == ' ' {
		t.lines[n] = line[:storyWidth]
		t.newline()
		return
	}
	at := storyWidth
	for i := storyWidth; i > 0; i-- {
		if line[i].r == ' ' {
			at = i + 1
			break
		}
	}
	rest := append([]storyCell(nil), line[at:]...)
	t.lines[n] = line[:at:at]
	t.newline()
	t.lines[len(t.lines)-1] = rest
}

func (t *storyScreen) Print(text string, style zmachine.Style) {
	for _, r := range text {
		if r != '\n' && (r < ' ' || r > 0xFF) {
			r = '?'
		}
		if t.window == 0 {
			t.put(storyCell{r: r, style: style})
			continue
		}
		if r == '\n' {
			t.row, t.col = t.row+1, 1
			continue
		}
		if t.row >= 1 && t.row <= len(t.upper) && t.col >= 1 && t.col <= t.cols {
			t.upper[t.row-1][t.col-1] = storyCell{r: r, style: style}
		}
		t.col++
	}
}

func (t *storyScreen) Split(rows int) {
	rows = min(max(rows, 0), t.rows-2)
	for len(t.upper) < rows {
		t.upper = append(t.upper, make([]storyCell, t.cols))
	}
	t.upper = t.upper[:rows]
	if t.row > rows {
		t.row, t.col = 1, 1
	}
}

func (t *storyScreen) Window(n int) {
	if t.window = n; n == 1 {
		t.row, t.col = 1, 1
	}
}

func (t *storyScreen) Erase(window int) {
	if window == -1 {
		t.Split(0)
		t.window = 0
	}
	if window != 1 {
		t.fresh()
		t.first = len(t.lines) - 1
		t.seen = t.first
	}
	if window != 0 {
		for _, l := range t.upper {
			clear(l)
		}
		t.row, t.col = 1, 1
	}
}

func (t *storyScreen) EraseLine() {
	if t.window == 1 && t.row >= 1 && t.row <= len(t.upper) {
		clear(t.upper[t.row-1][min(t.cols, t.col-1):])
	}
}

func (t *storyScreen) SetCursor(row, col int) { t.row, t.col = max(1, row), max(1, col) }
func (t *storyScreen) Cursor() (int, int)     { return max(1, t.row), max(1, t.col) }

func (t *storyScreen) Status(place, right string) { t.line, t.right, t.status = place, right, true }

// head is the number of rows that do not scroll.
func (t *storyScreen) head() int {
	n := len(t.upper)
	if t.status {
		n++
	}
	return n
}

func (t *storyScreen) cells(p *Panel, row int, line []storyCell) {
	for from := 0; from < len(line); {
		to := from
		var b strings.Builder
		for to < len(line) && line[to].style == line[from].style && line[to].color == line[from].color && (line[to].r == 0) == (line[from].r == 0) {
			b.WriteRune(line[to].r)
			to++
		}
		if c := line[from]; c.r != 0 {
			color := c.color
			switch {
			case color != 0:
			case c.style&zmachine.Bold != 0:
				color = white
			case c.style&zmachine.Italic != 0:
				color = turquoise
			default:
				color = green
			}
			var hl tn3270.Highlight
			if c.style&zmachine.Reverse != 0 {
				hl = reverse
			}
			p.Text(row, from, color, b.String(), hl)
		}
		from = to
	}
}

// draw shows the lines up to but not including end above the last row.
func (t *storyScreen) draw(end int) *Panel {
	p := t.s.panel()
	head := 0
	if t.status {
		right := t.right + " "
		p.Text(0, 0, green, tn3270.Fit(" "+tn3270.Cut(t.line, t.cols-len(right)-2), t.cols-len(right))+right, reverse)
		head++
	}
	for i, l := range t.upper {
		t.cells(p, head+i, l)
	}
	head += len(t.upper)
	size := t.rows - 1 - head
	from := max(end-size, 0)
	if from < t.first && end > t.first {
		from = t.first
	}
	for i := from; i < end; i++ {
		t.cells(p, t.rows-1-(end-i), t.lines[i])
	}
	return p
}

func (t *storyScreen) help(p *Panel) { t.s.tell(p, 75, blue, storyHelp...) }

// quit asks whether the user wants to leave.
func (t *storyScreen) quit(p *Panel) bool {
	for {
		q := p.Clone().Freeze()
		q.Text(-1, 0, 0, strings.Repeat(" ", t.cols))
		q.Text(-1, 0, yellow, "Really quit to the game list? (Y/N)", reverse)
		input(q, "in", t.rows-1, 37, 1, "", white)
		r := t.s.Show(q.CursorTo("in"))
		switch in := strings.ToUpper(field(r, "in")); {
		case in == "Y":
			return true
		case in == "N" || r.Key == tn3270.F3:
			return false
		}
	}
}

// more lets the user read everything that is new.
func (t *storyScreen) more() error {
	size := t.rows - 1 - t.head()
	for size > 1 && len(t.lines)-1-t.seen > size {
		t.seen += size
		p := t.draw(t.seen)
		p.Text(-1, 0, yellow, "[MORE - press ENTER]", reverse)
		r := t.s.Show(p.Cursor(t.rows-1, 0))
		switch r.Key {
		case tn3270.F1:
			t.help(p)
			t.seen -= size
		case tn3270.F3:
			if t.quit(p) {
				return errQuit
			}
			t.seen -= size
		case tn3270.KeyClear, tn3270.PA1, tn3270.PA2:
			t.seen -= size
		}
	}
	t.seen = len(t.lines) - 1
	return nil
}

// input waits for a line or a key. The field stands behind the last line of
// text, or at the cursor in the upper window.
func (t *storyScreen) input(size int, before string, one bool, limit time.Duration) (string, tn3270.AID, bool, error) {
	if len(t.lines) == 0 {
		t.lines = [][]storyCell{nil}
	}
	if err := t.more(); err != nil {
		return "", 0, false, err
	}
	back := 0
	for {
		last := len(t.lines) - 1
		prompt := t.lines[last]
		p := t.draw(last - back)
		if back > 0 {
			row := t.head()
			p.Text(row, 0, yellow, tn3270.Fit(fmt.Sprintf(" Scrollback: %d lines up  F7=Back F8=Forward ENTER=Bottom", back), t.cols))
		}
		row, col, room := t.rows-1, len(prompt)+1, t.cols-len(prompt)-2
		if one && t.window == 1 && t.row <= len(t.upper) && t.col < t.cols {
			row, col = t.head()-len(t.upper)+t.row-1, max(1, t.col-1)
			room = 1
			for l := t.upper[t.row-1]; col+room < t.cols-1 && (l[col+room].r == 0 || l[col+room].r == ' ') && l[col+room].style&zmachine.Reverse == 0; {
				room++
			}
			t.cells(p, t.rows-1, prompt)
		} else if room < 20 && len(prompt) > 0 {
			q := t.draw(last + 1)
			if back > 0 {
				q = p
			}
			p, col, room = q, 1, t.cols-2
		} else {
			t.cells(p, t.rows-1, prompt)
		}
		input(p, "in", row, col, min(size, room), before, white)
		p.CursorAfter("in")
		r, tick := t.s.ShowFor(p, limit, nil)
		if tick {
			return before, 0, true, nil
		}
		text := strings.TrimRight(r.Values["in"], " ")
		page := max(1, t.rows-2-t.head())
		switch r.Key {
		case tn3270.F1:
			t.help(p)
		case tn3270.F3:
			if t.quit(p) {
				return "", 0, false, errQuit
			}
		case tn3270.F7:
			back = min(back+page, max(0, last-page))
		case tn3270.F8:
			back = max(back-page, 0)
		case tn3270.KeyClear, tn3270.PA1, tn3270.PA2, tn3270.PA3:
		default:
			if back > 0 && text == strings.TrimRight(before, " ") {
				back = 0
				continue
			}
			if r.Key != tn3270.KeyEnter && !one {
				break
			}
			return text, r.Key, false, nil
		}
		before = text
	}
}

func (t *storyScreen) ReadLine(before string, size int, limit time.Duration) (string, bool, error) {
	t.keys = nil
	t.window = 0
	// What stands there already is part of the input now.
	if before != "" && len(t.lines) > 0 {
		l := t.lines[len(t.lines)-1]
		if n := len(l) - len([]rune(before)); n >= 0 {
			t.lines[len(t.lines)-1] = l[:n]
		}
	}
	text, _, out, err := t.input(size, before, false, limit)
	for _, r := range text {
		t.put(storyCell{r: r})
	}
	if out || err != nil {
		return text, out, err
	}
	t.newline()
	return text, false, nil
}

func (t *storyScreen) ReadKey(limit time.Duration) (byte, bool, error) {
	if len(t.keys) == 0 {
		text, key, out, err := t.input(60, "", true, limit)
		if out || err != nil {
			return 0, out, err
		}
		if key >= tn3270.F2 && key <= tn3270.F9 {
			return 133 + byte(key-tn3270.F1), false, nil
		}
		for _, r := range text {
			if r < 127 {
				t.keys = append(t.keys, byte(r))
			}
		}
		// A form gets a word at once, and Enter behind it.
		if len(t.keys) != 1 {
			t.keys = append(t.keys, 13)
		}
	}
	k := t.keys[0]
	t.keys = t.keys[1:]
	return k, false, nil
}

func (t *storyScreen) Save(position []byte) bool {
	file, err := saveGame(t.s.User().Name, t.story.id, position)
	if err != nil {
		log.Printf("Infocom: %s: %v", t.s.User().Name, err)
		t.note("[Not saved]")
		return false
	}
	t.note("[Saved as " + file + "]")
	return true
}

func (t *storyScreen) Restore() []byte {
	list := savedGames(t.s.User().Name, t.story.id)
	if len(list) == 0 {
		t.note("[You have no saved games for this game.]")
		return nil
	}
	g := list[0]
	if len(list) > 1 {
		i := t.pick(list)
		if i < 0 {
			t.note("[Restore cancelled.]")
			return nil
		}
		g = list[i]
	}
	data, err := os.ReadFile(filepath.Join(savedDir, g.file))
	if err != nil {
		t.note("[" + g.file + " cannot be read]")
		return nil
	}
	t.note("[Restoring " + g.file + "]")
	return data
}

// pick lets the user choose a position of this story.
func (t *storyScreen) pick(list []savedGame) int {
	page, msg := 0, ""
	for {
		p := t.s.panel()
		size := p.Rows - 8
		n := (len(list) + size - 1) / size
		page = min(max(page, 0), n-1)
		p.Text(0, 26, white, "INFOCOM Restore a Saved Game").Right(0, turquoise, fmt.Sprintf("Page %d/%d", page+1, n))
		p.Text(1, 0, green, "Game: "+tn3270.Cut(t.story.title, 50)+"   User: "+t.s.User().Name)
		for i, g := range list[page*size : min(len(list), (page+1)*size)] {
			p.Text(3+i, 0, green, fmt.Sprintf("%3d. %s  %s", page*size+i+1, g.at.In(t.s.now().Location()).Format("2006-01-02 15:04:05"), g.file))
		}
		p.Text(-4, 0, white, "Number (blank = newest) ===>")
		input(p, "in", p.Rows-4, 30, 5, "", white)
		p.Text(-3, 0, red, msg)
		p.Text(-1, 0, blue, "ENTER=Restore  F7=Back  F8=Forward  F3=Cancel")
		r := t.s.Show(p.CursorTo("in"))
		msg = ""
		switch r.Key {
		case tn3270.F3:
			return -1
		case tn3270.F7:
			page--
		case tn3270.F8:
			page++
		case tn3270.KeyEnter:
			in := field(r, "in")
			if in == "" {
				return 0
			}
			if i, err := strconv.Atoi(in); err == nil && i >= 1 && i <= len(list) {
				return i - 1
			}
			msg = fmt.Sprintf("Please enter a number from 1 to %d.", len(list))
		}
	}
}

func (t *storyScreen) finish() {
	if t.fresh(); t.more() != nil {
		return
	}
	for {
		p := t.draw(len(t.lines) - 1)
		p.Text(-1, 0, yellow, "[The game has ended - press ENTER for the game list]", reverse)
		if r := t.s.Show(p.Cursor(t.rows-1, 0)); r.Key == tn3270.KeyEnter || r.Key == tn3270.F3 {
			return
		}
	}
}

// infocomKarma counts the stories of which a user keeps a position.
func infocomKarma(u *store.User) int {
	games := map[string]bool{}
	for _, g := range savedGames(u.Name, "") {
		games[g.game] = true
	}
	return 25 * len(games)
}
