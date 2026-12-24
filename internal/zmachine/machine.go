// Package zmachine runs the stories of Infocom: a Z-machine for versions
// 3, 4, 5, 7 and 8. Positions are saved in the Quetzal format.
package zmachine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"
)

// Screen shows a story and reads what the player types. Window 1 is the fixed
// one at the top, window 0 the scrolling one below it.
type Screen interface {
	Size() (rows, cols int)
	Print(text string, style Style)
	Split(rows int)
	Window(n int)
	Erase(window int) // -1 all without the split, -2 all, or a window
	EraseLine()
	SetCursor(row, col int) // from 1, in window 1
	Cursor() (row, col int)
	Status(place, right string) // the line of version 3

	// ReadLine returns what was typed after what already stands there. The
	// text is what was typed so far when the time is over.
	ReadLine(before string, size int, limit time.Duration) (text string, timeout bool, err error)
	ReadKey(limit time.Duration) (key byte, timeout bool, err error)

	Save(position []byte) bool
	Restore() []byte // nil if there is none
}

// Style is a set of text styles.
type Style byte

const (
	Reverse Style = 1 << iota
	Bold
	Italic
	Fixed
)

// ErrStory is a file that is no story.
var ErrStory = errors.New("not a story file for this interpreter")

// ErrLoop ends a story that runs without asking for input.
var ErrLoop = errors.New("the story does not end its turn")

const maxTurn = 200_000_000 // instructions between two inputs

type frame struct {
	back   int // the program counter of the caller
	result int // the variable for the result, -1 to drop it
	args   int
	locals []uint16
	stack  []uint16
	direct bool // called by the machine itself
}

// Story identifies a story file.
type Story struct {
	Version byte
	Release int
	Serial  string
	Sum     uint16
}

// Inspect reads the header of a story file.
func Inspect(data []byte) (Story, error) {
	if len(data) < 64 {
		return Story{}, ErrStory
	}
	s := Story{data[0], int(binary.BigEndian.Uint16(data[2:])), string(data[0x12:0x18]), binary.BigEndian.Uint16(data[0x1C:])}
	static := int(binary.BigEndian.Uint16(data[0x0E:]))
	switch s.Version {
	case 3, 4, 5, 7, 8:
		if static >= 64 && static <= len(data) {
			return s, nil
		}
	}
	return Story{}, ErrStory
}

type undo struct {
	mem    []byte
	frames []frame
	pc     int
}

// Machine is a story that is being played.
type Machine struct {
	Story
	story  []byte // as in the file
	mem    []byte
	static int
	pc     int
	frames []frame
	screen Screen
	rand   *rand.Rand

	window  int
	style   Style
	tables  []int // output stream 3
	mute    bool  // output stream 1 is off
	undo    []undo
	steps   int
	halted  bool
	result  uint16 // of a direct call
	alpha   [3]string
	special []rune // characters 155 to 251
	resume  []byte
}

// New prepares a story. A position to go on from may be nil.
func New(data []byte, screen Screen, position []byte) (*Machine, error) {
	s, err := Inspect(data)
	if err != nil {
		return nil, err
	}
	m := &Machine{Story: s, story: data, screen: screen, resume: position}
	m.static = int(binary.BigEndian.Uint16(data[0x0E:]))
	m.rand = newRand(rand.Uint64())
	m.restart()
	return m, nil
}

