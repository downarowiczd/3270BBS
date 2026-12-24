package bbs

import (
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"

	"github.com/downarowiczd/3270BBS/internal/store"
)

// maxMentions is how many users one post can notify by name.
const maxMentions = 10

// An @ within a word or an address does not count.
var mentionRE = regexp.MustCompile(`(?:^|[^A-Za-z0-9._%+@-])@([A-Za-z][A-Za-z0-9]*)`)

// mentions lists the names that follow an @ in a text, each once. Quoted lines
// are left out, as their author has notified these users before.
func mentions(text string) (out []string) {
	for l := range strings.SplitSeq(store.StripTags(text), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), ">") {
			continue
		}
		for _, m := range mentionRE.FindAllStringSubmatch(l, -1) {
			if n := strings.ToLower(m[1]); !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out[:min(len(out), maxMentions)]
}

// newTopic starts a topic and tells the users it mentions.
func (s *Server) newTopic(u *store.User, conf int64, title, text string) (int64, error) {
	id, err := s.DB.CreateTopic(u.ID, conf, title, text)
	if err != nil {
		return 0, err
	}
	s.notifyPost(u, &store.Topic{ID: id, Conf: conf, Title: title, UserID: u.ID}, text, nil)
	return id, nil
}

// reply adds a post and tells the others in the topic about it, those who watch
// it and those whom it mentions.
func (s *Server) reply(u *store.User, t *store.Topic, text string) (int64, error) {
	if !u.IsMod() && s.DB.Locked(t.ID) {
		return 0, store.ErrLocked
	}
	id, err := s.DB.Reply(u.ID, t.ID, text)
	if err != nil {
		return 0, err
	}
	log.Printf("POST by %s in topic %d", u.Name, t.ID)
	ids, err := s.DB.Participants(t.ID, u.ID)
	if err != nil {
		log.Printf("ERROR notifying about topic %d: %v", t.ID, err)
	}
	s.notifyPost(u, t, text, ids)
	return id, nil
}

// notifyPost sends the notifications about a new post: to the users mentioned
// in it, and to the others who want to know of replies. Nobody gets two, or
// one about a conference they may not read.
func (s *Server) notifyPost(u *store.User, t *store.Topic, text string, others []int64) {
	from, err := s.DB.UserByName("noreply")
	if err != nil {
		return
	}
	quote := plain(text, 76)
	if len(quote) > 10 {
		quote = append(quote[:10], "...")
	}
	told := map[int64]bool{u.ID: true}
	tell := func(to *store.User, head string) bool {
		if told[to.ID] {
			return false
		}
		told[to.ID] = true
		if _, err := s.DB.Conference(to, t.Conf); err != nil {
			return false
		}
		body := fmt.Sprintf("%s \"%s\":\n<<white>>%s wrote:\n<<green>>%s\n<<white>><<reverse>>***  PRESS F12 TO OPT OUT OF NOTIFICATIONS FOR THIS TOPIC ***<</reverse>>",
			head, t.Title, u.Name, strings.Join(quote, "\n"))
		if err := s.DB.SendMail(from, []*store.User{to}, "", body); err != nil {
			log.Printf("ERROR notifying %s: %v", to.Name, err)
			return false
		}
		return true
	}
	for _, name := range mentions(text) {
		to, err := s.DB.UserByName(name)
		if err != nil || to.System() || s.DB.OptedOut(to.ID, t.ID) {
			continue
		}
		if tell(to, "You were mentioned in topic") {
			s.poke(to.ID, u.Name+" mentioned you in a topic - see 4 Mail")
		}
	}
	for _, o := range others {
		to, err := s.DB.UserByID(o)
		if err != nil {
			continue
		}
		head := "New reply in topic"
		if to.ID == t.UserID {
			head = "New reply in your topic"
		}
		tell(to, head)
	}
}

// refused returns the text for a user whose post was not accepted.
func refused(err error) string {
	if errors.Is(err, store.ErrLocked) {
		return err.Error()
	}
	return failed(err)
}
