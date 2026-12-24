package bbs

import "github.com/downarowiczd/3270BBS/internal/tn3270"

// help shows the main help screen.
func (s *Session) help() {
	p := s.panel()
	title(p, "MAIN HELP")
	p.Text(1, 1, green, "Common Function Keys:").Text(1, 41, green, "Editor Function Keys:")
	for i, l := range []string{
		"F1  = Display this help screen", "F3  = Exit/return to previous screen", "F4  = Reply", "F5  = Create new", "F7  = Scroll up",
		"F8  = Scroll down", "F9  = Delete an item", "F20 = Print Topic/Message/Note", "F22 = Copy/paste/follow a bbs:// link",
		"F23 = Virtual Sessions list", "F24 = Next virtual session", "F12 = Retrieve last menu command",
	} {
		p.Text(3+i, 2, white, l)
	}
	for i, l := range []string{
		"F2  = Spell checker", "F3  = Abandon edit session", "F4  = Delete current line", "F5  = Insert line below", "F6  = Insert line above",
		"F7  = Scroll up", "F8  = Scroll down", "F9  = Select text (press twice)", "F10 = Center current line", "F11 = Make centered box",
		"F12 = Save and exit", "F13 = Centered box until next empty row", "F14 = Go to first line of text", "F15 = Make left aligned box",
		"F22 = Paste a copied bbs:// link", "Save content with SAVE", "Exit editor unsaved with CANCEL",
	} {
		p.Text(3+i, 40, white, l)
	}
	p.Text(-4, 1, turquoise, "In Editor press F1 for detailed editor commands.")
	p.Text(-3, 1, turquoise, "From the TSO command line, issue LOGOFF command to disconnect")
	p.Text(-2, 1, turquoise, "In TSO, issue HELP to see useful commands in command line mode.")
	p.Text(-1, 2, blue, "F3=Return").Cursor(p.Rows-1, 1)
	for s.Show(p).Key == tn3270.F1 {
	}
}

// helpPage shows a full screen of help until a key is pressed.
func (s *Session) helpPage(head string, lines ...string) {
	p := s.panel()
	p.Text(0, 1, white, head)
	for i, l := range lines {
		p.Text(2+i, 1, green, l)
	}
	keys(p, blue, "Press any key to return")
	s.Show(p.Cursor(p.Rows-1, 1))
}

var pastebinHelp = []string{
	"PASTEBIN shares a picture, a document or any other file of up to 49 MB.", "",
	"1. Open the URL shown on the screen in a web browser, on any computer.",
	"2. Choose a file, drop it on the page, or paste a screenshot (Ctrl-V),",
	"   and give it a description if you like (up to 60 characters).",
	"3. When it has arrived the screen says RECEIVED and shows its bbs:// link.",
	"   The link is copied: F22 pastes it into chat or the editor.", "",
	"Anyone logged on to the BBS who has the link can open the file: put the",
	"cursor on the link and press F22. Each viewer gets a URL of their own.", "",
	"An upload URL works once and for 3 minutes. F5 makes a new one, F12",
	"cancels it. You can keep 50 files. Files are deleted after 180 days",
	"(those of admins and moderators are kept), and all of yours are deleted",
	"when you close your account.", "",
	"In the list type D (delete, then F11 to confirm), C (copy the link) or",
	"V (view) next to a file and press Enter. F22 on a file copies its link.",
	"Type over the description under a file and press Enter to change it.",
	"F7 and F8 page through the list.",
}

var pasteViewHelp = []string{
	"This is a file shared with PASTEBIN. Open the URL on the screen in a web",
	"browser to see or download it. The URL is yours alone and works for 30",
	"minutes; F5 makes a new one.", "",
	"Pictures (JPEG, PNG, GIF, WebP) and plain text open in the browser; every",
	"other file is downloaded.", "",
	"F22 copies the file's bbs:// link, to paste into chat or the editor.",
	"F3 returns to where you came from.", "",
	"The owner of the file and admins can delete it with F11 (press it twice);",
	"moderators can too, except files an admin uploaded.",
}
