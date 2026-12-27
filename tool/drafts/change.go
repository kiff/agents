package drafts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/tool"
)

// A change to a taf that has Cards: the notice says what its owner asked for and nothing else, KIFF puts that into its own copy of
// the rules, and the draft names the same change. So no rule that nobody mentioned passes through the model.

// rulesMoved is KIFF's code for a change read over rules that aren't in force any more.
const rulesMoved = "rules_moved"

// Preview asks KIFF how the taf's rules would stand with c, for its notice (show.Previewer).
func (t *Tool) Preview(ctx context.Context, change json.RawMessage, delivers bool) (drafts.Preview, error) {
	agent, ask, no := t.changing(ctx, change)
	if no != "" {
		return drafts.Preview{}, drafts.Refused("Not shown: " + no)
	}
	if delivers {
		ask["delivers"] = true
	}
	body, _ := json.Marshal(ask)
	p, err := t.svc.KIFF.Preview(ctx, t.key, body)
	if ke := (*kiffapi.Error)(nil); errors.As(err, &ke) && ke.Status < http.StatusInternalServerError {
		return drafts.Preview{}, drafts.Refused(refusedChange(ke, agent))
	}
	return p, err
}

// changing is what KIFF is asked for raw, a notice's change: the change without whose idea anything was, and each tool planque gives
// the taf, by the name the notice has for it and by KIFF's. no is why it can't be asked, for the agent.
func (t *Tool) changing(ctx context.Context, raw json.RawMessage) (agent string, ask map[string]any, no string) {
	var c struct {
		Agent string            `json:"agent"`
		From  string            `json:"from,omitempty"`
		Put   []json.RawMessage `json:"put,omitempty"`
		Away  []rule            `json:"away,omitempty"`
	}
	var away struct {
		Away json.RawMessage `json:"away"`
	}
	if json.Unmarshal(raw, &c) != nil || json.Unmarshal(raw, &away) != nil {
		return "", nil, "the notice's change can't be read. Show it again, then submit it."
	}
	l, ok := t.granted.(grantLister)
	if !ok {
		return "", nil, "planque can't say which tools this taf has."
	}
	grants, err := l.AgentGrantTools(ctx, c.Agent)
	if err != nil {
		return "", nil, "the taf's connections couldn't be read from planque. Do it again in a moment."
	}
	said, put := c.Away, make([]json.RawMessage, len(c.Put))
	for i, p := range c.Put {
		var r rule
		if json.Unmarshal(p, &r) != nil {
			return "", nil, "the notice's change can't be read. Show it again, then submit it."
		}
		said, put[i] = append(said, r), agreedPart(p)
	}
	change := map[string]any{}
	if c.From != "" {
		change["from"] = c.From
	}
	if len(put) > 0 {
		change["put"] = put
	}
	if len(c.Away) > 0 {
		change["away"] = away.Away
	}
	return c.Agent, map[string]any{"agent_id": c.Agent, "change": change, "actions": everyAction(said, grants)}, ""
}

// everyAction is each tool of the taf's connections, by KIFF's name and by the one its notice has for it: as said names it, else
// planque's own without the suffix that tells one connection's tools from another's.
func everyAction(said []rule, grants []tool.GrantTools) []action {
	out, _ := actionsFor(said, grants)
	for _, g := range grants {
		if !knownStatus[g.Status] && !comingStatus[g.Status] {
			continue
		}
		for _, tl := range g.Tools {
			if !slices.ContainsFunc(out, func(a action) bool { return a.Action == tl.Name }) {
				out = append(out, action{Tool: jobName(tl.Name, g.ID), On: g.Title, Action: tl.Name})
			}
		}
	}
	return out
}

// refusedChange is KIFF's refusal of a change, whole: each thing it named that isn't there or fits two, with what is, and each it
// can't hold.
func refusedChange(e *kiffapi.Error, agent string) string {
	switch {
	case e.Code == nothingToSign:
		return refusedRules(e, agent, "")
	case len(e.Problems) == 0 || string(e.Problems) == "null":
		return "Not shown: " + e.Error()
	}
	return fmt.Sprintf("Not shown: %s: %s. Name each as KIFF has it, or agree it with the owner as KIFF can hold it, then show the notice again.", e.Error(), e.Problems)
}
