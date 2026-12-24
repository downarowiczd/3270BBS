package bbs

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

// profile shows the user's account and preferences.
func (s *Session) profile(msg string) {
	note := ""
	u := *s.User()
	pr := s.Prefs()
	email, city, land, unit, del := u.Email, u.City, u.Country, u.Units, "no"
	if pr.ConfirmDelete {
		del = "yes"
	}
	order := map[bool]string{true: "N", false: "O"}
	v := map[string]string{"email": email, "city": city, "country": land, "units": unit, "del": del, "saver": yes(pr.Screensaver), "timeout": strconv.Itoa(pr.Timeout),
		"ticker": yes(pr.Ticker), "scroll": pr.EditorScroll, "num": yes(pr.LineNum), "refresh": strconv.Itoa(pr.Refresh), "held": yes(pr.PrintHeld),
		"log": yes(pr.ProgramLog), "order": order[pr.PostsNewest]}
	cursor := "city"
	for {
		s.at("profile")
		p := s.panel()
		title(p, "User Profile")
		rule(p, 1)
		pref := func(row, col int, label, name string, at, n int, hint string, hintAt int) {
			p.Text(row, col, white, label)
			c := red
			if row < 9 {
				c = green
			}
			input(p, name, row, at, n, v[name], c)
			p.Text(row, hintAt, blue, hint)
		}
		p.Text(3, 1, white, "Username:").Text(3, 19, red, u.Name).Text(3, 29, white, "Karma:").Text(3, 36, turquoise, strconv.FormatInt(s.User().Karma, 10))
		pref(4, 1, "Email:", "email", 19, 29, "", 50)
		pref(5, 1, "City:", "city", 19, 29, "", 50)
		pref(6, 1, "Country:", "country", 19, 29, "", 50)
		pref(7, 1, "Units:", "units", 19, 8, "", 50)
		pref(7, 31, "Confirm Delete:", "del", 47, 3, "", 52)
		p.Text(8, 1, blue, "Units: metric/imperial   Confirm Delete: yes/no")
		p.Text(9, 1, white, "Time Zone:").Text(9, 19, turquoise, u.TimeZone()).Text(9, 51, yellow, "(F4 to change)")
		dashes(p, 11, blue)
		p.Text(12, 1, turquoise, "Preferences")
		pref(13, 1, "Screensaver:", "saver", 19, 1, "Y/N", 23)
		pref(13, 31, "Timeout:", "timeout", 40, 2, "min(1-30)", 45)
		pref(13, 55, "Stock ticker:", "ticker", 69, 1, "Y/N", 72)
		pref(14, 1, "Editor Scroll:", "scroll", 19, 4, "CSR/PAGE/HALF", 26)
		pref(14, 45, "LineNum:", "num", 54, 1, "", 57)
		pref(15, 1, "Refresh rate for self-updating panels:", "refresh", 40, 2, "(1-5 seconds)", 45)
		pref(16, 1, "Print to Held:", "held", 19, 1, "Y/N", 23)
		pref(17, 1, "ASM/BASIC Log:", "log", 19, 1, "Y/N  Send ASM/BASIC session log to Held Output", 23)
		pref(18, 1, "Posts Sort Order:", "order", 19, 1, "Oldest first or newest first O/N", 23)
		p.Text(19, 1, turquoise, "F5=Password  F9=CloseAccount  F10=AboutMe")
		if p.Rows > 40 {
			topics, posts := s.srv.DB.UserCounts(u.ID)
			p.Text(23, 1, turquoise, strings.Repeat("-", 76)).Text(24, 1, turquoise, "Statistics:")
			p.Text(25, 1, white, "IP Address:").Text(25, 17, green, s.IP).Text(25, 58, white, "Topics:").Text(25, 66, green, strconv.Itoa(topics))
			p.Text(26, 1, white, "Connected For:").Text(26, 17, green, fmt.Sprintf("%d minutes", int(time.Since(s.Started).Minutes()))).
				Text(26, 58, white, "Posts:").Text(26, 66, green, strconv.Itoa(posts))
			p.Text(27, 1, white, "Login Count:").Text(27, 17, green, strconv.FormatInt(s.Prefs().LoginCount, 10))
			p.Text(28, 1, turquoise, strings.Repeat("-", 76))
			p.Text(29, 1, blue, fmt.Sprintf("Terminal: %dx80 %s CP %s", p.Rows, s.term.Type, s.term.Codepage))
		}
		if msg != "" {
			p.Text(-2, 1, red, tn3270.Cut(msg, 78))
		} else {
			p.Text(-2, 1, green, note, reverse)
		}
		keys(p, blue, "F1=Help  F3=Return  F4=Set TimeZone  ENTER=Save")
		r := s.Show(p.CursorTo(cursor))
		msg, note, cursor = "", "", "city"
		for k := range v {
			if x, ok := r.Values[k]; ok {
				v[k] = strings.TrimSpace(x)
			}
		}
		switch r.Key {
		case tn3270.F1:
			s.textScreen("Profile Help", profileHelp, nil)
		case tn3270.F3:
			return
		case tn3270.F4:
			if z, ok := s.timeZone(u.TimeZone(), false); ok && z != u.TimeZone() {
				u.SetTimeZone(z)
				n := *s.User()
				n.SetTimeZone(z)
				if msg = failed(s.srv.DB.SaveUser(&n)); msg == "" {
					s.user.Store(&n)
					note = "Time zone set to " + z
				}
			}
		case tn3270.F5:
			if s.changePassword() {
				note = "Password changed"
			}
		case tn3270.F9:
			if u.Admin.On() {
				msg = "Admin accounts cannot be deleted for security reasons"
			} else {
				s.closeOwnAccount()
			}
		case tn3270.F10:
			s.aboutMe()
		case tn3270.KeyEnter:
			msg, cursor = s.saveProfile(&u, v)
			if msg == "" {
				note = "Profile updated"
			}
		}
	}
}

