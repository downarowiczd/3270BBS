package bbs

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// The FTP and SSH servers show the notes of a user as files in one directory.
// Spaces in a subject become underscores, and .txt is added.

const subjectLen = 58

func noteFileName(subject string) string {
	return strings.NewReplacer(" ", "_", "/", "-", "\\", "-").Replace(subject) + ".txt"
}

func subjectOf(name string) string {
	switch ext := strings.ToLower(path.Ext(name)); ext {
	case ".txt", ".md", ".text":
		name = name[:len(name)-len(ext)]
	}
	return strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
}

// noteFile is a note as a file system sees it.
type noteFile struct {
	name string
	size int64
	time time.Time
	note store.Note
}

func (f noteFile) Name() string       { return f.name }
func (f noteFile) Size() int64        { return f.size }
func (f noteFile) Mode() os.FileMode  { return 0o644 }
func (f noteFile) ModTime() time.Time { return f.time }
func (f noteFile) IsDir() bool        { return false }
func (f noteFile) Sys() any           { return nil }

// noteDir is the one directory there is.
type noteDir struct{}

func (noteDir) Name() string       { return "/" }
func (noteDir) Size() int64        { return 0 }
func (noteDir) Mode() os.FileMode  { return os.ModeDir | 0o755 }
func (noteDir) ModTime() time.Time { return time.Now() }
func (noteDir) IsDir() bool        { return true }
func (noteDir) Sys() any           { return nil }

func (s *Server) noteFiles(user int64) ([]noteFile, error) {
	l, err := s.DB.Notes(user, "")
	if err != nil {
		return nil, err
	}
	out := make([]noteFile, 0, len(l))
	for _, n := range l {
		out = append(out, noteFile{noteFileName(n.Subject), int64(len(n.Content)), n.Updated.In(time.UTC), n})
	}
	slices.SortFunc(out, func(a, b noteFile) int { return byText(a.name, b.name) })
	return out, nil
}

// notePath checks a path that a client has sent. The name is empty for the
// directory itself.
func notePath(p string) (string, error) {
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if strings.Contains(p, "/") {
		return "", fmt.Errorf("%s: only files in your notes directory", cutText(p, 40))
	}
	return p, nil
}

func (s *Server) noteFile(user int64, name string) (*noteFile, error) {
	l, err := s.noteFiles(user)
	if err != nil {
		return nil, err
	}
	for _, same := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		for i := range l {
			if same(l[i].name, name) || same(l[i].name, name+".txt") {
				return &l[i], nil
			}
		}
	}
	return nil, os.ErrNotExist
}

var errNotText = errors.New("rejected: not a text file")

// storeNoteFile creates or replaces a note.
func (s *Server) storeNoteFile(user int64, name string, data []byte) error {
	if limit := s.noteLimit(); len(data) > limit {
		return fmt.Errorf("rejected: note exceeds the %d KB upload limit", limit>>10)
	}
	if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool { return r < 32 && !strings.ContainsRune("\t\n\r\f", r) }) >= 0 {
		return errNotText
	}
	n := &store.Note{UserID: user, Subject: tn3270.Cut(subjectOf(name), subjectLen)}
	if f, err := s.noteFile(user, name); err == nil {
		n = &f.note
	}
	if n.Subject == "" {
		return errors.New("rejected: no file name")
	}
	n.Content = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\f", "").Replace(string(data))
	_, err := s.DB.SaveNote(*n)
	return err
}

func (s *Server) noteLimit() int {
	if n := s.Cfg().FTPLimit; n > 0 {
		return n << 10
	}
	return 20 << 10
}
