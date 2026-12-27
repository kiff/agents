package show

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Change is what a notice puts on the Cards of a taf that has some, and what it takes off them. It holds what its owner asked for
// and nothing else: KIFF keeps every other rule from its own copy. A whole list, written anew at each change, once moved figures
// that nobody had mentioned.
type Change struct {
	Agent string `json:"agent"`
	// From is KIFF's digest of the rules that the change was read over, and never the agent's to say: the draft names it, so that a
	// change is made on what the owner was shown.
	From string `json:"from,omitempty"`
	// Put is a rule for each tool that something changes on, with the fields that change and no other. A limit takes the place of
	// the one with its name (Away.Limit), or is one more; a tool that has no rule has its whole one here.
	Put  []Rule `json:"put,omitempty"`
	Away []Away `json:"away,omitempty"`
}

// Away is a tool that the taf is to lose or, with Limit, one limit of a tool that stays.
type Away struct {
	Tool  string     `json:"tool"`
	On    string     `json:"on,omitempty"`
	Limit *LimitName `json:"limit,omitempty"`
}

// LimitName tells a tool's limits apart: what each counts, over which time, what happens past it, and for each of what. The figure is
// no part of it. Two limits on the money of one day are two names, where one asks and the other refuses.
type LimitName struct {
	Of     string `json:"of"`
	Window string `json:"window"`
	Past   string `json:"past"`
	Per    string `json:"per,omitempty"`
}

func (l Limit) name() LimitName { return LimitName{l.Of, l.Window, l.Past, l.Per} }

// Standing is KIFF's answer to a change: every rule as it would stand, in KIFF's own words, and which of them it leaves as they are.
type Standing struct {
	Rules  []json.RawMessage
	Digest string // of the rules in force that it was read over
	Stays  []Stays
}

// Stays says of one rule, at its place in Standing.Rules, what the change leaves as it is: the rule but for its limits, and each
// limit by its place.
type Stays struct {
	EachCall bool  `json:"each_call"`
	Limits   []int `json:"limits"`
}

// Previewer asks KIFF how a taf's rules would stand with a change, and signs nothing. A refusal is a Refused, for the agent to read.
type Previewer interface {
	Preview(ctx context.Context, c Change, delivers bool) (Standing, error)
}

// Refused is a change that can't be made as it was said, in words for the agent.
type Refused string

func (r Refused) Error() string { return string(r) }

// checkChange finds all that's wrong with the shape of a change. What it names is held against the rules in force by KIFF alone.
func (c *Change) check(f *faults) {
	if strings.TrimSpace(c.Agent) == "" {
		f.add("", "change names the taf by its agent, as its page or its list has it")
	}
	checkRules(c.Put, true, f)
	for i, a := range c.Away {
		at := fmt.Sprintf("away %d (%s)", i+1, a.Tool)
		if strings.TrimSpace(a.Tool) == "" {
			f.add(at, "it names a tool by planque's name for it")
		}
		if l := a.Limit; l != nil && (l.Of == "" || l.Window == "" || l.Past == "") {
			f.add(at, "a limit is named by its of, window and past, and by its per where it has one. With no limit there the whole tool goes")
		}
	}
}

// stand puts on the notice the rules as KIFF says that they'd stand, each marked where the change leaves it as it is. Whose idea a
// rule or a limit was is said of what the change put, and of nothing that its owner signed before.
func (c *Component) stand(s Standing, f *faults) error {
	if len(s.Stays) != len(s.Rules) || s.Digest == "" {
		return errors.New("show: KIFF's answer to a change doesn't say what stays")
	}
	rules := make([]Rule, len(s.Rules))
	for i, raw := range s.Rules {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields() // a field lost here would be a rule the owner never read
		if err := dec.Decode(&rules[i]); err != nil {
			return fmt.Errorf("show: a rule of KIFF's answer to a change: %w", err)
		}
		r := &rules[i]
		r.Stays = s.Stays[i].EachCall
		for _, j := range s.Stays[i].Limits {
			if j < 0 || j >= len(r.Limits) {
				return errors.New("show: KIFF's answer to a change names a limit that isn't there")
			}
			r.Limits[j].Stays = true
		}
	}
	for _, p := range c.Change.Put {
		for i := range rules {
			if r := &rules[i]; r.Tool == p.Tool && r.On == p.On {
				r.whoseIdea(p)
			}
		}
	}
	c.Rules, c.Change.From = rules, s.Digest
	for i, r := range rules {
		if at := fmt.Sprintf("rule %d (%s)", i+1, r.Tool); r.For != nil && !another(rules, r, *r.For) {
			f.add(at, forAnother)
		}
	}
	checkDelivery(c.DeliverTo, rules, f)
	return nil
}

// whoseIdea takes from p, as the agent wrote it, whose idea each part was that the change put.
func (r *Rule) whoseIdea(p Rule) {
	if !r.Stays {
		r.Asked, r.Suggested, r.For = p.Asked, p.Suggested, p.For
		if r.Purchase != nil && p.Purchase != nil {
			r.Purchase.Asked, r.Purchase.Suggested = p.Purchase.Asked, p.Purchase.Suggested
		}
	}
	for j := range r.Limits {
		for _, l := range p.Limits {
			if !r.Limits[j].Stays && r.Limits[j].name() == l.name() {
				r.Limits[j].Asked, r.Limits[j].Suggested = l.Asked, l.Suggested
			}
		}
	}
}

// wrote are the rules on c that the agent wrote: what a change puts, or a new taf's. That one stays is never the agent's to say.
func (c *Component) wrote() []Rule {
	rules := c.Rules
	if c.Change != nil {
		rules = c.Change.Put
	}
	for i := range rules {
		rules[i].Stays = false
		for j := range rules[i].Limits {
			rules[i].Limits[j].Stays = false
		}
	}
	return rules
}

// standing asks KIFF how the taf's rules would stand with the change on c, and puts them there. says is why they can't, for the agent.
func (t Tool) standing(ctx context.Context, c *Component) (says string, err error) {
	if t.previews == nil {
		return "a change to a taf's rules can't be shown here", nil
	}
	c.Change.From = ""
	s, err := t.previews.Preview(ctx, *c.Change, c.DeliverTo != nil)
	if no := Refused(""); errors.As(err, &no) {
		return string(no), nil
	}
	if err != nil {
		return "", err
	}
	var f faults
	if err := c.stand(s, &f); err != nil {
		return "", err
	}
	if err := f.err(*c); err != nil {
		return err.Error(), nil
	}
	return "", nil
}
