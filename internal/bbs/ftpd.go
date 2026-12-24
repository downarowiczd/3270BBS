package bbs

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
)

// The ports of the data connections.
const (
	ftpPassive      = 40000
	ftpPassivePorts = 101
)

func (s *Server) openFTP(ports []int) (func(), error) {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", ports[0]))
	if err != nil {
		return nil, portError(ports[0], err)
	}
	log.Printf("FTP server listening on port %d", ports[0])
	log.Printf("FTP upload limit: %d KB", s.noteLimit()>>10)
	v := s.Service("FTPD")
	return s.serve(v, l, 10, func(c net.Conn) {
		f := &ftpSession{srv: s, svc: v, conn: c, ip: hostOf(c.RemoteAddr())}
		defer f.closeData()
		f.run()
	}), nil
}

// ftpSession is one control connection.
type ftpSession struct {
	srv  *Server
	svc  *Service
	conn net.Conn
	ip   string

	name   string
	user   *store.User
	wait   net.Listener // passive: where the client will connect
	active string       // active: where the client listens
	ascii  bool
}

func ftpLog(format string, a ...any) {
	f, err := os.OpenFile("ftp.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
}

func (f *ftpSession) say(code int, format string, a ...any) {
	f.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	fmt.Fprintf(f.conn, "%d %s\r\n", code, fmt.Sprintf(format, a...))
}

// long sends an answer of several lines.
func (f *ftpSession) long(code int, first string, lines []string, last string) {
	var b strings.Builder
	fmt.Fprintf(&b, "%d-%s\r\n", code, first)
	for _, l := range lines {
		b.WriteString(" " + l + "\r\n")
	}
	fmt.Fprintf(&b, "%d %s\r\n", code, last)
	f.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	io.WriteString(f.conn, b.String())
}

func (f *ftpSession) closeData() {
	if f.wait != nil {
		f.wait.Close()
	}
	f.wait, f.active = nil, ""
}

func (f *ftpSession) run() {
	ftpLog("Connection attempt from %s", f.conn.RemoteAddr())
	f.say(220, "Welcome to %s FTP Server", f.srv.Cfg().BBSName)
	r := bufio.NewReaderSize(f.conn, 1024)
	f.ascii = true
	for {
		f.conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
		line, err := r.ReadSlice('\n')
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				f.say(421, "Idle for too long")
			}
			return
		}
		verb, arg, _ := strings.Cut(strings.TrimRight(string(line), "\r\n"), " ")
		if !f.command(strings.ToUpper(verb), arg) {
			return
		}
	}
}

func (f *ftpSession) command(verb, arg string) bool {
	switch verb {
	case "USER":
		f.name, f.user = strings.TrimSpace(arg), nil
		f.say(331, "OK")
		return true
	case "PASS":
		return f.login(arg)
	case "QUIT":
		f.say(221, "Goodbye")
		return false
	case "SYST":
		f.say(215, "UNIX Type: L8")
		return true
	case "FEAT":
		f.long(211, " These are my features", []string{"UTF8", "SIZE", "MDTM", "EPRT", "EPSV", "MLST type*;size*;modify*;", "MLSD"}, "end")
		return true
	case "NOOP", "ALLO":
		f.say(200, "OK")
		return true
	case "OPTS":
		if strings.HasPrefix(strings.ToUpper(arg), "UTF8") {
			f.say(200, "I'm in UTF8 only anyway")
		} else {
			f.say(501, "Don't know this option")
		}
		return true
	case "AUTH", "PBSZ", "PROT":
		f.say(502, "TLS is not configured for this FTP server")
		return true
	}
	if f.user == nil {
		f.say(530, "Please login with USER and PASS")
		return true
	}
	switch verb {
	case "PWD", "XPWD":
		f.say(257, `"/" is the current directory`)
	case "CWD", "XCWD", "CDUP":
		if p, err := notePath(arg); verb != "CDUP" && (err != nil || p != "") {
			f.say(550, "CD issue: file does not exist")
		} else {
			f.say(250, "CD worked on /")
		}
	case "TYPE":
		switch strings.ToUpper(strings.TrimSpace(arg)) {
		case "A", "A N":
			f.ascii = true
			f.say(200, "Type set to ASCII")
		case "I", "L 8":
			f.ascii = false
			f.say(200, "Type set to binary")
		default:
			f.say(500, "Not understood")
		}
	case "MODE":
		f.only(arg, "S")
	case "STRU":
		f.only(arg, "F")
	case "PASV", "EPSV":
		f.passive(verb == "EPSV")
	case "PORT", "EPRT":
		f.port(verb, arg)
	case "LIST", "NLST", "MLSD":
		f.list(verb)
	case "MLST", "SIZE", "MDTM":
		f.stat(verb, arg)
	case "RETR":
		f.get(arg)
	case "STOR":
		f.put(arg)
	case "STAT":
		f.long(211, "Server status", []string{"Connected from " + f.conn.RemoteAddr().String(), "Logged in as " + f.user.Name}, "End")
	case "ABOR":
		f.closeData()
		f.say(226, "Nothing to abort")
	case "REST":
		if arg == "0" {
			f.say(350, "OK")
		} else {
			f.say(501, "restart (REST) is not supported; send the whole file")
		}
	case "DELE", "RMD", "XRMD":
		f.long(550, "DELETE command is not allowed on this server.",
			[]string{"This FTP server only supports file uploads and downloads.", "File deletion operations are disabled for security reasons."},
			"Please use the web interface to manage your notes.")
	case "RNFR", "RNTO":
		f.long(550, "RENAME command is not allowed on this server.",
			[]string{"This FTP server only supports file uploads and downloads.", "File renaming operations are disabled for security reasons."},
			"Please use the web interface to manage your notes.")
	case "MKD", "XMKD":
		f.say(550, "mkdir not supported in notes filesystem")
	default:
		f.say(502, "This command hasn't been implemented !")
	}
	return true
}

