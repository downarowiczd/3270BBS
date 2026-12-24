package bbs

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// notesFS lets an SFTP client get, put and list notes.
type notesFS struct {
	srv  *Server
	user *store.User
	ip   string

	mu      sync.Mutex
	uploads int
}

func (s *Server) sftp(u *store.User, ip string, ch ssh.Channel) {
	fs := &notesFS{srv: s, user: u, ip: ip}
	r := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: fs, FilePut: fs, FileCmd: fs, FileList: fs})
	defer r.Close()
	if err := r.Serve(); err != nil && !errors.Is(err, io.EOF) {
		log.Printf("SSHD SFTP %s %s: %v", u.Name, ip, err)
	}
}

func (f *notesFS) find(p string) (*noteFile, error) {
	name, err := notePath(p)
	if err != nil {
		return nil, err
	}
	n, err := f.srv.noteFile(f.user.ID, name)
	if err != nil {
		return nil, os.ErrNotExist
	}
	return n, nil
}

func (f *notesFS) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	n, err := f.find(r.Filepath)
	if err != nil {
		return nil, err
	}
	log.Printf("SSHD SFTP GET %s %s %d bytes", f.user.Name, n.name, n.size)
	return strings.NewReader(n.note.Content), nil
}

// upload collects a file and stores the note when the file is closed.
type upload struct {
	fs   *notesFS
	name string
	mu   sync.Mutex
	data []byte
	have int64
	bad  error
}

func (f *notesFS) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	name, err := notePath(r.Filepath)
	if err != nil {
		return nil, err
	}
	if name == "" {
		return nil, errors.New("/: is a directory")
	}
	if r.Pflags().Append {
		return nil, fmt.Errorf("%s: append is not supported", name)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploads >= 4 {
		return nil, fmt.Errorf("%s: at most %d uploads at a time", name, 4)
	}
	f.uploads++
	return &upload{fs: f, name: name}, nil
}

func (u *upload) WriteAt(b []byte, at int64) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if limit := int64(u.fs.srv.noteLimit()); at < 0 || at+int64(len(b)) > limit {
		u.bad = fmt.Errorf("rejected: file larger than %d KB", limit>>10)
	}
	if u.bad != nil {
		return 0, u.bad
	}
	if n := int(at) + len(b); n > len(u.data) {
		u.data = append(u.data, make([]byte, n-len(u.data))...)
	}
	copy(u.data[at:], b)
	u.have += int64(len(b))
	return len(b), nil
}

func (u *upload) Close() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.fs.mu.Lock()
	u.fs.uploads--
	u.fs.mu.Unlock()
	err := u.bad
	switch {
	case err != nil:
	case u.have != int64(len(u.data)):
		err = errors.New("rejected: upload incomplete")
	default:
		err = u.fs.srv.storeNoteFile(u.fs.user.ID, u.name, u.data)
	}
	verb, what := "PUT", fmt.Sprintf("%d bytes", len(u.data))
	if err != nil {
		verb, what = "REJ", err.Error()
	}
	log.Printf("SSHD SFTP %s %s %s %s", verb, u.fs.user.Name, u.name, what)
	return err
}

func (f *notesFS) Filecmd(r *sftp.Request) error {
	if r.Method == "Setstat" { // clients set the time of a file they have sent
		return nil
	}
	log.Printf("SSHD SFTP REJ %s %s: only get, put and ls", f.user.Name, r.Method)
	return os.ErrPermission
}

type lister []os.FileInfo

func (l lister) ListAt(out []os.FileInfo, at int64) (int, error) {
	if at >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(out, l[at:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

func (f *notesFS) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if name, err := notePath(r.Filepath); err != nil {
		return nil, os.ErrNotExist
	} else if name != "" {
		n, err := f.find(name)
		if err != nil {
			return nil, err
		}
		return lister{*n}, nil
	}
	if r.Method != "List" {
		return lister{noteDir{}}, nil
	}
	l, err := f.srv.noteFiles(f.user.ID)
	if err != nil {
		return nil, errors.New("could not read your notes")
	}
	out := lister{}
	for _, n := range l {
		out = append(out, n)
	}
	return out, nil
}

// scp speaks the older protocol, which scp uses with the option -O.
func (s *Server) scp(u *store.User, ip string, ch ssh.Channel, command string) uint32 {
	args := strings.Fields(command)
	fail := func(text string) uint32 {
		fmt.Fprintf(ch, "\x01scp: %s\n", text)
		return 1
	}
	if len(args) < 2 || args[0] != "scp" {
		fmt.Fprint(ch.Stderr(), "Only the menu, scp and sftp are available here.\r\n")
		return 1
	}
	to, from, target := false, false, ""
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") || a == "-" {
			target = strings.Trim(a, `"'`)
			continue
		}
		to, from = to || strings.Contains(a, "t"), from || strings.Contains(a, "f")
		if strings.Contains(a, "r") {
			return fail("directories (-r) are not supported, copy single files")
		}
	}
	r := bufio.NewReader(ch)
	ok := func() bool { b, err := r.ReadByte(); return err == nil && b == 0 }
	switch {
	case from:
		n, err := (&notesFS{srv: s, user: u}).find(target)
		if err != nil {
			return fail(target + ": No such file or directory")
		}
		if !ok() {
			return 1
		}
		if fmt.Fprintf(ch, "C0644 %d %s\n", n.size, n.name); !ok() {
			return 1
		}
		io.WriteString(ch, n.note.Content+"\x00")
		log.Printf("SSHD SCP GET %s %s %d bytes", u.Name, n.name, n.size)
		if !ok() {
			return 1
		}
		return 0
	case to:
		ch.Write([]byte{0})
		code := uint32(0)
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return code
			}
			if l[0] == 'T' {
				ch.Write([]byte{0})
				continue
			}
			f := strings.SplitN(strings.TrimSpace(l), " ", 3)
			if l[0] != 'C' || len(f) != 3 {
				return fail("protocol error: unexpected record")
			}
			size, err := strconv.Atoi(f[1])
			if err != nil || size < 0 || size > s.noteLimit() {
				return fail(fmt.Sprintf("%s: rejected: file larger than %d KB", f[2], s.noteLimit()>>10))
			}
			ch.Write([]byte{0})
			b := make([]byte, size)
			if _, err := io.ReadFull(r, b); err != nil || !ok() {
				return fail("connection lost")
			}
			name := f[2]
			if t, err := notePath(target); err != nil {
				return fail(err.Error())
			} else if t != "" && t != "." {
				name = t
			}
			if err := s.storeNoteFile(u.ID, name, b); err != nil {
				fmt.Fprintf(ch, "\x01scp: %s: %v\n", name, err)
				log.Printf("SSHD SCP REJ %s %s %v", u.Name, name, err)
				code = 1
				continue
			}
			log.Printf("SSHD SCP PUT %s %s %d bytes", u.Name, name, size)
			ch.Write([]byte{0})
		}
	}
	return fail("unknown option")
}