// saveProfile checks and stores the fields. It returns a message and the
// field in error.
func (s *Session) saveProfile(u *store.User, v map[string]string) (string, string) {
	p := s.Prefs()
	upper := func(k string) string { v[k] = strings.ToUpper(v[k]); return v[k] }
	for _, k := range []string{"saver", "ticker", "num", "held", "log"} {
		if x := upper(k); x != "Y" && x != "N" {
			return "Please enter Y or N", k
		}
	}
	unit, err := units(v["units"])
	if err != nil {
		return err.Error(), "units"
	}
	land, err := country(v["country"])
	if err != nil {
		return err.Error(), "country"
	}
	if v["city"] == "" {
		return "City is required", "city"
	}
	del := strings.ToLower(v["del"])
	if del == "" || !strings.HasPrefix("yes", del) && !strings.HasPrefix("no", del) {
		return "Confirm Delete must be yes or no", "del"
	}
	timeout, err := strconv.Atoi(v["timeout"])
	if err != nil || timeout < 1 || timeout > 30 {
		return "The timeout must be from 1 to 30 minutes", "timeout"
	}
	refresh, err := strconv.Atoi(v["refresh"])
	if err != nil || refresh < 1 || refresh > 5 {
		return "The refresh rate must be from 1 to 5 seconds", "refresh"
	}
	scroll := ""
	for _, m := range []string{"CSR", "PAGE", "HALF"} {
		if x := upper("scroll"); x != "" && strings.HasPrefix(m, x) {
			scroll = m
		}
	}
	if scroll == "" {
		return "Editor Scroll must be CSR, PAGE or HALF", "scroll"
	}
	if o := upper("order"); o != "O" && o != "N" {
		return "Posts Sort Order must be O or N", "order"
	}
	if v["email"] != s.User().Email {
		switch {
		case !store.ValidEmail(v["email"]):
			return "Invalid email address", "email"
		case s.srv.Cfg().VerifyNewUserEmail && s.srv.mailEnabled():
			if !s.verifyEmail(v["email"]) {
				return "The email address was not changed", "email"
			}
		default:
			q := s.panel()
			title(q, "Change Email Address")
			if s.tell(q, 66, yellow, "Your email address will be changed to", "", "|W"+v["email"], "", "Passwords and printed documents are sent there.", "",
				"|WF12=Confirm   Any other key=Cancel").Key != tn3270.F12 {
				return "The email address was not changed", "email"
			}
		}
	}
	n := *s.User()
	n.Email, n.City, n.Country, n.Units = v["email"], v["city"], land, unit
	p.Screensaver, p.Ticker, p.LineNum, p.PrintHeld, p.ProgramLog = isYes(v["saver"]), isYes(v["ticker"]), isYes(v["num"]), isYes(v["held"]), isYes(v["log"])
	p.Timeout, p.Refresh, p.EditorScroll, p.PostsNewest, p.ConfirmDelete = timeout, refresh, scroll, v["order"] == "N", del[0] == 'y'
	if err := s.srv.DB.SaveUser(&n); err != nil {
		return failed(err), "city"
	}
	s.user.Store(&n)
	s.savePrefs(p)
	*u = n
	v["country"], v["units"], v["scroll"], v["del"] = land, unit, scroll, map[bool]string{true: "yes", false: "no"}[p.ConfirmDelete]
	return "", "city"
}

