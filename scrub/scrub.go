// Package scrub masks what a kept record may never hold: an email address outside the fixture domains, a phone or
// card number, an IBAN, a uuid, a token-shaped string. Each is swapped for a fixture value, the same fixture for the
// same value within one Scrubber, so what's kept still reads as one record. A Coach replay (eval/coachreplay) and a
// kept call trace (agent, session.CallTrace) mask the same shapes.
package scrub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
)

// What a Scrubber swaps, each for a fixture value no shape of the replays' refused list matches.
var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	uuidRe  = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	tokenRe = regexp.MustCompile(`\b(?:kiff_(?:live|dev|oat|ort|claim)_[A-Za-z0-9_-]+|(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{8,}|(?:acct|cus|pi|ch|pm|sub|in|dp)_(?:[A-Za-z0-9]*[0-9][A-Za-z0-9]*|[A-Za-z0-9]{14,})\b|whsec_[A-Za-z0-9]{8,}|sk-ant-[A-Za-z0-9_-]{8,}|AIza[0-9A-Za-z_-]{20,}|github_pat_[A-Za-z0-9_]{8,}|gh[pousr]_[A-Za-z0-9]{20,}|xox[abpr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}(?:\.[A-Za-z0-9_-]{10,})?|[0-9a-f]{32,}|[A-Za-z0-9+/]{40,}={0,2})|-----BEGIN [A-Z ]+-----`)
	ibanRe  = regexp.MustCompile(`\b[A-Z]{2}[0-9]{2}(?: ?[A-Z0-9]){11,30}\b`)
	// A number a person could be reached or paid by: 9 digits or more, with
	// spaces, dots or dashes between them, with or without a leading +, or
	// with its area code in parentheses.
	numberRe = regexp.MustCompile(`\(\p{Nd}{2,4}\)[ .-]?\p{Nd}{3}[ .-]?\p{Nd}{3,4}|\+?\p{Nd}(?:[ .-]?\p{Nd}){8,}`)

	fixtureEmail = regexp.MustCompile(`@example\.(?:com|org|net)$`)
)

// Scrubber swaps each real value for a fixture, the same value always for the same fixture, so a record still reads
// as one.
type Scrubber struct {
	seen  map[string]string
	count map[string]int
}

// New is a Scrubber with nothing seen yet.
func New() *Scrubber { return &Scrubber{seen: map[string]string{}, count: map[string]int{}} }

func (s *Scrubber) swap(kind string, fixture func(n int) string) func(string) string {
	return func(v string) string {
		if f, ok := s.seen[v]; ok {
			return f
		}
		s.count[kind]++
		f := fixture(s.count[kind])
		s.seen[v] = f
		return f
	}
}

// Text is v with each shape swapped for its fixture.
func (s *Scrubber) Text(v string) string {
	v = tokenRe.ReplaceAllStringFunc(v, s.swap("token", func(n int) string { return fmt.Sprintf("tok_fixture_%d", n) }))
	v = uuidRe.ReplaceAllStringFunc(v, s.swap("uuid", func(n int) string { return fmt.Sprintf("uuid-fixture-%d", n) }))
	v = emailRe.ReplaceAllStringFunc(v, func(e string) string {
		if fixtureEmail.MatchString(e) {
			return e
		}
		return s.swap("email", func(n int) string { return fmt.Sprintf("person%d@example.com", n) })(e)
	})
	v = ibanRe.ReplaceAllStringFunc(v, s.swap("iban", func(n int) string { return fmt.Sprintf("IBAN-FIXTURE-%d", n) }))
	return numberRe.ReplaceAllStringFunc(v, s.swap("number", func(n int) string { return fmt.Sprintf("number-fixture-%d", n) }))
}

// Value scrubs every string in a decoded JSON value, keys included.
func (s *Scrubber) Value(v any) any {
	switch x := v.(type) {
	case string:
		return s.Text(x)
	case json.Number:
		// A number a person could be paid or reached by is masked as one in a string is (it becomes the fixture's string).
		if t := s.Text(x.String()); t != x.String() {
			return t
		}
		return x
	case []any:
		for i := range x {
			x[i] = s.Value(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[s.Text(k)] = s.Value(e)
		}
		return out
	}
	return v
}

// Raw scrubs an encoded JSON value: each string decoded, so an escape next to a value can't be eaten.
func (s *Scrubber) Raw(b json.RawMessage) (json.RawMessage, error) {
	if len(b) == 0 {
		return b, nil
	}
	// Numbers as written (UseNumber), so a long one is read whole, never rounded, and masked as text would be.
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(s.Value(v))
}
