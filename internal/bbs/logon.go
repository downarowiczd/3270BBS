package bbs

import (
	_ "embed"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the zones do not depend on the host

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/downarowiczd/3270BBS/internal/store"
	"github.com/downarowiczd/3270BBS/internal/tn3270"
)

const badLogon = "Invalid username or password. Please try again."

// logonLoop runs a station from the logon screen to the end of the line.
func (s *Session) logonLoop() {
	for {
		s.at("logon")
		var u *store.User
		if !s.srv.ending() {
			u = s.logon()
		}
		for s.srv.stopping.Load() {
			s.Show(s.notice(s.srv.stopText)) // until the line drops
		}
		s.begin(u)
		if !s.welcome { // new users go straight to the menu
			s.broadcastScreen()
		}
		if u.City == "" || u.Country == "" || u.Email == "" {
			s.profile("Please complete your profile information for password recovery")
		}
		s.mainMenu()
		s.release(u)
	}
}

// release ends the logon but keeps the line, for TSO LOGON.
func (s *Session) release(u *store.User) {
	s.mu.Lock()
	for i, o := range s.slots {
		if o != nil && o != s {
			close(o.cancelled)
			s.slots[i] = nil
		}
	}
	s.mu.Unlock()
	s.srv.Chat.leaveAll(s.Station)
	s.loggedOff(u)
	s.user.Store(nil)
	s.setClip("")
	s.Started = time.Now()
}

// begin connects a user with the station.
func (s *Session) begin(u *store.User) {
	if err := s.srv.DB.LoggedOn(u); err != nil {
		log.Printf("logon of %s: %v", u.Name, err)
	}
	p, _ := s.srv.DB.Prefs(u.ID)
	s.prefs.Store(&p)
	s.user.Store(u)
	s.srv.DB.LogActivity(u.ID, "login", s.IP, s.N)
	s.srv.logins.in(s.Station, u.Name)
	s.srv.mu.Lock()
	s.srv.peak = max(s.srv.peak, len(s.srv.stations))
	s.srv.mu.Unlock()
	name := strings.ToUpper(u.Name)
	log.Printf("TSU  %5d  $HASP100 %-8s ON TSOINRDR", s.Port, name)
	log.Printf("TSU  %5d  $HASP373 %-8s STARTED", s.Port, name)
	log.Printf("TSU  %5d  IEF125I %-8s - LOGGED ON - TIME=%s", s.Port, name, time.Now().Format("15.04.05"))
}

// loggedOff writes the records of the end of a logon.
func (st *Station) loggedOff(u *store.User) {
	st.srv.logins.out(st)
	st.srv.DB.LogActivity(u.ID, "logout", st.IP, st.Active()+1)
	name := strings.ToUpper(u.Name)
	log.Printf("TSU  %5d  $HASP395 %-8s ENDED", st.Port, name)
	log.Printf("TSU  %5d  $HASP250 %-8s IS PURGED", st.Port, name)
}