func (m *Machine) restart() {
	flags := byte(0)
	if m.mem != nil {
		flags = m.mem[0x11] & 3 // the transcript and the fixed font stay
	}
	m.mem = append([]byte(nil), m.story...)
	m.mem[0x11] = m.mem[0x11]&^3 | flags
	m.frames = []frame{{result: -1}}
	m.pc = int(m.word(6))
	m.window, m.style, m.tables, m.mute = 0, 0, nil, false
	m.header()
	m.alpha = [3]string{"abcdefghijklmnopqrstuvwxyz", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", " \n0123456789.,!?_#'\"/\\-:()"}
	if m.Version >= 5 {
		if at := int(m.word(0x34)); at != 0 {
			for i := range m.alpha {
				m.alpha[i] = string(latin(m.mem[at+26*i : at+26*i+26]))
			}
		}
		if at := int(m.word(0x36)); at != 0 && m.word(at) >= 3 {
			if at = int(m.word(at + 6)); at != 0 {
				m.special = nil
				for i := range int(m.mem[at]) {
					m.special = append(m.special, rune(m.word(at+1+2*i)))
				}
			}
		}
	}
	if m.special == nil {
		m.special = []rune("äöüÄÖÜß»«ëïÿËÏáéíóúýÁÉÍÓÚÝàèìòùÀÈÌÒÙâêîôûÂÊÎÔÛåÅøØãñõÃÑÕæÆçÇþðÞÐ£œŒ¡¿")
	}
}

func newRand(n uint64) *rand.Rand { return rand.New(rand.NewPCG(n, 3270)) }

func latin(b []byte) []rune {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return r
}

// header tells the story what this interpreter is.
func (m *Machine) header() {
	rows, cols := m.screen.Size()
	if m.Version == 3 {
		m.mem[1] = m.mem[1]&^0x50 | 0x20
	} else {
		m.mem[1] = m.mem[1]&^0x23 | 0x9C // bold, italic, fixed and timed input
	}
	m.mem[0x11] &^= 0xA8 // no pictures, mouse or sound
	if m.Version < 4 {
		return
	}
	m.mem[0x1E], m.mem[0x1F] = 2, 'F' // an Apple IIe, whose stories need no more than text
	m.mem[0x20], m.mem[0x21] = byte(rows), byte(cols)
	if m.Version >= 5 {
		m.setWord(0x22, uint16(cols))
		m.setWord(0x24, uint16(rows))
		m.mem[0x26], m.mem[0x27] = 1, 1
	}
	m.mem[0x32], m.mem[0x33] = 1, 0
}

type stop struct{ error }

func (m *Machine) fail(f string, a ...any) { panic(stop{fmt.Errorf(f, a...)}) }

// Run plays the story to its end.
func (m *Machine) Run() (err error) {
	defer func() {
		switch e := recover().(type) {
		case nil:
		case stop:
			err = e.error
		case interface{ RuntimeError() }: // an address outside the story
			err = fmt.Errorf("the story failed at %05X: %v", m.pc, e)
		default:
			panic(e)
		}
	}()
	if m.resume != nil {
		if !m.load(m.resume) {
			return errors.New("the saved position belongs to another story")
		}
		m.resume = nil
	}
	m.run(1)
	return nil
}

// run executes until fewer than depth routines are left.
func (m *Machine) run(depth int) {
	for !m.halted && len(m.frames) >= depth {
		if m.steps++; m.steps > maxTurn {
			panic(stop{ErrLoop})
		}
		m.step()
	}
}

func (m *Machine) word(at int) uint16 { return binary.BigEndian.Uint16(m.mem[at:]) }

func (m *Machine) setWord(at int, v uint16) {
	m.setByte(at, byte(v>>8))
	m.setByte(at+1, byte(v))
}

func (m *Machine) setByte(at int, v byte) {
	if at >= m.static {
		m.fail("write to static memory at %05X", at)
	}
	m.mem[at] = v
}

func (m *Machine) fetch() byte {
	m.pc++
	return m.mem[m.pc-1]
}

func (m *Machine) fetchWord() uint16 {
	m.pc += 2
	return m.word(m.pc - 2)
}

func (m *Machine) top() *frame { return &m.frames[len(m.frames)-1] }

func (m *Machine) push(v uint16) {
	f := m.top()
	if len(f.stack) > 60000 {
		m.fail("stack overflow")
	}
	f.stack = append(f.stack, v)
}

func (m *Machine) pop() uint16 {
	f := m.top()
	n := len(f.stack) - 1
	if n < 0 {
		m.fail("stack underflow at %05X", m.pc)
	}
	v := f.stack[n]
	f.stack = f.stack[:n]
	return v
}

func (m *Machine) load16(n byte) uint16 {
	switch {
	case n == 0:
		return m.pop()
	case n < 16:
		return m.top().locals[n-1]
	}
	return m.word(int(m.word(0x0C)) + 2*int(n-16))
}

func (m *Machine) store(n byte, v uint16) {
	switch {
	case n == 0:
		m.push(v)
	case n < 16:
		m.top().locals[n-1] = v
	default:
		m.setWord(int(m.word(0x0C))+2*int(n-16), v)
	}
}

// peek and poke are for the instructions that name a variable: they do not
// push or pop the stack.
func (m *Machine) peek(n byte) uint16 {
	if n == 0 {
		v := m.pop()
		m.push(v)
		return v
	}
	return m.load16(n)
}

func (m *Machine) poke(n byte, v uint16) {
	if n == 0 {
		m.pop()
	}
	m.store(n, v)
}

func (m *Machine) answer(v uint16) { m.store(m.fetch(), v) }

func (m *Machine) branch(yes bool) {
	b := m.fetch()
	n := int(b & 0x3F)
	if b&0x40 == 0 {
		n = int(int16(uint16(n)<<10|uint16(m.fetch())<<2) >> 2)
	}
	if yes != (b&0x80 != 0) {
		return
	}
	if n == 0 || n == 1 {
		m.back(uint16(n))
		return
	}
	m.pc += n - 2
}

func (m *Machine) unpack(p uint16, text bool) int {
	switch m.Version {
	case 3:
		return 2 * int(p)
	case 4, 5:
		return 4 * int(p)
	case 7:
		at := 0x28
		if text {
			at = 0x2A
		}
		return 4*int(p) + 8*int(m.word(at))
	}
	return 8 * int(p)
}

// call enters a routine. The result goes to a variable, or nowhere if it is
// -1.
func (m *Machine) call(args []uint16, result int, direct bool) {
	if args[0] == 0 {
		if result >= 0 {
			m.store(byte(result), 0)
		}
		return
	}
	if len(m.frames) > 5000 {
		m.fail("too many routines within each other")
	}
	at := m.unpack(args[0], false)
	n := int(m.mem[at])
	if n > 15 {
		m.fail("no routine at %05X", at)
	}
	f := frame{back: m.pc, result: result, args: len(args) - 1, locals: make([]uint16, n), direct: direct}
	at++
	if m.Version < 5 {
		for i := range f.locals {
			f.locals[i] = m.word(at)
			at += 2
		}
	}
	copy(f.locals, args[1:])
	m.frames = append(m.frames, f)
	m.pc = at
}

// back returns from a routine.
func (m *Machine) back(v uint16) {
	f := m.top()
	if len(m.frames) == 1 {
		m.halted = true
		return
	}
	m.frames = m.frames[:len(m.frames)-1]
	m.pc = f.back
	switch {
	case f.direct:
		m.result = v
	case f.result >= 0:
		m.store(byte(f.result), v)
	}
}

// interrupt calls a routine while the story waits for input.
func (m *Machine) interrupt(routine uint16) bool {
	if routine == 0 {
		return false
	}
	n := len(m.frames)
	m.result = 0
	m.call([]uint16{routine}, -1, true)
	m.run(n + 1)
	return m.result != 0
}

// Position is the state of the story in the Quetzal format.
func (m *Machine) position() []byte {
	var cmem []byte
	zeros := 0
	flush := func() {
		for zeros > 0 {
			n := min(zeros, 256)
			cmem = append(cmem, 0, byte(n-1))
			zeros -= n
		}
	}
	for i := range m.static {
		if x := m.mem[i] ^ m.story[i]; x == 0 {
			zeros++
		} else {
			flush()
			cmem = append(cmem, x)
		}
	}
	var stks []byte
	for i, f := range m.frames {
		if i == 0 {
			f.back, f.result = 0, 0
		}
		flags, result := byte(len(f.locals)), byte(max(0, f.result))
		if f.result < 0 {
			flags |= 0x10
		}
		stks = append(stks, byte(f.back>>16), byte(f.back>>8), byte(f.back), flags, result, byte(1<<f.args-1))
		stks = binary.BigEndian.AppendUint16(stks, uint16(len(f.stack)))
		for _, v := range append(append([]uint16(nil), f.locals...), f.stack...) {
			stks = binary.BigEndian.AppendUint16(stks, v)
		}
	}
	head := append([]byte(nil), m.story[2:4]...)
	head = append(append(head, m.story[0x12:0x18]...), m.story[0x1C:0x1E]...)
	head = append(head, byte(m.pc>>16), byte(m.pc>>8), byte(m.pc))
	out := []byte("FORM\x00\x00\x00\x00IFZS")
	for _, c := range []struct {
		id   string
		data []byte
	}{{"IFhd", head}, {"CMem", cmem}, {"Stks", stks}} {
		out = append(out, c.id...)
		out = binary.BigEndian.AppendUint32(out, uint32(len(c.data)))
		out = append(out, c.data...)
		if len(c.data)%2 == 1 {
			out = append(out, 0)
		}
	}
	binary.BigEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out
}

// unpackPosition takes a saved position apart. It returns nil for one of
// another story.
func unpackPosition(story, data []byte) (*undo, bool) {
	if len(data) < 12 || string(data[:4]) != "FORM" || string(data[8:12]) != "IFZS" {
		return nil, false
	}
	static := int(binary.BigEndian.Uint16(story[0x0E:]))
	u := &undo{pc: -1}
	for data = data[12:]; len(data) >= 8; {
		id, n := string(data[:4]), int(binary.BigEndian.Uint32(data[4:]))
		if n < 0 || n > len(data)-8 {
			return nil, false
		}
		c := data[8 : 8+n]
		data = data[min(len(data), 8+n+n%2):]
		switch id {
		case "IFhd":
			if n < 13 || !bytes.Equal(c[:2], story[2:4]) || !bytes.Equal(c[2:8], story[0x12:0x18]) || !bytes.Equal(c[8:10], story[0x1C:0x1E]) {
				return nil, false
			}
			u.pc = int(c[10])<<16 | int(c[11])<<8 | int(c[12])
		case "UMem":
			if n == static {
				u.mem = append([]byte(nil), c...)
			}
		case "CMem":
			mem := append([]byte(nil), story[:static]...)
			at := 0
			for i := 0; i < len(c); i++ {
				if c[i] == 0 {
					if i++; i < len(c) {
						at += int(c[i])
					}
				} else if at < static {
					mem[at] ^= c[i]
				}
				at++
			}
			if at <= static {
				u.mem = mem
			}
		case "Stks":
			for len(c) >= 8 {
				locals, size := int(c[3]&15), int(binary.BigEndian.Uint16(c[6:]))
				f := frame{back: int(c[0])<<16 | int(c[1])<<8 | int(c[2]), result: int(c[4])}
				if c[3]&0x10 != 0 {
					f.result = -1
				}
				for a := c[5]; a != 0; a >>= 1 {
					f.args++
				}
				if c = c[8:]; len(c) < 2*(locals+size) {
					return nil, false
				}
				f.locals = make([]uint16, locals)
				for i := range locals + size {
					v := binary.BigEndian.Uint16(c[2*i:])
					if i < locals {
						f.locals[i] = v
					} else {
						f.stack = append(f.stack, v)
					}
				}
				c = c[2*(locals+size):]
				u.frames = append(u.frames, f)
			}
		}
	}
	return u, u.pc >= 0 && u.pc < len(story) && u.mem != nil && len(u.frames) > 0
}

// load goes on from a position. The program counter of a position stands
// before what the instruction does with its result.
func (m *Machine) load(data []byte) bool {
	u, ok := unpackPosition(m.story, data)
	if !ok {
		return false
	}
	u.frames[0].result = -1
	m.revert(*u)
	if m.Version == 3 {
		m.branch(true)
	} else {
		m.answer(2)
	}
	return true
}

func (m *Machine) revert(u undo) {
	flags := m.mem[0x11] & 3
	copy(m.mem, u.mem)
	m.mem[0x11] = m.mem[0x11]&^3 | flags
	m.header()
	m.frames, m.pc = copyFrames(u.frames), u.pc
}

func copyFrames(list []frame) []frame {
	out := append([]frame(nil), list...)
	for i := range out {
		out[i].locals = append([]uint16(nil), out[i].locals...)
		out[i].stack = append([]uint16(nil), out[i].stack...)
	}
	return out
}

func (m *Machine) keepUndo() {
	if len(m.undo) == 10 {
		m.undo = m.undo[1:]
	}
	m.undo = append(m.undo, undo{append([]byte(nil), m.mem[:m.static]...), copyFrames(m.frames), m.pc})
}

// Where reads the status line of a version 3 position: the place, and the
// score and moves or the time.
func Where(story, position []byte) (place, right string) {
	defer func() {
		if recover() != nil {
			place, right = "", ""
		}
	}()
	u, ok := unpackPosition(story, position)
	if s, err := Inspect(story); err != nil || !ok || s.Version != 3 {
		return "", ""
	}
	m, _ := New(story, blind{}, nil)
	copy(m.mem, u.mem)
	return m.status()
}

func (m *Machine) status() (place, right string) {
	place = m.objectName(m.load16(16))
	a, b := m.load16(17), m.load16(18)
	if m.mem[1]&2 != 0 {
		half := "am"
		if a >= 12 {
			half = "pm"
		}
		return place, fmt.Sprintf("Time: %d:%02d %s", (a+11)%12+1, b, half)
	}
	return place, fmt.Sprintf("Score: %d  Moves: %d", int16(a), b)
}

type blind struct{}

func (blind) Size() (int, int)                                          { return 24, 80 }
func (blind) Print(string, Style)                                       {}
func (blind) Split(int)                                                 {}
func (blind) Window(int)                                                {}
func (blind) Erase(int)                                                 {}
func (blind) EraseLine()                                                {}
func (blind) SetCursor(int, int)                                        {}
func (blind) Cursor() (int, int)                                        { return 1, 1 }
func (blind) Status(string, string)                                     {}
func (blind) ReadLine(string, int, time.Duration) (string, bool, error) { return "", false, ErrStory }
func (blind) ReadKey(time.Duration) (byte, bool, error)                 { return 0, false, ErrStory }
func (blind) Save([]byte) bool                                          { return false }
func (blind) Restore() []byte                                           { return nil }
