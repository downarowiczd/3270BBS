package bbs

import (
	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

func (s *Session) soon(what string) { s.menu.msg = what + " is not rebuilt yet" }

func (s *Session) assembler() { s.soon("Assembler") }
func (s *Session) infocom()   { s.soon("Infocom") }
func (s *Session) blackjack() { s.soon("Blackjack") }
func (s *Session) invaders()  { s.soon("Invaders") }
func (s *Session) flappy()    { s.soon("Flappy") }
func (s *Session) wordle()    { s.soon("Wordle") }
func (s *Session) checkers()  { s.soon("Checkers") }
func (s *Session) dslist()    { s.soon("DSLIST") }

func (s *Server) ticker(st *Station) string { return "" }

func gameKarma(u *store.User) int { return 0 }

func paintAsm(line string, all []tn3270.Attr) {}