func (s *Session) logon() *store.User {
	name, msg := "", ""
	if s.relogon != nil {
		name, s.relogon = *s.relogon, nil
	}
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(strings.ToUpper(host), ".")
	for {
		c := s.srv.Cfg()
		p := s.panel()
		now := time.Now().UTC()
		p.Text(1, 1, green, "HOST:").Text(1, 11, turquoise, cutText(host, 19)).Text(1, 31, green, "DATE:").
			Text(1, 37, turquoise, now.Format("January 2, 2006")).Text(1, 56, green, "TIME:").Text(1, 63, turquoise, now.Format("15:04:05 UTC"))
		p.Text(2, 1, green, "TERMINAL:").Text(2, 11, turquoise, cutText(s.IP, 19)).Text(2, 31, green, "PORT:").
			Text(2, 37, turquoise, fmt.Sprintf("%s - %d/Mod%c", s.Via, s.Port, s.term.Model()[0])).
			Text(2, 56, green, "BUILD:").Text(2, 63, turquoise, Version)
		if c.ShowLogonStats {
			p.Text(2, 69, turquoise, fmt.Sprintf("%02d %02d %02d", len(s.srv.Online()), s.srv.Chat.count(), s.srv.fed.count()))
		}
		p.Text(4, 26, red, "Welcome to "+c.BBSName).Text(5, 26, red, "a 3270BBS by moshix")
		logo(p)
		p.Text(15, 25, blue, "User:")
		input(p, "user", 15, 36, 7, name, red)
		p.Text(16, 25, blue, "Password:")
		secret(p, "password", 16, 36, 22)
		p.Text(18, 1, blue, "Use of this system is subject to the terms and conditions as posted")
		p.Text(19, 1, blue, "by the SysOp. Press F5 to register as a new user.")
		p.Text(20, 1, red, msg)
		p.Text(22, 1, turquoise, "F1").Text(22, 4, blue, "Help").Text(22, 10, turquoise, "F2").Text(22, 13, blue, "About").
			Text(22, 20, turquoise, "F5").Text(22, 23, blue, "Register as new user").Text(22, 45, turquoise, "F9").Text(22, 48, blue, "Recover lost password")
		p.CursorTo("user")
		if name != "" {
			p.CursorTo("password")
		}
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F1:
			s.help()
		case tn3270.F2:
			if c.ShowLogonStats {
				s.about()
			}
		case tn3270.F5:
			if u := s.register(); u != nil {
				return u
			}
		case tn3270.F9:
			s.recover()
		case tn3270.KeyEnter:
			name = field(r, "user")
			switch {
			case name == "":
				msg = "Username is required"
				continue
			case r.Values["password"] == "":
				msg = "Password is required"
				continue
			}
			if s.svc != nil && !s.svc.Admits() {
				msg = "New logons are not accepted at the moment. Please try again later."
				continue
			}
			id, err := s.srv.Login(name, strings.TrimRight(r.Values["password"], " "), s.IP, "TN3270")
			if err != nil {
				msg, name = err.Error(), ""
				continue
			}
			u, err := s.srv.DB.UserByID(id)
			if err == nil {
				return u
			}
			msg = badLogon
		}
	}
}

const banner = `
 ________ _________ ____  ____  ____ _____
/__  /__ \/__  / __ \/ __ )/ __ )/ ___/
 /_ <__/ /  / / / / / __  / __  \__ \
___/ / __/ / / /_/ / /_/ / /_/ /__/ /
/____/____/ /_/\____/_____/_____/____/`

func logo(p *Panel) {
	text, ok := readFile("3270bbs.logo")
	if !ok {
		text = banner[1:]
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	lines = lines[:min(len(lines), 8)]
	w := 0
	for _, l := range lines {
		w = max(w, tn3270.Width(strings.TrimRight(l, " ")))
	}
	col := max(1, 31-w/2)
	if w >= 60 {
		col = 1
	}
	colors := []Color{white, white, yellow, yellow, red, red, blue, turquoise}
	for i, l := range lines {
		p.Text(6+i, col, colors[i], tn3270.Cut(strings.ReplaceAll(l, "|", "!"), 79))
	}
}

// broadcastScreen shows the notice after the logon.
func (s *Session) broadcastScreen() {
	p := s.panel()
	now := s.now()
	p.Text(0, 1, red, fmt.Sprintf("%s LOGON IN PROGRESS AT %s ON %s", strings.ToUpper(s.User().Name), now.Format("15:04:05"),
		strings.ToUpper(now.Format("January 2, 2006"))))
	text, ok := readFile("3270bbs.logon.message")
	row := 3
	if !ok || strings.TrimSpace(text) == "" {
		p.Text(1, 1, red, "NO BROADCAST MESSAGES")
	} else {
		for l := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
			if row >= p.Rows-2 {
				break
			}
			p.Text(row, 1, red, tn3270.Cut(l, 79))
			row++
		}
	}
	p.Text(row, 1, red, "***").Cursor(row+1, 0)
	s.Show(p)
}

