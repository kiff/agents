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

// changed is a notice's change as KIFF is asked for it: without whose idea anything was, which only the owner's own session may say.
type changed struct {
	Agent string            `json:"agent"`
	From  string            `json:"from"`
	Put   []json.RawMessage `json:"put"`
	Away  []json.RawMessage `json:"away"`
	said  []rule
}

func readChange(raw json.RawMessage) (c changed, err error) {
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	c.said = make([]rule, len(c.Put)+len(c.Away))
	for i, r := range slices.Concat(c.Put, c.Away) {
		if err := json.Unmarshal(r, &c.said[i]); err != nil {
			return c, err
		}
	}
	for i := range c.Put {
		c.Put[i] = agreedPart(c.Put[i])
	}
	return c, nil
}

// ask is what KIFF is asked: the change, and each tool that grants give the taf, by the name the notice has for it and by KIFF's.
// delivers says that its owner gave an address, and never which: it may be all that changes.
func (c changed) ask(grants []tool.GrantTools, delivers bool) map[string]any {
	change := map[string]any{}
	if c.From != "" {
		change["from"] = c.From
	}
	if len(c.Put) > 0 {
		change["put"] = c.Put
	}
	if len(c.Away) > 0 {
		change["away"] = c.Away
	}
	ask := map[string]any{"agent_id": c.Agent, "change": change, "actions": everyAction(c.said, grants)}
	if delivers {
		ask["delivers"] = true
	}
	return ask
}

// covers are the tools the change's rules put on its Cards, by KIFF's name: what its one yes may connect (Tool.connections).
func (c changed) covers(grants []tool.GrantTools) map[string]bool {
	out := map[string]bool{}
	acts, _ := actionsFor(c.said[:len(c.Put)], grants)
	for _, a := range acts {
		out[a.Action] = true
	}
	return out
}

// Preview asks KIFF how the taf's rules would stand with change, for its notice (show.Previewer).
func (t *Tool) Preview(ctx context.Context, change json.RawMessage, delivers bool) (drafts.Preview, error) {
	c, err := readChange(change)
	if err != nil {
		return drafts.Preview{}, err
	}
	grants, no := t.grantsOf(ctx, c.Agent)
	if no != "" {
		return drafts.Preview{}, drafts.Refused("Not shown: " + no)
	}
	// Asked with what its draft will connect, so the preview says the apps it brings as the draft will.
	ask := c.ask(grants, delivers)
	if w := t.connections(ctx, c.Agent, c.covers(grants), true); len(w.named) > 0 {
		ask["connections"] = w.named
	}
	body, _ := json.Marshal(ask)
	p, err := t.svc.KIFF.Preview(ctx, t.key, body)
	if ke := (*kiffapi.Error)(nil); errors.As(err, &ke) && ke.Status < http.StatusInternalServerError {
		return drafts.Preview{}, drafts.Refused(refusedChange(ke, c.Agent))
	}
	return p, err
}

// grantsOf is every connection of agent's with its tools. no is why planque can't say them, for the agent.
func (t *Tool) grantsOf(ctx context.Context, agent string) (grants []tool.GrantTools, no string) {
	l, ok := t.granted.(grantLister)
	if !ok {
		return nil, "planque can't say which tools this taf has."
	}
	grants, err := l.AgentGrantTools(ctx, agent)
	if err != nil {
		return nil, "the taf's connections couldn't be read from planque. Do it again in a moment."
	}
	return grants, ""
}

// everyAction is each tool of the taf's connections, by KIFF's name and by the one its notice has for it: as said names it, else
// planque's own without the suffix that tells one connection's tools from another's. A look of the agent's own is among them only
// where said names it.
func everyAction(said []rule, grants []tool.GrantTools) []action {
	out, _ := actionsFor(said, grants)
	for _, g := range grants {
		if !knownStatus[g.Status] && !comingStatus[g.Status] {
			continue
		}
		for _, tl := range g.Tools {
			if !tl.Look && !slices.ContainsFunc(out, func(a action) bool { return a.Action == tl.Name }) {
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
