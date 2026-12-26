package show

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// All that's wrong with a notice is said in one answer, each fault with where it is and how to write it: a card in production
// stood at its fourth try, and a refund's at its eighth, since each try was told of one fault.
func TestANoticeIsToldAllItsFaultsAtOnce(t *testing.T) {
	said := func(rules string) string {
		t.Helper()
		ctx := tool.WithWrote(context.Background(), func() string { return "it buys paper, up to 30 euros by itself; add each order to my sheet" })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Buys paper","rules":`+rules+`}`))
		if err != nil || !r.IsError || r.Component != nil {
			t.Fatalf("shown: %v %s", err, r.Component)
		}
		return r.Text
	}
	const pay = `{"tool":"browse_pay","each_call":"asks","asked":"it buys paper","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"3000","window":"each","past":"refused"}]}`
	got := said(`[` + pay + `,` +
		`{"tool":"add_row","each_call":"runs","limits":[{"of":"count","most":20,"window":"a week","asked":"20 a week"}]},` +
		`{"tool":"send_reply","each_call":"runs","limits":[{"of":"count","most":5,"window":"calendar_day","past":"asks","asked":"five a day"}]}]`)
	for _, want := range []string{
		"4 things to put right, and these are all.",
		"limit 1 of rule 1 (browse_pay): amount is 3000.00 EUR, and", // told by what its person typed, which Call alone sees
		"limit 1 of rule 2 (add_row): window is each",
		"limit 1 of rule 2 (add_row): past is asks or refused",
		"rule 2 (add_row), rule 3 (send_reply): the owner gave a limit there in their own words", // said once, for both
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the answer lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "The owner hasn't seen this notice") != 1 {
		t.Errorf("not one ending:\n%s", got)
	}
	// One fault is said alone, with no count.
	if got := said(`[` + pay + `]`); strings.Contains(got, "(1)") || strings.Contains(got, "these are all") || !strings.HasPrefix(got, "notice rules-1: limit 1 of rule 1 (browse_pay): amount is 3000.00 EUR") {
		t.Errorf("one fault: %s", got)
	}
	// A cost in most alone is in no unit that can be said, so it isn't held against their words as well.
	if got := said(`[` + strings.Replace(pay, `"amount":"3000"`, `"most":4000`, 1) + `]`); !strings.Contains(got, "goes in amount") || strings.Contains(got, "neither in what the owner typed") {
		t.Errorf("a cost in most: %s", got)
	}
}

// The notice's own fields, its address and its rules are in the same answer.
func TestANoticesOwnFaultsAreInTheSameAnswer(t *testing.T) {
	_, err := Parse(json.RawMessage(`{"type":"notice","id":"rules-1","tone":"loud","text":"","lang":"German","rules":[{"tool":"browse_pay","each_call":"asks","purchase":{"currency":"euro","categories":[]}}],` +
		`"deliver_to":{"line1":"","postal_code":"10115","city":"Berlin","country":"Germany"}}`))
	if err == nil {
		t.Fatal("shown")
	}
	for _, want := range []string{"tone is one of", "text", "lang is the language", "rule 1 (browse_pay): purchase has the currency", "deliver_to.line1: it's required", "deliver_to.country: it's the country's two-letter code"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the answer lacks %q:\n%v", want, err)
		}
	}
}

// A currency nobody can read is one fault: what's wrong with the amounts can't be known before it.
func TestAnAmountIsntBlamedForItsCurrency(t *testing.T) {
	said, ok := shownRules(t, purchase("euro", `{"of":"sum(total)","amount":"30.505","window":"each","past":"refused"}`))
	if ok || strings.Contains(said, "amount is") || strings.Contains(said, "these are all") || !strings.Contains(said, "purchase has the currency") {
		t.Errorf("%v %s", ok, said)
	}
}
