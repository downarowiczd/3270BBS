package asm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/downarowiczd/3270BBS/internal/basic"
)

type tape struct {
	out []string
	in  []string
}

func (t *tape) Print(s string) { t.out = append(t.out, s) }
func (t *tape) Clear()         { t.out = append(t.out, "<page>") }
func (t *tape) Ask(string) (string, error) {
	if len(t.in) == 0 {
		return "", basic.ErrBreak
	}
	s := t.in[0]
	t.in = t.in[1:]
	return s, nil
}
func (t *tape) Sleep(time.Duration) error { return nil }
func (t *tape) Stopped() error            { return nil }

func run(t *testing.T, src string, in ...string) (*Machine, string, error) {
	t.Helper()
	p := Assemble(src)
	for _, e := range p.Errors {
		t.Errorf("%v", e)
	}
	m, tty := NewMachine(), &tape{in: in}
	err := m.Run(p, tty)
	return m, strings.Join(tty.out, "\n"), err
}

func TestPrograms(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.asm")
	if len(files) == 0 {
		t.Fatal("no programs")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			src, _ := os.ReadFile(f)
			want, err := os.ReadFile(strings.TrimSuffix(f, ".asm") + ".out")
			if err != nil {
				t.Fatal(err)
			}
			_, got, err := run(t, string(src), "MOSHE", " -42 7")
			if err != nil {
				got += "\n" + err.Error()
			}
			if got = strings.TrimSpace(got); got != strings.TrimSpace(string(want)) {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// Every case is a few instructions, and what registers 2 and 3 and the
// condition code are after them.
func TestInstructions(t *testing.T) {
	for _, c := range []struct {
		code   string
		r2, r3 uint32
		cc     byte
	}{
		{"L R2,=F'2147483647';A R2,=F'1'", 0x80000000, 0, 3},
		{"L R2,=X'80000000';LPR R3,R2", 0x80000000, 0x80000000, 3},
		{"LA R3,5;LNR R2,R3", 0xFFFFFFFB, 5, 1},
		{"LCR R2,R3", 0, 0, 0},
		{"LH R3,=H'-7';LA R2,0;SRDA R2,32;M R2,=F'0'", 0, 0, 0},
		{"L R3,=F'-17';M R2,=F'1';D R2,=F'5'", 0xFFFFFFFE, 0xFFFFFFFD, 0},
		{"LA R2,1;SLA R2,31", 0, 0, 3},
		{"L R2,=F'-1';SLA R2,4", 0xFFFFFFF0, 0, 1},
		{"L R2,=F'-16';SRA R2,2", 0xFFFFFFFC, 0, 1},
		{"L R2,=F'-1';SRL R2,28", 15, 0, 0},
		{"LA R3,1;SLDL R2,33", 2, 0, 0},
		{"L R2,=F'-1';AL R2,=F'1'", 0, 0, 2},
		{"LA R2,1;SL R2,=F'2'", 0xFFFFFFFF, 0, 1},
		{"LA R2,2;SL R2,=F'2'", 0, 0, 2},
		{"LA R2,3;LA R3,12;NR R2,R3", 0, 12, 0},
		{"LA R2,3;LA R3,12;OR R2,R3", 15, 12, 1},
		{"ICM R2,B'1010',=X'8001'", 0x80000100, 0, 1},
		{"ICM R2,B'0011',=X'0102'", 0x102, 0, 2},
		{"L R2,=X'01020304';CLM R2,B'0101',=X'0205'", 0x01020304, 0, 1},
		{"MVI AREA,X'0F';TM AREA,X'11'", 0, 0, 1},
		{"MVI AREA,X'11';TM AREA,X'11'", 0, 0, 3},
		{"CP =P'-5',=PL4'3'", 0, 0, 1},
		{"PACK AREA(8),=C'0123';CVB R2,AREA", 123, 0, 0},
		{"LA R3,99;LCR R3,R3;CVD R3,AREA;CVB R2,AREA", 0xFFFFFF9D, 0xFFFFFF9D, 1},
		{"MVO AREA(3),=X'1234';LH R2,AREA+1", 0x2340, 0, 0},
		{"LA R2,4;BCT R2,*;BCTR R2,0", 0xFFFFFFFF, 0, 0},
		{"LA R2,7;LA R3,8;CS R2,R3,=F'7'", 7, 8, 0},
		{"LA R2,7;LA R3,8;CS R2,R3,=F'9'", 9, 8, 1},
		{"TRT =C'AB',TABLE;LR R3,R2", 2, 2, 2},
		{"BAL R2,*+4;LA R2,0(R2);LA R3,*;SR R3,R2", 4, 4, 2},
		{"XDECI R2,=C'  +12X'", 12, 0, 2},
		{"XHEXI R3,=C'FF '", 0, 255, 2},
		{"XDECI R2,=C'X'", 0, 0, 3},
		{"BC 15,*+8;LA R2,1;LA R3,1", 0, 1, 0},
	} {
		src := "T CSECT\n USING T,R15\n " + strings.ReplaceAll(c.code, ";", "\n ") + "\n BR R14\n LTORG\nAREA DS D\nTABLE DC 194X'0',X'2',61X'0'\n END"
		m, _, err := run(t, src)
		if err != nil || m.R[2] != c.r2 || m.R[3] != c.r3 || m.CC != c.cc {
			t.Errorf("%s: R2=%08X R3=%08X CC=%d %v, want %08X %08X %d", c.code, m.R[2], m.R[3], m.CC, err, c.r2, c.r3, c.cc)
		}
	}
}

func TestTraps(t *testing.T) {
	for code, want := range map[string]string{
		"D R2,=F'0'":                   "D: divide by zero",
		"DR R3,R2":                     "DR: R1 must be even, got 3",
		"AP AREA(2),=P'1'":             "AP: data exception, no packed number at 000",
		"L R2,=X'00FFFFFE';L R3,0(R2)": "L: address FFFFFE is outside storage",
		"EX 0,*":                       "EX: cannot execute another EX instruction",
		"DC X'0000'":                   "operation exception at 000000, X'00' is no instruction",
		"DP =PL4'5',=P'0'":             "DP: divide by zero",
	} {
		_, _, err := run(t, "T CSECT\n USING T,R15\n "+strings.ReplaceAll(code, ";", "\n ")+"\n BR R14\nAREA DC XL8'0'\n END")
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v, want %s", code, err, want)
		}
	}
}

func TestErrors(t *testing.T) {
	for line, want := range map[string]string{
		" FOO 1":                 "Unknown mnemonic: FOO",
		" L R1,NOSUCH":           "undefined symbol NOSUCH",
		" LR R1,99":              "register or mask 99 out of range 0-15",
		" LA R1":                 "LA needs 2 operands",
		" LA R1,5000":            "displacement 5000 is outside 0-4095",
		"A EQU 1\nA EQU 2":       "symbol A is already defined in line 3",
		" EQU 5":                 "EQU requires a label",
		" DC F":                  "DC F has no value",
		" DC X'0G'":              "invalid value X'0G'",
		" DC C'AB":               "unterminated string constant",
		" MVC X(300),X":          "invalid length 300",
		" ZAP X(17),X":           "length 17 of ZAP exceeds 16",
		" AE R1,X":               "instruction AE is not supported",
		"1A DS F":                "label '1A' must start with a letter or @, #, $ and hold no other special characters",
		" DC 99999999F'1'":       "DC duplication factor 99999999 exceeds available storage (1048576 bytes)",
		" DROP R15\n L 1,X":      "symbol X at address 000000 is not addressable (no USING covers it)",
		"Y DS CL(Z-Y+1)\nZ DS C": "the addresses depend on each other and do not settle",
		" SAVE (14,99)":          "SAVE: register range (14,99) is outside 0-15",
	} {
		p := Assemble("X CSECT\n USING X,R15\n" + line + "\n END")
		if len(p.Errors) != 1 || p.Errors[0].Text != want {
			t.Errorf("%q: %v, want %s", line, p.Errors, want)
		}
	}
}

func TestLayout(t *testing.T) {
	p := Assemble(`A        START X'100'
         DC    C'X'
B        DS    0D,3H
C        DC    2AL3(B,*-A),Y(L'C)
D        CNOP  2,8
LATER    EQU   LAST-B
         DS    CL(TWO)
SECOND   CSECT
TWO      EQU   2
LAST     DC    P'1,-234',Z'-12',E'-1.5'
A        CSECT
         LA    1,LATER,                                                X
               THIS IS NOT PART OF IT
         END   LAST
`)
	want := map[string][2]int{"A": {0x100, 0}, "B": {0x108, 8}, "C": {0x10E, 3}, "D": {0x11C, 1}, "LATER": {0, 1}, "LAST": {0, 1}}
	want["LAST"] = [2]int{p.Symbols["SECOND"].Value, 1}
	want["LATER"] = [2]int{want["LAST"][0] - 0x108, 1}
	for name, w := range want {
		if s := p.Symbols[name]; s == nil || s.Value != w[0] || s.Length != w[1] {
			t.Errorf("%s is %v, want %X", name, s, w)
		}
	}
	if p.Entry != want["LAST"][0] {
		t.Errorf("entry %X", p.Entry)
	}
	last := p.image[p.Entry-p.Start:]
	if got := strings.ToUpper(hexOf(last[:10])); got != "1C234DF1D2000000C118" {
		t.Errorf("constants are %s", got)
	}
}

// Update the expected output with UPDATE=1 after a look at it.
func init() {
	if os.Getenv("UPDATE") == "" {
		return
	}
	files, _ := filepath.Glob("testdata/*.asm")
	for _, f := range files {
		src, _ := os.ReadFile(f)
		tty := &tape{in: []string{"MOSHE", " -42 7"}}
		if err := NewMachine().Run(Assemble(string(src)), tty); err != nil {
			tty.Print(err.Error())
		}
		os.WriteFile(strings.TrimSuffix(f, ".asm")+".out", []byte(strings.Join(tty.out, "\n")+"\n"), 0o644)
	}
}

func hexOf(b []byte) string {
	const d = "0123456789abcdef"
	s := ""
	for _, c := range b {
		s += string(d[c>>4]) + string(d[c&15])
	}
	return s
}

func TestPaint(t *testing.T) {
	line := "LOOP     MVC   BUF(R2),=CL3'A B'  MOVE"
	want := "WWWWGGGGGYYYGGGGGGGTTGGPPPPPPPPPBBBBBB"
	if got := string(Paint(line)); got != want {
		t.Errorf("\n%s\n%s\n%s", line, got, want)
	}
}

// Whatever is typed, the assembler and the machine must come back.
func FuzzAssemble(f *testing.F) {
	files, _ := filepath.Glob("testdata/*.asm")
	for _, x := range files {
		b, _ := os.ReadFile(x)
		f.Add(string(b))
	}
	f.Fuzz(func(t *testing.T, src string) {
		p := Assemble(src)
		p.Listing("FUZZ", time.Now())
		for _, l := range p.Source {
			Paint(l)
		}
		if len(p.Errors) == 0 && p.Size < 4096 {
			m := NewMachine()
			m.budget = 5000
			m.Run(p, &tape{})
			m.State()
		}
	})
}