func (s *Session) about() {
	p := s.panel()
	up := time.Since(s.srv.Started)
	p.Text(0, 2, white, s.srv.Cfg().BBSName+" - About")
	p.Text(0, 57, turquoise, fmt.Sprintf("Uptime: %dD %02dH%02dM", int(up.Hours())/24, int(up.Hours())%24, int(up.Minutes())%60))
	rule(p, 1)
	head := func(row int, s string) { p.Text(row, 1, turquoise, "── "+s+" "+strings.Repeat("─", 74-len(s))) }
	p.Text(3, 2, yellow, "A bulletin board for people who still love the 3270.")
	head(5, "WHAT WE TALK ABOUT")
	guest := &store.User{}
	confs, _ := s.srv.DB.Conferences(guest)
	for i, c := range confs[:min(len(confs), 9)] {
		p.Text(6+i/3, 2+24*(i%3), white, tn3270.Cut(c.Name, 22))
	}
	head(10, "WHAT YOU GET")
	for i, l := range []string{"Conferences and threaded discussion   Real-time chat", "Private mail                          Marketplace",
		"Notes and a full ISPF editor          Direct messages", "System and performance monitors       Games"} {
		p.Text(11+i, 3, green, l)
	}
	n := s.srv.DB.TableCounts()
	p.Text(17, 2, white, fmt.Sprintf("%d posts in %d topics across %d conferences, %d likes", n["posts"], n["topics"], n["conferences"], n["likes"]))
	p.Text(18, 1, blue, strings.Repeat("─", 78))
	p.Text(19, 2, yellow, "Not a member yet?  Press F3, then F5 to register.")
	p.Text(-1, 2, blue, "F3=Return to Login")
	s.Show(p)
}

// countries maps lower case names and codes to the name that is stored.
var countries = func() map[string]string {
	m := map[string]string{"usa": "United States", "uk": "United Kingdom", "england": "United Kingdom", "scotland": "United Kingdom",
		"wales": "United Kingdom", "czech republic": "Czechia", "holland": "Netherlands", "turkey": "Türkiye"}
	en := display.English.Regions()
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			r, err := language.ParseRegion(string(a) + string(b))
			if err != nil || !r.IsCountry() || r.String() != string(a)+string(b) {
				continue
			}
			name := en.Name(r)
			m[strings.ToLower(r.String())], m[strings.ToLower(r.ISO3())], m[strings.ToLower(name)] = name, name, name
		}
	}
	return m
}()

func country(v string) (string, error) {
	if v == "" {
		return "", fmt.Errorf("Country cannot be empty")
	}
	if n := countries[strings.ToLower(v)]; n != "" {
		return n, nil
	}
	return "", fmt.Errorf("Unknown country. Enter its name or ISO code, e.g. Germany or DE")
}

func units(v string) (string, error) {
	switch v = strings.ToLower(v); {
	case v != "" && strings.HasPrefix("metric", v):
		return "metric", nil
	case v != "" && strings.HasPrefix("imperial", v):
		return "imperial", nil
	}
	return "", fmt.Errorf("Units must be metric or imperial")
}

