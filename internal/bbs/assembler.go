package bbs

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/asm"
	"github.com/downarowiczd/3270BBS/internal/basic"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// asmFront connects the assembler with the terminal and the board.
type asmFront struct {
	*programScreen
	lib *basic.Library
}

// assembler is the timesharing assembler.
func (s *Session) assembler() {
	s.at("ASSEMBLER")
	lib := s.library(".asm")
	seedAssembler(lib.Root)
	t := newProgramScreen(s, "ASM")
	t.morePrompt = "ENTER=more PF3=stop"
	sh := asm.NewShell(asmFront{t, lib}, *lib)
	t.say("                    TIMESHARING ASSEMBLER V1.7.0", "64396 BYTES MEMORY", "TYPE HELP FOR COMMANDS, BYE TO EXIT",
		"MANUAL: https://tinyurl.com/timesharingassembler", "READY")
	for {
		in, key := t.read(">", true)
		switch key {
		case tn3270.KeyEnter:
		case tn3270.KeyClear:
			t.paging = nil
			t.clear()
			t.say("READY")
			continue
		case tn3270.F3:
			if t.paging == nil {
				return
			}
			t.paging = nil
			t.say("READY")
			continue
		default:
			continue
		}
		if strings.TrimSpace(in) == "" {
			if t.more() && t.paging == nil {
				t.say("READY")
			}
			continue
		}
		t.paging = nil
		t.say(in)
		stay := true
		t.work(func() { stay = sh.Exec(in) })
		if !stay {
			return
		}
		if t.paging == nil {
			t.say("READY")
		}
	}
}

func (f asmFront) Print(text string)                 { f.say(text) }
func (f asmFront) Say(lines ...string)               { f.say(lines...) }
func (f asmFront) Complain(text string)              { f.add(outRow{col: 1, text: text, color: red}) }
func (f asmFront) Clear()                            { f.clear() }
func (f asmFront) Ask(prompt string) (string, error) { return f.ask(prompt) }
func (f asmFront) Sleep(d time.Duration) error       { return f.wait(d) }
func (f asmFront) Stopped() error                    { return f.check() }
func (f asmFront) Now() time.Time                    { return f.s.now() }

func (f asmFront) Page(lines []string) {
	var rows []outRow
	for _, l := range lines {
		rows = append(rows, outRow{col: 1, text: l, color: turquoise})
	}
	f.pager(rows)
}

func (f asmFront) Code(lines []string) {
	var rows []outRow
	for i, l := range lines {
		l = strings.ReplaceAll(l, "\t", "        ")
		number := fmt.Sprintf("%4d  ", i+1)
		rows = append(rows, outRow{col: 1, text: number + l, colors: append([]byte(strings.Repeat("T", len(number))), asm.Paint(l)...)})
	}
	f.pager(rows)
}

func (f asmFront) Edit(file, text string, readOnly bool) (string, string, bool) {
	return f.edit(f.lib, file, text, readOnly)
}

func (f asmFront) Browse() (name string) {
	f.onSession(func() { name = f.s.fileBrowser(f.lib) })
	return name
}

func (f asmFront) Email(file, text string) { f.mail("ASM", file, text) }

func (f asmFront) Started() {
	f.mu.Lock()
	f.log = nil
	f.mu.Unlock()
	f.started()
}

func (f asmFront) Ended(file string, code int) { f.ended(file, code) }

func paintAsm(line string, all []tn3270.Attr) {
	for i, c := range asm.Paint(line) {
		all[i].Color = colorOf(c)
	}
}

//go:embed data/wto.asm
var wtoExample string

//go:embed data/hello.asm
var helloExample string

// seedAssembler puts examples into the community library when there is none.
func seedAssembler(root string) {
	dir := filepath.Join(root, "community")
	if _, err := os.Stat(dir); err == nil {
		return
	}
	err := os.MkdirAll(dir, 0o755)
	for name, text := range map[string]string{"_wto.asm": wtoExample, "_hello.asm": helloExample} {
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644)
		}
	}
	if err != nil {
		log.Printf("Assembler examples: %v", err)
	}
}
