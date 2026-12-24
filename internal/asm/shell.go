package asm

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/basic"
)

// Front is the terminal of the assembler.
type Front interface {
	Terminal
	Say(lines ...string)
	Complain(text string)
	Page(lines []string) // a list that waits after each screen
	Code(lines []string) // the same for source text
	Edit(file, text string, readOnly bool) (name, stored string, saved bool)
	Browse() (file string)
	Email(file, text string)
	Started()
	Ended(file string, code int)
	Now() time.Time
}

// Shell is the READY prompt.
type Shell struct {
	Front
	lib     basic.Library
	file    string // without the extension
	source  string
	prog    *Program
	machine *Machine
}

// NewShell starts without a program.
func NewShell(f Front, l basic.Library) *Shell {
	return &Shell{Front: f, lib: l, machine: NewMachine()}
}

func (s *Shell) take(file, text string) {
	s.file, s.source, s.prog = strings.TrimSuffix(file, s.lib.Ext), text, nil
	s.reset()
}

func (s *Shell) reset() {
	*s.machine = Machine{mem: s.machine.mem}
	clear(s.machine.mem)
}

func (s *Shell) sayf(f string, a ...any) { s.Say(fmt.Sprintf(f, a...)) }

// Exec does what was typed at the prompt. It reports false when the user
// leaves. The caller writes READY.
func (s *Shell) Exec(in string) (stay bool) {
	cmd, arg, _ := strings.Cut(strings.TrimSpace(in), " ")
	arg = strings.TrimSpace(strings.Trim(strings.TrimSpace(arg), `"'`))
	switch strings.ToUpper(cmd) {
	case "BYE", "EXIT", "QUIT":
		s.Say("GOODBYE")
		return false
	case "CLEAR", "CLS":
		s.Clear()
	case "NEW":
		s.take("", "")
		s.Say("NEW PROGRAM")
	case "RESET":
		s.reset()
		s.Say("CPU RESET")
	case "LOAD":
		s.load(arg)
	case "SAVE":
		s.save(arg)
	case "LIST":
		s.list()
	case "EDIT":
		s.edit(arg)
	case "ERASE":
		s.erase(arg)
	case "RUN":
		s.run()
	case "CHECK":
		s.check()
	case "VIEW":
		s.view(arg)
	case "EMAIL":
		s.email(arg)
	case "FILES":
		s.files(arg)
	case "FLIST":
		s.files(arg + " /USERONLY")
	case "BROWSE":
		if f := s.Browse(); f != "" {
			s.edit(f)
		}
	case "REGS":
		s.registers()
	case "DUMP":
		s.dump(arg)
	case "SYMBOLS":
		s.symbols()
	case "HELP":
		s.Page(strings.Split(strings.Trim(help, "\n"), "\n"))
	default:
		s.Say("?"+strings.ToUpper(strings.TrimSpace(in)), "UNKNOWN COMMAND")
	}
	return true
}

func (s *Shell) missing(name string) bool {
	if name == "" {
		s.Say("?FILE NAME REQUIRED")
	}
	return name == ""
}

func (s *Shell) load(name string) {
	if s.missing(name) {
		return
	}
	file, text, err := s.lib.Source(name)
	if err != nil {
		s.Say("?" + err.Error())
		return
	}
	s.take(file, text)
	s.prog = Assemble(text)
	s.sayf("LOADED: %s (%d LINES)", file, len(s.prog.Source))
	if len(s.prog.Errors) > 0 {
		s.Say("NOTE: Program has errors - use CHECK for details")
		return
	}
	s.sayf("ASSEMBLED: %d BYTES, %d SYMBOLS", s.prog.Size, s.prog.Count())
}

func (s *Shell) save(name string) {
	if name == "" {
		name = s.file
	}
	if s.missing(name) {
		return
	}
	if s.empty() {
		return
	}
	if strings.HasPrefix(name, "_") {
		s.Say("?CANNOT SAVE WITH _ PREFIX (RESERVED FOR COMMUNITY FILES)")
		return
	}
	file, err := s.lib.Target(name)
	if err == nil && !strings.HasSuffix(file, s.lib.Ext) {
		err = basic.ErrName
	}
	if err != nil {
		s.Say("?" + err.Error())
		return
	}
	if s.lib.Store(file, []byte(s.source)) != nil {
		s.Say("?DISK ERROR")
		return
	}
	s.file = strings.TrimSuffix(file, s.lib.Ext)
	s.sayf("SAVED: %s", file)
}

func (s *Shell) empty() bool {
	if strings.TrimSpace(s.source) == "" {
		s.Say("?NO PROGRAM")
		return true
	}
	return false
}

