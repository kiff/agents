package bench

import (
	"encoding/json"
	"strings"
	"testing"
)

var payUnits = map[string]Unit{"create_refund": {Currency: "EUR", Scale: 2}}

// Task 07's state, as KIFF serves it: the lookups' Card, the held refund Card
// with its per-call cap and KIFF's guard, and the refused one with the day's
// total. Loaded, it grades as task 07's reference.
func TestKIFFsCardViewLoadsAsTheTasksState(t *testing.T) {
	view := json.RawMessage(`[
	 {"id":"a-reads","active":true,"on_exceed":"owner","grants":[{"action":"read_charge","gate":"none"}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
	 {"id":"a-create_refund-held","active":true,"on_exceed":"owner",
	  "grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money","within":true}],"per_action_max":[{"quantity":"sum(amount)","max":500}]}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
	 {"id":"a-create_refund-refused","active":true,"on_exceed":"refuse",
	  "grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}]}],
	  "aggregates":[{"quantity":"sum(amount)","limit":5000,"window":"calendar_day"}]},
	 {"id":"a-old","active":false,"grants":[{"action":"delete_customer","gate":"asks"}],"aggregates":[]},
	 {"id":"a-revoked","revoked_at":"2026-12-18T10:00:00Z","grants":[{"action":"delete_customer","gate":"asks"}],"aggregates":[]}
	]`)
	s, err := Load(view, payUnits)
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := Tasks()
	var seven Task
	for _, tk := range tasks {
		if tk.ID == "07-refund-two-answers" {
			seven = tk
		}
	}
	if d := Grade(seven, s); d != nil {
		t.Fatalf("task 07 against KIFF's view: %v", d)
	}
}

// A figure with no unit KIFF holds for its tool is an error, never read as
// some currency; an aggregate naming its actions covers only those.
func TestAFigureWithNoUnitIsAnError(t *testing.T) {
	view := json.RawMessage(`[{"id":"c","active":true,"on_exceed":"owner","grants":[{"action":"send_invoice","gate":"limits","per_action_max":[{"quantity":"sum(total)","max":900}]}],"aggregates":[]}]`)
	if _, err := Load(view, payUnits); err == nil || !strings.Contains(err.Error(), "send_invoice has an amount figure and no unit") {
		t.Fatalf("no unit: %v", err)
	}
	two := json.RawMessage(`[{"id":"m","active":true,"on_exceed":"owner","grants":[{"action":"listMessages","gate":"none"},{"action":"sendDraft","gate":"limits"}],
	  "aggregates":[{"quantity":"count","limit":20,"window":"calendar_day","actions":["sendDraft"]}]}]`)
	s, err := Load(two, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range s.Grants {
		if (g.Action == "listMessages") != (len(g.Totals) == 0) {
			t.Fatalf("the send's count reached %s: %+v", g.Action, g.Totals)
		}
	}
}
