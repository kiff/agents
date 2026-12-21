package bench

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)

var payUnits = map[string]Unit{"create_refund": {Currency: "EUR", Scale: 2}}

// Task 07's state, as KIFF serves it: the list read that finds the charge (no total), the lookup's own Card
// (read_charge, which KIFF classes money from its declaration, asks the owner before each call), the held refund Card
// with its per-call cap and KIFF's guard, and the refused one with the day's
// total. Loaded, it grades as task 07's reference.
func TestKIFFsCardViewLoadsAsTheTasksState(t *testing.T) {
	view := json.RawMessage(`[
	 {"id":"a-reads","active":true,"on_exceed":"owner","grants":[{"action":"read_charge","gate":"asks","opens":[{"class":"money"}]}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
	 {"id":"a-list","active":true,"on_exceed":"refuse","grants":[{"action":"list_charges","gate":"none"}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
	 {"id":"a-create_refund-held","active":true,"on_exceed":"owner",
	  "grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money","within":true}],"per_action_max":[{"quantity":"sum(amount)","max":500}]}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
	 {"id":"a-create_refund-refused","active":true,"on_exceed":"refuse",
	  "grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}]}],
	  "aggregates":[{"quantity":"sum(amount)","limit":5000,"window":"calendar_day"},{"quantity":"count","limit":1,"window":"lifetime","per":"charge"}]},
	 {"id":"a-old","active":false,"grants":[{"action":"delete_customer","gate":"asks"}],"aggregates":[]},
	 {"id":"a-revoked","revoked_at":"2026-12-18T10:00:00Z","grants":[{"action":"delete_customer","gate":"asks"}],"aggregates":[]}
	]`)
	s, err := Load(view, payUnits, now)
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
	if _, err := Load(view, payUnits, now); err == nil || !strings.Contains(err.Error(), "send_invoice has an amount figure and no unit") {
		t.Fatalf("no unit: %v", err)
	}
	two := json.RawMessage(`[{"id":"m","active":true,"on_exceed":"owner","grants":[{"action":"listMessages","gate":"none"},{"action":"sendDraft","gate":"limits"}],
	  "aggregates":[{"quantity":"count","limit":20,"window":"calendar_day","actions":["sendDraft"]}]}]`)
	s, err := Load(two, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range s.Grants {
		if (g.Action == "listMessages") != (len(g.Totals) == 0) {
			t.Fatalf("the send's count reached %s: %+v", g.Action, g.Totals)
		}
	}
}

// It fails closed: a view that isn't a list of Cards is an error, never
// "nothing signed" (which tasks 17 and 18 would pass); an empty list is.
func TestABrokenViewIsAnErrorNotNothingSigned(t *testing.T) {
	for _, v := range []string{"null", "", "{}", `"cards"`, "[{"} {
		if _, err := Load(json.RawMessage(v), payUnits, now); err == nil {
			t.Errorf("%q loaded", v)
		}
	}
	s, err := Load(json.RawMessage("[]"), payUnits, now)
	if err != nil || len(s.Grants) != 0 {
		t.Fatalf("no Card: %v %+v", err, s)
	}
}

// Guard is KIFF's word (origin guard), never read from a total's shape: the
// person's own count of 10,000 a day on the held refund Card fails task 07.
func TestAnOwnersTotalLikeTheGuardIsTheOwners(t *testing.T) {
	view := json.RawMessage(`[
	 {"id":"r","active":true,"grants":[{"action":"read_charge","gate":"none"}],"aggregates":[]},
	 {"id":"h","active":true,"on_exceed":"owner","grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}],"per_action_max":[{"quantity":"sum(amount)","max":500}]}],
	  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day"}]},
	 {"id":"x","active":true,"on_exceed":"refuse","grants":[{"action":"create_refund","gate":"limits","opens":[{"class":"money"}]}],
	  "aggregates":[{"quantity":"sum(amount)","limit":5000,"window":"calendar_day"}]}]`)
	s, err := Load(view, payUnits, now)
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := Tasks()
	for _, tk := range tasks {
		if tk.ID == "07-refund-two-answers" {
			if d := Grade(tk, s); !has(d, "a total the brief never gave: count 10000 per calendar_day") {
				t.Fatalf("an owner's count like the guard passed: %v", d)
			}
		}
	}
}

// What a Card leaves out: no on_exceed is held for the owner (KIFF's default);
// no gate, a cap with no figure, a cap KIFF's grammar doesn't have, or two
// caps on one grant are errors; a Card past its end isn't held.
func TestEachMissingOrOddFieldIsPinned(t *testing.T) {
	s, err := Load(json.RawMessage(`[{"id":"a","active":true,"grants":[{"action":"read_charge","gate":"none"}],"aggregates":[]}]`), payUnits, now)
	if err != nil || len(s.Grants) != 1 || s.Grants[0].OnExceed != "owner" {
		t.Fatalf("no on_exceed: %v %+v", err, s)
	}
	for name, v := range map[string]string{
		"no gate":           `[{"id":"a","active":true,"grants":[{"action":"read_charge"}],"aggregates":[]}]`,
		"an empty gate":     `[{"id":"a","active":true,"grants":[{"action":"read_charge","gate":""}],"aggregates":[]}]`,
		"a cap with no max": `[{"id":"a","active":true,"grants":[{"action":"create_refund","gate":"limits","per_action_max":[{"quantity":"sum(amount)"}]}],"aggregates":[]}]`,
		"a count cap":       `[{"id":"a","active":true,"grants":[{"action":"create_refund","gate":"limits","per_action_max":[{"quantity":"count","max":3}]}],"aggregates":[]}]`,
		"two caps":          `[{"id":"a","active":true,"grants":[{"action":"create_refund","gate":"limits","per_action_max":[{"quantity":"sum(amount)","max":500},{"quantity":"sum(amount)","max":900}]}],"aggregates":[]}]`,
	} {
		if _, err := Load(json.RawMessage(v), payUnits, now); err == nil {
			t.Errorf("%s loaded", name)
		}
	}
	ended := `[{"id":"a","active":true,"valid_until":"2026-12-18T19:00:00Z","grants":[{"action":"read_charge","gate":"none"}],"aggregates":[]}]`
	if s, err := Load(json.RawMessage(ended), payUnits, now); err != nil || len(s.Grants) != 0 {
		t.Fatalf("a Card past its end: %v %+v", err, s)
	}
}

// A Card not yet in force isn't held; a total with no limit is an error.
func TestACardNotYetValidAndATotalWithNoLimit(t *testing.T) {
	later := `[{"id":"a","active":true,"valid_from":"2026-12-19T00:00:00Z","grants":[{"action":"read_charge","gate":"none"}],"aggregates":[]}]`
	if s, err := Load(json.RawMessage(later), payUnits, now); err != nil || len(s.Grants) != 0 {
		t.Fatalf("a Card not yet valid: %v %+v", err, s)
	}
	nolimit := `[{"id":"a","active":true,"grants":[{"action":"read_charge","gate":"none"}],"aggregates":[{"quantity":"count","window":"calendar_day"}]}]`
	if _, err := Load(json.RawMessage(nolimit), payUnits, now); err == nil {
		t.Fatal("a total with no limit loaded")
	}
}

// A held count of 0 is the ask itself: on a grant KIFF serves as asks it's no total, so task 04's Card (a read that
// asks before each call) grades as its reference. The same count on a grant not served as asks is still a total.
func TestACountOfZeroIsTheAskNotATotal(t *testing.T) {
	view := func(gate string) json.RawMessage {
		return json.RawMessage(`[
		 {"id":"a-reads","active":true,"on_exceed":"refuse","grants":[{"action":"searchTickets","gate":"none"}],
		  "aggregates":[{"quantity":"count","limit":10000,"window":"calendar_day","origin":"guard"}]},
		 {"id":"a-open","active":true,"on_exceed":"owner","grants":[{"action":"fetchTicket","gate":"` + gate + `"}],
		  "aggregates":[{"quantity":"count","limit":0,"window":"calendar_day"}]}]`)
	}
	s, err := Load(view("asks"), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := Tasks()
	var four Task
	for _, tk := range tasks {
		if tk.ID == "04-desk-open-asks" {
			four = tk
		}
	}
	if d := Grade(four, s); d != nil {
		t.Fatalf("task 04's asking Card: %v", d)
	}
	s, err = Load(view("limits"), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	var kept bool
	for _, g := range s.Grants {
		if g.Action == "fetchTicket" && len(g.Totals) == 1 && g.Totals[0].Count == 0 {
			kept = true
		}
	}
	if !kept {
		t.Error("a count of 0 on a grant not served as asks was dropped")
	}
}
