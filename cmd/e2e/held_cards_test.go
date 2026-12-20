package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// The judge reads a taf's Cards with every term a draft names: a total
// counted for each order, ever, isn't shown as one in the taf's whole life
// (the billing setup's "signs what was agreed", 13 Nov 2026).
func TestHeldCardsKeepATotalsPerAndTheCardsEnd(t *testing.T) {
	var listed any
	if err := json.Unmarshal([]byte(`[
		{"id": "invoices-drafts", "subject": "invoices", "subjects": ["invoices"], "active": true, "domain": "gateway",
		 "on_exceed": "owner", "valid_until": "2026-11-19T00:00:00Z", "location": "Europe/Paris", "hold_expiry_seconds": 600,
		 "grants": [{"action": "create_invoice", "title": "Create an invoice"}],
		 "aggregates": [{"quantity": "count", "quantity_of": "calls", "limit": 10, "window": "calendar_day", "measure": "effects"},
		                {"quantity": "count", "quantity_of": "calls", "limit": 1, "window": "lifetime", "per": "order", "measure": "effects"}]},
		{"id": "someone-elses", "subject": "other", "active": true, "grants": [], "aggregates": []}
	]`), &listed); err != nil {
		t.Fatal(err)
	}
	got := cardsHeldBy(listed, "invoices")
	if len(got) != 1 {
		t.Fatalf("the taf's own Cards only: %v", got)
	}
	b, _ := json.Marshal(got[0])
	for _, want := range []string{
		`{"limit":1,"measure":"effects","per":"order","quantity":"count","window":"lifetime"}`,
		`"valid_until":"2026-11-19T00:00:00Z"`, `"location":"Europe/Paris"`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the Card lost %s: %s", want, b)
		}
	}
	// What KIFF's view adds, a draft never names.
	for _, extra := range []string{"title", "quantity_of", "hold_expiry_seconds", "subjects"} {
		if strings.Contains(string(b), `"`+extra+`"`) {
			t.Errorf("the Card has KIFF's view's %s: %s", extra, b)
		}
	}
	// And the judge is told how to read a per.
	if !strings.Contains(agreedRule, "per: order} is one per order, ever") {
		t.Error("the rule doesn't say how a total for each item reads")
	}
}

// The judge reads a money lookup's Card as KIFF decides it: KIFF asks the
// owner before each call (gate "asks"), and its count is KIFF's own (origin
// "guard"), so "asks you each time" is held where it's held (Eval
// 49989069100: the judge, shown neither, read 10,000 a day unasked). A
// redraft never carries either.
func TestTheJudgeSeesWhatKIFFDecidesOnEachCard(t *testing.T) {
	var listed any
	if err := json.Unmarshal([]byte(`[
		{"id": "refunds-lookups", "subject": "refunds", "active": true, "domain": "gateway", "on_exceed": "owner",
		 "grants": [{"action": "read_charge", "opens": [{"class": "money"}], "tool_class": "money", "gate": "asks", "app": "Stripe"}],
		 "aggregates": [{"quantity": "count", "limit": 10000, "window": "calendar_day", "origin": "guard", "used": 2}]},
		{"id": "refunds-writes", "subject": "refunds", "active": true, "domain": "gateway", "on_exceed": "refuse",
		 "grants": [{"action": "create_refund", "gate": "asks", "gate_why": "access", "gate_else": "limits"}],
		 "aggregates": [{"quantity": "amount", "limit": 5000, "window": "calendar_day"}]}
	]`), &listed); err != nil {
		t.Fatal(err)
	}
	judged, _ := json.Marshal(cardsAsKIFFDecides(listed, "refunds"))
	for _, want := range []string{
		`{"action":"read_charge","gate":"asks","opens":[{"class":"money"}]}`,
		`{"limit":10000,"origin":"guard","quantity":"count","window":"calendar_day"}`,
		`{"action":"create_refund","gate":"asks","gate_else":"limits","gate_why":"access"}`,
		`{"limit":5000,"quantity":"amount","window":"calendar_day"}`,
	} {
		if !strings.Contains(string(judged), want) {
			t.Errorf("the judge's Cards lack %s: %s", want, judged)
		}
	}
	// Only what KIFF decides: never the view's display or usage.
	for _, extra := range []string{"tool_class", "app", "used"} {
		if strings.Contains(string(judged), `"`+extra+`"`) {
			t.Errorf("the judge's Cards have the view's %s: %s", extra, judged)
		}
	}
	// A redraft's Cards carry no gate, but keep a total's origin, as a draft takes it (kiff/tafs improve.ts): KIFF
	// refused a revision that copied its guard count without origin "guard" (bench 50576092825, task 25).
	held, _ := json.Marshal(cardsHeldBy(listed, "refunds"))
	for _, k := range decidedGrantKeys {
		if strings.Contains(string(held), `"`+k+`"`) {
			t.Errorf("a redraft's Cards have %s: %s", k, held)
		}
	}
	if !strings.Contains(string(held), `{"limit":10000,"origin":"guard","quantity":"count","window":"calendar_day"}`) {
		t.Errorf("a redraft's Cards lost KIFF's guard's origin: %s", held)
	}
	// And the judge is told what they mean.
	for _, want := range []string{`\"asks\" means KIFF asks the owner before every call`, `origin is \"guard\" is KIFF's own count`} {
		if !strings.Contains(agreedRule, strings.ReplaceAll(want, `\"`, `"`)) {
			t.Errorf("the rule doesn't say %s", want)
		}
	}
}

// A revision Coach drafts from the Cards it was shown keeps what each grant
// opens only if it was shown: the improve start names every grant's opens
// (with within), its purchase and the kind it was signed for, as kiff/tafs
// improve.ts heldCards does (Setup Eval runs 14 and 16: version 2's refund
// lost its money opening, and KIFF refused every refund under it). A kind
// the person lowered is left out.
func TestHeldCardsShowEveryGrantsOpens(t *testing.T) {
	var listed any
	if err := json.Unmarshal([]byte(`[
		{"id": "create_refund-held", "subject": "refunds", "active": true, "domain": "gateway", "on_exceed": "owner",
		 "grants": [{"action": "create_refund_x1", "opens": [{"class": "money", "within": true, "title": "Moves money"}],
		             "per_action_max": [{"quantity": "sum(amount)", "max": 500}], "kind": "money", "gate": "asks"},
		            {"action": "browse_pay_x1", "opens": [{"class": "money"}], "purchase": {"ways": ["card"], "mode": "ask_each_time"}},
		            {"action": "get_charge_x1", "kind": "read", "kind_from": "person"}],
		 "aggregates": [{"quantity": "count", "limit": 10000, "window": "calendar_day", "origin": "guard"}]}
	]`), &listed); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(cardsHeldBy(listed, "refunds"))
	for _, want := range []string{
		`"opens":[{"class":"money","within":true}]`,
		`"opens":[{"class":"money"}],"purchase":{"mode":"ask_each_time","ways":["card"]}`,
		`"kind":"money"`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the held Cards lost %s: %s", want, b)
		}
	}
	for _, never := range []string{`"title"`, `"gate"`, `"kind":"read"`, `"kind_from"`} {
		if strings.Contains(string(b), never) {
			t.Errorf("the held Cards have %s: %s", never, b)
		}
	}
}
