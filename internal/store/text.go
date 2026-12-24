package store

import (
	"regexp"
	"strings"
)

// A color tag is a word in double angle brackets. Unknown words are removed too.
var tagRE = regexp.MustCompile(`<</?[A-Za-z]+>>`)

// StripTags removes the color tags from a text.
func StripTags(s string) string { return tagRE.ReplaceAllString(s, "") }

// TagAt returns the color tag at the beginning of s, or "".
func TagAt(s string) string {
	if loc := tagRE.FindStringIndex(s); loc != nil && loc[0] == 0 {
		return s[:loc[1]]
	}
	return ""
}

// Words counts the words of a text. Color tags are not words.
func Words(s string) int { return len(strings.Fields(StripTags(s))) }

// Preview is the beginning of a text on one line.
func Preview(s string) string { return strings.Join(strings.Fields(StripTags(s)), " ") }
