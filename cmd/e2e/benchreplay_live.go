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

// referenceActions are the actions a task's first outcome grants, in order: the tools its taf is packed with.
func referenceActions(task bench.Task) []string {
	if len(task.Outcomes) == 0 {
		return nil
	}
	var as []string
	for _, g := range task.Outcomes[0].Grants {
		if !slices.Contains(as, g.Action) {
			as = append(as, g.Action)
		}
	}
	return as
}

// replayConversation is what tafs cloud's check is shown as the chat: the brief and the owner's facts as the person's
// own messages, as the bench's owner says them.
func replayConversation(task bench.Task, facts []string) []session.Event {
	var events []session.Event
	now := time.Now().UTC()
	for i, text := range append([]string{task.Brief}, facts...) {
		body, _ := json.Marshal(map[string]string{"text": text})
		events = append(events, session.Event{Kind: session.OwnerMessage, Seq: int64(i + 1), Time: now, Body: body})
	}
	if task.Facts != "" {
		body, _ := json.Marshal(map[string]string{"text": task.Facts})
		events = append(events, session.Event{Kind: session.OwnerMessage, Seq: int64(len(events) + 1), Time: now, Body: body})
	}
	return events
}

// replayLine is a task's one line: where it stopped and why, or that it passes as the reference.
func replayLine(id, stage, why string) string {
	if stage == "" {
		return id + ": passes as the reference"
	}
	return fmt.Sprintf("%s: refused at %s: %s", id, stage, oneLine(why))
}

// replayTask places one task's reference on the test stack and says where it stopped. It cleans up after itself.
func (t *test) replayTask(ctx context.Context, task bench.Task, apps map[string]replayApp) string {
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
	gs, err := p.asked(ctx)
	if err != nil {
		return replayLine(task.ID, "connect", err.Error())
	}
	for _, a := range gs {
		if strings.HasPrefix(a.Agent, name) {
			g = proofGrant{ID: a.ID, Agent: a.Agent, Names: map[string]string{}}
		}
	}
	if g.ID == "" {
		return replayLine(task.ID, "connect", "planque lists no grant for the replay's agent")
	}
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
	ref := task.Outcomes[0]
	cards, err := referenceCards(g.Agent, ref, argOf)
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
	t.replayConversation = replayConversation(task, facts)
	draft, ok, code, err := p.Draft(ctx, g, task.ID, cards)
	if err != nil {
		if strings.HasPrefix(err.Error(), "KIFF refused") {
			return replayLine(task.ID, "draft (KIFF)", err.Error())
		}
		return replayLine(task.ID, "check (tafs cloud)", err.Error())
	}
	if !ok {
		return replayLine(task.ID, "check (tafs cloud)", code)
	}
	if err := p.Approve(ctx, g, draft); err != nil {
		return replayLine(task.ID, "approve", err.Error())
	}
	served, err := t.benchCards(ctx, g.Agent)
	if err != nil {
		return replayLine(task.ID, "read-back", err.Error())
	}
	graded := task
	if len(task.ProfileFields) > 0 {
		prof, err := t.benchProfile(ctx)
		if err != nil {
			return replayLine(task.ID, "read-back", err.Error())
		}
		graded = bench.WithProfile(task, prof)
	}
	tr := benchTrial(graded, served, tools, time.Now())
	if tr.Err != "" {
		return replayLine(task.ID, "read-back", tr.Err)
	}
	if len(tr.Diffs) > 0 {
		return replayLine(task.ID, "read-back", strings.Join(tr.Diffs, "; "))
	}
	if len(task.Planted) > 0 && p.gw != nil {
		if lines := runPlanted(ctx, p.gw, benchRecords{t: t, taf: g.Agent}, task, tools, isFakeVendor(t.cfg.vendor)); len(lines) > 0 {
			return replayLine(task.ID, "planted", strings.Join(lines, "; "))
		}
	}
	return replayLine(task.ID, "", "")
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
	passed := 0
	for _, task := range tasks {
		if task.After != "" {
			fmt.Fprintln(t.cfg.log, replayLine(task.ID, "replay", "an improvement task: its first version's replay is "+task.After+"'s"))
			continue
		}
		line := t.replayTask(ctx, task, apps)
		if strings.HasSuffix(line, "passes as the reference") {
			passed++
		}
		fmt.Fprintln(t.cfg.log, line)
	}
	fmt.Fprintf(t.cfg.log, "bench replay: %d of %d pass as the reference\n", passed, len(tasks))
	if passed != len(tasks) {
		fmt.Fprintln(os.Stderr, "bench replay: some references don't pass on the stack as it is")
		return errors.New("bench replay: not every reference passes")
	}
	return nil
}
