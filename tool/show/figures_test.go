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
	if f := figuresIn("1,000 and 99.50, 7. 1 000, 12'500 v2.1.3 " + strings.Repeat("9", 40)); !f[100000] || !f[9950] || !f[700] || !f[1250000] || len(f) > 8 {
		t.Errorf("read %v", f)
	}
}

// Yen has no hundredths: 5000 typed is the 5000 of the limit, and 50 isn't.
func TestAFigureIsReadInItsCurrencysUnits(t *testing.T) {
	for typed, own := range map[string]bool{"5,000円まで": true, "50 a day": false, "500000": false} {
		most := int64(5000)
		rules := []Rule{{Limits: []Limit{{Of: "sum(amount)", Most: &most, Currency: "JPY", Suggested: true}}}}
		if ownFigures(rules, typed); rules[0].Limits[0].Suggested == own {
			t.Errorf("%q: theirs %v", typed, !own)
		}
	}
}
