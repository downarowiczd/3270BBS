// 3270BBS is a bulletin board system for IBM 3270 terminals.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/downarowiczd/3270BBS/internal/bbs"
	"github.com/downarowiczd/3270BBS/internal/config"
	"github.com/downarowiczd/3270BBS/internal/store"
)

const usage = `usage: 3270BBS [--config <file>]
       [--change-admin-password | --version]
  (no arguments)              start the BBS
  --config <file>             use <file> as the configuration file
  --change-admin-password    reset the password of the user 'admin'
                             and exit; SQLite3 deployments only
  --version                  print the 3270BBS version and exit
`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	path, reset := "3270bbs.cnf", false
	for _, a := range args {
		// The version is asked for by start_bbs.bash; it wins over the rest.
		if a == "-version" || a == "--version" {
			fmt.Println("3270BBS-VERSION=" + bbs.FullVersion)
			return 0
		}
	}
	for i := 0; i < len(args); i++ {
		name, value, has := strings.Cut(args[i], "=")
		switch name {
		case "-config", "--config":
			if !has && i+1 < len(args) {
				i++
				value = args[i]
			}
			if value == "" || strings.HasPrefix(value, "-") {
				fmt.Fprint(os.Stderr, "--config needs a file name\n", usage)
				return 2
			}
			path = value
		case "-change-admin-password", "--change-admin-password":
			reset = true
		default:
			fmt.Fprintf(os.Stderr, "unknown option %q\n%s", args[i], usage)
			return 2
		}
	}
	if dir := filepath.Dir(path); dir != "." {
		if _, err := os.Stat(dir); err != nil {
			fmt.Fprintf(os.Stderr, "The directory of %s does not exist\n", path)
			return 1
		}
	}
	if reset {
		return changeAdminPassword(path)
	}

	syslog, err := bbs.OpenSyslog(os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "The system log cannot be written:", err)
		return 1
	}
	log.SetFlags(0) // the system log writes the time itself
	log.SetOutput(syslog)
	log.Printf("3270BBS Version %s", bbs.FullVersion)
	if need, err := needsSetup(path); err != nil {
		log.Print(err)
		return 1
	} else if need {
		return runSetup(path)
	}
	c, err := config.Load(path)
	if err != nil {
		log.Printf("Please fix the configuration error in %s before starting the application.", path)
		return 1
	}
	log.Printf("Configuration file: %s", path)
	for _, w := range c.Warnings {
		log.Print(w)
	}
	db, err := store.Open(c)
	if err != nil {
		log.Printf("The database cannot be opened: %v", err)
		return 1
	}
	defer db.Close()
	if err := db.Integrity(); err != nil {
		log.Printf("Database integrity check failed: %v", err)
		return 1
	}
	log.Printf("Database: %s, integrity check passed", db.Engine())

	server := bbs.New(c, db, syslog)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		log.Printf("%v - shutting down", <-stop)
		server.Stop(0)
		<-stop
		os.Exit(1)
	}()
	if interactive() && term.IsTerminal(int(os.Stdout.Fd())) {
		if v, err := openView(c.BBSName, syslog, server); err == nil {
			defer v.close()
		}
	}
	code, err := server.Run()
	if err != nil {
		log.Printf("The BBS cannot start: %v", err)
	}
	log.Printf("3270BBS ended with exit code %d", code)
	return code
}

// changeAdminPassword resets the password of admin while the BBS is down.
func changeAdminPassword(path string) int {
	c, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s cannot be read: %v\n", path, err)
		return 1
	}
	if c.DBType != "sqlite3" {
		fmt.Fprintln(os.Stderr, "--change-admin-password works with SQLite3 databases only")
		return 1
	}
	db, err := store.Open(c)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer db.Close()
	u, err := db.UserByName("admin")
	if err != nil {
		fmt.Fprintln(os.Stderr, "There is no user 'admin' in", c.SQLiteDB)
		return 1
	}
	pw, err := readPassword("New password for admin: ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	again, err := readPassword("Type it again: ")
	if err != nil || pw != again {
		fmt.Fprintln(os.Stderr, "The two passwords are not the same")
		return 1
	}
	if err := store.CheckPassword(pw); err == nil {
		err = db.SetPassword(u.ID, pw)
	} else {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("The password of admin has been changed.")
	return 0
}

func missing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}
