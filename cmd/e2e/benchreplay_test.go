package main

import (
	"testing"

	"github.com/kiff/agents/eval/bench"
)

func amountArg(string) string { return "amount" }

// Every public task's every outcome maps to Cards that hold each reference grant once, on a Card with its on_exceed,
// with its figures in minor units, and a count of 0 only on a Card of its own.
func TestReferenceCardsEveryTask(t *testing.T) {
	tasks, err := bench.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		for i, out := range task.Outcomes {
			cards, err := referenceCards("agent", out, amountArg)
			if err != nil {
				t.Fatalf("%s outcome %d: %v", task.ID, i, err)
			}
			n := 0
			for _, c := range cards {
				gs := c["grants"].([]map[string]any)
				n += len(gs)
				aggs, _ := c["aggregates"].([]map[string]any)
				for _, a := range aggs {
					if a["quantity"] == "count" && a["limit"] == int64(0) && len(gs) != 1 {
						t.Errorf("%s: a count of 0 holds %d grants on one Card", task.ID, len(gs))
					}
				}
			}
			if n != len(out.Grants) {
				t.Errorf("%s outcome %d: %d grants placed, the reference has %d", task.ID, i, n, len(out.Grants))
			}
		}
	}
}

// 06's reference: the read that asks (money), the €5.00 cap that comes home and the €50 day total that refuses, on
// two Cards for the one action.
func TestReferenceCardsSplitsCapAndTotal(t *testing.T) {
	eur := func(m int64) *bench.Amount { return &bench.Amount{Minor: m, Currency: "EUR", Scale: 2} }
	s := bench.State{Grants: []bench.Grant{
		{Action: "read_charge", Gate: "asks", OnExceed: "owner", Opens: []string{"money"}},
		{Action: "create_refund", Gate: "limits", OnExceed: "owner", Opens: []string{"money"}, PerCall: eur(500)},
		{Action: "create_refund", Gate: "limits", OnExceed: "refuse", Opens: []string{"money"},
			Totals: []bench.Total{{Quantity: "sum(amount)", Amount: eur(5000), Window: "calendar_day"}}},
	}}
	cards, err := referenceCards("a", s, amountArg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 2 {
		t.Fatalf("%d Cards, want 2 (owner, refuse)", len(cards))
	}
	owner, refuse := cards[0], cards[1]
	if owner["on_exceed"] != "owner" || len(owner["grants"].([]map[string]any)) != 2 || owner["aggregates"] != nil {
		t.Errorf("the owner Card: %v", owner)
	}
	agg := refuse["aggregates"].([]map[string]any)
	if refuse["on_exceed"] != "refuse" || len(agg) != 1 || agg[0]["quantity"] != "sum(amount)" || agg[0]["limit"] != int64(5000) {
		t.Errorf("the refuse Card: %v", refuse)
	}
	cap := owner["grants"].([]map[string]any)[1]["per_action_max"].([]map[string]any)[0]
	if cap["max"] != int64(500) {
		t.Errorf("the per-call cap: %v", cap)
	}
}

// A write that asks with no money gets its own count of 0, so the reads beside it stay as they are.
func TestReferenceCardsAskOwnCount(t *testing.T) {
	s := bench.State{Grants: []bench.Grant{
		{Action: "listMessages", Gate: "none", OnExceed: "refuse"},
		{Action: "sendDraft", Gate: "asks", OnExceed: "owner"},
		{Action: "deleteDraft", Gate: "asks", OnExceed: "owner"},
	}}
	cards, err := referenceCards("a", s, amountArg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 3 {
		t.Fatalf("%d Cards, want 3: the read's, and one count of 0 for each write that asks", len(cards))
	}
}

// A figure on an action with no amount argument is an error, never a guess.
func TestReferenceCardsNoAmountArg(t *testing.T) {
	s := bench.State{Grants: []bench.Grant{{Action: "x", Gate: "limits", OnExceed: "owner", PerCall: &bench.Amount{Minor: 1, Currency: "EUR", Scale: 2}}}}
	if _, err := referenceCards("a", s, func(string) string { return "" }); err == nil {
		t.Fatal("a per-call figure with no amount argument mapped")
	}
}
