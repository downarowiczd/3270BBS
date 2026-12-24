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
