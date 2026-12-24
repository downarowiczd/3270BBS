package store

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

var backupRE = regexp.MustCompile(`-\d{8}-\d{6}\.db$`)

// Backup writes a copy of the database into a directory while the BBS runs,
// checks it, and then deletes the oldest copies there beyond keep; 0 keeps all.
// It returns the name of the copy. SQLite only.
func (d *DB) Backup(dir string, keep int) (string, error) {
	if d.pg {
		return "", errors.New("Use pg_dump to back up a PostgreSQL database")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(dir, d.backupName()+time.Now().Format("-20060102-150405")+".db")
	part := name + ".part"
	// The copy holds everything private. VACUUM INTO accepts an empty file.
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	f.Close()
	defer os.Remove(part)
	if _, err := d.sql.Exec("VACUUM INTO ?", part); err != nil {
		return "", err
	}
	if err := checkCopy(part); err != nil {
		return "", fmt.Errorf("the copy is damaged: %w", err)
	}
	if err := os.Rename(part, name); err != nil {
		return "", err
	}
	if keep > 0 {
		l, err := d.Backups(dir)
		if err != nil {
			return name, err
		}
		for _, old := range l[:max(0, len(l)-keep)] {
			if err := os.Remove(old); err != nil {
				return name, err
			}
		}
	}
	return name, nil
}

func (d *DB) backupName() string {
	return strings.TrimSuffix(filepath.Base(d.path), filepath.Ext(d.path))
}

// Backups lists the copies in a directory that Backup has written, the oldest
// first.
func (d *DB) Backups(dir string) ([]string, error) {
	l, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range l {
		if rest, ok := strings.CutPrefix(e.Name(), d.backupName()); ok && e.Type().IsRegular() && backupRE.MatchString(rest) && len(rest) == len("-20060102-150405.db") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	slices.Sort(out)
	return out, err
}

// BackupTime tells when a copy was made, by its name.
func BackupTime(name string) time.Time {
	s := strings.TrimSuffix(filepath.Base(name), ".db")
	t, _ := time.ParseInLocation("20060102-150405", s[max(0, len(s)-15):], time.Local)
	return t
}

func checkCopy(path string) error {
	x, err := openCopy(path)
	if err != nil {
		return err
	}
	defer x.Close()
	var s string
	if err := x.QueryRow("PRAGMA integrity_check").Scan(&s); err != nil {
		return err
	}
	if s != "ok" {
		return errors.New(s)
	}
	return nil
}
