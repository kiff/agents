package main

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
)

// updateCardView is the Eval account's update_dispute Card as KIFF's Card
// list shows it once its irreversible class was opened with a count total of
// 20 calls a calendar day beside an amount total: the shape the raise starts
// from. The holder's id, the draft id and the words are stand-ins.
const updateCardView = `{
  "id": "chargebacks-eval-update-dispute-2",
  "subject": "agt_evalHolder0000000000",
  "subjects": ["agt_evalHolder0000000000"],
  "domain": "gateway",
  "environment": "",
  "grants": [{"action": "update_dispute", "entity_states": null, "title": "Update a dispute",
    "per_action_max": [{"quantity": "sum(amount)", "quantity_of": "amount", "max": 10000, "unit": "EUR", "scale": 2}],
    "opens": [{"class": "irreversible"}]}],
  "aggregates": [
    {"quantity": "sum(amount)", "quantity_of": "amount", "limit": 1000000, "window": "calendar_day", "measure": "effects", "unit": "EUR", "scale": 2},
    {"quantity": "count", "limit": 20, "window": "calendar_day", "used": 7, "remaining": 13}],
  "active": true,
  "location": "",
  "on_exceed": "refuse",
  "hold_expiry_seconds": 86400,
  "title": "Disputes",
  "draft_id": "drf_eval0001",
  "lines": ["Update a dispute: up to €100.00 each", "At most €10,000.00 a day", "At most 20 a day"]
}`

const updateCard, updateAction = "chargebacks-eval-update-dispute-2", "update_dispute"

// editView is view with f applied, as JSON.
func editView(t *testing.T, view string, f func(c map[string]any)) string {
	t.Helper()
	var c map[string]any
	if err := json.Unmarshal([]byte(view), &c); err != nil {
		t.Fatal(err)
	}
	f(c)
	b, _ := json.Marshal(c)
	return string(b)
}

// The raise previews the update_dispute Card with its one count total at 40
// and submits nothing; step 2 submits exactly that and reads it back. Its
// grants, opening, amount total and on_exceed are as they were, and the
// Card beside it isn't touched.
func TestCardClassRaisesTheUpdateCardsCountOnly(t *testing.T) {
	k := newFakeKIFF(t, updateCardView, evalCardView)
	kiffc := k.server(t)
	ctx := context.Background()

	var out strings.Builder
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	if k.previews != 1 || len(k.submits) != 0 {
		t.Fatalf("step 1: %d previews, %d submits; want 1 and 0", k.previews, len(k.submits))
	}
	log := out.String()
	for _, want := range []string{"raise its count total from 20 to 40 calls a calendar_day", `"revises": "chargebacks-eval-update-dispute-2"`, "nothing submitted"} {
		if !strings.Contains(log, want) {
			t.Fatalf("step 1's log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "agt_evalHolder0000000000") {
		t.Fatalf("the public log names the holder's whole id:\n%s", log)
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(log, "openings_digest: ", 2)[1], "\n", 2)[0])

	out.Reset()
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, digest, "cd1:contract", &out); err != nil {
		t.Fatalf("step 2: %v\n%s", err, out.String())
	}
	if len(k.submits) != 1 {
		t.Fatalf("step 2 sent %d submits; want 1", len(k.submits))
	}
	want := asJSON(map[string]any{
		"id": updateCard, "subject": "agt_evalHolder0000000000", "domain": "gateway", "environment": "",
		"location": "", "on_exceed": "refuse",
		"grants": []any{map[string]any{"action": updateAction, "entity_states": nil,
			"per_action_max": []any{map[string]any{"quantity": "sum(amount)", "max": 10000}},
			"opens":          []any{map[string]any{"class": "irreversible"}}}},
		"aggregates": []any{
			map[string]any{"quantity": "sum(amount)", "limit": 1000000, "window": "calendar_day", "measure": "effects"},
			map[string]any{"quantity": "count", "limit": 40, "window": "calendar_day"}},
	})
	if got := asList(k.submits[0]["cards"]); len(got) != 1 || !reflect.DeepEqual(asJSON(got[0]), want) {
		b, _ := json.MarshalIndent(k.submits[0]["cards"], "", " ")
		t.Fatalf("the submitted Card:\n%s", b)
	}
	if !strings.Contains(out.String(), "confirmed: Card chargebacks-eval-update-dispute-2 now counts 40 calls a calendar_day, raised from 20") {
		t.Fatalf("step 2's log:\n%s", out.String())
	}
	if other := k.cards[1]; other["id"] != evalCard || other["grants"].([]any)[0].(map[string]any)["opens"] != nil {
		t.Fatalf("the Card beside it changed: %v", other)
	}
	// Raised once, it holds 40: the raise again finds nothing to raise.
	n := len(k.submits)
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, "", "", io.Discard); err == nil || !strings.Contains(err.Error(), "nothing to raise") {
		t.Fatalf("the raise again: %v", err)
	}
	if len(k.submits) != n {
		t.Fatal("a refused raise was submitted")
	}
}

