package basic

import (
	"strings"
	"testing"
	"time"
)

// board is a terminal without a user.
type board struct {
	out     []string
	replies []string
	edited  string
}

func (b *board) Show(o Output)             { b.out = append(b.out, o.Text) }
func (b *board) Clear()                    { b.out = nil }
func (b *board) Sleep(time.Duration) error { return nil }
func (b *board) Stopped() error            { return nil }
func (b *board) Now() time.Time            { return time.Date(2026, 12, 24, 13, 30, 5, 0, time.UTC) }
func (b *board) Code(l []Line) {
	for _, x := range l {
		b.out = append(b.out, x.Text)
	}
}
func (b *board) Page(l []string) { b.out = append(b.out, l...) }
func (b *board) Edit(file, text string, readOnly bool) (string, string, bool) {
	b.edited = file
	return file, "10 PRINT 7\n", !readOnly
}
func (b *board) Browse() string              { return "" }
func (b *board) Email(string, string)        {}
func (b *board) Started()                    {}
func (b *board) Ended(string, string, error) {}
func (b *board) Ask(prompt string) (string, error) {
	if len(b.replies) == 0 {
		return "", ErrBreak
	}
	r := b.replies[0]
	b.replies = b.replies[1:]
	b.out = append(b.out, prompt+r)
	return r, nil
}
func (b *board) Data(source string, args []int) map[string]string {
	if source == "USERINFO" {
		return map[string]string{"username": "ann"}
	}
	return nil
}

func newShell(t *testing.T) (*Shell, *board) {
	b := &board{}
	return NewShell(b, Library{Root: t.TempDir(), User: "ann", Ext: ".bas"}), b
}

// run returns what a program prints.
func run(t *testing.T, src string, replies ...string) string {
	t.Helper()
	s, b := newShell(t)
	b.replies = replies
	if err := s.Store("p.bas", []byte(src)); err != nil {
		t.Fatal(err)
	}
	s.Exec("LOAD p")
	b.out = nil
	s.Exec("RUN")
	out := b.out
	if len(out) > 3 {
		out = out[3:]
	}
	return strings.TrimSuffix(strings.Join(out, "\n"), "\n")
}

// The expected output is that of release 4.4.3.
func TestPrograms(t *testing.T) {
	for _, x := range []struct{ src, want string }{
		{`10 PRINT 10/3;" ";1/3;" ";2^0.5;" ";1E17`, "3.3333333333333335 0.3333333333333333 1.4142135623730951 100000000000000000"},
		{`10 PRINT 3 = 3 = -1; 1<2<3; 2*3+4; 2+3*4 MOD 5; 10/4*2; -3^2; 2*-3; 5--3`, "-1-11045-9-68"},
		{`10 PRINT NOT 1=2; 1 AND 0 OR 1; "a"+"b"="ab"`, "-1-1-1"},
		{`10 PRINT "A"+5: X=2.7: ON X GOTO 20,30` + "\n20 PRINT 1\n30 PRINT 2", "A5\n2"},
		{"10 FOR I = 5 TO 1: PRINT \"NO\": NEXT I: PRINT \"SKIP\";I", "SKIP5"},
		{"10 FOR I = 1 TO 3: FOR J = 1 TO 2: PRINT I;J;\" \";: NEXT J, I: PRINT", "11 12 21 22 31 32 "},
		{"10 FOR I=1 TO 2\n20 GOSUB 100\n30 NEXT I\n40 END\n100 FOR J=1 TO 5: IF J=2 THEN RETURN\n110 PRINT J: NEXT J\n120 RETURN", "1\n1"},
		{"10 N=3: IF N=4 THEN PRINT \"A\" ELSE IF N=3 THEN PRINT \"B\" ELSE PRINT \"C\"", "B"},
		{"10 N=3\n20 IF N >= 90 THEN\n30 PRINT \"A\"\n40 ELSEIF N >= 3 THEN\n50 PRINT \"B\"\n60 ELSE\n70 PRINT \"F\"\n80 END IF", "B"},
		{"10 SELECT CASE 3\n20 CASE 1: PRINT 1\n30 CASE 2 TO 4, IS > 10: PRINT \"IN\"\n40 CASE ELSE: PRINT 0\n50 END SELECT", "IN"},
		{"START:\n  X = X + 1\n  IF X < 3 THEN GOTO START\n  PRINT X", "3"},
		{"PRINT 1\nEND", "\n?MISSING START: LABEL"},
		{"10 DEF FNA(X)=X^2+Y: Y=1: PRINT FNA(3);EVAL(\"FNA(2)+1\")", "106"},
		{"10 U{}=$UserInfo: PRINT U{\"USERNAME\"};U{\"x\"};\"|\"", "ann|"},
		{"10 PRINT \"a\";: X=1/0", "a\n?DIVISION BY ZERO IN LINE 10"},
		{"10 PRINT 1;1/0", "?DIVISION BY ZERO IN LINE 10"},
		{"10 GOTO 99", "?UNDEFINED LINE 99 IN LINE 10"},
		{"10 GOTO 10", "?LOOP IN CODE?"},
		{"10 GOSUB 10", "?OUT OF STACK IN LINE 10"},
		{"10 PRINT A(1)", "?ARRAY NOT DIMENSIONED: A IN LINE 10"},
		{"10 DIM A(300,300)", "?ARRAY TOO LARGE (MAX 65535 ELEMENTS) IN LINE 10"},
		{"10 PI=3", "?PI IS A BUILT-IN FUNCTION - RENAME VARIABLE IN LINE 10"},
		{"10 PRINT 1: FOO BAR", "?SYNTAX ERROR IN LINE 10"},
		{"10 IF A != 5 THEN PRINT 1", "?SYNTAX ERROR IN LINE 10"},
		{"10 PRINT CHR$(200000000)", "?ILLEGAL QUANTITY ERROR IN LINE 10"},
	} {
		if got := run(t, x.src); got != x.want {
			t.Errorf("%s\n got %q\nwant %q", x.src, got, x.want)
		}
	}
}

