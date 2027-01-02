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

	"github.com/kiff/agents/currency"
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
	Stays    bool      `json:"stays"`
	Purchase *struct{} `json:"purchase"`
	Limits   []limit   `json:"limits"`
}

// limit is one of its figures: whether it's the agent's own, and none that the owner typed (tool/show's ownFigures).
type limit struct {
	Suggested bool `json:"suggested"`
}

// notAgreed are what stands beside a rule on a notice and is no part of what was agreed: whose idea it was, and what it's for,
// is said to KIFF on the owner's own session, and never by the agent (tafs cloud, from what they typed).
var notAgreed = []string{"asked", "for", "suggested"}

// ReadsNotice is whether this call drafts from the chat's rules notice (tool.NoticeReader).
func (t *Tool) ReadsNotice(input json.RawMessage) bool {
	var in struct {
		Notice string `json:"notice"`
	}
	return json.Unmarshal(input, &in) == nil && in.Notice != ""
}

// fromNotice makes the draft from the notice's rules, over the tools planque gives the taf.
func (t *Tool) fromNotice(ctx context.Context, agent, label, id string) (tool.Result, error) {
	refuse := func(why, format string, a ...any) (tool.Result, error) {
		return tool.Result{Text: "Not submitted: " + fmt.Sprintf(format, a...), IsError: true, Refused: []string{why}}, nil
	}
	n, ok, err := tool.NoticeFrom(ctx)
	switch {
	case err != nil:
		return tool.Result{}, err
	case !ok || n.ID == "":
		return refuse("no_notice", "this chat shows no rules notice. Show it first (notice, with rules), then submit it by its id.")
	case n.ID != id:
		return refuse("older_notice", "the newest rules notice in this chat is %q, and the owner's yes is for that one. Submit it, or show %q again first.", n.ID, id)
	}
	if len(n.Rules) == 0 && n.Change == nil {
		return t.submitNoTools(ctx, agent, label, nil) // a taf with no app: an agent with no Card
	}
	rules, sent := make([]rule, len(n.Rules)), make([]json.RawMessage, len(n.Rules))
	for i, raw := range n.Rules {
		if err := json.Unmarshal(raw, &rules[i]); err != nil || rules[i].EachCall == "" {
			return refuse("rule_shape", "rule %d of notice %q isn't in the shape KIFF writes Cards from. Show the notice again with each rule as {tool, each_call, limits?}, then submit it.", i+1, id)
		}
		// One that stays was signed on a Card when such a list had one.
		if !rules[i].Stays && slices.ContainsFunc(slices.Collect(maps.Values(itemCardActions)), func(own []string) bool { return slices.Contains(own, rules[i].Tool) }) {
			return refuse("rule_own_list", "%s is the taf's own list, which needs no Card and so no rule. Show the notice again without it (rules [] when nothing else is left), then submit it.", rules[i].Tool)
		}
		sent[i] = agreedPart(raw)
	}
	grants, no := t.grantsOf(ctx, agent)
	if no != "" {
		return refuse("connections_unread", "%s", no)
	}
	actions, bare := actionsFor(rules, grants)
	if len(bare) > 0 && n.Change == nil { // a rule that stays may be for an app that isn't connected now
		says, why := noTool(bare, grants, agent, id)
		return tool.Result{Text: "Not submitted: " + says, IsError: true, Refused: why}, nil
	}
	picks, known := tool.PickedFrom(ctx)
	typed := tool.Joined(tool.TypedFrom(ctx))
	theirs := func(r rule, tools []tool.GrantTool, grant string) bool {
		return r.Stays || tool.Holds(typed, r.Asked) || pickedAsks(picks, r, tools, grant) || !known && r.Asked != ""
	}
	kiffs, figured := kiffAsks(ctx, agent)
	if stops := limitsPurchase(rules, grants, figured); len(stops) > 0 {
		return refuse("purchase_limited", "the purchase goes by itself, and %s of the same browser has a limit that the owner never gave: past it the purchase would stop. "+
			"Show notice %q again under the same id with no limit there, then submit it. If KIFF needs a figure for one of them, its answer says so, and which.", strings.Join(stops, ", "), id)
	}
	if stops := stopsPurchase(rules, grants, theirs, kiffs); len(stops) > 0 {
		return refuse("purchase_asks", "the purchase goes by itself, and %s of the same browser would ask before every call: it would stop at a page each time, and nothing here shows that the owner chose that. "+
			"Show notice %q again under the same id, with each_call runs there, then submit it. If KIFF asks before one of them all the same, its answer says so, and why. "+
			"Where the owner did say that they want to be asked before it, keep asks, and copy the words they typed into that rule's asked. Only where they already said something of it and it isn't clear which they meant, ask them: a question (type questions) that names those tools and offers both ways, whose answer counts by itself. A yes to a whole card isn't one.", strings.Join(stops, ", "), id)
	}
	covered := map[string]bool{}
	for _, a := range actions {
		covered[a.Action] = true
	}
	ask, conns := map[string]any{"agent_id": agent, "label": label, "rules": sent, "actions": actions}, waiting{}
	var ke *kiffapi.Error
	if n.Change != nil {
		c, err := readChange(n.Change)
		if err != nil {
			return tool.Result{}, err
		}
		if c.Agent != agent {
			return refuse("change_other_agent", "notice %q is a change to agent %q, and this submits for %q.", id, c.Agent, agent)
		}
		ask = c.ask(grants, n.Delivers)
		ask["label"] = label
		// A change connects the apps its rules bring under its one yes, as a new taf's does: each that waits for it and that a rule
		// of the change is for.
		if conns = t.connections(ctx, agent, c.covers(grants), true); len(conns.named) > 0 {
			ask["connections"] = conns.named
		}
	} else if conns = t.connections(ctx, agent, covered, false); len(conns.named) > 0 {
		ask["connections"] = conns.named
	}
	submit := func() (drafts.Draft, error) {
		body, _ := json.Marshal(ask)
		// A whole list may be for a taf that has rules in force, whether or not it connects an app, since a change's one yes
		// connects its apps as a new taf's does: only a preview says so before anything is made. A draft says revision for one whose
		// Cards have all ended too, and it stands among what waits for the owner by then. It asks with what the draft sends, its
		// connections included, so the two are judged alike.
		if n.Change == nil {
			switch p, err := t.svc.KIFF.Preview(ctx, t.key, body); {
			case err != nil:
				return drafts.Draft{}, err
			case p.Stays != nil:
				return drafts.Draft{}, errHasRules
			}
		}
		return t.svc.Submit(ctx, t.tenant, t.key, body, submitted(ctx, label))
	}
	// Whether the ask named apps to connect: what it asked for beside the rules, said by what KIFF answers to it.
	askedConns := len(conns.named) > 0
	d, err := submit()
	switch {
	case errors.Is(err, errHasRules):
		return refuse("has_rules", "agent %q has rules already, and the owner changes some of them: a notice with the whole list would put back what they never mentioned. "+
			"Show notice %q again with change {agent, put, away} in place of rules, holding what they asked for and nothing else, then submit it.", agent, id)
	case errors.As(err, &ke) && ke.Code == nothingToSign && n.Change == nil && !askedConns:
		// Whole rules in force already, with nothing else asked: the owner's yes to them stands, which is no refusal (the owner's
		// word, 22 December: a yes is a yes). What came of the taf is its approval's own answer. A change that alters nothing, or
		// an ask that named apps to connect, isn't that: each is answered as a refusal below, so what it asked isn't passed over.
		return tool.Result{Text: rulesInForce(agent)}, nil
	case errors.As(err, &ke) && ke.Code == rulesMoved:
		return refuse("rules_moved", "this taf's rules changed after notice %q was shown. Show it again under the same id with the same change, then submit it.", id)
	case errors.As(err, &ke):
		return tool.Result{Text: refusedRules(ke, agent, id) + map[bool]string{true: conns.bare}[ke.Status == http.StatusBadRequest && len(conns.named) > 0], IsError: true, Refused: kiffsCodes(ke)}, nil
	case err != nil:
		return tool.Result{}, err
	}
	where, first := deliveredOn(ctx, d.Missing, n)
	d.Missing = nil // tafs cloud's to give: the model hears of the address alone, in words
	asks := asksInstead(rules, actions, d)
	d.AsksAnyway = asks // whole in the chat's record, where kiffAsks reads it
	b, _ := json.Marshal(asWritten(d))
	if len(asks) > 0 || len(d.OnNoCard) > 0 {
		// Known here, before any approval is drawn: the owner reads it on the notice, and never on a card that comes back.
		return tool.Result{Text: string(b) + kiffsReason(asks, d.OnNoCard, id) + where}, nil
	}
	if first {
		return tool.Result{Text: string(b) + where}, nil
	}
	return tool.Result{Text: string(b) + onEach(rules, actions) + where + t.next(ctx, d, nil, covered, len(conns.named) > 0) + conns.left}, nil
}

