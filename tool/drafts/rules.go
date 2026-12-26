package drafts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// A draft made from the rules notice the owner was shown (kiff/cloud, "From rules, in place of Cards"). The model names the
// notice and nothing else: the rules are read from the chat's own record, KIFF writes the Cards from them, and answers what
// they hold. tafs cloud then holds that to the same notice, so nobody writes a rule a second time.

// rule is a rule as the notice shows it, as far as this tool reads one.
type rule struct {
	Tool     string    `json:"tool"`
	On       string    `json:"on"`
	EachCall string    `json:"each_call"`
	Asked    string    `json:"asked"`
	Purchase *struct{} `json:"purchase"`
}

// notAgreed are what stands beside a rule on a notice and is no part of what was agreed: whose idea it was is said to KIFF on
// the owner's own session, and never by the agent (tafs cloud, from what they typed).
var notAgreed = []string{"asked", "suggested"}

// ReadsNotice is whether this call drafts from the chat's rules notice (tool.NoticeReader).
func (t *Tool) ReadsNotice(input json.RawMessage) bool {
	var in struct {
		Notice string `json:"notice"`
	}
	return json.Unmarshal(input, &in) == nil && in.Notice != ""
}

// fromNotice makes the draft from the notice's rules, over the tools planque gives the taf.
func (t *Tool) fromNotice(ctx context.Context, agent, label, id string) (tool.Result, error) {
	refuse := func(format string, a ...any) (tool.Result, error) {
		return tool.Result{Text: "Not submitted: " + fmt.Sprintf(format, a...), IsError: true}, nil
	}
	n, ok, err := tool.NoticeFrom(ctx)
	switch {
	case err != nil:
		return tool.Result{}, err
	case !ok || n.ID == "":
		return refuse("this chat shows no rules notice. Show it first (notice, with rules), then submit it by its id.")
	case n.ID != id:
		return refuse("the newest rules notice in this chat is %q, and the owner's yes is for that one. Submit it, or show %q again first.", n.ID, id)
	}
	if len(n.Rules) == 0 {
		return t.submitNoTools(ctx, agent, label, nil) // a taf with no app: an agent with no Card
	}
	rules, sent := make([]rule, len(n.Rules)), make([]json.RawMessage, len(n.Rules))
	for i, raw := range n.Rules {
		if err := json.Unmarshal(raw, &rules[i]); err != nil || rules[i].EachCall == "" {
			return refuse("rule %d of notice %q isn't in the shape KIFF writes Cards from. Show the notice again with each rule as {tool, each_call, limits?}, then submit it.", i+1, id)
		}
		if slices.ContainsFunc(slices.Collect(maps.Values(itemCardActions)), func(own []string) bool { return slices.Contains(own, rules[i].Tool) }) {
			return refuse("%s is the taf's own list, which needs no Card and so no rule. Show the notice again without it (rules [] when nothing else is left), then submit it.", rules[i].Tool)
		}
		sent[i] = agreedPart(raw)
	}
	l, ok := t.granted.(grantLister)
	if !ok {
		return refuse("planque can't say which tools this taf has.")
	}
	grants, err := l.AgentGrantTools(ctx, agent)
	if err != nil {
		return refuse("the taf's connections couldn't be read from planque. Submit it again in a moment.")
	}
	actions, bare := actionsFor(rules, grants)
	if len(bare) > 0 {
		return refuse("no connection of this taf gives it %s. Its tools are %s. Show the notice again with a rule for each tool it has, by planque's name for it, then submit it.", strings.Join(bare, ", "), strings.Join(toolNames(grants), ", "))
	}
	answered, known := tool.AnsweredFrom(ctx)
	if stops := stopsPurchase(rules, grants, func(quote string) bool { return tool.Holds(tool.Joined(answered), quote) || !known && quote != "" }); len(stops) > 0 {
		return refuse("the purchase goes by itself, and %s of the same browser would ask before every call: it would stop at a page each time, and nothing here shows that the owner chose that. "+
			"Show notice %q again under the same id, with each_call runs there, then submit it. What KIFF asks about by itself it still asks. "+
			"Where they did choose to be asked before it, keep asks, and copy into that rule's asked the words they typed, or the choice they picked on a question (type questions) about just that: a yes to a whole card isn't one. "+
			"You may ask them that once.", strings.Join(stops, ", "), id)
	}
	covered := map[string]bool{}
	for _, a := range actions {
		covered[a.Action] = true
	}
	conns := t.connections(ctx, agent, covered)
	connects := conns.named
	for {
		ask := map[string]any{"agent_id": agent, "label": label, "rules": sent, "actions": actions}
		if len(connects) > 0 {
			ask["connections"] = connects
		}
		body, _ := json.Marshal(ask)
		d, err := t.svc.Submit(ctx, t.tenant, t.key, body, submitted(ctx, label))
		var ke *kiffapi.Error
		switch {
		case errors.As(err, &ke) && ke.Code == connectsNewTaf && len(connects) > 0:
			connects = nil // a change to a taf at work: its new app has an approval of its own
			continue
		case errors.As(err, &ke):
			return tool.Result{Text: refusedRules(ke, id) + map[bool]string{true: conns.bare}[ke.Status == http.StatusBadRequest && len(connects) > 0], IsError: true}, nil
		case err != nil:
			return tool.Result{}, err
		}
		where, first := deliveredOn(ctx, d.Missing, n)
		d.Missing = nil // tafs cloud's to give: the model hears of the address alone, in words
		b, _ := json.Marshal(d)
		if asks := asksInstead(rules, actions, d.Holds); len(asks) > 0 {
			// Known here, before any approval is drawn: the owner reads it on the notice, and never on a card that comes back.
			return tool.Result{Text: string(b) + goesWithIt(d.LeftOut) + fmt.Sprintf("\nKIFF will ask before every call of %s, though the notice says it runs. Ask the owner for no figure to change that, but for one: where it moves money and you haven't proposed a total yet, propose one once, theirs to change or refuse. Any other figure is theirs to bring. A purchase goes by itself only on an account where KIFF pays it so: for one named here, no figure changes that, and each purchase asks. "+
				"Show no approval yet. Show notice %q again under the same id, with that total, or else with each_call asks there and saying that KIFF asks them first each time, and every figure they gave as it is, then submit it again.", strings.Join(asks, ", "), id) + where}, nil
		}
		if first {
			return tool.Result{Text: string(b) + goesWithIt(d.LeftOut) + where}, nil
		}
		text := string(b) + onEach(rules, actions) + goesWithIt(d.LeftOut) + where + t.next(ctx, d, nil, len(connects) > 0)
		if !d.Revision {
			text += conns.left
		}
		return tool.Result{Text: text}, nil
	}
}