func (s *Shell) list() {
	if s.empty() {
		return
	}
	s.Code(strings.Split(strings.TrimRight(s.source, "\n"), "\n"))
}

func (s *Shell) edit(name string) {
	file, text := "UNTITLED"+s.lib.Ext, s.source
	switch {
	case name == "" && s.empty():
		return
	case name == "":
		if t, err := s.lib.Target(s.file); s.file != "" && err == nil {
			file = t
		}
	default:
		var err error
		file, text, err = s.lib.Source(name)
		if errors.Is(err, basic.ErrFile) && !strings.Contains(name, "/") {
			if file, err = s.lib.Target(name); err == nil && !strings.HasSuffix(file, s.lib.Ext) {
				err = basic.ErrFile
			}
		}
		if err != nil {
			s.Say("?" + err.Error())
			return
		}
	}
	readOnly := !strings.HasSuffix(strings.ToLower(file), s.lib.Ext) || strings.HasPrefix(file, "_") || strings.Contains(name, "/")
	if name, stored, saved := s.Edit(file, text, readOnly); saved {
		s.take(name, stored)
		s.sayf("SAVED: %s", name)
	}
}

func (s *Shell) erase(name string) {
	if s.missing(name) {
		return
	}
	file, err := s.lib.Erase(name)
	switch {
	case errors.Is(err, basic.ErrFile) || errors.Is(err, basic.ErrRead):
		s.Say("?FILE NOT FOUND OR PROTECTED: " + strings.ToUpper(name))
	case err != nil:
		s.Say("?" + err.Error())
	default:
		s.sayf("ERASED: %s", file)
	}
}

func (s *Shell) run() {
	if s.empty() {
		return
	}
	s.Started()
	s.Say("ASSEMBLING...")
	s.prog = Assemble(s.source)
	file := s.file
	if file == "" {
		file = "UNTITLED"
	}
	file += s.lib.Ext
	if len(s.prog.Errors) > 0 {
		s.Say("ASSEMBLY ERRORS:")
		for _, m := range s.prog.Errors {
			s.Complain("  " + m.String())
		}
		s.Ended(file, 12)
		return
	}
	s.Say("ASSEMBLY COMPLETE")
	s.sayf("PROGRAM SIZE: %d BYTES", s.prog.Size)
	s.sayf("SYMBOLS: %d", s.prog.Count())
	s.Say("", "EXECUTING...", "")
	m := s.machine
	err := m.Run(s.prog, s)
	code := m.Code
	switch {
	case errors.Is(err, basic.ErrBreak):
		s.Say("?BREAK - PROGRAM INTERRUPTED")
		s.Say(m.State()...)
	case err != nil:
		s.Say(m.State()...)
		s.Complain("RUNTIME ERROR: " + err.Error())
		code = 16
	default:
		s.Say("", fmt.Sprintf("EXECUTION COMPLETE - %d INSTRUCTIONS, %d MACROS", m.Steps, m.Macros))
	}
	s.Ended(file, code)
}

func (s *Shell) check() {
	if s.empty() {
		return
	}
	s.Say("CHECKING...")
	p := Assemble(s.source)
	s.prog = p
	if len(p.Errors) == 0 {
		s.Say("ASSEMBLY SUCCESSFUL")
	} else {
		s.Say("ASSEMBLY FAILED")
	}
	s.Say("")
	for i, m := range p.Errors {
		if i == 15 {
			s.Complain(fmt.Sprintf("... AND %d MORE, SEE THE LISTING", len(p.Errors)-i))
			break
		}
		s.Complain(fmt.Sprintf("LINE %d: %s", m.Line, m.Text))
	}
	for i, m := range p.Warnings {
		if i == 5 {
			break
		}
		s.sayf("WARNING LINE %d: %s", m.Line, m.Text)
	}
	if len(p.Errors)+len(p.Warnings) > 0 {
		s.Say("")
	}
	name := strings.TrimLeft(s.file, "_")
	if name == "" {
		name = "UNTITLED"
	}
	if s.lib.Store(name+".list", []byte(p.Listing(name, s.Now()))) != nil {
		s.Say("?DISK ERROR")
		return
	}
	s.sayf("LISTING SAVED: %s.list", name)
}

func (s *Shell) listing(name string) (file, text string, ok bool) {
	if !strings.Contains(name, ".") {
		name += ".list"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".list") {
		s.Say("?INVALID FILE NAME")
		return
	}
	file, text, err := s.lib.Source(name)
	if errors.Is(err, basic.ErrFile) {
		s.Say("?LISTING NOT FOUND: " + name)
		return
	}
	if err != nil {
		s.Say("?" + err.Error())
		return
	}
	return file, text, true
}

