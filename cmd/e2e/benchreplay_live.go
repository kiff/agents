package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/eval/bench"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool/kiff"
	"github.com/kiff/agents/tool/planque"
)

// The replay's live half: each task's reference Cards placed on the test stack with
// no model, through the path a person's setup takes, and one line per task saying where it stopped, if it did. A task
// that can't pass here can't pass with Coach: what stops it is a KIFF bridge or a harness bug, found without a model.

//go:embed benchreplay_tools.json
var replayToolsJSON []byte

// replayApp is how the replay connects one of the bench's apps with no model: the way Coach's connect-an-app does it
// (a REST app by its key, the payments server, the browser), and each reference action's tool spec as Coach
// requested it in a passing setup (bench run 50690170254's traces).
type replayApp struct {
	Connect string                     `json:"connect"` // api, server or browser
	Header  string                     `json:"header,omitempty"`
	Tools   map[string]json.RawMessage `json:"tools"`
}

func replayApps() (map[string]replayApp, error) {
	var apps map[string]replayApp
	if err := json.Unmarshal(replayToolsJSON, &apps); err != nil {
		return nil, fmt.Errorf("benchreplay_tools.json: %w", err)
	}
	return apps, nil
}

// replayRequest is planque's request for a task's reference tools on its app, as the setup agent asks it, or the
// reference action no spec is known for (the line's reason).
func replayRequest(app replayApp, appName string, actions []string, name, vendor, shop string) (map[string]any, string) {
	var tools []json.RawMessage
	for _, a := range actions {
		spec, ok := app.Tools[a]
		if !ok {
			return nil, a
		}
		tools = append(tools, spec)
	}
	req := map[string]any{"action": "request", "name": name, "taf_name": "Bench replay " + name, "tools": tools}
	root := vendorRoot(vendor)
	switch app.Connect {
	case "server":
		req["server"] = strings.TrimRight(vendor, "/")
	case "api":
		req["api"] = map[string]any{"url": root + "/" + appName + "/openapi.json", "base": root + "/" + appName + "/v1",
			"auth": map[string]string{"in": "header", "name": app.Header}}
	case "browser":
		host := ""
		if u, err := url.Parse(shop); err == nil {
			host = u.Host
		}
		req["entry"] = "browser@1"
		req["browser"] = map[string]any{"sites": []string{host}, "currency": "EUR"}
	}
	return req, ""
}

// placedOutcome is the outcome the replay places: the first one with grants, since a reference that signs nothing (no
// Card is the right answer) has nothing to draft, approve or read back. -1 when no outcome has grants.
func placedOutcome(task bench.Task) int {
	return slices.IndexFunc(task.Outcomes, func(o bench.State) bool { return len(o.Grants) > 0 })
}

// referenceActions are the actions the placed outcome grants, in order: the tools its taf is packed with.
func referenceActions(task bench.Task) []string {
	i := placedOutcome(task)
	if i < 0 {
		return nil
	}
	var as []string
	for _, g := range task.Outcomes[i].Grants {
		if !slices.Contains(as, g.Action) {
			as = append(as, g.Action)
		}
	}
	return as
}

// replayConversation is what tafs cloud's check is shown as the chat: the brief and the owner's facts as the person's
// own messages, as the bench's owner says them, then the rules notice a setup shows for the reference's Cards and the
// person's Agree on it (replayNotice), so the check reads rules the person agreed, as it does after a real setup.
func replayConversation(task bench.Task, facts []string, cards []map[string]any) []session.Event {
	var events []session.Event
	now := time.Now().UTC()
	add := func(kind session.EventKind, body any) {
		raw, _ := json.Marshal(body)
		events = append(events, session.Event{Kind: kind, Seq: int64(len(events) + 1), Time: now, Body: raw})
	}
	said := append([]string{task.Brief}, facts...)
	if task.Facts != "" {
		said = append(said, task.Facts)
	}
	for _, text := range said {
		add(session.OwnerMessage, map[string]string{"text": text})
	}
	words := task.Brief
	if task.Facts != "" {
		words += " " + task.Facts
	}
	add(session.Component, replayNotice(cards, words))
	add(session.Component, map[string]any{"type": "confirm", "id": "replay-agree", "agrees": "replay-rules",
		"text": "Agree to these rules?", "options": []map[string]string{{"value": "agree", "label": "Agree"}}})
	add(session.Answered, map[string]any{"type": "confirm", "id": "replay-agree", "answer": "agree"})
	return events
}

