package outshine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SampleName is the name of the built-in example.
const SampleName = "SAMPLE"

const maxSheets = 100

var sheetName = regexp.MustCompile(`^[A-Z0-9_-]{1,16}$`)

// ErrNameRule says what a sheet may be called.
var ErrNameRule = errors.New("Sheet names: 1-16 letters, digits, _ or -")

// IsSample says whether a name is the built-in example's.
func IsSample(name string) bool { return strings.EqualFold(name, SampleName) }

// ValidName says whether a sheet can have a name.
func ValidName(name string) bool { return sheetName.MatchString(strings.ToUpper(name)) }

// Store keeps the sheets of all users as files in one directory.
type Store struct{ Dir string }

// Owner is a user of the store.
type Owner struct {
	Name string
	ID   int64
}

// Info is a sheet in a list.
type Info struct {
	Name string
	Size int64
	Time time.Time
}

func (o Owner) valid() bool {
	return o.Name != "" && !strings.ContainsAny(o.Name, `/\`+"\x00") && o.Name != "." && o.Name != ".."
}

func (s Store) path(o Owner, name string) (string, error) {
	if !o.valid() {
		return "", errors.New("invalid user")
	}
	if !ValidName(name) {
		return "", errors.New("invalid sheet name")
	}
	return filepath.Join(s.Dir, strings.ToLower(o.Name)+"_"+strings.ToUpper(name)+".xlsx"), nil
}

func readFile(p string) ([]byte, error) {
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if st.Size() > maxFile {
		return nil, errors.New("the file is too large")
	}
	return os.ReadFile(p)
}

// owns says whether a file belongs to o: names can be given to a new user
// after an account is closed, the number can't.
func owns(b []byte, o Owner) bool {
	id := ownerOf(b)
	return id == 0 || o.ID == 0 || id == o.ID
}

// List gives a user's sheets by name.
func (s Store) List(o Owner) ([]Info, error) {
	if !o.valid() {
		return nil, errors.New("invalid user")
	}
	files, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Info
	for _, f := range files {
		name, ok := strings.CutPrefix(f.Name(), strings.ToLower(o.Name)+"_")
		if name, ok2 := strings.CutSuffix(name, ".xlsx"); ok && ok2 && sheetName.MatchString(name) {
			st, err := f.Info()
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			if b, err := readFile(filepath.Join(s.Dir, f.Name())); err != nil || !owns(b, o) {
				continue
			}
			out = append(out, Info{name, st.Size(), st.ModTime()})
		}
	}
	slices.SortFunc(out, func(a, b Info) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Exists says whether a user has a sheet.
func (s Store) Exists(o Owner, name string) bool {
	p, err := s.path(o, name)
	if err != nil {
		return false
	}
	_, err = os.Lstat(p)
	return err == nil
}

// Save writes a sheet under a name.
func (s Store) Save(o Owner, name string, sh *Sheet) error {
	if IsSample(name) {
		return errors.New("SAMPLE is built in and reserved")
	}
	p, err := s.path(o, name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o750); err != nil {
		return err
	}
	if old, err := readFile(p); err == nil && !owns(old, o) {
		return errors.New("only the owner can save this sheet")
	}
	if !s.Exists(o, name) {
		list, err := s.List(o)
		if err != nil {
			return err
		}
		if len(list) >= maxSheets {
			return fmt.Errorf("too many sheets (%d); /DELETE one first", maxSheets)
		}
	}
	was := sh.Name
	sh.Name = strings.ToUpper(name)
	b, err := sh.Bytes(o.ID)
	if err == nil && len(b) > maxFile {
		err = errors.New("the sheet is too large to save (file over 8 MB)")
	}
	if err == nil {
		err = writeFile(s.Dir, p, b)
	}
	if err != nil {
		sh.Name = was
		return err
	}
	sh.Modified = false
	return nil
}

// writeFile replaces a file in one step.
func writeFile(dir, p string, b []byte) error {
	f, err := os.CreateTemp(dir, ".calc-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	return err
}

func missing(name string) error { return fmt.Errorf("no sheet %s", strings.ToUpper(name)) }

// Load reads a user's sheet into sh, which must be new.
func (s Store) Load(o Owner, name string, sh *Sheet) (note string, err error) {
	p, err := s.path(o, name)
	if err != nil {
		return "", err
	}
	b, err := readFile(p)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !owns(b, o) {
		return "", missing(name)
	}
	if err != nil {
		return "", err
	}
	sh.Name = strings.ToUpper(name)
	return sh.Read(b)
}

// Rename gives a sheet another name.
func (s Store) Rename(o Owner, from, to string) error {
	if IsSample(from) || IsSample(to) {
		return errors.New("SAMPLE is built in and reserved")
	}
	old, err := s.path(o, from)
	if err != nil {
		return err
	}
	p, err := s.path(o, to)
	if err != nil {
		return err
	}
	if p == old {
		return errors.New("that is already its name")
	}
	b, err := readFile(old)
	if errors.Is(err, fs.ErrNotExist) {
		return missing(from)
	}
	if err != nil {
		return err
	}
	if !owns(b, o) {
		return errors.New("only the owner can rename this sheet")
	}
	// A hard link fails when the new name is taken, a rename wouldn't.
	if err := os.Link(old, p); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("sheet %s already exists", strings.ToUpper(to))
		}
		if s.Exists(o, to) || os.Rename(old, p) != nil {
			return errors.New("rename failed")
		}
		return nil
	}
	return os.Remove(old)
}

// Delete removes a sheet.
func (s Store) Delete(o Owner, name string) error {
	p, err := s.path(o, name)
	if err != nil {
		return err
	}
	b, err := readFile(p)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !owns(b, o) {
		return missing(name)
	}
	return os.Remove(p)
}

// DeleteAll removes the sheets of a closed account and says how many.
func (s Store) DeleteAll(o Owner) (int, error) {
	list, err := s.List(o)
	n := 0
	for _, x := range list {
		if e := s.Delete(o, x.Name); e != nil {
			err = e
			continue
		}
		n++
	}
	return n, err
}
