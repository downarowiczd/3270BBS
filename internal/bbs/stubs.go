package bbs

import (
	"errors"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
)

func (s *Session) soon(what string) { s.menu.msg = what + " is not rebuilt yet" }

func (s *Session) sdsf()                    { s.soon("SDSF") }
func (s *Session) profile(msg string)       { s.soon("Profile") }
func (s *Session) adminTopics()             { s.soon("Admin") }
func (s *Session) adminPosts()              { s.soon("Admin") }
func (s *Session) adminFiles()              { s.soon("Admin") }
func (s *Session) adminMenu()               { s.soon("Admin") }
func (s *Session) adminConferences()        { s.soon("Admin") }
func (s *Session) adminUser(id int64)       { s.soon("Admin") }
func (s *Session) tso()                     { s.logoff = true }
func (s *Session) doors()                   { s.soon("Doors") }
func (s *Session) market()                  { s.soon("Market") }
func (s *Session) itemView(i *store.Item)   { s.soon("Market") }
func (s *Session) pasteView(p *store.Paste) { s.soon("Paste") }
func (s *Session) deltamon()                { s.soon("DELTAMON") }
func (s *Session) console()                 { s.soon("Console") }
func (s *Session) basic()                   { s.soon("BASIC") }
func (s *Session) assembler()               { s.soon("Assembler") }
func (s *Session) saverNow()                { s.soon("Screen saver") }
func (s *Session) clockScreen()             { s.soon("Clock") }
func (s *Session) infocom()                 { s.soon("Infocom") }
func (s *Session) blackjack()               { s.soon("Blackjack") }
func (s *Session) invaders()                { s.soon("Invaders") }
func (s *Session) flappy()                  { s.soon("Flappy") }
func (s *Session) wordle()                  { s.soon("Wordle") }
func (s *Session) checkers()                { s.soon("Checkers") }
func (s *Session) dbmon()                   { s.soon("DBMON") }
func (s *Session) dslist()                  { s.soon("DSLIST") }
func (s *Session) pastebin()                { s.soon("PASTEBIN") }
func (s *Session) ispf()                    { s.soon("ISPF") }
func (s *Session) held(arg string)          { s.soon("Held output") }
func (s *Session) logScreen()               { s.soon("LOG") }
func (s *Session) firewallScreen()          { s.soon("Firewall") }

func (s *Server) openHTTP(int) (func(), error)   { return nil, errors.New("not rebuilt") }
func (s *Server) openSSH(int) (func(), error)    { return nil, errors.New("not rebuilt") }
func (s *Server) openFTP(int) (func(), error)    { return nil, errors.New("not rebuilt") }
func (s *Server) openFinger(int) (func(), error) { return nil, errors.New("not rebuilt") }
func (s *Server) openSMTP(int) (func(), error)   { return nil, errors.New("not rebuilt") }
func (s *Server) expirePastes()                  {}
func (s *Server) ticker(st *Station) string      { return "" }
func (s *Server) saverPanel(st *Station) *Panel  { return st.panel() }

type loginLog struct{}

func (l *loginLog) in(st *Station, name string) {}
func (l *loginLog) out(st *Station)             {}

type perf struct{}

func (p *perf) sample(s *Server) {}

func gameKarma(u *store.User) int { return 0 }

func hold(user string, d document) (string, error) { _ = time.Now; return "", nil }

var screenNames = map[string]string{}