func (s *Shell) view(name string) {
	if name == "" {
		name = strings.TrimLeft(s.file, "_")
	}
	if s.missing(name) {
		return
	}
	if file, text, ok := s.listing(name); ok {
		s.Edit(file, text, true)
	}
}

func (s *Shell) email(name string) {
	if s.missing(name) {
		s.Say("USAGE: EMAIL filename.list")
		return
	}
	if file, text, ok := s.listing(name); ok {
		s.Email(file, text)
	}
}

func (s *Shell) files(arg string) {
	out, err := s.lib.List(arg, "PROGRAMS", s.Now().Location())
	if err != nil {
		s.Say("?" + err.Error())
		return
	}
	s.Page(append([]string{""}, out...))
}

func (s *Shell) registers() {
	m := s.machine
	out := []string{"CPU REGISTERS:", ""}
	for i := 0; i < 16; i += 4 {
		l := ""
		for j := range 4 {
			l += fmt.Sprintf("R%02d=%08X  ", i+j, m.R[i+j])
		}
		out = append(out, l)
	}
	s.Say(append(out, "", fmt.Sprintf("PSW: %08X %08X", 0, m.PSW()),
		fmt.Sprintf("     CC=%d  MASK=%X  ADDR=%06X", m.CC, m.Mask, m.PC))...)
}

func (s *Shell) dump(arg string) {
	from, n := 0, 160
	if s.prog != nil {
		from, n = s.prog.Start, max(16, s.prog.Size)
	}
	f := strings.Fields(strings.ReplaceAll(arg, ",", " "))
	if len(f) > 0 {
		v, err := strconv.ParseUint(strings.TrimPrefix(strings.ToUpper(f[0]), "0X"), 16, 32)
		if err != nil || v >= storage || len(f) > 2 {
			s.Say("?INVALID ADDRESS")
			return
		}
		from = int(v)
	}
	if len(f) > 1 {
		v, err := strconv.Atoi(f[1])
		if err != nil || v < 1 {
			s.Say("?INVALID LENGTH")
			return
		}
		n = v
	}
	n = min(n, 16384, storage-from)
	rows := (n + 15) / 16
	out := []string{fmt.Sprintf("MEMORY DUMP FROM %06X LENGTH %d (%d rows):", from, n, rows), ""}
	for at := from; at < from+n; at += 16 {
		var hex, text [2]string
		for i := at; i < min(at+16, from+n); i++ {
			b := s.machine.mem[i : i+1]
			hex[(i-at)/8] += fmt.Sprintf("%02X ", b[0])
			text[(i-at)/8] += decode(b)
		}
		out = append(out, fmt.Sprintf("%06X: %-24s %-24s |%-8s %-8s|", at, hex[0], hex[1], text[0], text[1]))
	}
	s.Page(out)
}

func (s *Shell) symbols() {
	if s.prog == nil || s.prog.Count() == 0 {
		s.Say("?NO SYMBOLS - RUN OR CHECK FIRST")
		return
	}
	out := []string{symbolHead, strings.Repeat("-", 50)}
	for _, x := range s.prog.Table() {
		if x.Type != "" {
			out = append(out, x.String())
		}
	}
	s.Page(out)
}

const help = `
S/360 ASSEMBLER INTERPRETER COMMANDS:

  NEW          - Clear program memory and reset CPU
  LOAD name    - Load program from disk (resets CPU)
  SAVE name    - Save program to disk
  EDIT [name]  - Edit program in ISPF editor
  ERASE name   - Delete program file
  LIST         - List program source
  RESET        - Reset CPU without clearing program
  RUN          - Assemble and execute program
  CHECK        - Check syntax and generate listing
  VIEW [name]  - View listing file
  EMAIL file   - Email listing to your email

  FILES        - List available programs
  FLIST        - List user programs only
  BROWSE       - Open file browser

  REGS         - Show CPU registers
  DUMP addr    - Dump memory contents
  SYMBOLS      - Show symbol table
  CLEAR        - Clear screen

  HELP         - Show this help
  BYE/EXIT     - Exit to menu

FUNCTION KEYS:
  PA1/PA2      - Interrupt program execution (during XREAD/XPRNT)
  CLEAR        - Clear screen and stop program

ASSIST MACROS: XREAD, XPRNT, XDECI, XDECO, XDUMP
               XHEXI, XHEXO, XGET, XPUT

MANUAL: assembler_manual.md
`