// A raise previews and submits nothing unless the Card is the shape it was
// read for: its class already open on one grant, and one count total over
// all its calls at 20 a calendar day.
func TestCardClassRaiseRefusesAndSendsNothing(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		edit func(c map[string]any)
		says string
	}{
		"a count total at another number": {func(c map[string]any) { c["aggregates"].([]any)[1].(map[string]any)["limit"] = 25.0 }, "nothing to raise"},
		"a count total in another window": {func(c map[string]any) { c["aggregates"].([]any)[1].(map[string]any)["window"] = "calendar_month" }, "nothing to raise"},
		"no count total":                  {func(c map[string]any) { c["aggregates"] = c["aggregates"].([]any)[:1] }, "has 0 count totals"},
		"two count totals": {func(c map[string]any) {
			c["aggregates"] = append(c["aggregates"].([]any), map[string]any{"quantity": "count", "limit": 20.0, "window": "rolling_1h"})
		}, "has 2 count totals"},
		"a count total for each item only": {func(c map[string]any) { c["aggregates"].([]any)[1].(map[string]any)["per"] = "dispute" }, "has 0 count totals"},
		"the class not open":               {func(c map[string]any) { delete(c["grants"].([]any)[0].(map[string]any), "opens") }, "doesn't open"},
		"the class open only for one argument": {func(c map[string]any) {
			c["grants"].([]any)[0].(map[string]any)["opens"] = []any{map[string]any{"class": "irreversible", "argument": "dispute_id"}}
		}, "doesn't open"},
		"two grants for the action": {func(c map[string]any) {
			c["grants"] = append(c["grants"].([]any), map[string]any{"action": updateAction, "entity_states": nil})
		}, "has 2 grants"},
	} {
		k := newFakeKIFF(t, editView(t, updateCardView, c.edit))
		err := cardClass(ctx, k.server(t), updateCard, updateAction, evalClass, evalRaise, "", "", io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v (want %q)", name, err, c.says)
		}
		if k.previews != 0 || len(k.submits) != 0 || k.posts != 0 {
			t.Errorf("%s: %d previews, %d submits, %d posts; want none", name, k.previews, len(k.submits), k.posts)
		}
	}
}

