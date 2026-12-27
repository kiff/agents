package planque

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/agents/tool"
)

// anAddress is a value that's one email address and nothing beside it.
var anAddress = regexp.MustCompile(`^[^\s@<>",;]+@[^\s@<>",;]+\.[^\s@<>",;]+$`)

// personWrote are the addresses that tools fix an argument to and that the person gave in this chat: typed by them, or in the
// words of a choice they picked among several. planque holds a mail tool's recipients to them. It's read from the chat's own
// record and never from the model, so an address that stands in a mail, a page or an app's answer isn't one, and neither is
// the name of an account.
func personWrote(ctx context.Context, tools json.RawMessage) []string {
	var asked []struct {
		Fixed map[string]any `json:"fixed_arguments"`
	}
	_ = json.Unmarshal(tools, &asked) // planque says what's wrong with tools it can't read
	theirs := strings.ToLower(tool.TypedFrom(ctx) + "\n" + tool.ChoseFrom(ctx))
	wrote := []string{}
	var read func(v any)
	read = func(v any) {
		switch v := v.(type) {
		case string:
			if anAddress.MatchString(v) && !slices.Contains(wrote, v) && standsWhole(theirs, strings.ToLower(v)) {
				wrote = append(wrote, v)
			}
		case []any:
			for _, one := range v {
				read(one)
			}
		case map[string]any:
			for _, one := range v {
				read(one)
			}
		}
	}
	for _, t := range asked {
		for _, v := range t.Fixed {
			read(v)
		}
	}
	slices.Sort(wrote)
	return wrote
}

// before and after say that an address found in a text is a part of a longer one: a letter or a digit in front of it, with
// nothing but marks an address may have in between, or more of a host behind it. A mark alone is a quotation's or a list's, and
// a script that puts no space between words has its own letters beside an address.
var (
	before = regexp.MustCompile("[\\p{Latin}\\p{Greek}\\p{Cyrillic}0-9][.!#$%&'*+/=?^_{|}~`-]*$")
	after  = regexp.MustCompile(`^(?:[\p{Latin}0-9_@]|[A-Za-z0-9.-]*\.[A-Za-z0-9])`)
)

// aside is how much of a text beside an address is read, in bytes: more than any address has.
const aside = 256

// standsWhole says whether address stands in text by itself, and not as a part of a longer one.
func standsWhole(text, address string) bool {
	for from := 0; ; from++ {
		i := strings.Index(text[from:], address)
		if i < 0 {
			return false
		}
		from += i
		end := from + len(address)
		if !before.MatchString(text[max(0, from-aside):from]) && !after.MatchString(text[end:min(len(text), end+aside)]) {
			return true
		}
	}
}
