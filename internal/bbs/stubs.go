package bbs

import (
	"errors"

	"github.com/downarowiczd/3270BBS/internal/store"
)

func (s *Session) soon(what string) { s.menu.msg = what + " is not rebuilt yet" }

func (s *Session) adminFiles()              { s.soon("Admin") }
func (s *Session) smtpMonitor()             { s.soon("SMTP") }
func (s *Session) doors()                   { s.soon("Doors") }
func (s *Session) market()                  { s.soon("Market") }
func (s *Session) itemView(i *store.Item)   { s.soon("Market") }
func (s *Session) pasteView(p *store.Paste) { s.soon("Paste") }
func (s *Session) basic()                   { s.soon("BASIC") }
func (s *Session) assembler()               { s.soon("Assembler") }
func (s *Session) infocom()                 { s.soon("Infocom") }
func (s *Session) blackjack()               { s.soon("Blackjack") }
func (s *Session) invaders()                { s.soon("Invaders") }
func (s *Session) flappy()                  { s.soon("Flappy") }
func (s *Session) wordle()                  { s.soon("Wordle") }
func (s *Session) checkers()                { s.soon("Checkers") }
func (s *Session) dslist()                  { s.soon("DSLIST") }
func (s *Session) pastebin()                { s.soon("PASTEBIN") }
func (s *Session) ispf()                    { s.soon("ISPF") }

func (s *Server) openHTTP([]int) (func(), error)   { return nil, errors.New("not rebuilt") }
func (s *Server) openSSH([]int) (func(), error)    { return nil, errors.New("not rebuilt") }
func (s *Server) openFTP([]int) (func(), error)    { return nil, errors.New("not rebuilt") }
func (s *Server) openFinger([]int) (func(), error) { return nil, errors.New("not rebuilt") }
func (s *Server) openSMTP([]int) (func(), error)   { return nil, errors.New("not rebuilt") }
func (s *Server) expirePastes()                    {}
func (s *Server) ticker(st *Station) string        { return "" }
func (s *Server) removePaste(id int64)             {}

const (
	ftpPassive      = 40000
	ftpPassivePorts = 101
)

func gameKarma(u *store.User) int { return 0 }