// The check behind the raise: one count total's number changed to 40 in its
// window, or it refuses. Any other change to the Card is caught.
func TestOnlyCountRaisedCatchesAnyOtherChange(t *testing.T) {
	var view map[string]any
	_ = json.Unmarshal([]byte(updateCardView), &view)
	before, err := draftOfCard(view)
	if err != nil {
		t.Fatal(err)
	}
	after, err := withRaisedCount(before, updateAction, evalClass, evalCount.Limit, evalRaise)
	if err != nil {
		t.Fatal(err)
	}
	if err := onlyCountRaised(before, after, evalCount.Limit, evalRaise); err != nil {
		t.Fatalf("the raise itself: %v", err)
	}
	aggs := func(c map[string]any) []any { return c["aggregates"].([]any) }
	for name, f := range map[string]func(c map[string]any){
		"another number":           func(c map[string]any) { aggs(c)[1].(map[string]any)["limit"] = 41.0 },
		"another window":           func(c map[string]any) { aggs(c)[1].(map[string]any)["window"] = "calendar_month" },
		"the amount total touched": func(c map[string]any) { aggs(c)[0].(map[string]any)["limit"] = 2000000.0 },
		"the amount total and the count": func(c map[string]any) {
			aggs(c)[0].(map[string]any)["limit"] = 2000000.0
			aggs(c)[1].(map[string]any)["limit"] = 41.0
		},
		"a limit added": func(c map[string]any) {
			c["aggregates"] = append(aggs(c), map[string]any{"quantity": "count", "limit": 5.0, "window": "rolling_1h"})
		},
		"a limit dropped":   func(c map[string]any) { c["aggregates"] = aggs(c)[1:] },
		"on_exceed changed": func(c map[string]any) { c["on_exceed"] = "ask" },
		"an opening added": func(c map[string]any) {
			g := c["grants"].([]any)[0].(map[string]any)
			g["opens"] = append(g["opens"].([]any), map[string]any{"class": "delete"})
		},
		"the opening dropped": func(c map[string]any) { delete(c["grants"].([]any)[0].(map[string]any), "opens") },
		"a grant added": func(c map[string]any) {
			c["grants"] = append(c["grants"].([]any), map[string]any{"action": "close_dispute"})
		},
		"the holder changed": func(c map[string]any) { c["subject"] = "agt_other" },
		"a per added":        func(c map[string]any) { aggs(c)[1].(map[string]any)["per"] = "dispute" },
	} {
		changed := asJSON(after).(map[string]any)
		f(changed)
		if err := onlyCountRaised(before, changed, evalCount.Limit, evalRaise); err == nil {
			t.Errorf("%s: not caught", name)
		}
	}
	// Nothing changed at all is no raise either.
	if err := onlyCountRaised(before, asJSON(before).(map[string]any), evalCount.Limit, evalRaise); err == nil {
		t.Error("no change: not caught")
	}
}

// Only the pinned raise goes on: 40 a calendar day on the update_dispute
// Card. Another number, window, Card, action or class is refused before
// anything is read.
func TestCardClassRaisesOnlyThePinnedCount(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		card, action, class string
		count               countTotal
	}{
		"39 a day":              {updateCard, updateAction, evalClass, countTotal{Limit: 39, Window: "calendar_day"}},
		"41 a day":              {updateCard, updateAction, evalClass, countTotal{Limit: 41, Window: "calendar_day"}},
		"40 a month":            {updateCard, updateAction, evalClass, countTotal{Limit: 40, Window: "calendar_month"}},
		"40 on the close Card":  {evalCard, evalAction, evalClass, evalRaise},
		"40 on another Card":    {"chargebacks-eval-update-dispute-1", updateAction, evalClass, evalRaise},
		"40 on another action":  {updateCard, "refund_charge", evalClass, evalRaise},
		"40 with another class": {updateCard, updateAction, "delete", evalRaise},
	} {
		err := runCardClass(ctx, "http://127.0.0.1:1", config{}, c.card, c.action, c.class, c.count, "", "", false, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "revises only Card") {
			t.Errorf("%s: %v", name, err)
		}
	}
	var out strings.Builder
	err := runCardClass(ctx, "http://127.0.0.1:1", config{}, updateCard, "x", evalClass, evalRaise, "", "", false, &out)
	if err == nil || !strings.Contains(err.Error(), "raising its count total from 20 to 40 calls a calendar_day") {
		t.Errorf("the refusal names the raise: %v", err)
	}
	if err := runCardClass(ctx, "http://127.0.0.1:1", config{}, updateCard, updateAction, evalClass, evalRaise, "", "", false, io.Discard); err == nil || !strings.Contains(err.Error(), "are required") {
		t.Errorf("the pinned raise goes on to the session: %v", err)
	}
}

// A session held to the phone's approval key signs the widening with that key
// (KIFF counts it as the approval), so the raise previews and submits there
// as on a device key alone.
func TestCardClassGoesOnOnASessionHeldToItsApprovalKey(t *testing.T) {
	k := newFakeKIFF(t, updateCardView)
	k.mode = "key"
	kiffc := k.server(t)
	ctx := context.Background()
	var out strings.Builder
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), `approval_mode: "key"`) || k.previews != 1 || len(k.submits) != 0 {
		t.Fatalf("step 1 on a key session: %d previews, %d submits\n%s", k.previews, len(k.submits), out.String())
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, digest, "cd1:contract", io.Discard); err != nil || len(k.submits) != 1 {
		t.Fatalf("step 2 on a key session: %v, %d submits", err, len(k.submits))
	}
}