func (s *Session) changePassword() bool {
	msg := ""
	for {
		p := s.panel()
		title(p, "Change Password")
		p.Text(2, 1, green, "Enter your current password and a new password (6-22 characters):")
		for i, f := range [][2]string{{"Current Password:", "old"}, {"New Password:", "new"}, {"Confirm Password:", "again"}} {
			p.Text(4+2*i, 1, white, f[0])
			secret(p, f[1], 4+2*i, 20, 22)
		}
		message(p, msg)
		keys(p, blue, "F3=Cancel    F12=Save New Password")
		r := s.Show(p.CursorTo("old"))
		msg = ""
		switch r.Key {
		case tn3270.F3:
			return false
		case tn3270.KeyEnter, tn3270.F12:
		default:
			continue
		}
		old, pw, again := strings.TrimRight(r.Values["old"], " "), strings.TrimRight(r.Values["new"], " "), strings.TrimRight(r.Values["again"], " ")
		u, err := s.srv.DB.UserByID(s.User().ID)
		switch {
		case err != nil:
			msg = failed(err)
		case !u.CheckPassword(old):
			msg = "Current password is incorrect"
			time.Sleep(time.Second)
		case pw != again:
			msg = "New passwords do not match"
		case store.CheckPassword(pw) != nil:
			msg = store.CheckPassword(pw).Error()
		default:
			if msg = failed(s.srv.DB.SetPassword(u.ID, pw)); msg == "" {
				log.Printf("PASSWORD CHANGED BY %s", u.Name)
				return true
			}
		}
	}
}

// aboutMe edits the PUBLIC note.
func (s *Session) aboutMe() {
	text := ""
	if n, err := s.srv.DB.NoteBySubject(s.User().ID, "PUBLIC"); err == nil {
		text = n.Content
	}
	if s.edit("About Me of "+s.User().Name, text, func(t string) string {
		return failed(s.srv.DB.PutNote(s.User().ID, "PUBLIC", t))
	}) {
		s.srv.DB.UpdateKarma(s.User())
	}
}

