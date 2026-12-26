package tool

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// WordsOf are s's words: its runs of letters and digits, folded, so a name or a quote is found however it's written.
func WordsOf(s string) []string {
	return strings.FieldsFunc(strings.ToLower(norm.NFKC.String(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) })
}

// Joined is s's words with nothing between them: "Google Calendar" and googlecalendar are one name.
func Joined(s string) string { return strings.Join(WordsOf(s), "") }

// Holds says whether the joined text said has words in it. A language may write them with no space around, so any place counts.
func Holds(said, words string) bool {
	n := Joined(words)
	return n != "" && strings.Contains(said, n)
}
