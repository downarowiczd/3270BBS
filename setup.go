package main

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

var stdin = bufio.NewReader(os.Stdin)

func interactive() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// readPassword reads a line without showing it on a terminal.
func readPassword(prompt string) (string, error) {
	fmt.Print(prompt)
	if interactive() {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		return string(b), err
	}
	s, err := stdin.ReadString('\n')
	if s != "" {
		err = nil
	}
	return strings.TrimRight(s, "\r\n"), err
}

// newPassword makes up a password for the user admin.
func newPassword() string { return strings.ToLower(rand.Text()[:8]) }