// closeOwnAccount asks twice and closes the account of the user.
func (s *Session) closeOwnAccount() {
	u, msg := s.User(), ""
	for {
		p := s.panel()
		p.Text(0, 27, red, "DELETE ACCOUNT - WARNING")
		p.Text(2, 1, red, "You are about to DELETE your account permanently!")
		for i, l := range []string{"This action is IRREVERSIBLE and will:", "- Delete all your messages and notes", "- Remove your profile information", "- Close your connection immediately",
			"- Make this username unavailable forever"} {
			p.Text(4+i, 1, white, l)
		}
		p.Text(10, 1, blue, "Your username:").Text(10, 17, red, u.Name)
		p.Text(12, 1, blue, "Type your username to confirm:")
		input(p, "name", 12, 33, 20, "", red)
		p.Text(14, 1, yellow, "Are you absolutely sure you want to continue?")
		message(p, msg)
		keys(p, blue, "F3=Cancel (Return to Profile)        F9=YES, I want to delete my account")
		r := s.Show(p.CursorTo("name"))
		if r.Key == tn3270.F3 {
			return
		}
		if r.Key != tn3270.F9 {
			continue
		}
		if field(r, "name") == u.Name {
			break
		}
		msg = "The username does not match"
	}
	p := s.panel()
	p.Text(0, 26, red, "FINAL CONFIRMATION - LAST CHANCE")
	p.Text(2, 28, yellow, "LAST CHANCE TO CANCEL!")
	for i, l := range []string{"You have confirmed that you want to delete your account.", "This is your FINAL OPPORTUNITY to change your mind.", "", "Username: " + u.Name, "",
		"Pressing F12 will:", "- IMMEDIATELY delete your account", "- CLOSE your connection", "- Make this action IRREVERSIBLE"} {
		p.Text(4+i, 1, white, l)
	}
	keys(p, blue, "F3=Cancel (Safe Choice)       F12=DELETE ACCOUNT PERMANENTLY")
	p.Cursor(p.Rows-1, 1)
	if s.Show(p).Key != tn3270.F12 {
		return
	}
	if err := s.srv.DB.CloseAccount(u.ID); err != nil {
		s.menu.msg = failed(err)
		return
	}
	log.Printf("ACCOUNT %s CLOSED BY ITS OWNER", u.Name)
	q := s.panel()
	q.Center(10, white, "Your account has been deleted.").Center(12, green, "Goodbye, and thank you for having been here.")
	s.ShowFor(q, 3*time.Second, nil)
	s.Hangup()
}

var profileHelp = strings.Split(`Email           Printed documents and passwords are sent to this address. A
                change must be confirmed.
City            Your home city. You are asked for it when you have lost your
                password, so keep it up to date.
Country         Your country.
Units           metric or imperial.
Confirm Delete  yes: deletions ask for confirmation.
Time Zone       F4 sets it. All times are shown in this zone.

Screensaver     Y starts the screen saver when the terminal is left idle.
Timeout         The minutes before it starts.
Stock ticker    Y shows market prices on the menus, if they are available.
Editor Scroll   How far F7 and F8 scroll in the ISPF-style editor: to the
                cursor (CSR), a PAGE or HALF a page.
LineNum         Y shows line numbers in the ISPF-style editor.
Refresh rate    Seconds between refreshes of SDSF and the monitors.
Print to Held   Y puts printed documents into held output (SDSF) instead of
                mailing them to you as PDF files.
ASM/BASIC Log   Y writes a log of each BASIC or assembler run to held output.
Posts Sort      O shows the oldest post of a topic first, N the newest.

Karma points
  1  for every 10 logons
  5  for each topic you started
  1  for each reply in a topic of another user
  1  for each like of another user for a topic of yours
  1  for each item you offer or seek in the marketplace
  2  for each user you have a direct message conversation with
  3  for each one-liner on the wall
 15  for each poll you created
  3  for each poll you voted in
  4  for each comment you wrote on a poll
  1  for each poll comment of another user that you liked
 50  for an About Me page (the PUBLIC note)
 30  for a finger reply (the FINGER note)
 30  for each game with a score on record: Wordle, Flappy Bird, Space
     Invaders and Blackjack
 25  for each Infocom game with a saved position`, "\n")