// deliveredOn says what comes of the address a notice's purchases need, and whether the model still has to ask for it: only
// where KIFF waits for one, since a taf at work keeps the one it was signed with. The notice's own stands, then the one the
// owner keeps. With neither it's known here, so it's asked with what else there is to ask, before any approval.
func deliveredOn(ctx context.Context, missing []string, n tool.Notice) (says string, ask bool) {
	if n.Delivers || !slices.Contains(missing, "deliver_to") {
		return "", false
	}
	if _, saved := run.DeliverToFrom(ctx); saved {
		return deliversSaved, false
	}
	return fmt.Sprintf("\nNobody has said where what it buys is delivered, and the owner keeps no one address to use. Show no approval yet. Where they already said it in this chat, take it from there; "+
		"else ask them once, with whatever else is still to ask. Their answer is for this taf, and they needn't save it anywhere. Then show notice %q again under the same id, with it in deliver_to beside the same rules, and submit it again.", n.ID), true
}

// agreedPart is a notice's rule without what stands beside it, every other field as it was shown.
func agreedPart(raw json.RawMessage) json.RawMessage {
	var r map[string]json.RawMessage
	if json.Unmarshal(raw, &r) != nil {
		return raw
	}
	for _, k := range notAgreed {
		delete(r, k)
	}
	var limits []map[string]json.RawMessage
	if json.Unmarshal(r["limits"], &limits) == nil && limits != nil {
		for _, l := range limits {
			for _, k := range notAgreed {
				delete(l, k)
			}
		}
		r["limits"], _ = json.Marshal(limits)
	}
	out, _ := json.Marshal(r)
	return out
}

// action is which of the account's tools a rule is for, beside the rules, as KIFF takes it: nobody agreed to that name.
type action struct {
	Tool   string `json:"tool"`
	On     string `json:"on,omitempty"`
	Action string `json:"action"`
}

// actionsFor pairs each rule with the taf's own tools, by planque's list of its connections, and names the rules that are for
// none. A connection that's over gives no tool. Each goes by its connection's name, planque's own, so KIFF can say which one to
// choose; one rule for the same tool of two connections is for both, unless it says on.
func actionsFor(rules []rule, grants []tool.GrantTools) (out []action, bare []string) {
	for _, r := range rules {
		found := false
		for _, g := range grants {
			if !knownStatus[g.Status] && !comingStatus[g.Status] || r.On != "" && r.On != g.Title {
				continue
			}
			for _, tl := range g.Tools {
				if named(r.Tool, tl, g.ID) {
					if a := (action{Tool: r.Tool, On: g.Title, Action: tl.Name}); !slices.Contains(out, a) {
						out = append(out, a)
					}
					found = true
				}
			}
		}
		if !found {
			name := strconv.Quote(r.Tool)
			if r.On != "" {
				name += " on " + strconv.Quote(r.On)
			}
			bare = append(bare, name)
		}
	}
	return out, bare
}