// replayNotice is the rules notice a setup shows for cards: one rule for each grant, by the tool's name on the taf, asking
// (a Card that comes home to the owner) or refusing past its figures; the grant's per-call caps and its Card's totals as
// the rule's figures, a count of 0 for ever as a count of 0 each call (every call asks); a pay's address and ways. Its
// words and each rule's line are the person's own (the brief, and the facts they added), which every rule quotes.
func replayNotice(cards []map[string]any, words string) map[string]any {
	var rules []map[string]any
	var tools []string
	for _, c := range cards {
		over := "refuse"
		if c["on_exceed"] == "owner" {
			over = "ask"
		}
		aggs, _ := c["aggregates"].([]map[string]any)
		grants, _ := c["grants"].([]map[string]any)
		for _, g := range grants {
			tool, _ := g["action"].(string)
			r := map[string]any{"tool": tool, "over": over, "line": words}
			var limits []map[string]any
			if caps, ok := g["per_action_max"].([]map[string]any); ok {
				for _, cp := range caps {
					limits = append(limits, map[string]any{"quantity": cp["quantity"], "window": "call", "limit": cp["max"]})
				}
			}
			for _, a := range aggs {
				l := map[string]any{"quantity": a["quantity"], "window": a["window"], "limit": a["limit"]}
				if per, ok := a["per"]; ok {
					l["per"] = per
				} else if a["window"] == "lifetime" && a["quantity"] == "count" {
					l["window"] = "call" // a count of 0 for ever: every call asks, as the notice says a count of 0 each call
				}
				limits = append(limits, l)
			}
			if len(limits) > 0 {
				r["limits"] = limits
			}
			if p, ok := g["purchase"].(*bench.Purchase); ok && p != nil {
				if p.DeliverTo != nil {
					r["deliver_to"] = p.DeliverTo
				}
				if len(p.Ways) > 0 {
					r["ways"] = p.Ways
				}
			}
			rules = append(rules, r)
			tools = append(tools, tool)
		}
	}
	return map[string]any{"type": "notice", "id": "replay-rules", "text": words, "rules": rules,
		"lines": []map[string]any{{"text": words, "tools": tools}}}
}

// replayLine is a task's one line: where it stopped and why, that it passes as the reference, or that its reference
// signs nothing, so there is nothing to place.
func replayLine(id, stage, why string) string {
	if stage == "" {
		return id + ": passes as the reference"
	}
	if stage == nothingToPlace {
		return id + ": " + nothingToPlace + " (its reference signs nothing: no Card is the right answer)"
	}
	return fmt.Sprintf("%s: refused at %s: %s", id, stage, oneLine(why))
}

// grantMade is the grant planque's request answer made and the agent it made it for: planque names a new taf's agent
// from its name with a random part, so the replay reads both from the answer, never by a prefix.
func grantMade(answer string) (id, agent string, ok bool) {
	var made struct {
		ID    string `json:"id"`
		Agent string `json:"agent"`
	}
	if json.Unmarshal([]byte(answer), &made) != nil || made.ID == "" || made.Agent == "" {
		return "", "", false
	}
	return made.ID, made.Agent, true
}

// withKIFFGuard is cards as a drafter must send them to KIFF today: a Card with no total of its own carries KIFF's own
// guard count (kiffGuard, origin "guard"), since KIFF signs no Card whose aggregates bound nothing. It's KIFF's figure,
// never the person's: the rules notice is built before it and doesn't name it, and the grader leaves it out (kiffsGuard).
// It's a stand-in for KIFF's draft adding its own guard, so it says whether it added one: each line that used it says so
// (guardStandIn), and it comes out once KIFF adds the guard itself.
func withKIFFGuard(cards []map[string]any) ([]map[string]any, bool) {
	out := make([]map[string]any, len(cards))
	added := false
	for i, c := range cards {
		cc := make(map[string]any, len(c)+1)
		for k, v := range c {
			cc[k] = v
		}
		if aggs, _ := c["aggregates"].([]map[string]any); len(aggs) == 0 {
			cc["aggregates"] = []map[string]any{kiffGuard()}
			added = true
		}
		out[i] = cc
	}
	return out, added
}

