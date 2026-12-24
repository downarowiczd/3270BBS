package basic

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Front is the terminal side of the interpreter.
type Front interface {
	Show(Output)
	Clear()
	Ask(prompt string) (string, error)
	Sleep(time.Duration) error
	Stopped() error
	Data(source string, args []int) map[string]string
	Now() time.Time

	Code(lines []Line)   // a part of the program, colored
	Page(lines []string) // a list that waits after each screen
	// Edit runs the full-screen editor. It returns the file as it was stored
	// last, or saved false.
	Edit(file, text string, readOnly bool) (name, stored string, saved bool)
	Browse() (file string)
	Email(file, text string)
	Started() // a program begins
	Ended(name, source string, err error)
}

// Shell is the READY prompt.
type Shell struct {
	Front
	Library
	prog *Program
	vm   *vm
	c    *compiler
}

// NewShell starts without a program.
func NewShell(f Front, l Library) *Shell {
	s := &Shell{Front: f, Library: l}
	s.clear()
	return s
}

func (s *Shell) clear() {
	s.prog = &Program{}
	s.vm = newVM(s)
	s.c = newCompiler(s.prog)
	s.vm.reset(s.c)
}

// Load reads a program for CHAIN and RUN.
func (s *Shell) Load(name string) (*Program, error) {
	file, text, err := s.Source(strings.Trim(name, `"' `))
	if err != nil {
		return nil, err
	}
	p, _ := Parse(strings.TrimSuffix(file, s.Ext), text)
	return p, nil
}

func (s *Shell) say(t string)            { s.Show(Output{t, Turquoise, ""}) }
func (s *Shell) sayf(f string, a ...any) { s.say(fmt.Sprintf(f, a...)) }
func (s *Shell) complain(err error)      { s.say("?" + err.Error()) }
func unquote(t string) string            { return strings.TrimSpace(strings.Trim(strings.TrimSpace(t), `"'`)) }

var words = regexp.MustCompile(`^([A-Za-z]+)(?:\s*(.*))$`)

// Exec does what was typed at the prompt. It reports false when the user
// leaves, and whether READY belongs under the answer.
func (s *Shell) Exec(in string) (stay, ready bool) {
	in = strings.TrimSpace(in)
	if in == "" {
		return true, false
	}
	if isDigit(in[0]) {
		return true, s.line(in)
	}
	cmd, arg := "", ""
	if m := words.FindStringSubmatch(in); m != nil {
		cmd, arg = strings.ToUpper(m[1]), strings.TrimSpace(m[2])
	}
	bare := arg == ""
	switch {
	case bare && (cmd == "BYE" || cmd == "EXIT" || cmd == "QUIT" || cmd == "X"):
		s.say("GOODBYE")
		return false, false
	case bare && cmd == "CLEAR":
		s.Clear()
	case bare && cmd == "NEW":
		s.clear()
		return true, true
	case bare && cmd == "RUN":
		return true, s.run()
	case bare && cmd == "VARS":
		s.vars()
	case cmd == "LIST" && (bare || lines.MatchString(arg)):
		s.list(arg)
	case cmd == "DELETE" && (bare || lines.MatchString(arg)):
		s.delete(arg)
	case cmd == "RENUM":
		s.renumber(arg)
	case cmd == "SAVE":
		s.save(unquote(arg))
	case cmd == "LOAD":
		s.load(unquote(arg))
	case cmd == "ERASE":
		s.erase(unquote(arg))
	case cmd == "RENAME":
		s.rename(arg)
	case cmd == "FILES" || cmd == "FLIST":
		s.files(arg, cmd == "FLIST")
	case bare && cmd == "CHECK":
		s.check()
	case cmd == "VIEW":
		s.view(unquote(arg))
	case cmd == "EMAIL":
		s.email(unquote(arg))
	case cmd == "EDIT":
		s.edit(unquote(arg))
	case bare && cmd == "BROWSE":
		if f := s.Browse(); f != "" {
			s.edit(f)
		} else {
			return true, true
		}
	case bare && cmd == "HELP":
		s.Page(append([]string{""}, strings.Split(strings.TrimSpace(help), "\n")...))
		return true, true
	default:
		return true, s.direct(in)
	}
	return true, false
}

var lines = regexp.MustCompile(`^\d*\s*-?\s*\d*$`)