// onEach names, for Coach, each rule that says no connection and covers its tool on more than one. KIFF's lines name every one,
// so the owner signs what they read. This is for the owner who said one, and whose notice didn't.
func onEach(rules []rule, actions []action) string {
	var said []string
	for _, r := range rules {
		var on []string
		for _, a := range actions {
			if r.On == "" && a.Tool == r.Tool && !slices.Contains(on, strconv.Quote(a.On)) {
				on = append(on, strconv.Quote(a.On))
			}
		}
		if len(on) > 1 {
			said = append(said, r.Tool+" on "+strings.Join(on, " and "))
		}
	}
	if len(said) == 0 {
		return ""
	}
	return "\nOne rule covers " + strings.Join(said, "; ") + ". That's right where the owner meant each of them. Where they said one, show the notice again with on, that connection's title, before any approval."
}

var numbered = regexp.MustCompile(`^\d{0,2}$`)

// named says whether a rule's tool is tl: by planque's own name, by KIFF's, or by KIFF's without the suffix planque gives a
// connection's tools ("send_reminder" for "send_reminder_3qa1"), as tafs cloud pairs them (kiff/tafs rules.ts, ruleOf).
func named(ruled string, tl tool.GrantTool, grant string) bool {
	want, name := strings.ToLower(ruled), strings.ToLower(tl.Name)
	if want == name || want == strings.ToLower(tl.Tool) {
		return true
	}
	at := strings.LastIndex(name, grantSuffix(grant))
	if grantSuffix(grant) == "" || at <= 0 || !numbered.MatchString(name[at+5:]) {
		return false
	}
	job := name[:at]
	// planque cuts a long name so that it fits with its suffix.
	return want == job || at == 59-len(name[at+5:]) && strings.HasPrefix(want, job)
}

// grantSuffix is the suffix planque gives a grant's tools in KIFF: _ and the first four letters or digits of its id.
func grantSuffix(id string) string {
	four := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(strings.TrimPrefix(id, "grt_")))
	if len(four) < 4 {
		return ""
	}
	return "_" + four[:4]
}

func toolNames(grants []tool.GrantTools) (out []string) {
	for _, g := range grants {
		for _, n := range g.Names {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// stopsPurchase names the rules that ask before every call of a tool beside a purchase that goes by itself, on the connection
// that pays, and that their owner didn't choose: theirs has a quote of what they typed or picked (theirs). Whose tool it is goes
// by planque's list of the connection, never by its name; another connection's rules, and those beside a purchase that asks,
// are as they were written.
func stopsPurchase(rules []rule, grants []tool.GrantTools, theirs func(quote string) bool) (out []string) {
	of := func(r rule, g tool.GrantTools) bool {
		return (r.On == "" || r.On == g.Title) && slices.ContainsFunc(g.Tools, func(tl tool.GrantTool) bool { return named(r.Tool, tl, g.ID) })
	}
	for _, g := range grants {
		if !knownStatus[g.Status] && !comingStatus[g.Status] || !slices.ContainsFunc(rules, func(r rule) bool { return r.Purchase != nil && r.EachCall == "runs" && of(r, g) }) {
			continue
		}
		for _, r := range rules {
			if r.Purchase == nil && r.EachCall == "asks" && of(r, g) && !theirs(r.Asked) && !slices.Contains(out, r.Tool) {
				out = append(out, r.Tool)
			}
		}
	}
	return out
}

// goesWithIt tells the model what a change takes with it that its rules don't mention: a figure, a tool, or that one goes ahead
// by itself. Whether the owner meant that is for the model to know from what they said, and theirs to read before they sign.
func goesWithIt(left []drafts.LeftOut) string {
	if len(left) == 0 {
		return ""
	}
	return "\nleft_out is what this taf has today and these rules leave out: on the owner's yes it ends. An action with a limit is a figure, one with each_call goes ahead by itself today " +
		"and would ask about every call, and one alone is a tool. Before any approval: what they didn't ask to end goes back into the notice, shown again under the same id, and is submitted again; " +
		"what they did ask to end is said in the notice's text."
}

// asksInstead names the rules that say their tool runs where KIFF asks before every call of it, a purchase's too: whether one
// goes by itself on this account is KIFF's to say.
func asksInstead(rules []rule, actions []action, holds []drafts.Held) (out []string) {
	for _, r := range rules {
		if r.EachCall != "runs" {
			continue
		}
		if slices.ContainsFunc(actions, func(a action) bool {
			return a.Tool == r.Tool && (r.On == "" || a.On == r.On) && slices.ContainsFunc(holds, func(h drafts.Held) bool { return strings.EqualFold(h.Action, a.Action) && h.EachCall == "asks" })
		}) {
			out = append(out, r.Tool)
		}
	}
	return out
}

// refusedRules is KIFF's refusal of a draft of rules, whole: every rule it can't hold, with what it can.
func refusedRules(e *kiffapi.Error, notice string) string {
	if len(e.Problems) == 0 || bytes.Equal(e.Problems, []byte("null")) {
		return e.Error()
	}
	return fmt.Sprintf("%s: %s. Nothing was drafted. Agree each with the owner as KIFF can hold it, show notice %q again under the same id, then submit it.", e.Error(), e.Problems, notice)
}