// KIFF puts display fields on each grant of a Card in force (kiff/cloud
// card_lines.go inForceGrantKeys: its kind, its app, and gate* for what KIFF
// does with its calls). They aren't signed and a draft never carries them, so
// the copy reads past them and sends none back.
func TestCardClassReadsPastAGrantsDisplayFields(t *testing.T) {
	view := editView(t, updateCardView, func(c map[string]any) {
		g := c["grants"].([]any)[0].(map[string]any)
		for k, v := range map[string]any{"tool_class": "irreversible", "kind_floor": "irreversible", "kind_known": true, "kind_unknown": true, "app": "stripe",
			"gate": "limits", "gate_why": "access", "gate_else": "asks", "gate_when": "whole", "gate_limit": "40 a day", "gate_from": "read"} {
			g[k] = v
		}
	})
	k := newFakeKIFF(t, view)
	kiffc := k.server(t)
	ctx := context.Background()
	var out strings.Builder
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, digest, "cd1:contract", io.Discard); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	g := asList(asList(k.submits[0]["cards"])[0]["grants"])[0]
	for _, key := range []string{"tool_class", "kind_floor", "kind_known", "kind_unknown", "app", "gate", "gate_why", "gate_else", "gate_when", "gate_limit", "gate_from", "title"} {
		if _, ok := g[key]; ok {
			t.Errorf("the draft carries the view's %q", key)
		}
	}
	// A key it knows neither way still stops the copy, before anything is sent.
	k2 := newFakeKIFF(t, editView(t, updateCardView, func(c map[string]any) { c["grants"].([]any)[0].(map[string]any)["gate_new"] = "x" }))
	if err := cardClass(ctx, k2.server(t), updateCard, updateAction, evalClass, evalRaise, "", "", io.Discard); err == nil || !strings.Contains(err.Error(), `"gate_new"`) || k2.posts != 0 {
		t.Fatalf("an unknown grant key: %v, %d posts", err, k2.posts)
	}
}

// A grant's kind, the class its person signed for the tool, and where it came
// from are part of the Card (contract.CardGrant kind, kind_from): the copy
// carries them unchanged, never drops them, so a revision never lowers a kind.
// A stop names every key the copy doesn't know, not only the first.
func TestCardClassCarriesAGrantsSignedKind(t *testing.T) {
	view := editView(t, updateCardView, func(c map[string]any) {
		g := c["grants"].([]any)[0].(map[string]any)
		g["kind"], g["kind_from"], g["gate"] = "irreversible", "person", "limits"
	})
	k := newFakeKIFF(t, view)
	kiffc := k.server(t)
	ctx := context.Background()
	var out strings.Builder
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, "", "", &out); err != nil {
		t.Fatalf("step 1: %v\n%s", err, out.String())
	}
	digest := strings.TrimSpace(strings.SplitN(strings.SplitN(out.String(), "openings_digest: ", 2)[1], "\n", 2)[0])
	if err := cardClass(ctx, kiffc, updateCard, updateAction, evalClass, evalRaise, digest, "cd1:contract", io.Discard); err != nil {
		t.Fatalf("step 2: %v", err)
	}
	g := asList(asList(k.submits[0]["cards"])[0]["grants"])[0]
	if g["kind"] != "irreversible" || g["kind_from"] != "person" {
		t.Fatalf("the draft's grant: kind %v, kind_from %v; want irreversible, person", g["kind"], g["kind_from"])
	}
	if _, ok := g["gate"]; ok {
		t.Fatal("the draft carries the view's gate")
	}
	k2 := newFakeKIFF(t, editView(t, updateCardView, func(c map[string]any) {
		g := c["grants"].([]any)[0].(map[string]any)
		g["zeta_new"], g["alpha_new"] = "x", "y"
	}))
	err := cardClass(ctx, k2.server(t), updateCard, updateAction, evalClass, evalRaise, "", "", io.Discard)
	if err == nil || !strings.Contains(err.Error(), `"alpha_new", "zeta_new"`) || k2.posts != 0 {
		t.Fatalf("two unknown grant keys: %v, %d posts", err, k2.posts)
	}
}
