package output

import "strings"

// StripControl removes C0/C1 control characters (including ESC) from text that
// came from the API, so task, comment or check text cannot inject terminal
// escape sequences into table output. Tabs and newlines become spaces.
func StripControl(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			return -1
		default:
			return r
		}
	}, s)
}
