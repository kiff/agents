package coachreplay

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The values a replay may not hold: an email address outside example.com, a
// phone number, a card number, an IBAN, and anything shaped like a token, a
// key or an account's id. Scrub swaps each for a fixture value in every
// string of the replay, decoded; Check refuses a replay that still has one.
var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	uuidRe  = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	// A token: KIFF's own key, session, OAuth and claim prefixes, a known
	// vendor secret prefix, a JWT, or a long run of hex or base64.
	tokenRe = regexp.MustCompile(`\b(?:kiff_(?:live|dev|oat|ort|claim)_[A-Za-z0-9_-]+|(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{8,}|gh[pousr]_[A-Za-z0-9]{20,}|xox[abpr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}|[0-9a-f]{32,}|[A-Za-z0-9+/]{40,}={0,2})`)
	ibanRe  = regexp.MustCompile(`\b[A-Z]{2}[0-9]{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,4})?\b`)
	// A number a person could be reached or paid by: 9 or more digits, with
	// spaces, dots or dashes between them, with or without a leading +.
	numberRe = regexp.MustCompile(`\+?[0-9](?:[ .-]?[0-9]){8,}`)

	fixtureEmail = regexp.MustCompile(`@example\.com$`)
	fixturePhone = "+1555000"
	fixtureUUID  = regexp.MustCompile(`^00000000-0000-4000-8000-0000000000[0-9]{2}$`)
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
	v = uuidRe.ReplaceAllStringFunc(v, func(u string) string {
		if fixtureUUID.MatchString(u) {
			return u
		}
		return s.swap("uuid", func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-0000000000%02d", n) })(u)
	})
	v = emailRe.ReplaceAllStringFunc(v, func(e string) string {
		if fixtureEmail.MatchString(e) {
			return e
		}
		return s.swap("email", func(n int) string { return fmt.Sprintf("person%d@example.com", n) })(e)
	})
	v = ibanRe.ReplaceAllStringFunc(v, s.swap("iban", func(n int) string { return fmt.Sprintf("IBAN-FIXTURE-%d", n) }))
	return outsideUUIDs(v, func(part string) string {
		return numberRe.ReplaceAllStringFunc(part, func(p string) string {
			if strings.HasPrefix(p, fixturePhone) {
				return p
			}
			return s.swap("number", func(n int) string { return fmt.Sprintf("%s%04d", fixturePhone, n) })(p)
		})
	})
}

// outsideUUIDs applies f to the parts of v between its uuids, which are
// already fixtures by then: a uuid's digits aren't a phone number.
func outsideUUIDs(v string, f func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range uuidRe.FindAllStringIndex(v, -1) {
		b.WriteString(f(v[last:m[0]]))
		b.WriteString(v[m[0]:m[1]])
		last = m[1]
	}
	b.WriteString(f(v[last:]))
	return b.String()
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
	out = append(out, r.About)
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

// Check refuses a replay that holds an email address outside example.com, a
// phone or card number outside the fixture range, an IBAN, a uuid that isn't
// a fixture, or a token-shaped string. A person still reads a recorded replay
// before it is committed: Check is the net, not the read.
func Check(r Replay) error {
	all, err := r.strings()
	if err != nil {
		return err
	}
	for _, s := range all {
		for _, e := range emailRe.FindAllString(s, -1) {
			if !fixtureEmail.MatchString(e) {
				return fmt.Errorf("a replay holds an email address outside example.com")
			}
		}
		for _, u := range uuidRe.FindAllString(s, -1) {
			if !fixtureUUID.MatchString(u) {
				return fmt.Errorf("a replay holds a uuid that isn't a fixture")
			}
		}
		if tokenRe.MatchString(s) {
			return fmt.Errorf("a replay holds a token-shaped string")
		}
		if ibanRe.MatchString(s) {
			return fmt.Errorf("a replay holds an IBAN")
		}
		for _, n := range numberRe.FindAllString(uuidRe.ReplaceAllString(s, " "), -1) {
			if !strings.HasPrefix(n, fixturePhone) {
				return fmt.Errorf("a replay holds a phone or card number")
			}
		}
	}
	return nil
}
