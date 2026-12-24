package show

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// A figure its owner typed is never read back to them as the agent's idea, in whatever way or script they wrote it; one they
// didn't, and one like it that isn't it, stays marked.
func TestAFigureItsOwnerTypedIsntTheAgentsSuggestion(t *testing.T) {
	for typed, stays := range map[string][2]bool{ // whether 100 euros a day, and 3 calls, stay the agent's idea
		"No. Make it €100 a day before you ask me":  {false, true},
		"höchstens 100,00 € am Tag, dreimal":        {false, true},
		"3 calls, never more than 1.000 euros":      {true, false},
		"up to 100.5 a day":                         {true, true},
		"we have 10000 customers and 300 suppliers": {true, true},
		"حتى ١٠٠ يورو":                              {false, true},
		"a hundred a day, 1000 in all":              {true, true},
		"":                                          {true, true},
	} {
		ctx := tool.WithTyped(context.Background(), func() string { return typed })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Takes deposits","rules":[{"tool":"take_deposit","each_call":"runs","limits":[`+
			`{"of":"sum(amount)","most":10000,"currency":"EUR","window":"calendar_day","past":"asks","suggested":true},{"of":"count","most":3,"window":"rolling_7d","past":"asks","suggested":true}]}]}`))
		if err != nil || r.IsError {
			t.Fatalf("%q: %v %s", typed, err, r.Text)
		}
		var c Component
		_ = json.Unmarshal(r.Component, &c)
		if got := [2]bool{c.Rules[0].Limits[0].Suggested, c.Rules[0].Limits[1].Suggested}; got != stays {
			t.Errorf("%q: suggested %v, want %v", typed, got, stays)
		}
	}
	if f := figuresIn("1,000 and 99.50, 7. 1 000, 12'500 v2.1.3 "+strings.Repeat("9", 40), false); !f[1000000] || !f[99500] || !f[7000] || !f[12500000] || len(f) > 8 {
		t.Errorf("read %v", f)
	}
}

// A figure said in words is its owner's where the agent quotes the words they typed, in any language; a quote they never wrote,
// or none, leaves it the agent's idea, whatever the agent says of it. The quote is shown to nobody.
func TestAFigureSaidInWordsIsItsOwners(t *testing.T) {
	for _, c := range []struct {
		typed, limit string
		theirs       bool
	}{
		{"Every evening, tell me which emails I need to answer. Never look into my mailbox more than three times a day in all.", `"asked":"more than three times a day in all"`, true},
		{"Schau höchstens  dreimal\nam Tag nach.", `"asked":"höchstens dreimal am Tag"`, true},
		{"一日三回まで見てください", `"asked":"一日三回まで"`, true},
		{"tell me which emails I need to answer", `"asked":"three times a day"`, false},
		{"tell me which emails I need to answer", `"asked":" "`, false},
		{"tell me which emails I need to answer", `"suggested":false`, false},
		{"three times a day", `"suggested":true`, false},
		{"3 times a day", `"suggested":true`, true},
	} {
		typed := c.typed
		ctx := tool.WithTyped(context.Background(), func() string { return typed })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Reads mails","rules":[{"tool":"list_mails","each_call":"runs","limits":[`+
			`{"of":"count","most":3,"window":"calendar_day","past":"refused",`+c.limit+`}]}]}`))
		if err != nil || r.IsError {
			t.Fatalf("%q: %v %s", typed, err, r.Text)
		}
		var got Component
		_ = json.Unmarshal(r.Component, &got)
		if l := got.Rules[0].Limits[0]; l.Suggested == c.theirs || l.Asked != "" || strings.Contains(string(r.Component), `"asked"`) {
			t.Errorf("%q with %s: %s", typed, c.limit, r.Component)
		}
	}
}

// A figure is read in its currency's units: 5,000 typed is a yen limit of 5000, and 1000 is no limit of 100 dinars.
func TestAFigureIsReadInItsCurrencysUnits(t *testing.T) {
	for _, c := range []struct {
		typed, currency string
		most            int64
		own             bool
	}{
		{"5,000円まで", "JPY", 5000, true}, {"50 a day", "JPY", 5000, false}, {"500000", "JPY", 5000, false},
		{"100 a day", "KWD", 100000, true}, {"we have 1000 customers", "KWD", 100000, false}, {"99.50", "KWD", 99500, true}, {"99.50", "KWD", 99505, false},
		{"99.500 a day", "KWD", 99500, true}, {"1,000 a day", "KWD", 1000000, true}, {"99.500", "EUR", 9950, false}, {"99.500", "EUR", 9950000, true},
	} {
		rules := []Rule{{Limits: []Limit{{Of: "sum(amount)", Most: &c.most, Currency: c.currency, Suggested: true}}}}
		if ownFigures(rules, c.typed); rules[0].Limits[0].Suggested == c.own {
			t.Errorf("%q for %d %s: theirs %v", c.typed, c.most, c.currency, !c.own)
		}
	}
}