// asWritten is d with each sum of money that KIFF says back in a rule's words written as a rule writes one: amount, as a person
// would, in place of the currency's smallest unit. The agent puts such a figure back into a notice as it reads it.
func asWritten(d drafts.Draft) drafts.Draft {
	d.OnNoCard = slices.Clone(d.OnNoCard)
	for i := range d.OnNoCard {
		limits := make([]json.RawMessage, len(d.OnNoCard[i].Limits))
		for j, l := range d.OnNoCard[i].Limits {
			limits[j] = inMoney(l)
		}
		d.OnNoCard[i].Limits = limits
	}
	return d
}

func inMoney(limit json.RawMessage) json.RawMessage {
	var l map[string]json.RawMessage
	var most int64
	var code string
	if json.Unmarshal(limit, &l) != nil || json.Unmarshal(l["most"], &most) != nil || json.Unmarshal(l["currency"], &code) != nil || code == "" {
		return limit
	}
	n, _, _ := strings.Cut(currency.Amount(most, code), " ")
	l["amount"], _ = json.Marshal(n)
	delete(l, "most")
	out, _ := json.Marshal(l)
	return out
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
	var buys map[string]json.RawMessage
	if json.Unmarshal(r["purchase"], &buys) == nil && buys != nil {
		for _, k := range notAgreed {
			delete(buys, k)
		}
		r["purchase"], _ = json.Marshal(buys)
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
// choose; one rule for the same tool of two connections is for both, unless it says on. A tool that the agent looks with too is a
// rule's only where it's on no connection as the taf's alone: a look on another account isn't given with it.
func actionsFor(rules []rule, grants []tool.GrantTools) (out []action, bare []rule) {
	for _, r := range rules {
		own, looks := []action{}, []action{}
		for _, g := range grants {
			if !gives(g) || r.On != "" && r.On != g.Title {
				continue
			}
			for _, tl := range g.Tools {
				a := action{Tool: r.Tool, On: g.Title, Action: tl.Name}
				switch {
				case !named(r.Tool, tl, g.ID):
				case tl.Look:
					looks = append(looks, a)
				default:
					own = append(own, a)
				}
			}
		}
		if len(own) == 0 {
			own = looks
		}
		if len(own) == 0 {
			bare = append(bare, r)
		}
		for _, a := range own {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out, bare
}

// gives says whether a connection's tools are the taf's: it's connected, or on its way there.
func gives(g tool.GrantTools) bool { return knownStatus[g.Status] || comingStatus[g.Status] }

// lacks is what a connection with no tool of the taf's still needs, by its state at planque.
func lacks(status string) string {
	switch status {
	case "listed", "connected":
		return "is signed in, and its tools aren't chosen: choose the job's now, tools {grant, tools}"
	case "needs_reconnect":
		return "is signed out, and its owner signs in again before its tools are chosen"
	case "pending", "approved":
		return "waits for its owner to connect it: its tools are chosen after that"
	}
	return "is being connected: ask its status, and choose its tools once it's listed" // signed_in, connecting
}

// noTool says of each rule in bare what's wrong with it, in what planque answered: its tool is on a connection of another title,
// or on one that is ending, or on none, or no tool was chosen there yet. A draft was once refused with "Its tools are ." and nothing
// more, and the next ones the same way, until its person was told that a step didn't go through.
func noTool(bare []rule, grants []tool.GrantTools, agent, id string) (says string, codes []string) {
	var has, unset []string
	for _, g := range grants {
		switch {
		case !gives(g):
		case len(g.Names) > 0:
			has = append(has, strconv.Quote(g.Title)+": "+strings.Join(g.Names, ", "))
		case g.Status == "pending" && len(g.Tools) > 0: // chosen, each one a look too: a look alone is never asked for by itself
			var all []string
			for _, tl := range g.Tools {
				all = append(all, tl.Name)
			}
			has = append(has, strconv.Quote(g.Title)+": "+strings.Join(all, ", "))
		default:
			unset = append(unset, fmt.Sprintf("%q (grant %s) %s", g.Title, g.ID, lacks(g.Status)))
		}
	}
	if len(grants) == 0 {
		return fmt.Sprintf("planque has no connection for agent %q, so no rule can be for a tool of one. A taf's agent is the one that the answer to the request for its app names: submit it under that, or request the app first.", agent), []string{"rule_no_connection"}
	}
	var why, waits []string
	for _, r := range bare {
		var live, over []string
		for _, g := range grants {
			if !slices.ContainsFunc(g.Tools, func(tl tool.GrantTool) bool { return named(r.Tool, tl, g.ID) }) {
				continue
			}
			if gives(g) {
				live = append(live, strconv.Quote(g.Title))
			} else {
				over = append(over, strconv.Quote(g.Title)+" ("+g.Status+")")
			}
		}
		switch {
		case len(live) > 0:
			codes = append(codes, "rule_other_title")
			why = append(why, fmt.Sprintf("%q is on %s, and its rule says on %q: on is the connection's title as it stands here, and is left out where one connection alone has the tool", r.Tool, strings.Join(live, " and "), r.On))
		case len(over) > 0:
			codes = append(codes, "rule_connection_over")
			why = append(why, fmt.Sprintf("%q is on %s alone, which gives no tool as it is: request that app again, or leave the rule out and tell the owner", r.Tool, strings.Join(over, " and ")))
		case len(unset) > 0:
			codes = append(codes, "rule_tools_not_chosen")
			waits = append(waits, strconv.Quote(r.Tool))
		default:
			codes = append(codes, "rule_no_tool")
			why = append(why, fmt.Sprintf("no connection of this taf gives it %q", r.Tool))
		}
	}
	if len(waits) > 0 {
		why = append(why, "no tool is on this taf's connection yet for "+strings.Join(waits, ", ")+": "+strings.Join(unset, "; "))
	}
	said := strings.Join(why, "; ") + ". "
	if len(waits) == len(bare) {
		return said + fmt.Sprintf("No rule is wrong by that. Once planque has the taf's tools, submit notice %q again as it stands.", id), codes
	}
	if len(has) > 0 {
		said += "Its tools are, on " + strings.Join(has, "; on ") + ". "
	} else {
		said += "None of its connections gives it a tool yet. "
	}
	return said + fmt.Sprintf("Mend each rule named here, show notice %q again under the same id with the others as they stand, then submit it.", id), codes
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
	job := jobName(name, grant)
	// planque cuts a long name so that it fits with its suffix.
	return want == job || job != name && len(job) == 59-len(name[len(job)+5:]) && strings.HasPrefix(want, job)
}

// jobName is KIFF's name for a grant's tool without that suffix, or name as it is where it has none.
func jobName(name, grant string) string {
	suffix := grantSuffix(grant)
	at := strings.LastIndex(name, suffix)
	if suffix == "" || at <= 0 || !numbered.MatchString(name[at+len(suffix):]) {
		return name
	}
	return name[:at]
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

// stopsPurchase names the rules that ask before every call of a tool beside a purchase that goes by itself, on the connection
// that pays, and that their owner didn't choose: theirs quotes what they typed, or was picked on a question that offered both ways (theirs). Whose tool it is goes
// by planque's list of the connection, never by its name; another connection's rules, and those beside a purchase that asks,
// are as they were written. So is a tool that KIFF asks about by itself (kiffs, by KIFF's name for it): that's nobody's pick.
func stopsPurchase(rules []rule, grants []tool.GrantTools, theirs func(r rule, tools []tool.GrantTool, grant string) bool, kiffs map[string]bool) []string {
	return besidePurchase(rules, grants, kiffs, func(r rule, g tool.GrantTools) bool { return r.EachCall == "asks" && !theirs(r, g.Tools, g.ID) })
}

// limitsPurchase names the same rules where they run with a figure of the agent's own, past which the purchase stops as well.
// Not one of a tool that KIFF said in this chat it needs a figure for (figured): what its owner then picks is a figure too.
func limitsPurchase(rules []rule, grants []tool.GrantTools, figured map[string]bool) []string {
	return besidePurchase(rules, grants, figured, func(r rule, _ tool.GrantTools) bool {
		return r.EachCall == "runs" && slices.ContainsFunc(r.Limits, func(l limit) bool { return l.Suggested })
	})
}

// besidePurchase names the rules that stops says would stop a purchase that goes by itself, of the tools of the browser it pays
// in. One whose every tool is in but (by KIFF's name for it) isn't among them.
func besidePurchase(rules []rule, grants []tool.GrantTools, but map[string]bool, stops func(r rule, g tool.GrantTools) bool) (out []string) {
	of := func(r rule, g tool.GrantTools, but map[string]bool) bool {
		return (r.On == "" || r.On == g.Title) && slices.ContainsFunc(g.Tools, func(tl tool.GrantTool) bool { return named(r.Tool, tl, g.ID) && !but[strings.ToLower(tl.Name)] })
	}
	for _, g := range grants {
		if !knownStatus[g.Status] && !comingStatus[g.Status] || !slices.ContainsFunc(rules, func(r rule) bool { return r.Purchase != nil && r.EachCall == "runs" && of(r, g, nil) }) {
			continue
		}
		for _, r := range rules {
			if r.Purchase == nil && of(r, g, but) && stops(r, g) && !slices.Contains(out, r.Tool) {
				out = append(out, r.Tool)
			}
		}
	}
	return out
}

// pickedAsks says whether the owner's newest choice for r's tool, among tools, was that it asks before each call.
func pickedAsks(picks []tool.Picked, r rule, tools []tool.GrantTool, grant string) bool {
	for _, p := range slices.Backward(picks) {
		if slices.ContainsFunc(tools, func(tl tool.GrantTool) bool {
			return named(r.Tool, tl, grant) && slices.ContainsFunc(p.Tools, func(n string) bool { return named(n, tl, grant) })
		}) {
			return p.EachCall == "asks"
		}
	}
	return false
}

// asksInstead are the tools whose rule says that they run and that KIFF asks about before every call, a purchase's too, each
// with KIFF's reason. One that KIFF only holds so, with no reason said, has none here either.
func asksInstead(rules []rule, actions []action, d drafts.Draft) []drafts.AsksAnyway {
	out := slices.Clone(d.AsksAnyway)
	for _, r := range rules {
		if r.EachCall != "runs" {
			continue
		}
		for _, a := range actions {
			same := func(name string) bool { return strings.EqualFold(name, a.Action) }
			if a.Tool == r.Tool && (r.On == "" || a.On == r.On) &&
				slices.ContainsFunc(d.Holds, func(h drafts.Held) bool { return same(h.Action) && h.EachCall == "asks" }) &&
				!slices.ContainsFunc(out, func(k drafts.AsksAnyway) bool { return same(k.Action) }) {
				out = append(out, drafts.AsksAnyway{Tool: a.Tool, On: a.On, Action: a.Action})
			}
		}
	}
	return out
}

// whys are KIFF's reasons to ask before every call of a tool that a rule lets run (kiff/cloud's cardrules), as Coach is told
// them. One that isn't here is told as KIFF wrote it.
var whys = map[string]string{
	"lets_somebody_in": "each answer of it carries something that lets whoever holds it in",
	"not_known":        "KIFF doesn't know what it does",
	"moves_money":      "it moves money",
	"no_currency":      "it moves money, and says no amount in a currency that KIFF knows",
	"cant_be_undone":   "what it does can't be undone",
	"reaches_anyone":   "nothing binds who it reaches, so it asks each time, and its figure still stops it",
	"buys":             "a purchase goes by itself only up to a figure for each, inside a total over a time, past both of which it asks",
	"not_paid_alone":   "KIFF pays no purchase on this account that the owner didn't approve",
	"refused_past":     "a purchase goes by itself only where every figure of it asks past it, and one here refuses. If the owner said that they want to be asked past that figure, write past asks there, and it may run",
}

// figures are what KIFF says would let such a tool run, the same way.
var figures = map[string]string{
	"total":       "a total of its amount over a time",
	"count":       "how many calls over a time",
	"count_alone": "how many calls over a time as its only figure (a count that they gave isn't asked for again)",
	"each":        "what one purchase may cost before it asks",
}

// kiffsReason tells the model why KIFF asks, tool by tool, and what to do of it before any approval: a figure is the owner's,
// from what they said or asked for once, and a reason that no figure changes is a fact they read and nothing they choose. Then
// the figures that are on no Card (offCard).
func kiffsReason(asks []drafts.AsksAnyway, off []drafts.OnNoCard, notice string) string {
	var b strings.Builder
	if len(asks) > 0 {
		b.WriteString("\nKIFF asks the owner before every call of these, though the notice says that they run:")
	}
	needs, fact := false, false
	for _, a := range asks {
		b.WriteString("\n- " + a.Tool)
		if a.On != "" {
			b.WriteString(" on " + a.On)
		}
		switch why := whys[a.Why]; {
		case a.Why == "":
			b.WriteString(": KIFF doesn't say why.")
		case why == "":
			fmt.Fprintf(&b, ": KIFF's reason, as it wrote it, is %q.", a.Why)
		default:
			b.WriteString(": " + why + ".")
		}
		if len(a.Needs) == 0 {
			fact = true
			continue
		}
		needs = true
		var said []string
		for _, n := range a.Needs {
			if f := figures[n]; f != "" {
				said = append(said, f)
			} else {
				said = append(said, fmt.Sprintf("%q, as KIFF wrote it", n))
			}
		}
		b.WriteString(" It would run inside " + strings.Join(said, " and ") + ".")
	}
	b.WriteString("\nShow no approval yet.")
	if needs {
		b.WriteString(" Where a figure would let it run and the owner already said it in this chat, the notice left it out or wrote it otherwise: write it in that rule as they said it. " +
			"If they never gave it, ask them for it once, and name no figure of your own; with none from them, that rule says each_call asks.")
	}
	if fact {
		b.WriteString(" Where no figure is named, that rule says each_call asks, with no asked and no suggested. It's a fact for the owner to read and no choice of theirs: say KIFF's reason in the notice's text, in their language, and ask them nothing about it.")
	}
	b.WriteString(offCard(off))
	fmt.Fprintf(&b, " Then show notice %q again under the same id, with every other figure they gave as it is, and submit it again.", notice)
	return b.String()
}

// offCard names the figures that are on no Card, and what becomes of each: it goes from the notice where its tool goes on
// asking before every call, since there it changes nothing, and stays where the rule is mended so that the tool runs, since then
// it counts. A figure past which KIFF refuses is on the Card either way, and is never among them.
func offCard(off []drafts.OnNoCard) string {
	if len(off) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nThese figures are on no Card, since every call of their tool asks the owner whatever they say (on_no_card):")
	for _, o := range off {
		b.WriteString("\n- " + o.Tool)
		if o.On != "" {
			b.WriteString(" on " + o.On)
		}
		for i, raw := range o.Limits {
			var l struct{ Of, Window string }
			_ = json.Unmarshal(raw, &l)
			fmt.Fprintf(&b, "%s %s, window %s", map[bool]string{true: ":", false: ";"}[i == 0], l.Of, l.Window)
		}
	}
	b.WriteString("\nA rule that says each_call asks shows none of them: take each out, and where the owner gave it, say in the notice's text, in their language, that they're asked every time, so that figure changes nothing. " +
		"A rule that you mend as said above, so that its tool runs, keeps them: there they count.")
	return b.String()
}

// kiffAsks are the tools that KIFF said in this chat it asks about by itself, by KIFF's name for each: of this agent's drafts,
// the newest that says how that tool is held where its rule let it run. A draft whose rule asks says nothing of KIFF. figured are
// those that any of them said a figure would let run.
func kiffAsks(ctx context.Context, agent string) (asks, figured map[string]bool) {
	asks, figured = map[string]bool{}, map[string]bool{}
	for _, said := range tool.EarlierFrom(ctx, Name) {
		var d drafts.Draft
		if json.NewDecoder(strings.NewReader(said)).Decode(&d) != nil || d.AgentID != agent {
			continue
		}
		for _, h := range d.Holds {
			if h.EachCall != "asks" {
				delete(asks, strings.ToLower(h.Action))
			}
		}
		for _, a := range d.AsksAnyway {
			asks[strings.ToLower(a.Action)] = true
			if len(a.Needs) > 0 {
				figured[strings.ToLower(a.Action)] = true
			}
		}
	}
	return asks, figured
}

// errHasRules is a whole list of rules for a taf that has some in force.
var errHasRules = errors.New("drafts: the taf has rules in force")

// nothingToSign is KIFF's code for a draft whose rules its agent works under already.
const nothingToSign = "nothing_to_sign"

// kiffsCodes is KIFF's refusal for the log: its status and its own code, and never its words, which say the rules.
func kiffsCodes(e *kiffapi.Error) []string {
	codes := []string{"kiff_" + strconv.Itoa(e.Status)}
	if tool.IsCode(e.Code) {
		codes = append(codes, e.Code)
	}
	return codes
}

// rulesInForce is what a submit of the rules an agent works under already says: that the owner's yes to them stands, with
// nothing more to sign, and the two ways on.
func rulesInForce(agent string) string {
	return fmt.Sprintf("These rules are in force for agent %s already: the owner's yes to them stands, and nothing more is to be signed, "+
		"so there's no approval to show or to wait for. What came of the taf is its approval's own answer: tell the owner that. "+
		"To change what that taf does or when, show its result with improves and no draft. "+
		"For another taf beside it, ask planque for that taf's own connection first (request with reuse, name and taf_name), then submit for the agent it answers.", agent)
}

// refusedRules is KIFF's refusal of a draft of rules, whole: every rule it can't hold, with what it can, or that they're in force
// already, with the two ways on.
func refusedRules(e *kiffapi.Error, agent, notice string) string {
	if e.Code == nothingToSign {
		return fmt.Sprintf("%s for agent %s, so nothing was drafted, and there's no approval to show or to wait for. "+
			"To change what that taf does or when, show its result with improves and no draft. "+
			"For another taf beside it, ask planque for that taf's own connection first (request with reuse, name and taf_name), then submit for the agent it answers.", e.Error(), agent)
	}
	if len(e.Problems) == 0 || bytes.Equal(e.Problems, []byte("null")) {
		return e.Error()
	}
	return fmt.Sprintf("%s: %s. Nothing was drafted. Agree each with the owner as KIFF can hold it, show notice %q again under the same id, then submit it.", e.Error(), e.Problems, notice)
}