func (f *ftpSession) only(arg, ok string) {
	if strings.EqualFold(strings.TrimSpace(arg), ok) {
		f.say(200, "OK")
	} else {
		f.say(504, "Not supported")
	}
}

func (f *ftpSession) login(pw string) bool {
	if f.srv.stopping.Load() {
		f.say(421, "%s", f.srv.stopText)
		return false
	}
	ftpLog("Login attempt: user='%s' from %s", cutText(f.name, 20), f.conn.RemoteAddr())
	id, err := f.srv.Login(f.name, pw, f.ip, "FTP")
	if err == nil {
		f.user, err = f.srv.DB.UserByID(id)
	}
	if err != nil {
		f.svc.Bad.Add(1)
		ftpLog("FAILED login: user='%s' from %s: %v", cutText(f.name, 20), f.conn.RemoteAddr(), err)
		f.say(530, "Authentication error: %v", err)
		return false
	}
	f.svc.Good.Add(1)
	ftpLog("SUCCESSFUL login: user='%s' from %s", f.user.Name, f.conn.RemoteAddr())
	f.srv.DB.LogActivity(id, "ftp", f.ip, 0)
	f.say(230, "Password ok, continue")
	return true
}

func (f *ftpSession) passive(extended bool) {
	f.closeData()
	// The ports are tried from a place that changes with the clock.
	start := int(time.Now().UnixNano() / 1000 % ftpPassivePorts)
	for i := range ftpPassivePorts {
		port := ftpPassive + (start+i)%ftpPassivePorts
		l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			continue
		}
		f.wait = l
		if extended {
			f.say(229, "Entering Extended Passive Mode (|||%d|)", port)
			return
		}
		ip := net.ParseIP(hostOf(f.conn.LocalAddr())).To4()
		if ip == nil {
			f.closeData()
			f.say(425, "Use EPSV on an IPv6 connection")
			return
		}
		f.say(227, "Entering Passive Mode (%d,%d,%d,%d,%d,%d)", ip[0], ip[1], ip[2], ip[3], port>>8, port&255)
		return
	}
	f.say(421, "Could not listen for passive connection")
}

// port accepts only the address of the client itself.
func (f *ftpSession) port(verb, arg string) {
	f.closeData()
	host, port := "", 0
	if verb == "EPRT" {
		if p := strings.Split(arg, arg[:min(1, len(arg))]); len(p) == 5 {
			host = p[2]
			port, _ = strconv.Atoi(p[3])
		}
	} else if p := strings.Split(arg, ","); len(p) == 6 {
		hi, _ := strconv.Atoi(p[4])
		lo, _ := strconv.Atoi(p[5])
		host, port = strings.Join(p[:4], "."), hi<<8|lo&255
	}
	if ip := net.ParseIP(host); ip == nil || !ip.Equal(net.ParseIP(f.ip)) || port < 1024 || port > 65535 {
		f.say(501, "Bad address")
		return
	}
	f.active = net.JoinHostPort(host, strconv.Itoa(port))
	f.say(200, "%s command successful", verb)
}

