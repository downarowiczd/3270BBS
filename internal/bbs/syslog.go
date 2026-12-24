package bbs

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Syslog keeps the latest lines of the log for the screens and writes all of
// them to a file in temp, like the console of the original.
type Syslog struct {
	mu    sync.Mutex
	lines []string
	file  *os.File
	echo  io.Writer
}

const logLines = 10000

// OpenSyslog starts a new log file.
func OpenSyslog(echo io.Writer) (*Syslog, error) {
	if err := os.MkdirAll("temp", 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join("temp", "syslog_"+time.Now().Format("20060102_150405")+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &Syslog{file: f, echo: echo}, nil
}

// Write implements io.Writer for the log package.
func (l *Syslog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	stamp := time.Now().Format("2006002 15:04:05 ")
	for line := range strings.SplitSeq(string(bytes.TrimRight(b, "\n")), "\n") {
		line = strings.Map(func(r rune) rune {
			if r < ' ' {
				return ' '
			}
			return r
		}, line)
		line = strings.ToUpper(line)
		if l.lines = append(l.lines, stamp+line); len(l.lines) > logLines {
			l.lines = slices.Delete(l.lines, 0, logLines/10)
		}
		if l.file != nil {
			io.WriteString(l.file, stamp+line+"\n")
		}
		if l.echo != nil {
			io.WriteString(l.echo, stamp+line+"\n")
		}
	}
	return len(b), nil
}

// Echo sets where the lines go besides the file, or nil for nowhere.
func (l *Syslog) Echo(w io.Writer) {
	l.mu.Lock()
	l.echo = w
	l.mu.Unlock()
}

// Lines returns the lines now in storage.
func (l *Syslog) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

// Path is the name of the log file of this run.
func (l *Syslog) Path() string {
	if l.file == nil {
		return ""
	}
	return l.file.Name()
}
