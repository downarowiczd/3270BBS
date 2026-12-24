package bbs

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// polls lists the polls.
func (s *Session) polls() {
	db := s.srv.DB
	cols := []column[store.Poll]{
		{0, 54, func(a, b store.Poll) int { return byText(a.Question, b.Question) }},
		{54, 63, func(a, b store.Poll) int { return byText(a.Author, b.Author) }},
		{63, 73, func(a, b store.Poll) int { return cmp.Compare(a.Created, b.Created) }},
		{73, 80, func(a, b store.Poll) int { return cmp.Compare(a.Voters, b.Voters) }},
	}
	names := []string{"Latest Activity", "Question", "Author", "Date", "Voters"}
	order, msg := sorting{}, ""
	t := &table{first: 4, keep: 3, sel: white}
	for !s.leave {
		s.at("polls")
		u := s.User()
		l, err := db.Polls()
		if err != nil {
			msg = failed(err)
		}
		sortBy(order, cols, l)
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 1, green, "Polls - Sorted by "+names[order.col])
			p.Text(1, 3, blue, "Total polls: "+strconv.Itoa(len(l))).Text(1, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(2, 1, green, "S Question").Text(2, 54, green, "By").Text(2, 63, green, "Date").Text(2, 73, green, "Voters")
			rule(p, 3)
			if len(l) == 0 {
				p.Text(6, 15, yellow, "No polls yet - press F5 to create the first one")
			}
			p.Text(-2, 1, red, msg)
			keys(p, blue, "F1=Help  F3=Return  F5=New Poll  F7=Prev  F8=Next  F11=Sort  F22=CopyLink")
		}
		t.row = func(p *Panel, row, i int) {
			c := turquoise
			if l[i].Activity > u.LastLogin && u.LastLogin > 0 {
				c = pink
			}
			p.Text(row, 3, c, tn3270.Ellipsis(l[i].Question, 50)).Text(row, 54, red, tn3270.Cut(l[i].Author, 8)).
				Text(row, 63, blue, s.local(l[i].Created).Format("02Jan2006")).Text(row, 73, white, strconv.FormatInt(l[i].Voters, 10))
		}
		r, marks, under := s.table(t)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 76, green, "|TPolls - Help", "", "F1    This help", "F3    Back to the conference list", "F5    Create a new poll", "F7/F8 Previous / next page",
				"F11   Sort by the column under the cursor; again to reverse", "F22   Copy the link of the poll under the cursor",
				"Enter Open a poll: mark it with any character, or put the cursor on it", "", "There are two kinds of polls:", "Simple: put an X next to one item.",
				"Ranked: number the items 1, 2, 3... in order of preference, at least 2.", "Ranked results are points: your first choice earns the most.", "",
				"Everyone can vote once: press F5 on a poll. Votes are secret, only the", "totals are shown. F4 on a poll shows its comments.", "", "|YPress Enter to close")
		case tn3270.F3:
			return
		case tn3270.F5:
			if id := s.newPoll(); id != 0 {
				s.pollView(id)
			}
		case tn3270.F11:
			if choose(&order, cols, r.Col) {
				t.page = 0
			}
		case tn3270.F22:
			if under < 0 {
				msg = noCopy
			} else {
				msg = s.copyLink("poll", l[under].Question, l[under].ID)
			}
		case tn3270.KeyEnter:
			if i := pick(marks, under); i >= 0 {
				s.pollView(l[i].ID)
			}
		}
	}
}

// frozen is the panel of a table, for a window over it.
func (s *Session) frozen(t *table) *Panel {
	p := s.panel()
	h := max(t.height, 1)
	first, last, count := pages(t.n, max(1, (p.Rows-t.first-t.keep)/h), &t.page)
	t.draw(p, t.page+1, count)
	for i := first; i < last; i++ {
		t.row(p, t.first+(i-first)*h, i)
	}
	return p
}

