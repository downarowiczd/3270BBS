package bbs

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
)

// backup writes a copy of the database and returns a line about it.
func (s *Server) backup() (string, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	c := s.Cfg()
	start := time.Now()
	name, err := s.DB.Backup(c.BackupDir, c.BackupKeep)
	if name == "" {
		return "", err
	}
	size := int64(0)
	if i, err := os.Stat(name); err == nil {
		size = i.Size()
	}
	log.Printf("BACKUP %s WRITTEN, %s IN %v", name, shortSize(size), time.Since(start).Round(time.Millisecond))
	return fmt.Sprintf("%s written, %s", filepath.Base(name), shortSize(size)), err
}

// lastDue is the most recent moment at which the daily backup was to run.
func lastDue(clock string, now time.Time) (time.Time, bool) {
	t, err := time.Parse("15:04", clock)
	if err != nil {
		return time.Time{}, false
	}
	at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if at.After(now) {
		at = time.Date(now.Year(), now.Month(), now.Day()-1, t.Hour(), t.Minute(), 0, 0, now.Location())
	}
	return at, true
}

// backupIfDue makes the daily backup in the background once its time has come,
// also when the BBS was down at that time. After a failure it tells the
// administrators and waits for the next day. Only housekeeping calls it.
func (s *Server) backupIfDue(now time.Time) {
	c := s.Cfg()
	due, on := lastDue(c.BackupTime, now)
	if !on || !due.After(s.backupDone) {
		return
	}
	l, err := s.DB.Backups(c.BackupDir)
	s.backupDone = due
	if err == nil && len(l) > 0 && !store.BackupTime(l[len(l)-1]).Before(due) {
		return
	}
	go func() {
		if _, err := s.backup(); err != nil {
			log.Printf("ERROR DAILY BACKUP FAILED: %v", err)
			s.tellAdmins("The daily backup has failed", err.Error())
		}
	}()
}

// tellAdmins sends a mail to every administrator.
func (s *Server) tellAdmins(subject, text string) {
	from, err := s.DB.UserByName("noreply")
	if err != nil {
		return
	}
	all, _ := s.DB.Users("", false)
	for _, a := range all {
		if a.Admin.On() {
			s.DB.SendMail(from, []*store.User{a}, subject, text)
		}
	}
}