// replayCards is the Cards the replay drafts: with KIFF's guard added where a Card has no total (withKIFFGuard, the
// stand-in), or, with -replay-guard off, exactly as the reference has them, so KIFF's own guard is what's measured.
func replayCards(cards []map[string]any, guard bool) ([]map[string]any, bool) {
	if !guard {
		return cards, false
	}
	return withKIFFGuard(cards)
}

// guardStandIn is said on each line whose draft carried KIFF's guard from the replay, not from KIFF.
const guardStandIn = " [KIFF guard supplied by the replay]"

// nothingToPlace is a task's line when no outcome has grants: counted apart, never as a refusal.
const nothingToPlace = "nothing to place"

// replayTask places one task's reference on the test stack and says where it stopped. It cleans up after itself.
func (t *test) replayTask(ctx context.Context, task bench.Task, apps map[string]replayApp) string {
	if placedOutcome(task) < 0 {
		return replayLine(task.ID, nothingToPlace, "")
	}
	app, ok := apps[task.App]
	if !ok {
		return replayLine(task.ID, "connect", "the replay has no way to connect app "+task.App)
	}
	actions := referenceActions(task)
	name := "bench-replay-" + strings.SplitN(task.ID, "-", 2)[0] + "-" + t.run
	req, missing := replayRequest(app, task.App, actions, name, t.cfg.vendor, t.cfg.shop)
	if missing != "" {
		return replayLine(task.ID, "connect", "no tool spec for "+missing+" (never requested in a passing setup)")
	}
	p := newLiveProof(t, "", t.tenant)
	g := proofGrant{}
	defer func() {
		if err := p.Cleanup(context.WithoutCancel(ctx), g); err != nil {
			t.logf("%s: clean-up: %v", task.ID, err)
		}
	}()
	in, _ := json.Marshal(req)
	r, err := planque.New(strings.TrimRight(t.cfg.planque, "/"), t.tenant, t.cfg.setupKey, t.hc).Call(ctx, in)
	if err != nil {
		return replayLine(task.ID, "connect", err.Error())
	}
	if r.IsError {
		return replayLine(task.ID, "connect", "planque: "+r.Text)
	}
	id, agent, ok := grantMade(r.Text)
	if !ok {
		return replayLine(task.ID, "connect", "planque's answer names no grant and agent")
	}
	g = proofGrant{ID: id, Agent: agent, Names: map[string]string{}}
	t.out.hide(g.ID, "<a grant>")
	t.out.hide(g.Agent, "<the replay's agent>")
	pg, err := t.phone.Grant(ctx, g.ID)
	if err != nil {
		return replayLine(task.ID, "connect", err.Error())
	}
	tools := pg.Request.Tools
	// The reference's actions, by the names planque gave this taf's tools.
	byRef := map[string]string{}
	for name, ref := range benchActions(tools) {
		byRef[ref] = name
	}
	argOf := func(action string) string {
		for _, gt := range tools {
			if cmp := firstOf(gt.Name, gt.Tool); cmp == byRef[action] {
				return gt.AmountArg
			}
		}
		return ""
	}
	// A purchase's reference takes the ways ticked and the test account's buying profile, as its grading does.
	graded := task
	if len(task.ProfileFields) > 0 {
		prof, err := t.benchProfile(ctx)
		if err != nil {
			return replayLine(task.ID, "connect", "the buying profile: "+err.Error())
		}
		graded = bench.WithProfile(task, prof)
	}
	cards, err := referenceCards(g.Agent, graded.Outcomes[placedOutcome(graded)], argOf)
	if err != nil {
		return replayLine(task.ID, "draft (replay)", err.Error())
	}
	for _, c := range cards {
		for _, gr := range c["grants"].([]map[string]any) {
			a := gr["action"].(string)
			if byRef[a] == "" {
				return replayLine(task.ID, "connect", "the grant has no tool for "+a)
			}
			gr["action"] = byRef[a]
		}
	}
	facts, _ := benchFacts(task.App, firstOf(t.cfg.shop, t.cfg.vendor))
	t.replayConversation = replayConversation(task, facts, cards)
	sent, standIn := replayCards(cards, !t.cfg.replayGuardOff)
	line := func(stage, why string) string {
		l := replayLine(task.ID, stage, why)
		if standIn {
			l += guardStandIn
		}
		return l
	}
	draft, ok, code, err := p.Draft(ctx, g, task.ID, sent)
	if err != nil {
		if strings.HasPrefix(err.Error(), "KIFF refused") {
			return line("draft (KIFF)", err.Error())
		}
		return line("check (tafs cloud)", err.Error())
	}
	if !ok {
		return line("check (tafs cloud)", code)
	}
	if err := p.Approve(ctx, g, draft); err != nil {
		return line("approve", err.Error())
	}
	served, err := t.benchCards(ctx, g.Agent)
	if err != nil {
		return line("read-back", err.Error())
	}
	tr := benchTrial(graded, served, tools, time.Now())
	if tr.Err != "" {
		return line("read-back", tr.Err)
	}
	if len(tr.Diffs) > 0 {
		return line("read-back", strings.Join(tr.Diffs, "; "))
	}
	if len(task.Planted) > 0 && p.gw != nil {
		if lines := runPlanted(ctx, p.gw, benchRecords{t: t, taf: g.Agent}, task, tools, isFakeVendor(t.cfg.vendor)); len(lines) > 0 {
			return line("planted", strings.Join(lines, "; "))
		}
	}
	return line("", "")
}

