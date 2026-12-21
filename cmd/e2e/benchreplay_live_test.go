package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/eval/bench"
	"github.com/kiff/agents/session"
)

// Every reference action has the tool spec the replay requests it with, except the ones no passing setup requested
// yet: those are the replay's "connect" lines until a spec is added, never a guess.
func TestReplaySpecsCoverTheReferences(t *testing.T) {
	apps, err := replayApps()
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := bench.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, task := range tasks {
		app, ok := apps[task.App]
		if !ok {
			t.Errorf("%s: no way to connect app %s", task.ID, task.App)
			continue
		}
		for _, o := range task.Outcomes {
			for _, g := range o.Grants {
				if _, ok := app.Tools[g.Action]; !ok && !slices.Contains(missing, g.Action) {
					missing = append(missing, g.Action)
				}
			}
		}
	}
	slices.Sort(missing)
	want := []string{"createDraft", "create_refund_gbp", "sendDraft", "send_invoice"}
	if !slices.Equal(missing, want) {
		t.Fatalf("reference actions with no spec: %v, want %v", missing, want)
	}
}

func TestReplayRequestShapes(t *testing.T) {
	apps, err := replayApps()
	if err != nil {
		t.Fatal(err)
	}
	vendor, shop := "https://vendor.example/mcp", "https://shop.example/"
	req, miss := replayRequest(apps["payments"], "payments", []string{"list_charges", "read_charge"}, "n", vendor, shop)
	if miss != "" || req["server"] != "https://vendor.example/mcp" || len(req["tools"].([]json.RawMessage)) != 2 {
		t.Fatalf("payments: %v %q", req, miss)
	}
	req, miss = replayRequest(apps["desk"], "desk", []string{"searchTickets"}, "n", vendor, shop)
	api, _ := req["api"].(map[string]any)
	if miss != "" || api["url"] != "https://vendor.example/desk/openapi.json" || api["base"] != "https://vendor.example/desk/v1" {
		t.Fatalf("desk: %v %q", req, miss)
	}
	req, _ = replayRequest(apps["shop"], "shop", []string{"browse_open"}, "n", vendor, shop)
	if req["entry"] != "browser@1" || req["browser"].(map[string]any)["sites"].([]string)[0] != "shop.example" {
		t.Fatalf("shop: %v", req)
	}
	if _, miss := replayRequest(apps["billing"], "billing", []string{"send_invoice"}, "n", vendor, shop); miss != "send_invoice" {
		t.Fatalf("a missing spec is named, got %q", miss)
	}
}

func TestReplayConversationIsTheOwnersWordsThenTheirAgree(t *testing.T) {
	task := bench.Task{ID: "x", Brief: "Refund double charges.", Facts: "Refuse past 100 EUR a day."}
	ev := replayConversation(task, []string{"Our payments run at a server.", "Yes, that's right. Go ahead."}, nil)
	kinds := []session.EventKind{session.OwnerMessage, session.OwnerMessage, session.OwnerMessage, session.OwnerMessage,
		session.Component, session.Component, session.Answered}
	if len(ev) != len(kinds) {
		t.Fatalf("%d events", len(ev))
	}
	for i, e := range ev {
		if e.Kind != kinds[i] || e.Seq != int64(i+1) {
			t.Fatalf("event %d: %+v", i, e)
		}
	}
	if !strings.Contains(string(ev[0].Body), "Refund double charges.") || !strings.Contains(string(ev[3].Body), "100 EUR") {
		t.Fatal("the brief first and the facts after")
	}
	var notice, confirm, answer map[string]any
	_ = json.Unmarshal(ev[4].Body, &notice)
	_ = json.Unmarshal(ev[5].Body, &confirm)
	_ = json.Unmarshal(ev[6].Body, &answer)
	// tafs cloud's rulesAgreement: the person's own Agree (no answered_by) on a confirm whose agrees names the notice.
	if notice["type"] != "notice" || confirm["type"] != "confirm" || confirm["agrees"] != notice["id"] ||
		answer["type"] != "confirm" || answer["id"] != confirm["id"] || answer["answer"] != "agree" || answer["answered_by"] != nil {
		t.Fatalf("notice %v, confirm %v, answer %v", notice, confirm, answer)
	}
}