// data opens the data connection.
func (f *ftpSession) data() (net.Conn, error) {
	defer f.closeData()
	var c net.Conn
	var err error
	switch {
	case f.active != "":
		c, err = net.DialTimeout("tcp", f.active, 10*time.Second)
	case f.wait != nil:
		f.wait.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Second))
		for {
			if c, err = f.wait.Accept(); err != nil || hostOf(c.RemoteAddr()) == f.ip {
				break
			}
			c.Close() // somebody else
		}
	default:
		err = errors.New("Use PASV or PORT first")
	}
	if err == nil {
		c.SetDeadline(time.Now().Add(2 * time.Minute))
	}
	return c, err
}

// send transfers text to the client.
func (f *ftpSession) send(text string) {
	c, err := f.data()
	if err != nil {
		f.say(425, "%v", err)
		return
	}
	f.say(150, "Using transfer connection")
	_, err = io.WriteString(c, text)
	c.Close()
	if err != nil {
		f.say(550, "Issue during transfer: %v", err)
		return
	}
	f.svc.Third.Add(1)
	f.say(226, "Closing transfer connection")
}

func (f *ftpSession) list(verb string) {
	l, err := f.srv.noteFiles(f.user.ID)
	if err != nil {
		f.say(550, "Could not list: %s", failed(err))
		return
	}
	var b strings.Builder
	for _, n := range l {
		switch verb {
		case "NLST":
			b.WriteString(n.name + "\r\n")
		case "MLSD":
			b.WriteString(n.facts() + "\r\n")
		default:
			when := n.time.Format("Jan _2 15:04")
			if time.Since(n.time) > 180*24*time.Hour {
				when = n.time.Format("Jan _2  2006")
			}
			fmt.Fprintf(&b, "-rw-r--r-- 1 ftp ftp %12d %s %s\r\n", n.size, when, n.name)
		}
	}
	f.send(b.String())
}

func (n noteFile) facts() string {
	return fmt.Sprintf("Type=file;Size=%d;Modify=%s; %s", n.size, n.time.Format("20060102150405"), n.name)
}

func (f *ftpSession) find(arg string) *noteFile {
	if strings.ContainsAny(arg, "*?") {
		f.long(550, "MGET command is not allowed on this server.", []string{"Multiple file downloads are disabled for security reasons.",
			"Please download files individually using GET command."}, "Use LIST to see available files first.")
		return nil
	}
	name, err := notePath(arg)
	var n *noteFile
	if err == nil {
		n, err = f.srv.noteFile(f.user.ID, name)
	}
	if err != nil {
		f.say(550, "Could not access file: file does not exist")
		return nil
	}
	return n
}

func (f *ftpSession) stat(verb, arg string) {
	n := f.find(arg)
	if n == nil {
		return
	}
	switch verb {
	case "SIZE":
		f.say(213, "%d", n.size)
	case "MDTM":
		f.say(213, "%s", n.time.Format("20060102150405"))
	default:
		f.long(250, "File details", []string{n.facts()}, "End")
	}
}

func (f *ftpSession) get(arg string) {
	n := f.find(arg)
	if n == nil {
		return
	}
	ftpLog("%s downloaded %s (%d bytes) from %s", f.user.Name, n.name, n.size, f.conn.RemoteAddr())
	text := n.note.Content
	if f.ascii {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	f.send(text)
}

func (f *ftpSession) put(arg string) {
	if strings.ContainsAny(arg, "*?") {
		f.long(550, "MPUT command is not allowed on this server.", []string{"Multiple file uploads are disabled for security reasons.",
			"Please upload files individually using PUT command."}, "Upload one file at a time for better control.")
		return
	}
	name, err := notePath(arg)
	if err != nil || name == "" {
		f.say(550, "can't write to a directory")
		return
	}
	c, err := f.data()
	if err != nil {
		f.say(425, "%v", err)
		return
	}
	f.say(150, "Using transfer connection")
	limit := f.srv.noteLimit()
	b, err := io.ReadAll(io.LimitReader(c, int64(limit)+1))
	c.Close()
	if err == nil {
		err = f.srv.storeNoteFile(f.user.ID, name, b)
	}
	if err != nil {
		f.say(552, "%v", err)
		return
	}
	f.svc.Third.Add(1)
	ftpLog("%s uploaded %s (%d bytes) from %s", f.user.Name, name, len(b), f.conn.RemoteAddr())
	f.say(226, "Closing transfer connection")
}