func (s *Session) newPoll() int64 {
	v := map[string]string{"rank": "N"}
	msg, cursor := "", "q"
	for {
		p := s.panel()
		p.Text(0, 1, green, "NEW POLL")
		p.Text(2, 1, green, "Question (up to 60 characters):")
		input(p, "q", 3, 3, 60, v["q"], turquoise)
		p.Text(5, 1, green, "Items (fill at least 2, from item 1 down, up to 40 characters):")
		for i := range 6 {
			n := strconv.Itoa(i + 1)
			p.Text(6+i, 1, green, "Item "+n+":")
			input(p, "i"+n, 6+i, 10, 40, v["i"+n], turquoise)
		}
		p.Text(13, 1, green, "Allow ranking (Y/N):")
		input(p, "rank", 13, 23, 1, v["rank"], turquoise)
		p.Text(13, 25, blue, "Y only with 3 to 6 items")
		for i, l := range []string{"Without ranking every voter marks one item with an X, and each item", "scores its number of votes.",
			"With ranking voters number the items 1, 2, 3... (at least 2 of them), and", "each item scores points by rank (Borda count): first place earns the most.",
			"Everybody votes once. Only the results are shown, never who voted for what."} {
			p.Text(15+i, 1, blue, l)
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F3=Cancel  Enter=Create the poll")
		r := s.Show(p.CursorTo(cursor))
		if r.Key == tn3270.F3 {
			return 0
		}
		for k := range r.Values {
			v[k] = field(r, k)
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		var items []string
		gap := false
		for i := 1; i <= 6; i++ {
			if x := v["i"+strconv.Itoa(i)]; x != "" {
				items = append(items, x)
				gap = gap || len(items) != i
			}
		}
		msg, cursor = "", "q"
		switch {
		case v["q"] == "":
			msg = "Type a question"
		case gap:
			msg, cursor = "Fill the items from item 1 down, without gaps", "i1"
		case len(items) < 2:
			msg, cursor = "Type at least 2 items", "i"+strconv.Itoa(len(items)+1)
		case !strings.EqualFold(v["rank"], "Y") && !strings.EqualFold(v["rank"], "N"):
			msg, cursor = "Type Y or N", "rank"
		case isYes(v["rank"]) && len(items) < 3:
			msg, cursor = "Only a poll with 3 to 6 items can be ranked", "rank"
		}
		if msg != "" {
			continue
		}
		id, err := s.srv.DB.CreatePoll(s.User().ID, v["q"], items, isYes(v["rank"]))
		if err != nil {
			msg = failed(err)
			continue
		}
		return id
	}
}

var standing = []Color{green, red, turquoise, blue, yellow, pink}

// pollView shows a poll with its results and latest comments.
func (s *Session) pollView(id int64) {
	db := s.srv.DB
	msg := ""
	for !s.leave {
		s.at("poll_view")
		u := s.User()
		poll, err := db.Poll(id, u.ID)
		if err != nil {
			return
		}
		comments, _ := db.PollComments(id, u.ID)
		p := s.panel()
		p.Text(0, 1, green, "POLL").Right(0, blue, plural(len(comments), "comment"))
		p.Text(1, 1, white, poll.Question)
		p.Text(2, 1, green, "By").Text(2, 4, red, poll.Author).Text(2, 5+len(poll.Author), red, points(poll.Karma))
		x := 5 + len(poll.Author) + len(points(poll.Karma)) + 1
		p.Text(2, x, green, "on "+s.local(poll.Created).Format("2 January 2006")).Text(2, x+24, white, plural(int(poll.Voters), "voter"))
		row := 4
		if poll.Ranked.On() {
			p.Text(2, x+36, yellow, "Ranked (Borda)")
			p.Text(3, 1, blue, fmt.Sprintf("Points: rank 1 earns %d, each lower rank one less, unranked 0.", len(poll.Items)))
			row = 5
		}
		row = pollBars(p, row, poll)
		if poll.Voted {
			p.Text(row, 1, green, "You have voted in this poll.")
		} else {
			p.Text(row, 1, red, "You have not voted yet - press F5 to vote.")
		}
		row += 2
		p.Text(row, 1, blue, "Latest comments "+strings.Repeat("*", 62))
		fit := p.Rows - row - 5
		shown := comments[max(0, len(comments)-fit):]
		for i, c := range shown {
			input(p, "s"+strconv.Itoa(i), row+1+i, 1, 1, "", white)
			p.Text(row+1+i, 3, red, tn3270.Cut(c.Author, 8)).Text(row+1+i, 13, green, commentText(c)).Text(row+1+i, 75, pink, points(c.Likes))
		}
		p.Text(-2, 1, red, msg)
		k := "F3=Return  F4=Comments  F5=Vote  L=Like  F22=CopyLink"
		if poll.Voted {
			k = "F3=Return  F4=Comments  L=Like  F22=CopyLink"
		}
		if u.IsMod() {
			k += "  F9=Delete"
		}
		keys(p, blue, k)
		p.Cursor(p.Rows-1, 1)
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F3, tn3270.F12:
			return
		case tn3270.F4:
			s.pollComments(poll)
		case tn3270.F5:
			if poll.Voted {
				msg = "You have already voted in this poll"
			} else {
				msg = s.vote(poll)
			}
		case tn3270.F9:
			if u.IsMod() && s.tell(p, 50, red, "|RPress F9 again to delete this poll", "|Rwith its votes and comments.").Key == tn3270.F9 {
				if msg = failed(db.DeletePoll(id)); msg == "" {
					return
				}
			}
		case tn3270.F22:
			msg = s.copyLink("poll", poll.Question, poll.ID)
		case tn3270.KeyEnter:
			if i, ch := selected(r, "s"); i >= 0 {
				msg = s.actOnComment(shown[i], ch)
			}
		}
	}
}

func commentText(c store.PollComment) string {
	if c.Hidden.On() {
		return "[removed by moderator]"
	}
	return tn3270.Cut(c.Content, 60)
}

// pollBars draws a bar for each item and returns the row below them.
func pollBars(p *Panel, row int, poll *store.Poll) int {
	total := 0
	for _, n := range poll.Scores {
		total += n
	}
	rank := make([]int, len(poll.Items))
	for i := range rank {
		rank[i] = i
	}
	slices.SortStableFunc(rank, func(a, b int) int { return cmp.Compare(poll.Scores[b], poll.Scores[a]) })
	for place, i := range rank {
		n, share := poll.Scores[i], 0
		if total > 0 {
			share = (200*n/total + 1) / 2
		}
		c := standing[place]
		label := tn3270.Fit(fmt.Sprintf(" %d. %s", i+1, poll.Items[i]), 60)
		bar := 60 * share / 100
		p.Text(row+i, 1, c, tn3270.Cut(label, bar), reverse)
		p.Text(row+i, 1+bar, c, string([]rune(label)[bar:]))
		unit := "votes"
		if poll.Ranked.On() {
			unit = "pts"
		} else if n == 1 {
			unit = "vote"
		}
		p.Right(row+i, c, fmt.Sprintf("%d %s %3d%%", n, unit, share))
	}
	return row + len(poll.Items) + 1
}

func (s *Session) vote(poll *store.Poll) string {
	msg := ""
	v := map[string]string{}
	for {
		p := s.panel()
		p.Text(0, 1, green, "POLL VOTE")
		p.Text(2, 1, white, poll.Question)
		if poll.Ranked.On() {
			p.Text(4, 1, blue, fmt.Sprintf("Number the items in order of preference, 1 = best, up to %d.", len(poll.Items)))
			p.Text(5, 1, blue, "Rank at least 2 items, each number once and without gaps.")
		} else {
			p.Text(4, 1, blue, "Type X next to the one item you choose.")
		}
		for i, it := range poll.Items {
			n := "v" + strconv.Itoa(i)
			input(p, n, 7+i, 4, 1, v[n], turquoise)
			p.Text(7+i, 6, green, fmt.Sprintf("%d. %s", i+1, it))
		}
		p.Text(-2, 1, red, msg)
		keys(p, blue, "F3=Cancel  Enter=Cast your vote")
		r := s.Show(p.CursorTo("v0"))
		if r.Key == tn3270.F3 {
			return "You did not vote"
		}
		for k := range r.Values {
			v[k] = field(r, k)
		}
		if r.Key != tn3270.KeyEnter {
			continue
		}
		var order []int
		order, msg = ballot(poll, v)
		if msg != "" {
			continue
		}
		if err := s.srv.DB.Vote(s.User().ID, poll.ID, order); err != nil {
			return err.Error()
		}
		return "Your vote was recorded"
	}
}

// ballot reads the vote typed next to the items: the items in order of
// preference, or a message.
func ballot(poll *store.Poll, v map[string]string) ([]int, string) {
	place := map[int]int{}
	n := 0
	for i := range poll.Items {
		x := v["v"+strconv.Itoa(i)]
		if x == "" {
			continue
		}
		n++
		if !poll.Ranked.On() {
			place[1] = i
			continue
		}
		k, err := strconv.Atoi(x)
		if err != nil || k < 1 || k > len(poll.Items) {
			return nil, fmt.Sprintf("Type numbers from 1 to %d", len(poll.Items))
		}
		if _, twice := place[k]; twice {
			return nil, "Use each number only once"
		}
		place[k] = i
	}
	if !poll.Ranked.On() {
		if n != 1 {
			return nil, "Mark exactly one item"
		}
		return []int{place[1]}, ""
	}
	if n < 2 {
		return nil, "Rank at least 2 items"
	}
	order := make([]int, n)
	for k := 1; k <= n; k++ {
		i, ok := place[k]
		if !ok {
			return nil, "Number the items without gaps, starting with 1"
		}
		order[k-1] = i
	}
	return order, ""
}

// actOnComment does what was typed in front of a comment.
func (s *Session) actOnComment(c store.PollComment, ch string) string {
	db, u := s.srv.DB, s.User()
	switch ch {
	case "L":
		if c.UserID == u.ID {
			return "You cannot like your own comment"
		}
		if c.Hidden.On() {
			return "This comment was removed"
		}
		if err := db.ToggleCommentLike(u.ID, c.ID); err != nil {
			return failed(err)
		}
		if c.Mine.On() {
			return "Your like was taken back"
		}
		return "You like this comment"
	case "D":
		if c.UserID != u.ID && !u.IsMod() {
			return "You can only delete your own comments"
		}
		if err := db.DeleteComment(c.ID); err != nil {
			return failed(err)
		}
		return "Comment deleted"
	case "H":
		if !u.IsMod() {
			break
		}
		if err := db.HideComment(u.ID, c.ID, !c.Hidden.On()); err != nil {
			return failed(err)
		}
		if c.Hidden.On() {
			return "Comment shown again"
		}
		return "Comment hidden"
	}
	return "Type L to like or D to delete"
}

func (s *Session) pollComments(poll *store.Poll) {
	db := s.srv.DB
	t := &table{first: 4, keep: 4, height: 2, sel: white, cursor: "text", page: 1 << 30}
	msg, text := "", ""
	for {
		s.at("poll_comments")
		u := s.User()
		l, err := db.PollComments(poll.ID, u.ID)
		if err != nil {
			msg = failed(err)
		}
		t.n = len(l)
		t.draw = func(p *Panel, page, pages int) {
			p.Text(0, 1, green, "POLL COMMENTS").Text(0, 45, blue, plural(len(l), "comment")).Text(0, 61, white, fmt.Sprintf("Page %d of %d", page, pages))
			p.Text(1, 1, white, poll.Question)
			p.Text(2, 1, green, "S By        Date             Likes  L=Like/unlike  D=Delete yours")
			rule(p, 3)
			p.Text(-3, 1, turquoise, "Comment:")
			input(p, "text", -3, 10, 60, text, green)
			p.Text(-3, 72, blue, "max 60")
			p.Text(-2, 1, red, msg)
			keys(p, blue, "F1=Help F3=Return F7=Older F8=Newer F10=Oldest F11=Newest L=Like")
		}
		t.row = func(p *Panel, row, i int) {
			c := l[i]
			p.Text(row, 3, red, tn3270.Cut(c.Author, 8)).Text(row, 13, blue, dayTime(s.local(c.Created))).Text(row, 30, pink, points(c.Likes))
			if c.Mine.On() {
				p.Text(row, 34, pink, "(you)")
			}
			p.Text(row+1, 3, green, commentText(c))
		}
		r, marks, _ := s.table(t)
		msg, text = "", ""
		switch r.Key {
		case tn3270.F1:
			s.tell(s.frozen(t), 76, green, "|TPoll Comments - Help", "", "F1    This help", "F3    Back to the poll", "F7/F8 Older / newer comments, a full page", "F10   The oldest comments",
				"F11   The newest comments", "Enter Post the comment typed at the bottom, and act on a mark", "L     Like a comment; L again takes the like back",
				"D     Delete one of your own comments", "H     Moderators: hide a comment; H again shows it", "", "Type the letter in the S column of one comment, then press Enter.",
				"A comment is up to 60 characters; you need not vote to comment.", "You cannot like your own comment, nor a removed one.", "", "|YPress Enter to close")
		case tn3270.F3, tn3270.F12:
			return
		case tn3270.F10:
			t.page = 0
		case tn3270.F11:
			t.page = 1 << 30
		case tn3270.KeyEnter:
			if len(marks) > 1 {
				msg = "Mark only one comment at a time"
				text = field(r, "text")
				continue
			}
			if len(marks) == 1 {
				msg = s.actOnComment(l[marks[0].i], marks[0].ch)
			}
			if v := field(r, "text"); v != "" {
				if err := db.CommentPoll(u, poll.ID, v); err != nil {
					msg, text = err.Error(), v
					continue
				}
				msg, t.page = "Your comment was posted", 1<<30
			}
		}
	}
}