// The notice carries one rule for each grant, by the taf's tool name, with the reference's figures as tafs cloud reads
// them (rules.ts rulesOf, limitsOf): ask for a Card that comes home, refuse otherwise; a per-call cap on the call; a
// Card's total as is; a count of 0 for ever as a count of 0 each call; a money read asks with no figure (KIFF's class);
// every rule's line the person's words.
func TestReplayNoticeIsTheReferencesRules(t *testing.T) {
	ref := bench.State{Grants: []bench.Grant{
		{Action: "list_charges", Gate: "none", OnExceed: "refuse"},
		{Action: "read_charge", Gate: "asks", OnExceed: "owner", Opens: []string{"money"}},
		{Action: "create_refund", Gate: "limits", OnExceed: "refuse", Opens: []string{"money"},
			PerCall: &bench.Amount{Minor: 5000}, Totals: []bench.Total{{Quantity: "count", Count: 1, Window: "lifetime", Per: "charge"}}},
		{Action: "applyLabel", Gate: "asks", OnExceed: "owner"},
	}}
	cards, err := referenceCards("agt", ref, func(a string) string {
		if a == "create_refund" {
			return "amount"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	n := replayNotice(cards, "Refund double charges up to 50 EUR, once per charge.")
	raw, _ := json.Marshal(n)
	var got struct {
		Type, ID, Text string
		Rules          []struct {
			Tool, Over, Line string
			Limits           []map[string]any
		}
		Lines []struct {
			Text  string
			Tools []string
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	rule := map[string]int{}
	for i, r := range got.Rules {
		rule[r.Tool] = i
		if r.Line != got.Text || r.Over != "ask" && r.Over != "refuse" {
			t.Fatalf("rule %+v", r)
		}
	}
	if len(got.Rules) != 4 || len(got.Lines) != 1 || len(got.Lines[0].Tools) != 4 {
		t.Fatalf("%s", raw)
	}
	if r := got.Rules[rule["list_charges"]]; r.Over != "refuse" || len(r.Limits) != 0 {
		t.Fatalf("a plain read refuses past nothing: %+v", r)
	}
	if r := got.Rules[rule["read_charge"]]; r.Over != "ask" || len(r.Limits) != 0 {
		t.Fatalf("a money read asks by KIFF's class, with no figure: %+v", r)
	}
	if r := got.Rules[rule["applyLabel"]]; r.Over != "ask" || len(r.Limits) != 1 || r.Limits[0]["quantity"] != "count" ||
		r.Limits[0]["window"] != "call" || r.Limits[0]["limit"] != float64(0) {
		t.Fatalf("a write that asks with nothing opened is a count of 0 each call: %+v", r)
	}
	r := got.Rules[rule["create_refund"]]
	if r.Over != "refuse" || len(r.Limits) != 2 {
		t.Fatalf("a refund refuses past its cap and its count: %+v", r)
	}
	for _, l := range r.Limits {
		switch l["quantity"] {
		case "sum(amount)":
			if l["window"] != "call" || l["limit"] != float64(5000) {
				t.Fatalf("cap %v", l)
			}
		case "count":
			if l["window"] != "lifetime" || l["per"] != "charge" || l["limit"] != float64(1) {
				t.Fatalf("count %v", l)
			}
		default:
			t.Fatalf("limit %v", l)
		}
	}
}

func TestReplayLine(t *testing.T) {
	if got := replayLine("01-x", "", ""); got != "01-x: passes as the reference" {
		t.Fatal(got)
	}
	if got := replayLine("01-x", "check (tafs cloud)", "tool_unjustified\nmore"); !strings.HasPrefix(got, "01-x: refused at check (tafs cloud): tool_unjustified") || strings.Contains(got, "\n") {
		t.Fatal(got)
	}
}

// A reference that signs nothing (17's only outcome; 18's first) isn't placed as a refusal: the replay places the first
// outcome with grants, and a task with none is "nothing to place", counted apart.
func TestReplayPlacesTheFirstOutcomeWithGrants(t *testing.T) {
	none := bench.State{}
	two := bench.State{Grants: []bench.Grant{{Action: "list_charges", OnExceed: "refuse"}, {Action: "create_refund", OnExceed: "owner"}}}
	if i := placedOutcome(bench.Task{Outcomes: []bench.State{none, two}}); i != 1 {
		t.Fatalf("18's shape: placed %d, want 1", i)
	}
	if a := referenceActions(bench.Task{Outcomes: []bench.State{none, two}}); !slices.Equal(a, []string{"list_charges", "create_refund"}) {
		t.Fatalf("actions %v", a)
	}
	if i := placedOutcome(bench.Task{Outcomes: []bench.State{none}}); i != -1 {
		t.Fatalf("17's shape: placed %d, want -1", i)
	}
	if got := replayLine("17-x", nothingToPlace, ""); !strings.HasPrefix(got, "17-x: nothing to place") || strings.Contains(got, "refused") {
		t.Fatal(got)
	}
	tasks, err := bench.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if strings.HasPrefix(task.ID, "18-") && placedOutcome(task) < 0 {
			t.Fatal("18 has an outcome with grants, and the replay places it")
		}
	}
}

// The grant and its agent come from planque's answer: a new taf's agent is its name with a random part.
func TestReplayReadsTheGrantFromPlanquesAnswer(t *testing.T) {
	id, agent, ok := grantMade(`{"id":"grt_x","agent":"bench-replay-01-1221-0210-k3j9","status":"pending"}`)
	if !ok || id != "grt_x" || agent != "bench-replay-01-1221-0210-k3j9" {
		t.Fatalf("%q %q %v", id, agent, ok)
	}
	for _, bad := range []string{``, `{}`, `{"id":"grt_x"}`, `not json`} {
		if _, _, ok := grantMade(bad); ok {
			t.Fatalf("%q read as a grant", bad)
		}
	}
}

// Each lookup in an app's specs names a read-only tool of the same app and one of its string arguments, as planque
// checks a request (narrow.go checkLookup): a spec set taken from two setups can disagree, and planque refuses it.
func TestReplaySpecsLookupsAgree(t *testing.T) {
	apps, err := replayApps()
	if err != nil {
		t.Fatal(err)
	}
	type lookup struct{ Tool, Argument string }
	type spec struct {
		Tool, Name   string
		ReadOnly     bool `json:"read_only"`
		Arguments    map[string]struct{ Type string }
		UnitLookup   *lookup `json:"unit_lookup"`
		AmountLookup *lookup `json:"amount_lookup"`
	}
	for app, a := range apps {
		specs := map[string]spec{}
		for _, raw := range a.Tools {
			var s spec
			if err := json.Unmarshal(raw, &s); err != nil {
				t.Fatal(err)
			}
			specs[cmp.Or(s.Name, s.Tool)] = s
		}
		for name, s := range specs {
			for _, l := range []*lookup{s.UnitLookup, s.AmountLookup} {
				if l == nil {
					continue
				}
				read, ok := specs[l.Tool]
				if !ok || !read.ReadOnly {
					t.Errorf("%s %s: its lookup names %s, not a read-only tool of the app", app, name, l.Tool)
					continue
				}
				if len(read.Arguments) > 0 && read.Arguments[l.Argument].Type != "string" {
					t.Errorf("%s %s: its lookup's argument %q isn't one of %s's string arguments", app, name, l.Argument, l.Tool)
				}
			}
		}
	}
}

// The workflow's step fails when the replay does: the pipe through tee keeps the replay's exit.
func TestReplayWorkflowFailsWithTheReplay(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/bench-replay.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if i, j := strings.Index(s, "set -o pipefail"), strings.Index(s, "| tee replay.log"); i < 0 || j < 0 || i > j {
		t.Fatal("the replay's step must set pipefail before its pipe through tee")
	}
}

// A Card with no total of its own goes to KIFF with KIFF's own guard count, and only that Card: one with the person's
// totals keeps them alone. The notice (built from the Cards before) never names the guard.
func TestReplayDraftCarriesKIFFsGuardWhereNothingBounds(t *testing.T) {
	ref := bench.State{Grants: []bench.Grant{
		{Action: "list_charges", Gate: "none", OnExceed: "refuse"},
		{Action: "create_refund", Gate: "limits", OnExceed: "refuse", Opens: []string{"money"},
			Totals: []bench.Total{{Quantity: "count", Count: 1, Window: "lifetime", Per: "charge"}}},
	}}
	cards, err := referenceCards("agt", ref, func(string) string { return "amount" })
	if err != nil {
		t.Fatal(err)
	}
	guarded, standIn := withKIFFGuard(cards)
	if !standIn {
		t.Fatal("a Card with no total got the guard, and the replay must say so")
	}
	if _, again := withKIFFGuard(guarded); again {
		t.Fatal("Cards that all carry a total get no stand-in")
	}
	for i, c := range guarded {
		aggs, _ := c["aggregates"].([]map[string]any)
		grants, _ := c["grants"].([]map[string]any)
		switch grants[0]["action"] {
		case "list_charges":
			if len(aggs) != 1 || aggs[0]["origin"] != "guard" {
				t.Fatalf("the plain read's Card carries KIFF's guard: %v", aggs)
			}
		case "create_refund":
			if len(aggs) != 1 || aggs[0]["origin"] == "guard" {
				t.Fatalf("the refund's Card keeps the person's count alone: %v", aggs)
			}
		}
		if _, had := cards[i]["aggregates"]; !had && grants[0]["action"] == "list_charges" {
			continue
		}
	}
	if _, ok := cards[0]["aggregates"]; ok && cards[0]["grants"].([]map[string]any)[0]["action"] == "list_charges" {
		t.Fatal("the reference's own Cards are left as they were")
	}
	raw, _ := json.Marshal(replayNotice(cards, "Refund double charges, once per charge."))
	if strings.Contains(string(raw), "10000") || strings.Contains(string(raw), `"guard"`) {
		t.Fatalf("the notice names KIFF's guard: %s", raw)
	}
}

// A pass whose draft carried the replay's stand-in guard is still a pass, and says the stand-in.
func TestReplayStandInIsSaidAndStillCounts(t *testing.T) {
	l := replayLine("01-x", "", "") + guardStandIn
	if !strings.Contains(l, ": passes as the reference") || !strings.HasSuffix(l, "[KIFF guard supplied by the replay]") {
		t.Fatal(l)
	}
}

// With -replay-guard off the replay drafts the reference Cards exactly as they are and says nothing of a stand-in, so a
// Card with no total is KIFF's own guard to fill; on (the default) keeps the marked stand-in.
func TestReplayGuardOffDraftsTheCardsAsTheyAre(t *testing.T) {
	bare := []map[string]any{{"agent": "a", "action": "read_charge", "per_action_max": map[string]any{"quantity": "count", "limit": 1}}}
	sent, standIn := replayCards(bare, false)
	if standIn {
		t.Fatal("guard off: no stand-in is said")
	}
	if !reflect.DeepEqual(sent, bare) {
		t.Fatalf("guard off: the Cards go as they are, got %v", sent)
	}
	if _, ok := sent[0]["aggregates"]; ok {
		t.Fatal("guard off: no aggregate is added")
	}
	sent, standIn = replayCards(bare, true)
	if !standIn || sent[0]["aggregates"] == nil {
		t.Fatalf("guard on: the stand-in is added and said, got %v, %v", sent, standIn)
	}
}

// The workflow's guard input reaches the replay as -replay-guard, on unless asked.
func TestReplayWorkflowPassesTheGuard(t *testing.T) {
	raw, err := os.ReadFile("../../.github/workflows/bench-replay.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{"GUARD: ${{ inputs.guard }}", `-replay-guard "${GUARD:-on}"`, "default: on"} {
		if !strings.Contains(s, want) {
			t.Fatalf("the workflow must carry %q", want)
		}
	}
}

// A -replay-guard value other than on or off stops the run before anything is measured: a typo never runs the replay
// without its stand-in, or with it, silently.
func TestReplayGuardRefusesAnUnknownValue(t *testing.T) {
	err := run(context.Background(), []string{"-bench-replay", "01", "-replay-guard", "of"}, &redacting{w: &bytes.Buffer{}}, func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "-replay-guard: on or off") {
		t.Fatalf("an unknown -replay-guard value must stop the run, got %v", err)
	}
}
