package show

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/kiff/agents/model"
)

// A new taf's approval may hold the whole taf (Component.Taf), so that its owner's yes makes it, whatever is open then: tafs
// cloud keeps the card, makes the taf from it at the yes, and answers it with what came of it (Outcome), as a result is.

// whole is the result that an approval stands for: its taf, with the draft and the hour that the card itself says.
func (c Component) whole() Component {
	t := *c.Taf
	t.Draft, t.Cron, t.Once, t.Unscheduled = c.Draft, c.Cron, c.Once, c.Cron == "" && c.Once == ""
	if t.Agent == "" {
		t.Agent = c.Draft // KIFF's draft says whose it is
	}
	return Component{Type: "result", ID: c.ID, Text: "Ready.", Taf: &t, Tools: c.Tools} // its text is a result's own, which the owner never reads here
}

// wholeAtItsHour is the refusal of an approval that says when its new taf comes back and holds no taf: its owner would sign
// an hour and never read what each run looks at, and the taf wouldn't be made.
const wholeAtItsHour = "an approval with cron holds its taf, so its owner reads what each run looks at before they sign: add taf, with taf.check, the read that lists its open work (or taf.checks, for more than one list), or taf.timed for a job at set times"

// checkWhole says what's wrong with the taf an approval holds. The card says its draft and its hour, once.
func (c Component) checkWhole() error {
	t := c.Taf
	switch {
	case t == nil && len(c.Tools) > 0:
		return errors.New("tools stand beside taf, on the approval of a new taf that holds it")
	case t == nil:
		return nil
	case c.Draft == "":
		return errors.New("an approval that holds its taf names the taf's draft")
	case t.Improves != "":
		return errors.New("an approval holds a new taf: an improvement is shown as a result")
	case t.Draft != "" || t.Cron != "" || t.Once != "" || t.Unscheduled:
		return errors.New("the draft and the hour are the approval's own: leave taf.draft, taf.cron, taf.once and taf.unscheduled out, and say when it works with the approval's cron or once, or neither")
	}
	if err := c.whole().check(); err != nil {
		return errors.New(strings.NewReplacer("taf.cron", "cron", "taf.once", "once").Replace(err.Error()))
	}
	return nil
}

// Drawn is the approvals that stand in a session, each by its new taf's draft. The calls of one turn run beside each other.
type Drawn struct {
	mu  sync.Mutex
	all map[string]drawn
}

type drawn struct {
	card Component
	made bool // answered with the taf it made
}

// DrawnIn is the first approval that msgs shows for each draft, but for one that was refused as it was shown.
func DrawnIn(msgs []model.Message) *Drawn {
	calls, all := map[string]Component{}, map[string]drawn{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch b.Kind {
			case model.ToolUse:
				if b.Tool != Name {
					continue
				}
				if c, err := Parse(b.Input); err == nil && c.Type == "approval" && c.Draft != "" {
					calls[b.CallID] = c
				}
			case model.ToolResult:
				c, ok := calls[b.CallID]
				if !ok || b.IsError {
					continue
				}
				d, stood := all[c.Draft]
				if !stood {
					d.card = c
				}
				d.made = d.made || c.Taf != nil && saysMade(b.Result)
				all[c.Draft] = d
			}
		}
	}
	return &Drawn{all: all}
}

// saysMade reports whether a card's result says that its taf was made.
func saysMade(result string) bool {
	var a struct {
		Answer Outcome `json:"answer"`
	}
	return json.Unmarshal([]byte(result), &a) == nil && a.Answer.TafID != ""
}

type drawnKey struct{}

// WithDrawn marks ctx with the approvals that stand in the session. Set by the agent's loop, never by the model.
func WithDrawn(ctx context.Context, d *Drawn) context.Context {
	return context.WithValue(ctx, drawnKey{}, d)
}

func drawnFrom(ctx context.Context) *Drawn {
	if d, ok := ctx.Value(drawnKey{}).(*Drawn); ok && d != nil {
		return d
	}
	return &Drawn{all: map[string]drawn{}}
}

// madeAlready refuses a result for a new taf that its approval made.
func (d *Drawn) madeAlready(c Component) error {
	if c.Type != "result" || c.Taf == nil || c.Taf.Improves != "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := d.all[c.Taf.Draft]; a.made {
		return fmt.Errorf("draft %s's taf is set up already, by its approval %s: it needs no result", c.Taf.Draft, a.card.ID)
	}
	return nil
}

// stand puts an approval in the session for its draft, as the last thing before it's shown. It refuses one whose draft stands on
// another card already with something else to make: a yes names the draft and not the card, so it would have two answers.
func (d *Drawn) stand(c Component) error {
	if c.Type != "approval" || c.Draft == "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.all[c.Draft]
	if !ok {
		d.all[c.Draft] = drawn{card: c}
		return nil
	}
	if c.Taf == nil && a.card.Taf == nil || c.makes() == a.card.makes() {
		return nil
	}
	return fmt.Errorf("draft %s stands on approval %s already, with another taf or another hour, and a yes to it makes that one. "+
		"What changed takes a draft of its own: submit it again, and show the approval with the new draft", c.Draft, a.card.ID)
}

// makes is all that a yes to an approval sets up, to hold one card against another.
func (c Component) makes() string {
	tools := slices.Clone(c.Tools)
	slices.Sort(tools)
	b, _ := json.Marshal([]any{c.Taf, strings.Join(tools, " "), c.Cron, c.Once, c.HandsOff, c.AtSetup})
	return string(b)
}

// TakesFrom says why c doesn't take answer from who sends it: a service (service), or the person whose run it is. The owner never
// answers in a service's place, nor a service in theirs. An approval that holds its taf takes either: the owner's own word, as
// any approval, or, from the service that made the taf, what came of it.
func TakesFrom(c Component, answer json.RawMessage, service bool) error {
	outcome := isOutcome(answer)
	switch {
	case c.Type == "approval" && c.Taf != nil && service == outcome:
		return nil
	case c.Type == "approval" && c.Taf != nil:
		return errors.New("an approval that holds its taf takes the person's own word (requester), or what came of it from the service that made the taf (answered_by)")
	case slices.Contains(ByService, c.Type) && !service:
		return fmt.Errorf("a %s is answered by the service that hands the owner over (answered_by), not by the person", c.Type)
	case !slices.Contains(ByService, c.Type) && service:
		return fmt.Errorf("a %s is answered by the person whose run it is (requester), not by a service", c.Type)
	}
	return nil
}

// isOutcome reports whether answer is an object, as an Outcome is, and not the words of a person's answer.
func isOutcome(answer json.RawMessage) bool {
	return strings.HasPrefix(strings.TrimSpace(string(answer)), "{")
}