func (s *Session) register() *store.User {
	s.at("register")
	if s.srv.stopping.Load() {
		s.refuse()
		return nil
	}
	db := s.srv.DB
	n := store.NewUser{Units: "imperial"}
	msg, cursor := "", "username"
	for {
		p := s.panel()
		p.Text(0, 30, white, s.srv.Cfg().BBSName+" - User Registration")
		p.Text(2, 1, green, "Please fill out the following information to create an account.")
		row := func(r int, label, name, value string, length int, hint string) {
			p.Text(r, 3, turquoise, label)
			if strings.HasPrefix(name, "pass") {
				secret(p, name, r, 16, length).Attr.Color = green
			} else {
				input(p, name, r, 16, length, value, green)
			}
			p.Text(r, 45, turquoise, hint)
		}
		row(5, "Username:", "username", n.Name, 7, "Minimum 6 char, must start A-Z")
		row(7, "Password:", "password", "", 22, "6-22 characters")
		row(9, "Confirm:", "password2", "", 22, "")
		hint := ""
		if s.srv.mailEnabled() && s.srv.Cfg().VerifyNewUserEmail {
			hint = "Verification code will be emailed"
		}
		row(11, "Email:", "email", n.Email, 50, "")
		p.Text(12, 16, turquoise, hint)
		row(13, "Home City:", "city", n.City, 26, "Required for password recovery")
		row(15, "Country:", "country", n.Country, 26, "")
		row(17, "Units:", "units", n.Units, 8, "")
		p.Text(17, 25, white, "(metric or imperial)")
		p.Text(20, 16, green, "ALL FIELDS REQUIRE INPUT FOR ACCOUNT CREATION", reverse)
		p.Text(22, 1, red, msg)
		p.Text(23, 2, blue, "F1=Help  F3=Cancel").CursorTo(cursor)
		r := s.Show(p)
		if r.Key == tn3270.F3 {
			return nil
		}
		if r.Key == tn3270.F1 {
			s.help()
			continue
		}
		n.Name, n.Password, n.Email, n.City = field(r, "username"), strings.TrimRight(r.Values["password"], " "), field(r, "email"), field(r, "city")
		n.Country, n.Units = field(r, "country"), field(r, "units")
		check := func() (string, error) {
			if err := store.CheckUsername(n.Name); err != nil {
				return "username", err
			}
			if db.NameTaken(n.Name) {
				return "username", fmt.Errorf("Username already exists. Please choose another.")
			}
			if err := store.CheckPassword(n.Password); err != nil {
				return "password", err
			}
			if n.Password != strings.TrimRight(r.Values["password2"], " ") {
				return "password", fmt.Errorf("Passwords do not match")
			}
			if !store.ValidEmail(n.Email) {
				return "email", fmt.Errorf("Please enter a valid email address")
			}
			if n.City == "" {
				return "city", fmt.Errorf("City cannot be empty")
			}
			c, err := country(n.Country)
			if err != nil {
				return "country", err
			}
			n.Country = c
			n.Units, err = units(n.Units)
			return "units", err
		}
		var err error
		if cursor, err = check(); err != nil {
			msg = err.Error()
			continue
		}
		if s.srv.mailEnabled() && s.srv.Cfg().VerifyNewUserEmail && !s.verifyEmail(n.Email) {
			return nil
		}
		zone, ok := s.timeZone("UTC", true)
		if s.srv.stopping.Load() {
			s.refuse()
			return nil
		}
		if !ok {
			return nil
		}
		n.TimeZone = zone
		id, err := db.CreateUser(n)
		if err != nil {
			msg = "Error creating user: " + err.Error()
			continue
		}
		u, err := db.UserByID(id)
		if err != nil {
			return nil
		}
		log.Printf("NEW USER %s from %s", u.Name, s.IP)
		s.srv.welcome(u)
		s.welcome = true
		return u
	}
}

// welcome sends the greeting to a new user and tells the administrators.
func (s *Server) welcome(u *store.User) {
	from, err := s.DB.UserByName("noreply")
	if err != nil {
		return
	}
	if text, ok := readFile("3270bbs.greet"); ok && strings.TrimSpace(text) != "" {
		s.DB.SendMail(from, []*store.User{u}, "", text)
	} else {
		log.Printf("3270bbs.greet is missing or empty: no welcome mail for %s", u.Name)
	}
	if !s.Cfg().NotifyAdminAccounts {
		return
	}
	all, _ := s.DB.Users("", false)
	for _, a := range all {
		if a.Admin.On() {
			s.DB.SendMail(from, []*store.User{a}, "New user "+u.Name, fmt.Sprintf("%s from %s, %s has registered.", u.Name, u.City, u.Country))
		}
	}
}

func (s *Session) recover() {
	s.at("password_reset")
	user, mail, msg := "", "", ""
	for {
		p := s.panel()
		title(p, "Password Reset")
		p.Text(2, 1, green, "Forgot your password? Please provide your information:")
		p.Text(5, 21, green, "Username:").Text(7, 21, green, "Email:").Text(9, 21, green, "Home City")
		input(p, "user", 5, 31, 7, user, turquoise)
		input(p, "email", 7, 31, 45, mail, turquoise)
		input(p, "city", 9, 31, 29, "", turquoise)
		p.Text(11, 1, yellow, "If your information matches our records,")
		p.Text(12, 1, yellow, "a new temporary password will be displayed on the next screen.")
		message(p, msg)
		p.Text(-1, 2, green, "F1=Help  F3=Cancel  ENTER=Continue").CursorTo("user")
		r := s.Show(p)
		switch r.Key {
		case tn3270.F3:
			return
		case tn3270.F1:
			s.help()
			continue
		}
		user, mail = field(r, "user"), field(r, "email")
		if user == "" || mail == "" || field(r, "city") == "" {
			msg = "All fields are required"
			continue
		}
		msg = "password reset could not be completed"
		if _, locked := s.srv.Wall.Locked("", s.IP); locked {
			continue
		}
		pw, err := s.srv.DB.ResetPassword(user, mail, field(r, "city"))
		if err != nil {
			s.srv.Wall.Wrong("", s.IP, "TN3270")
			log.Printf("PASSWORD RESET REFUSED for %q from %s", user, s.IP)
			continue
		}
		log.Printf("PASSWORD RESET of %s from %s", user, s.IP)
		p = s.panel()
		title(p, "Password Reset")
		p.Text(4, 5, green, "Your new temporary password is:").Text(6, 5, yellow, pw)
		p.Text(9, 5, green, "Write it down now. It will not be displayed again.")
		p.Text(10, 5, green, "Log on with it and change it with F5 on the Edit Profile screen.")
		p.Text(-1, 2, blue, "Press any key to return to the logon screen")
		s.Show(p)
		return
	}
}

