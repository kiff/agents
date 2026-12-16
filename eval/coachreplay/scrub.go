package coachreplay

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/kiff/agents/scrub"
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

// Scrub swaps every email address, phone or card number, IBAN, uuid and
// token-shaped string in a replay for a fixture value: each string is scrubbed
// decoded, so an escape next to a value can't be eaten.
func Scrub(r Replay) (Replay, error) {
	s := scrub.New()
	out := Replay{About: s.Text(r.About), Source: r.Source}
	var err error
	if out.Recorded, err = s.Raw(r.Recorded); err != nil {
		return r, fmt.Errorf("recorded: %w", err)
	}
	if out.State, err = s.Raw(r.State); err != nil {
		return r, fmt.Errorf("state: %w", err)
	}
	for i, t := range r.Turns {
		nt := Turn{Owner: s.Text(t.Owner), Text: s.Text(t.Text)}
		for j, c := range t.Calls {
			in, err := s.Raw(c.Input)
			if err != nil {
				return r, fmt.Errorf("turn %d, call %d: %w", i+1, j+1, err)
			}
			res, err := s.Raw(c.Result)
			if err != nil {
				return r, fmt.Errorf("turn %d, call %d result: %w", i+1, j+1, err)
			}
			nt.Calls = append(nt.Calls, Call{Tool: c.Tool, Input: in, Result: res, IsError: c.IsError, Partial: c.Partial})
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
