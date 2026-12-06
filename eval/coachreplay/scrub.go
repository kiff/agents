package coachreplay

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The values a replay file may not hold: an email address outside
// example.com, a phone number, and anything shaped like a token, a key or an
// account's id. Scrub swaps each for a fixture value; Check refuses a file
// that still has one.
var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	phoneRe = regexp.MustCompile(`\+[1-9][0-9 ]{7,16}[0-9]`)
	uuidRe  = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	// A token: a known secret prefix, a JWT, or a long run of hex or base64.
	tokenRe      = regexp.MustCompile(`\b(?:(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{8,}|gh[pousr]_[A-Za-z0-9]{20,}|xox[abpr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}|[0-9a-f]{32,}|[A-Za-z0-9+/]{40,}={0,2})\b`)
	fixtureEmail = regexp.MustCompile(`@example\.com$`)
)

// Scrub swaps every email address, phone number, uuid and token-shaped string
// in a replay for a fixture value. The same value always gets the same
// fixture, so a replay still reads as one chat.
func Scrub(r Replay) (Replay, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	seen := map[string]string{}
	count := map[string]int{}
	swap := func(kind string, fixture func(n int) string) func(string) string {
		return func(v string) string {
			if kind == "email" && fixtureEmail.MatchString(v) {
				return v
			}
			if f, ok := seen[v]; ok {
				return f
			}
			count[kind]++
			f := fixture(count[kind])
			seen[v] = f
			return f
		}
	}
	s := string(b)
	s = tokenRe.ReplaceAllStringFunc(s, swap("token", func(n int) string { return fmt.Sprintf("tok_fixture_%d", n) }))
	s = uuidRe.ReplaceAllStringFunc(s, swap("uuid", func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }))
	s = emailRe.ReplaceAllStringFunc(s, swap("email", func(n int) string { return fmt.Sprintf("person%d@example.com", n) }))
	s = phoneRe.ReplaceAllStringFunc(s, swap("phone", func(n int) string { return fmt.Sprintf("+1555000%04d", n) }))
	var out Replay
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return r, fmt.Errorf("scrubbed replay: %w", err)
	}
	return out, Check(out)
}

// Check refuses a replay that holds an email address outside example.com, a
// phone number outside the fixture range, or a token-shaped string.
func Check(r Replay) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	s := string(b)
	for _, e := range emailRe.FindAllString(s, -1) {
		if !fixtureEmail.MatchString(e) {
			return fmt.Errorf("a replay holds an email address outside example.com")
		}
	}
	for _, p := range phoneRe.FindAllString(s, -1) {
		if !strings.HasPrefix(p, "+1555000") {
			return fmt.Errorf("a replay holds a phone number")
		}
	}
	if t := tokenRe.FindString(s); t != "" {
		return fmt.Errorf("a replay holds a token-shaped string")
	}
	return nil
}