//go:embed data/zones.txt
var zoneList string

// timeZone lets the user choose a time zone.
func (s *Session) timeZone(now string, first bool) (string, bool) {
	zones := strings.Fields(zoneList)
	region, msg, top := "Africa", "", 0
	if r, _, ok := strings.Cut(now, "/"); ok {
		region = r
	}
	const size = 12
	for {
		var l []string
		for _, z := range zones {
			if strings.HasPrefix(z, region+"/") {
				l = append(l, z)
			}
		}
		top = min(max(top, 0), max(0, len(l)-size))
		p := s.panel()
		p.Text(0, 27, blue, "Time Zone Selection")
		p.Text(2, 1, white, "Select a region, then choose a time zone:")
		p.Text(3, 1, green, "Region:")
		input(p, "region", 3, 11, 10, region, turquoise)
		p.Text(3, 22, turquoise, "America or Europe or Asia, then Enter to update the list")
		p.Text(4, 1, white, strings.Repeat("-", 77))
		p.Text(5, 1, green, "Current Selection:").Text(5, 21, turquoise, now)
		for i := 0; i < size && top+i < len(l); i++ {
			p.Text(6+i, 1, green, string(rune('A'+i))+")").Text(6+i, 4, white, l[top+i])
			if l[top+i] == now {
				p.Text(6+i, 41, yellow, "<-- Current")
			}
		}
		if top+size < len(l) {
			p.Text(5+size, 61, yellow, "More below")
		}
		p.Text(18, 1, green, "City code:")
		input(p, "code", 18, 12, 2, "", turquoise)
		p.Text(19, 1, red, msg)
		p.Text(20, 1, green, "1. Enter continent in Region: and press ENTER")
		p.Text(21, 1, green, "2. Then pick input the desired city into City Code: and press ENTER.")
		p.Text(22, 1, green, "3. Verify your selection, and press F10 to accept and go to Main Menu")
		if !first {
			p.Text(22, 1, green, tn3270.Fit("3. Verify your selection, and press F10 to accept", 78))
		}
		keys(p, blue, "F3=Cancel  F7=Scroll Up  F8=Scroll Down  F10=Select")
		p.CursorTo("region")
		r := s.Show(p)
		msg = ""
		switch r.Key {
		case tn3270.F3:
			return now, false
		case tn3270.F7:
			top -= size
			continue
		case tn3270.F8:
			top += size
			continue
		case tn3270.F10:
			return now, true
		}
		if v := field(r, "region"); !strings.EqualFold(v, region) {
			i := slices.IndexFunc(zones, func(z string) bool {
				return v != "" && strings.HasPrefix(strings.ToLower(z), strings.ToLower(v)) && strings.Contains(z, "/")
			})
			if i < 0 {
				msg = "Unknown region. Enter Africa, America, Asia, Atlantic, Australia, Europe or Pacific"
				continue
			}
			region, _, _ = strings.Cut(zones[i], "/")
			top = 0
			continue
		}
		v := strings.ToUpper(field(r, "code"))
		if v == "" {
			continue
		}
		if i := int(v[0]-'A') + top; len(v) == 1 && v[0] >= 'A' && v[0] < 'A'+size && i < len(l) {
			now = l[i]
			msg = "Selected: " + now + " - Press F10 to confirm"
		} else {
			msg = "Enter one of the letters in front of the cities"
		}
	}
}