func TestInput(t *testing.T) {
	got := run(t, "10 INPUT \"Num\"; X\n20 INPUT A, B$\n30 PRINT X;A;B$", "x", "7", "1, two")
	if want := "Numx\n?REDO FROM START\nNum7\n? 1, two\n71two"; got != want {
		t.Errorf("got %q", got)
	}
}

func TestFiles(t *testing.T) {
	got := run(t, `10 OPEN "t.dat" FOR OUTPUT AS #1: PRINT #1, "one": PRINT #1, "n";5: CLOSE #1
20 OPEN "t.dat" FOR INPUT AS #1: WHILE NOT EOF(1): INPUT #1, L$: PRINT "[";L$;"]": WEND: CLOSE
30 OPEN "i.dat" FOR INDEXED AS #1 KEY = "id"
40 C{"id"}="2": C{"name"}="Bob": PUT #1, C{}: C{"id"}="1": C{"name"}="Al": PUT #1, C{}: CLOSE
50 OPEN "i.dat" FOR INDEXED AS #1 KEY = "id"
60 GET #1, C{}, NEXT: PRINT C{"name"}: DELETE #1, KEY="2": GET #1, C{}, REC=1: PRINT FOUND(1);DELETED(1)
70 GET #1, C{}, KEY="9": PRINT FOUND(1)
80 OPEN "../x.dat" FOR OUTPUT AS #2`)
	if want := "[one]\n[n5]\nAl\n11\n0\n?ILLEGAL FILE NAME IN LINE 80"; got != want {
		t.Errorf("got %q", got)
	}
}

func TestChain(t *testing.T) {
	s, b := newShell(t)
	s.Store("leaf.bas", []byte("10 PRINT \"LEAF \";A;B: A=A+1: B=9"))
	s.Store("main.bas", []byte("10 COMMON A: A=1: B=2: CHAIN \"leaf\": PRINT A;B"))
	s.Exec("LOAD main")
	b.out = nil
	s.Exec("RUN")
	if got := strings.Join(b.out[3:], "\n"); got != "LEAF 10\n22\n" {
		t.Errorf("got %q", got)
	}
}

func TestShell(t *testing.T) {
	s, b := newShell(t)
	for _, x := range [][2]string{
		{"20 GOTO 10", "20 GOTO 10"}, {"10 PRINT 5: IF X THEN 20 ELSE 10", "10 PRINT 5: IF X THEN 20 ELSE 10"},
		{"RENUM 100,5", "RENUMBERED"}, {"LIST", "PRINT 5: IF X THEN 105 ELSE 100\nGOTO 100"},
		{"SAVE %Hello.bas", "SAVED %Hello.bas (2 LINES)"}, {"SAVE averylongname", "?FILE NAME TOO LONG (MAX 10 CHARACTERS)"},
		{"SAVE ../../x", "?INVALID FILE NAME"}, {"SAVE _x", "?COMMUNITY FILES ARE READ-ONLY"},
		{"105", "LINE 105 DELETED"}, {"DELETE 100-", "1 LINE(S) DELETED"}, {"RUN", "NO PROGRAM LOADED"},
		{"LOAD bob/hello", "?ONLY SHARED FILES (%) CAN BE LOADED FROM OTHER USERS"}, {"LOAD ann/%hello", "LOADED %Hello.bas (2 LINES)"},
		{"FLIST /W", "YOUR FILES:\n  %Hello.bas             49"}, {"X=6", ""}, {"PRINT X*7", "42"}, {"VARS", "VARIABLES:\n  X = 6"},
		{"FOO", "?SYNTAX ERROR"}, {"RENAME %hello.bas b.bas", "RENAMED %Hello.bas TO b.bas"}, {"ERASE *.bas", "ERASED 1 FILE(S)"}, {"ERASE b", "?FILE NOT FOUND"},
	} {
		b.out = nil
		s.Exec(x[0])
		if got := strings.Join(b.out, "\n"); got != x[1] {
			t.Errorf("%s: got %q, want %q", x[0], got, x[1])
		}
	}
}

func TestCheck(t *testing.T) {
	p, _ := Parse("x", "10 X = 2 + 3 * 4\n20 GOTO 99\n30 PRINT X +\n40 L = LEN(\"abc\")\n50 IF X THEN")
	l := Check(p, time.Now())
	if l.Errors != 3 || l.Warnings != 0 {
		t.Errorf("%d errors, %d warnings\n%s", l.Errors, l.Warnings, l.Text)
	}
	for _, want := range []string{"UNDEFINED LINE 99", "SYNTAX ERROR", "IF block without END IF",
		"    10   CONSTANT_FOLD     2 + 12                   14", "    40   FUNC_PRECOMPUTE   LEN(\"abc\")               3"} {
		if !strings.Contains(l.Text, want) {
			t.Errorf("%q is missing in\n%s", want, l.Text)
		}
	}
}