func span(arg string) (from, to int, ok bool) {
	arg = strings.ReplaceAll(arg, " ", "")
	a, b, dash := strings.Cut(arg, "-")
	from, to = 0, 1<<30
	var err1, err2 error
	if a != "" {
		from, err1 = strconv.Atoi(a)
	}
	if !dash {
		to = from
	} else if b != "" {
		to, err2 = strconv.Atoi(b)
	}
	return from, to, err1 == nil && err2 == nil && arg != "" && arg != "-"
}

func (s *Shell) line(in string) (ready bool) {
	n, text, ok := splitNumber(in)
	switch bad := badChar(text); {
	case !ok || s.prog.Labels && len(s.prog.Lines) > 0:
		s.complain(errSyntax)
		return false
	case len(text) > maxLine:
		s.say("?LINE TOO LONG (MAX 255)")
		return false
	case bad > 0:
		s.sayf("?INVALID CHARACTER AT POSITION %d", bad)
		return false
	}
	s.prog.Labels = false
	text = strings.TrimRight(text, " \t")
	found := s.prog.Set(n, text)
	if strings.TrimSpace(text) == "" {
		if found {
			s.sayf("LINE %d DELETED", n)
		}
		return false
	}
	s.sayf("%d %s", n, text)
	return true
}

func (s *Shell) list(arg string) {
	if len(s.prog.Lines) == 0 {
		s.say("NO PROGRAM")
		return
	}
	from, to, ok := 0, 1<<30, true
	if arg != "" {
		from, to, ok = span(arg)
	}
	if !ok {
		s.complain(errSyntax)
		return
	}
	var out []Line
	for _, l := range s.prog.Lines {
		if l.Num >= from && l.Num <= to {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		s.say("NO LINES IN RANGE")
		return
	}
	s.Code(out)
}

func (s *Shell) delete(arg string) {
	from, to, ok := span(arg)
	if !ok {
		s.complain(errSyntax)
		return
	}
	n := 0
	keep := s.prog.Lines[:0:0]
	for _, l := range s.prog.Lines {
		if l.Num >= from && l.Num <= to {
			n++
		} else {
			keep = append(keep, l)
		}
	}
	s.prog.Lines = keep
	s.sayf("%d LINE(S) DELETED", n)
}

func (s *Shell) renumber(arg string) {
	start, step := 10, 10
	if arg = strings.Trim(arg, "() "); arg != "" {
		a, b, two := strings.Cut(arg, ",")
		var err error
		if start, err = strconv.Atoi(strings.TrimSpace(a)); err == nil && two {
			step, err = strconv.Atoi(strings.TrimSpace(b))
		}
		if err != nil || start < 1 || step < 1 {
			s.complain(errSyntax)
			return
		}
	}
	if len(s.prog.Lines) == 0 {
		s.say("NO PROGRAM")
		return
	}
	if err := s.prog.Renumber(start, step); err != nil {
		s.complain(err)
		return
	}
	s.say("RENUMBERED")
}

// Renumber gives the lines new numbers, and changes the jumps to them.
func (p *Program) Renumber(start, step int) error {
	if n := start + step*(len(p.Lines)-1); n > 999999 || step > 999999 {
		return Error("LINE NUMBER TOO LARGE")
	}
	to := map[int]int{}
	for i, l := range p.Lines {
		to[l.Num] = start + i*step
	}
	out := make([]Line, len(p.Lines))
	for i, l := range p.Lines {
		text := l.Text
		if !p.Labels {
			text = moveJumps(text, to)
		}
		if len(text) > maxLine {
			return Error("LINE TOO LONG (MAX 255)")
		}
		out[i] = Line{to[l.Num], text}
	}
	p.Lines = out
	return nil
}

func moveJumps(text string, to map[int]int) string {
	toks, _ := scan(text)
	var b strings.Builder
	from := 0
	jump := false
	for i, t := range toks {
		if t.kind == tName {
			jump = t.text == "GOTO" || t.text == "GOSUB" || t.text == "THEN" || t.text == "ELSE"
			continue
		}
		if t.kind == tNumber && jump {
			if n, ok := to[int(t.num)]; ok && t.num == float64(int(t.num)) {
				b.WriteString(text[from:t.at] + strconv.Itoa(n))
				from = t.at + len(t.text)
			}
			if i > 0 && (toks[i-1].text == "THEN" || toks[i-1].text == "ELSE") {
				jump = false
			}
			continue
		}
		jump = jump && t.kind == tOp && t.text == ","
	}
	return b.String() + text[from:]
}

func (s *Shell) save(name string) {
	switch {
	case name == "" && s.prog.Name == "":
		s.say("?FILE NAME REQUIRED")
		return
	case len(s.prog.Lines) == 0:
		s.say("NO PROGRAM TO SAVE")
		return
	case name == "":
		name = s.prog.Name
	}
	if ext := strings.ToLower(name); strings.HasSuffix(ext, ".list") || strings.HasSuffix(ext, ".dat") || strings.HasSuffix(ext, ".idx") {
		s.complain(ErrName)
		return
	}
	file, err := s.Target(name)
	if err == nil {
		err = s.keep(file, s.prog.Text())
	}
	if err != nil {
		s.complain(err)
		return
	}
	s.prog.Name = strings.TrimSuffix(file, s.Ext)
	s.sayf("SAVED %s (%d LINES)", file, len(s.prog.Lines))
}

func (s *Shell) keep(file, text string) error {
	if len(text) > maxSource {
		return Error("FILE SIZE LIMIT EXCEEDED")
	}
	if s.Store(file, []byte(text)) != nil {
		return Error("DISK ERROR")
	}
	return nil
}

func (s *Shell) load(name string) {
	if name == "" {
		s.say("?FILE NAME REQUIRED")
		return
	}
	file, text, err := s.Source(name)
	if err != nil {
		s.complain(err)
		return
	}
	s.take(file, text)
}

func (s *Shell) take(file, text string) {
	s.clear()
	p, warn := Parse(strings.TrimSuffix(file, s.Ext), text)
	s.prog = p
	for _, w := range warn {
		s.say(w)
	}
	s.sayf("LOADED %s (%d LINES)", file, len(p.Lines))
}

func (s *Shell) erase(name string) {
	switch {
	case name == "":
		s.say("?FILE NAME REQUIRED")
	case strings.ContainsAny(name, "*?"):
		n := 0
		for _, f := range s.Files(s.User) {
			if Wild(name, f.Name) {
				if _, err := s.Library.Erase(f.Name); err == nil {
					n++
				}
			}
		}
		if n == 0 {
			s.say("?NO FILES MATCHED")
			return
		}
		s.sayf("ERASED %d FILE(S)", n)
	default:
		file, err := s.Library.Erase(name)
		if err != nil {
			s.complain(err)
			return
		}
		s.sayf("ERASED %s", file)
	}
}

func (s *Shell) rename(arg string) {
	f := strings.Fields(arg)
	if len(f) != 2 {
		s.sayf("?USAGE: RENAME old%s new%[1]s (both must include %[1]s)", s.Ext)
		return
	}
	from, to := unquote(f[0]), unquote(f[1])
	if !strings.HasSuffix(strings.ToLower(from), s.Ext) || !strings.HasSuffix(strings.ToLower(to), s.Ext) {
		s.sayf("?BOTH NAMES MUST INCLUDE %s EXTENSION", s.Ext)
		return
	}
	old, name, err := s.Library.Rename(from, to)
	if err != nil {
		s.complain(err)
		return
	}
	if strings.EqualFold(s.prog.Name+s.Ext, old) {
		s.prog.Name = strings.TrimSuffix(name, s.Ext)
	}
	s.sayf("RENAMED %s TO %s", old, name)
}

func (s *Shell) files(arg string, mine bool) {
	var wide, shared, community bool
	pattern, user := "", ""
	f := strings.Fields(arg)
	for i := 0; i < len(f); i++ {
		switch w := strings.ToUpper(f[i]); w {
		case "/W":
			wide = true
		case "/C":
			community = true
		case "/USERONLY":
			mine = true
		case "/U":
			shared = true
			if i+1 < len(f) && f[i+1][0] != '/' {
				i++
				user = f[i]
			}
		default:
			pattern = unquote(f[i])
		}
	}
	var out []string
	add := func(title string, list []File, times bool) {
		if title != "" {
			out = append(out, title)
		}
		n := len(out)
		for _, x := range list {
			if !Wild(pattern, x.Name) {
				continue
			}
			switch {
			case wide:
				t := fmt.Sprintf("%-18s %6d", cutTo(x.Name, 18), x.Size)
				if l := len(out) - 1; l >= n && len(out[l]) < 32 {
					out[l] = fmt.Sprintf("%-31s%s", out[l], t)
				} else {
					out = append(out, "  "+t)
				}
			case times:
				out = append(out, fmt.Sprintf("  %-20s %5d bytes  %s", x.Name, x.Size, x.Time.In(s.Now().Location()).Format("02 Jan 2006 15:04")))
			default:
				out = append(out, fmt.Sprintf("  %-20s %5d bytes", x.Name, x.Size))
			}
		}
		if len(out) == n {
			out = append(out, "  (none)")
		}
	}
	switch {
	case shared:
		if user == "" {
			s.say("?USERNAME REQUIRED AFTER /U")
			return
		}
		if !plainName.MatchString(user) {
			s.say("?INVALID USER NAME")
			return
		}
		var list []File
		for _, x := range s.Files(user) {
			if x.Name[0] == '%' {
				list = append(list, x)
			}
		}
		if len(list) == 0 {
			out = append(out, "SHARED FILES FROM "+strings.ToUpper(user)+":", "  (no shared files)")
		} else {
			add("SHARED FILES FROM "+strings.ToUpper(user)+":", list, false)
		}
		out = append(out, "", "Use: LOAD "+strings.ToLower(user)+"/%filename to load")
	default:
		if !community {
			add("YOUR FILES:", s.Files(s.User), true)
		}
		if !mine {
			if !community {
				out = append(out, "")
			}
			add("COMMUNITY FILES (read-only):", s.Files("community"), false)
		}
	}
	s.Page(out)
}

func (s *Shell) vars() {
	list := s.vm.list()
	if len(list) == 0 {
		s.say("NO VARIABLES DEFINED")
		return
	}
	out := []string{"VARIABLES:"}
	for _, v := range list {
		out = append(out, "  "+v.Name+" = "+clean(v.Value))
	}
	s.Page(out)
}

func (s *Shell) check() {
	if len(s.prog.Lines) == 0 {
		s.say("NO PROGRAM TO CHECK")
		return
	}
	s.say("CHECKING PROGRAM...")
	l := Check(s.prog, s.Now())
	if l.Errors+l.Warnings == 0 {
		s.say("NO ERRORS OR WARNINGS FOUND")
	}
	if l.Errors > 0 {
		s.sayf("%d ERROR(S) FOUND", l.Errors)
	}
	if l.Warnings > 0 {
		s.sayf("%d WARNING(S) FOUND", l.Warnings)
	}
	name := strings.TrimLeft(s.prog.Name, "_")
	if name == "" {
		name = "UNNAMED"
	}
	if s.Store(name+".list", []byte(l.Text)) != nil {
		s.say("?DISK ERROR")
		return
	}
	s.sayf("LISTING SAVED TO %s.list", name)
	s.sayf("USE VIEW %s.list TO SEE FULL LISTING", name)
}

func (s *Shell) listing(name string) (file, text string, ok bool) {
	if name == "" {
		s.say("?FILE NAME REQUIRED")
		return
	}
	if !strings.Contains(name, ".") {
		name += ".list"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".list") {
		s.complain(ErrName)
		return
	}
	file, text, err := s.Source(name)
	if err != nil {
		s.complain(err)
		return
	}
	return file, text, true
}

func (s *Shell) view(name string) {
	if file, text, ok := s.listing(name); ok {
		s.say("VIEWING: " + file)
		s.Edit(file, text, true)
	}
}

func (s *Shell) email(name string) {
	if name == "" {
		s.say("?FILE NAME REQUIRED")
		s.say("USAGE: EMAIL filename.list")
		return
	}
	if file, text, ok := s.listing(name); ok {
		s.Email(file, text)
	}
}

func (s *Shell) edit(name string) {
	var file, text string
	if name == "" {
		if len(s.prog.Lines) == 0 {
			s.say("?NO PROGRAM IN MEMORY")
			return
		}
		text = s.prog.Text()
		file, _ = s.Target(s.prog.Name)
		if file == "" {
			file = "UNTITLED" + s.Ext
		}
	} else {
		if strings.HasPrefix(name, "_") {
			s.complain(ErrRead)
			return
		}
		var err error
		if file, text, err = s.Source(name); errors.Is(err, ErrFile) && !strings.Contains(name, "/") {
			if file, err = s.Target(name); err == nil && !strings.HasSuffix(file, s.Ext) {
				err = ErrFile
			}
		}
		if err != nil {
			s.complain(err)
			return
		}
	}
	readOnly := !strings.HasSuffix(strings.ToLower(file), s.Ext)
	s.say("ISPF EDITING: " + file)
	if name, t, saved := s.Edit(file, text, readOnly); saved {
		s.clear()
		s.prog, _ = Parse(strings.TrimSuffix(name, s.Ext), t)
		s.say("SAVED " + name)
	}
}

// Editable refuses a source that would lose lines when it is read again.
func Editable(text string) error {
	_, warn := Parse("", text)
	if len(warn) == 0 {
		return nil
	}
	return Error(strings.TrimSuffix(strings.TrimPrefix(warn[0], "?WARNING: "), " (SKIPPED)"))
}

// run executes the program.
func (s *Shell) run() (ready bool) {
	if len(s.prog.Lines) == 0 {
		s.say("NO PROGRAM LOADED")
		return false
	}
	s.vm = newVM(s)
	s.c = compile(s.prog)
	s.say("")
	if e := s.c.broken(s.prog); e != "" {
		s.say("?" + e)
		return false
	}
	s.say("RUNNING...")
	s.say("")
	s.vm.reset(s.c)
	s.vm.pc = s.c.entry()
	s.Started()
	err := s.vm.run(s.prog.Name)
	s.settle()
	if err == nil {
		s.say("")
	} else {
		s.say(err.Error())
	}
	s.Ended(s.prog.Name, s.prog.Text(), err)
	return err == nil || errors.Is(err, ErrBreak)
}

// settle ends what a program left behind.
func (s *Shell) settle() {
	s.vm.loops, s.vm.frames, s.vm.calls = nil, nil, nil
}

// direct runs a statement without a line number.
func (s *Shell) direct(in string) (ready bool) {
	c := newCompiler(&Program{})
	c.slots = s.c.slots
	c.names = s.c.names
	toks, err := scan(in)
	if badChar(in) > 0 {
		err = errSyntax
	}
	err = c.compileLine(toks, err, false)
	if err == nil && len(c.blocks) > 0 {
		err = errSyntax
	}
	if err != nil {
		s.complain(err)
		return false
	}
	for i := range c.code {
		c.code[i].line = 0
	}
	s.c.names = c.names
	was := s.vm.c
	s.vm.c, s.vm.pc = c, 0
	s.vm.grow()
	err = s.vm.run("")
	s.settle()
	s.c.names, s.vm.c = c.names, was
	if err != nil {
		s.say(err.Error())
	}
	return err == nil
}

// Program returns the source in memory and its name.
func (s *Shell) Program() (name, text string) { return s.prog.Name, s.prog.Text() }

// Exists reports whether the user's directory is there at all.
func (l *Library) Exists() bool { _, err := os.Stat(l.dir(l.User)); return err == nil }

const help = `
BASIC COMMANDS:

System:
  BYE/EXIT/QUIT - Return to menu
  CLEAR         - Clear screen
  VARS          - List variables

Program:
  NEW           - Clear program
  RUN           - Execute program
  LIST range    - Show program
  RENUM (s,i)   - Renumber lines
  DELETE range  - Delete lines

Files:
  SAVE "name"   - Save program
  LOAD "name"   - Load program
  RENAME old.bas new.bas - Rename .bas file (both must include .bas)
  EDIT "name"   - Edit file (ISPF editor)
  EDIT          - Edit program in memory
  BROWSE        - Browse and select files
  ERASE "name"  - Delete file (.bas .list .dat .idx)
  ERASE pattern - Delete files matching wildcard (* and ?)
  FILES         - List saved files
  FILES /W      - Wide format (2 columns)
  FILES /U user - List user's shared (%) files
  FILES /C      - List only community files
  FLIST         - List only your files (no community)
  LOAD user/%f  - Load shared file from user

Syntax Checking:
  CHECK         - Syntax check, create name.list
  VIEW name.list- View listing (keeps program)
  EMAIL name.list-Email listing as PDF to your email

Indexed Files (ISAM):
  OPEN "f.dat" FOR INDEXED AS #n KEY = "field"
  PUT #n, array{}           - Write record
  GET #n, array{}, KEY=val  - Read by key
  GET #n, array{}, REC=num  - Read by record#
  GET #n, array{}, NEXT     - Sequential read
  DELETE #n, KEY=val        - Delete by key
  RESET #n                  - Rewind for NEXT
  FOUND(n) DELETED(n) EOF(n)- Status checks

Function Keys:
  F11/F12     - Command history (newer/older)
  F23/F24     - Virtual session list/next
  PA1/PA2     - Break program execution
  CLEAR       - Clear screen and stop program

See the language manual here:
https://tinyurl.com/mucrc3sd`