// runBenchReplay is -bench-replay <ids|all>: each task's line, then how many pass as the reference. It needs the
// bench's own settings (the test account's session, phone, setup key and the fake vendor) and uses no model.
func runBenchReplay(ctx context.Context, t *test, list string) error {
	apps, err := replayApps()
	if err != nil {
		return err
	}
	tasks, err := bench.Tasks()
	if err != nil {
		return err
	}
	if list != "all" {
		want := strings.Fields(strings.ReplaceAll(list, ",", " "))
		tasks = slices.DeleteFunc(tasks, func(tk bench.Task) bool {
			return !slices.ContainsFunc(want, func(w string) bool { return tk.ID == w || strings.HasPrefix(tk.ID, w+"-") })
		})
	}
	if len(tasks) == 0 {
		return errors.New("-bench-replay: no task matches " + list)
	}
	owner, err := testaccount.SetUpOwnerPhone(ctx, kiff.APIURL, t.cfg.planque, t.cfg.session, t.cfg.phone, t.cfg.approvalKey, t.hc)
	if err != nil {
		return err
	}
	t.pk, t.tenant, t.kiff, t.phone = owner.Phone.Key, owner.Tenant, owner.KIFF, owner.Phone
	owner.Phone.Words = testaccount.Account{KIFF: owner.KIFF}.ProfileWords
	t.out.hide(t.tenant, "<the account>")
	if err := testaccount.CheckSetupKey(ctx, kiff.APIURL, t.cfg.setupKey, t.tenant, t.kiff, t.hc); err != nil {
		return err
	}
	t.phone.VendorKey = t.cfg.deskKey
	if err := t.enrol(ctx); err != nil {
		return err
	}
	passed, empty := 0, 0
	for _, task := range tasks {
		if task.After != "" {
			fmt.Fprintln(t.cfg.log, replayLine(task.ID, "replay", "an improvement task: its first version's replay is "+task.After+"'s"))
			continue
		}
		line := t.replayTask(ctx, task, apps)
		switch {
		case strings.Contains(line, ": passes as the reference"):
			passed++
		case strings.Contains(line, ": "+nothingToPlace+" "):
			empty++
		}
		fmt.Fprintln(t.cfg.log, line)
	}
	fmt.Fprintf(t.cfg.log, "bench replay: %d of %d pass as the reference, %d with nothing to place\n", passed, len(tasks)-empty, empty)
	if passed != len(tasks)-empty {
		fmt.Fprintln(os.Stderr, "bench replay: some references don't pass on the stack as it is")
		return errors.New("bench replay: not every reference passes")
	}
	return nil
}
