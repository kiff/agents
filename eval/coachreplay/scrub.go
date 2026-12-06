package coachreplay

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
)

// Refused is the list of shapes a replay may never hold (refused.json, the
// same file as kiff/tafs contracts/coach-replay-refused.json): an address
// outside the fixture domains, and each pattern. Check refuses a replay that
// holds one; Scrub swaps each kind it knows for a fixture value that matches
// none of them.
//
//go:embed refused.json
var refusedJSON []byte

// Refused is refused.json, read.
type Refused struct {
	Address        string `json:"address"`
	AddressAllowed string `json:"address_allowed"`
	Refused        []struct {
		What    string `json:"what"`
		Pattern string `json:"pattern"`
	} `json:"refused"`
	Caught []string `json:"caught"`
	Kept   []string `json:"kept"`
}

type shape struct {
	what string
	re   *regexp.Regexp
}

var (
	refused        Refused
	shapes         []shape
	addressRe      *regexp.Regexp
	addressAllowed *regexp.Regexp
)

func init() {
	if err := json.Unmarshal(refusedJSON, &refused); err != nil {
		panic(fmt.Sprintf("coachreplay: refused.json: %v", err))
	}
	addressRe = regexp.MustCompile(refused.Address)
	addressAllowed = regexp.MustCompile(refused.AddressAllowed)
	for _, r := range refused.Refused {
		shapes = append(shapes, shape{r.What, regexp.MustCompile(r.Pattern)})
	}
}

// RefusedList is the shared list as this package reads it, for its self-test.
func RefusedList() Refused { return refused }

// Refuses says which refused shape s holds, or "" when none.
func Refuses(s string) string {
	for _, m := range addressRe.FindAllStringSubmatch(s, -1) {
		if len(m) > 1 && !addressAllowed.MatchString(m[1]) {
			return "an email address outside the fixture domains"
		}
	}
	for _, sh := range shapes {
		if sh.re.MatchString(s) {
			return sh.what
		}
	}
	return ""
}

// What Scrub swaps, each for a fixture value no refused shape matches.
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

// scrubber swaps each real value for a fixture, the same value always for
// the same fixture, so a replay still reads as one chat.
type scrubber struct {
	seen  map[string]string
	count map[string]int
}

func (s *scrubber) swap(kind string, fixture func(n int) string) func(string) string {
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

func (s *scrubber) text(v string) string {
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

// value scrubs every string in a decoded JSON value, keys included.
func (s *scrubber) value(v any) any {
	switch x := v.(type) {
	case string:
		return s.text(x)
	case []any:
		for i := range x {
			x[i] = s.value(x[i])
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[s.text(k)] = s.value(e)
		}
		return out
	}
	return v
}

func (s *scrubber) raw(b json.RawMessage) (json.RawMessage, error) {
	if len(b) == 0 {
		return b, nil
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return json.Marshal(s.value(v))
}

// Scrub swaps every email address, phone or card number, IBAN, uuid and
// token-shaped string in a replay for a fixture value: each string is scrubbed
// decoded, so an escape next to a value can't be eaten.
func Scrub(r Replay) (Replay, error) {
	s := &scrubber{seen: map[string]string{}, count: map[string]int{}}
	out := Replay{About: s.text(r.About), Source: r.Source}
	var err error
	if out.Recorded, err = s.raw(r.Recorded); err != nil {
		return r, fmt.Errorf("recorded: %w", err)
	}
	if out.State, err = s.raw(r.State); err != nil {
		return r, fmt.Errorf("state: %w", err)
	}
	for i, t := range r.Turns {
		nt := Turn{Owner: s.text(t.Owner), Text: s.text(t.Text)}
		for j, c := range t.Calls {
			in, err := s.raw(c.Input)
			if err != nil {
				return r, fmt.Errorf("turn %d, call %d: %w", i+1, j+1, err)
			}
			res, err := s.raw(c.Result)
			if err != nil {
				return r, fmt.Errorf("turn %d, call %d result: %w", i+1, j+1, err)
			}
			nt.Calls = append(nt.Calls, Call{Tool: c.Tool, Input: in, Result: res, IsError: c.IsError})
		}
		out.Turns = append(out.Turns, nt)
	}
	return out, Check(out)
}

// strings lists every string in a replay, decoded.
func (r Replay) strings() ([]string, error) {
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for k, e := range x {
				out = append(out, k)
				walk(e)
			}
		}
	}
	raw := func(b json.RawMessage) error {
		if len(b) == 0 {
			return nil
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		walk(v)
		return nil
	}
	out = append(out, r.About, r.Source)
	if err := raw(r.Recorded); err != nil {
		return nil, err
	}
	if err := raw(r.State); err != nil {
		return nil, err
	}
	for _, t := range r.Turns {
		out = append(out, t.Owner, t.Text)
		for _, c := range t.Calls {
			out = append(out, c.Tool)
			if err := raw(c.Input); err != nil {
				return nil, err
			}
			if err := raw(c.Result); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Check refuses a replay that holds any shape on the refused list. A person
// still reads a recorded replay before it is committed: Check is the net, not
// the read.
func Check(r Replay) error {
	all, err := r.strings()
	if err != nil {
		return err
	}
	for _, s := range all {
		if what := Refuses(s); what != "" {
			return fmt.Errorf("a replay holds %s", what)
		}
	}
	return nil
}
