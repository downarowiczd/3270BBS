package basic

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const maxSource = 256 << 10

// Library holds the program and data files of a user: a directory for each
// user and one for the community, whose file names begin with "_".
type Library struct {
	Root string
	User string
	Ext  string // of programs, .bas
}

// File is an entry of a library.
type File struct {
	Name string
	Size int64
	Time time.Time
}

var (
	ErrName   = Error("INVALID FILE NAME")
	ErrLong   = Error("FILE NAME TOO LONG (MAX 10 CHARACTERS)")
	ErrFile   = Error("FILE NOT FOUND")
	ErrShared = Error("ONLY SHARED FILES (%) CAN BE LOADED FROM OTHER USERS")
	ErrRead   = Error("COMMUNITY FILES ARE READ-ONLY")
)

var plainName = regexp.MustCompile(`^[A-Za-z0-9_%$#@-]+$`)

func (l *Library) dir(user string) string { return filepath.Join(l.Root, strings.ToLower(user)) }

// split separates the extension, which may be left out for a program.
func (l *Library) split(name string) (base, ext string, err error) {
	name = strings.TrimSpace(name)
	ext = strings.ToLower(path.Ext(name))
	base = name[:len(name)-len(ext)]
	if ext == "" {
		ext = l.Ext
	}
	if !plainName.MatchString(base) || !slices.Contains([]string{l.Ext, ".list", ".dat", ".idx"}, ext) || len(base) > 40 {
		return "", "", ErrName
	}
	return base, ext, nil
}

// Path finds an existing file, whatever the case of its name. The name may
// be user/%file for a shared one.
func (l *Library) Path(name string) (string, error) {
	user := l.User
	if u, f, ok := strings.Cut(name, "/"); ok {
		if !plainName.MatchString(u) {
			return "", ErrName
		}
		if !strings.HasPrefix(f, "%") {
			return "", ErrShared
		}
		user, name = u, f
	} else if strings.HasPrefix(name, "_") {
		user = "community"
	}
	base, ext, err := l.split(name)
	if err != nil {
		return "", err
	}
	if p := match(l.dir(user), base+ext); p != "" {
		return p, nil
	}
	return "", ErrFile
}

func match(dir, name string) string {
	list, _ := os.ReadDir(dir)
	found := ""
	for _, e := range list {
		if e.Type().IsRegular() && (e.Name() == name || found == "" && strings.EqualFold(e.Name(), name)) {
			found = filepath.Join(dir, e.Name())
		}
	}
	return found
}

// Source reads a file for the editor or the interpreter.
func (l *Library) Source(name string) (file, text string, err error) {
	p, err := l.Path(name)
	if err != nil {
		return "", "", err
	}
	if st, err := os.Stat(p); err != nil || st.Size() > maxSource {
		return "", "", Error("FILE SIZE LIMIT EXCEEDED")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", "", ErrFile
	}
	return filepath.Base(p), string(data), nil
}

// Target checks the name a program is stored under.
func (l *Library) Target(name string) (string, error) {
	base, ext, err := l.split(name)
	switch {
	case err != nil:
		return "", err
	case strings.HasPrefix(base, "_"):
		return "", ErrRead
	case ext == l.Ext && len(strings.TrimPrefix(base, "%")) > 10:
		return "", ErrLong
	}
	if p := match(l.dir(l.User), base+ext); p != "" {
		return filepath.Base(p), nil
	}
	return base + ext, nil
}

// Store writes one of the user's files.
func (l *Library) Store(file string, data []byte) error {
	dir := l.dir(l.User)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	p := match(dir, file)
	if p == "" {
		p = filepath.Join(dir, file)
	}
	tmp, err := os.CreateTemp(dir, ".new*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// Read and Write are the data files of a program.
func (l *Library) Read(file string) ([]byte, error) {
	p, err := l.Path(strings.TrimPrefix(file, "_"))
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(p); err != nil || st.Size() > maxIndexed {
		return nil, errors.New("too large")
	}
	return os.ReadFile(p)
}

func (l *Library) Write(file string, data []byte) error { return l.Store(file, data) }

// Files lists the files of a user in the order of their names.
func (l *Library) Files(user string) []File {
	var out []File
	list, _ := os.ReadDir(l.dir(user))
	for _, e := range list {
		st, err := e.Info()
		if err != nil || !e.Type().IsRegular() || e.Name()[0] == '.' {
			continue
		}
		out = append(out, File{e.Name(), st.Size(), st.ModTime()})
	}
	slices.SortStableFunc(out, func(a, b File) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// Erase deletes one of the user's files.
func (l *Library) Erase(name string) (string, error) {
	if strings.HasPrefix(name, "_") {
		return "", Error("CANNOT ERASE COMMUNITY FILES")
	}
	if strings.Contains(name, "/") {
		return "", ErrName
	}
	p, err := l.Path(name)
	if err == nil && os.Remove(p) != nil {
		err = Error("DISK ERROR")
	}
	return filepath.Base(p), err
}

// Rename gives a program another name.
func (l *Library) Rename(from, to string) (old, name string, err error) {
	if strings.HasPrefix(from, "_") || strings.HasPrefix(to, "_") {
		return "", "", Error("CANNOT RENAME COMMUNITY FILES")
	}
	if strings.Contains(from, "/") {
		return "", "", ErrName
	}
	p, err := l.Path(from)
	if err != nil {
		return "", "", err
	}
	name, err = l.Target(to)
	if err != nil {
		return "", "", err
	}
	if match(l.dir(l.User), name) != "" {
		return "", "", Error("TARGET FILE ALREADY EXISTS")
	}
	if os.Rename(p, filepath.Join(l.dir(l.User), name)) != nil {
		return "", "", Error("DISK ERROR")
	}
	return filepath.Base(p), name, nil
}

// Wild reports whether a name fits a pattern with * and ?.
func Wild(pattern, name string) bool {
	pattern, name = strings.ToLower(pattern), strings.ToLower(name)
	if pattern == "" || pattern == "*.*" {
		return true
	}
	var fit func(p, s string) bool
	seen := map[[2]int]bool{}
	fit = func(p, s string) bool {
		at := [2]int{len(p), len(s)}
		if seen[at] {
			return false
		}
		seen[at] = true
		switch {
		case p == "":
			return s == ""
		case p[0] == '*':
			return fit(p[1:], s) || s != "" && fit(p, s[1:])
		case s == "":
			return false
		}
		return (p[0] == '?' || p[0] == s[0]) && fit(p[1:], s[1:])
	}
	return fit(pattern, name)
}

// List is the FILES command: /W for two columns, /C for the community alone,
// /U for the shared files of another user. What names the user's own files.
func (l *Library) List(arg, what string, zone *time.Location) ([]string, error) {
	var wide, shared, community, mine bool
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
				if i := len(out) - 1; i >= n && len(out[i]) < 32 {
					out[i] = fmt.Sprintf("%-31s%s", out[i], t)
				} else {
					out = append(out, "  "+t)
				}
			case times:
				out = append(out, fmt.Sprintf("  %-20s %5d bytes  %s", x.Name, x.Size, x.Time.In(zone).Format("02 Jan 2006 15:04")))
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
			return nil, Error("USERNAME REQUIRED AFTER /U")
		}
		if !plainName.MatchString(user) {
			return nil, Error("INVALID USER NAME")
		}
		var list []File
		for _, x := range l.Files(user) {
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
			add("YOUR "+what+":", l.Files(l.User), true)
		}
		if !mine {
			if !community {
				out = append(out, "")
			}
			add("COMMUNITY "+what+" (read-only):", l.Files("community"), false)
		}
	}
	return out, nil
}
