package show

import (
	"context"
	"encoding/json"
	"strconv"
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

// A limit given in words goes on with those words, as the agent quotes them: whether the owner typed them is tafs cloud's to
// find, and nothing here says that they did. More of them than are shown beside a limit is refused, with how much is.
func TestALimitGivenInWordsKeepsThem(t *testing.T) {
	shown := func(asked string) (tool.Result, Limit) {
		ctx := tool.WithTyped(context.Background(), func() string { return "Never more than three times a day" })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Reads mails","rules":[{"tool":"list_mails","each_call":"runs","limits":[`+
			`{"of":"count","most":3,"window":"calendar_day","past":"refused","asked":`+strconv.Quote(asked)+`}]}]}`))
		if err != nil {
			t.Fatal(err)
		}
		var c Component
		if !r.IsError {
			_ = json.Unmarshal(r.Component, &c)
			return r, c.Rules[0].Limits[0]
		}
		return r, Limit{}
	}
	for _, said := range []string{"Never more than three times a day", "一日三回まで", strings.Repeat("é", 120)} {
		if r, l := shown(said); r.IsError || l.Asked != said || l.Suggested {
			t.Errorf("%q: %s, kept %+v", said, r.Text, l)
		}
	}
	if r, _ := shown(strings.Repeat("a", 121)); !r.IsError || !strings.Contains(r.Text, "at most 120 characters") {
		t.Errorf("too many words of theirs: %v %s", r.IsError, r.Text)
	}
}

// A limit the agent proposed is from no words of the owner's: sent with a quote of theirs, it keeps none, also where the
// same number happens to stand in what they typed and the mark comes off.
func TestAProposedLimitKeepsNoWordsOfTheOwners(t *testing.T) {
	for typed, marked := range map[string]bool{"Never look more than three times a day": true, "I send 5 invoices. Never look more than three times a day": false} {
		ctx := tool.WithTyped(context.Background(), func() string { return typed })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Reads mails","rules":[{"tool":"list_mails","each_call":"runs","limits":[`+
			`{"of":"count","most":5,"window":"calendar_day","past":"refused","suggested":true,"asked":"never look more than three times a day"}]}]}`))
		if err != nil || r.IsError {
			t.Fatalf("%q: %v %s", typed, err, r.Text)
		}
		var c Component
		_ = json.Unmarshal(r.Component, &c)
		if l := c.Rules[0].Limits[0]; l.Asked != "" || l.Suggested != marked {
			t.Errorf("%q: %+v", typed, l)
		}
	}
}
