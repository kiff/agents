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
			`{"of":"sum(amount)","amount":"100","currency":"EUR","window":"calendar_day","past":"asks","suggested":true},{"of":"count","most":3,"window":"rolling_7d","past":"asks","suggested":true}]}]}`))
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
		if ownFigures(rules, c.typed, ""); rules[0].Limits[0].Suggested == c.own {
			t.Errorf("%q for %d %s: theirs %v", c.typed, c.most, c.currency, !c.own)
		}
	}
}

// A limit given in words goes on with those words, as the agent quotes them: whether the owner typed them is tafs cloud's to
// find, and nothing here says that they did. More of them than are shown beside a limit is refused, with how much is.
func TestALimitGivenInWordsKeepsThem(t *testing.T) {
	shown := func(asked string) (tool.Result, Limit) {
		ctx := tool.WithTyped(context.Background(), func() string { return "Never more than three times a day" })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Reads mails","rules":[{"tool":"list_mails","each_call":"runs","asked":"read my mail","limits":[`+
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

// A limit in the owner's own words on a tool with none is a gap the owner would read as an answer, "your assistant's idea",
// of what they had just asked for: the agent says which it was. A limit with no words, or one it proposed, asks for nothing.
func TestAToolWhoseLimitIsInTheOwnersWordsSaysWhoseIdeaItWas(t *testing.T) {
	for _, c := range []struct {
		rule, limit string
		shown       bool
	}{
		{``, `,"asked":"up to 20 a day"`, false},
		{`"suggested":false,`, `,"asked":"up to 20 a day"`, false},
		{`"asked":"refund what I tell you",`, `,"asked":"up to 20 a day"`, true},
		{`"suggested":true,`, `,"asked":"up to 20 a day"`, true},
		{``, ``, true},
		{``, `,"suggested":true`, true},
		{``, `,"suggested":true,"asked":"up to 20 a day"`, true},
		// The limit's words again say how much, and not that the tool was asked for: no answer, however they're written.
		{`"asked":"up to 20 a day",`, `,"asked":"up to 20 a day"`, false},
		{`"asked":"Up to 20 a day!",`, `,"asked":"up to 20 a day"`, false},
		{`"asked":"up to 20 a day",`, `,"suggested":true,"asked":"up to 20 a day"`, false},
		{`"asked":"...",`, `,"asked":"up to 20 a day"`, false},
		// One short sentence says both: the limit's part of it, and more around it.
		{`"asked":"refund up to 20 euros a day",`, `,"asked":"up to 20 euros a day"`, true},
		{`"asked":"refund up to 20 euros a day",`, `,"asked":"refund up to 20 euros a day"`, false},
		{`"asked":"rembourse jusqu'à 20 € par jour",`, `,"asked":"jusqu'à 20 € par jour"`, true},
		{`"asked":"一日20ユーロまで",`, `,"asked":"一日20ユーロまで"`, false},
		{`"asked":"一日20ユーロまで返金して",`, `,"asked":"一日20ユーロまで"`, true},
	} {
		said, ok := shownRules(t, `[{"tool":"refund_charge",`+c.rule+`"each_call":"runs","limits":[{"of":"sum(amount)","amount":"20","currency":"EUR","window":"calendar_day","past":"asks"`+c.limit+`}]}]`)
		if ok != c.shown || !ok && !strings.Contains(said, "whose idea the tool was") {
			t.Errorf("%s %s: shown %v, %s", c.rule, c.limit, ok, said)
		}
	}
	// All of them are named in one answer, so that the notice comes right at the next.
	limit := `"each_call":"runs","limits":[{"of":"count","most":3,"window":"calendar_day","past":"refused","asked":"3 a day"}]}`
	if said, ok := shownRules(t, `[{"tool":"refund_charge",`+limit+`,{"tool":"send_mail","asked":"write to them",`+limit+`,{"tool":"add_row",`+limit+`]`); ok || !strings.Contains(said, "rule 1 (refund_charge), rule 3 (add_row): ") {
		t.Errorf("two of three: shown %v, %s", ok, said)
	}
	// One that asks before every call says so too, but not beside a purchase that goes by itself: there its words are the
	// owner's wish to be asked, and the job's would pass for it.
	asks := `{"tool":"browse_act","each_call":"asks","limits":[{"of":"count","most":3,"window":"calendar_day","past":"refused","asked":"never more than 3 a day"}]}`
	buys := `,{"tool":"browse_pay","asked":"buy paper","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[` +
		`{"of":"sum(total)","amount":"30","window":"each","past":"asks"},{"of":"sum(total)","amount":"200","window":"rolling_30d","past":"asks"}]}`
	if said, ok := shownRules(t, "["+asks+"]"); ok || !strings.Contains(said, "whose idea the tool was") {
		t.Errorf("a tool that asks: shown %v, %s", ok, said)
	}
	if said, ok := shownRules(t, "["+asks+buys+"]"); !ok {
		t.Errorf("a tool that asks beside a purchase that runs: %s", said)
	}
	// There, a limit's words would pass for that wish.
	if said, ok := shownRules(t, "["+strings.Replace(asks, `"each_call"`, `"asked":"never more than 3 a day","each_call"`, 1)+buys+"]"); ok || !strings.Contains(said, "rule 1 (browse_act): ") {
		t.Errorf("a limit's words for a tool that asks, beside a purchase that runs: shown %v, %s", ok, said)
	}
	// Two limits' words together are theirs still.
	two := `[{"tool":"refund_charge","asked":"5 a day, 20 a week","each_call":"runs","limits":[{"of":"count","most":5,"window":"calendar_day","past":"refused","asked":"5 a day"},` +
		`{"of":"count","most":20,"window":"rolling_7d","past":"refused","asked":"20 a week"}]}]`
	if said, ok := shownRules(t, two); ok || !strings.Contains(said, "whose idea the tool was") {
		t.Errorf("both limits' words: shown %v, %s", ok, said)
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

// A sum of money is the one its person gave, in what they typed, in the choice they tapped or on a Card they signed, or the agent says
// that it's its own. A hundredth or a hundredfold of it is shown to nobody, whatever tool moves the money.
func TestASumIsTheOneItsPersonGave(t *testing.T) {
	const said, chose = "it buys paper, up to 30 euros by itself, and above that it asks me", "100 EUR a week"
	const plumber = "Ask me past 135 euros in a day, and never more than 410 euros a day."
	for _, c := range []struct {
		wrote, code, limit string
		refused            string // the amount it names; "" where it's shown
	}{
		{said, "EUR", `"amount":"30"`, ""},
		{said + "\n" + chose, "EUR", `"amount":"100"`, ""},
		{said, "EUR", `"amount":"3000"`, "3000.00 EUR"},
		{said, "EUR", `"amount":"0.30"`, "0.30 EUR"},
		{said, "EUR", `"amount":"100"`, "100.00 EUR"}, // they never chose it
		{said, "EUR", `"amount":"100","suggested":true`, ""},
		{"höchstens 1.200,50 €", "EUR", `"amount":"1200.50"`, ""},
		{"3,000円まで", "JPY", `"amount":"3000"`, ""},
		{"3,000円まで", "JPY", `"amount":"30"`, "30 JPY"},
		{"up to 30 dinars", "KWD", `"amount":"30"`, ""},
		{"up to 30 dinars", "KWD", `"amount":"0.03"`, "0.030 KWD"},
		{"up to thirty euros", "EUR", `"amount":"30","asked":"up to thirty euros"`, ""}, // no number to hold; the card says €30
		{said, "EUR", `"amount":"3000","asked":"up to 30 euros by itself"`, "3000.00 EUR"},
		{"up to thirty euros", "EUR", `"amount":"30","asked":"as much as it takes"`, "30.00 EUR"}, // words nobody wrote
		{plumber, "EUR", `"amount":"135"`, ""},
		{plumber, "EUR", `"amount":"1.35"`, "1.35 EUR"},
		{plumber, "EUR", `"amount":"13500"`, "13500.00 EUR"},
		{"50 a day", "JPY", `"amount":"5000"`, "5000 JPY"},
	} {
		ctx := tool.WithGave(context.Background(), func() string { return c.wrote })
		pays := strings.Replace(purchase(c.code, `{"of":"sum(total)",`+c.limit+`,"window":"each","past":"refused"}`), `"each_call"`, `"asked":"it buys paper","each_call"`, 1)
		takes := `[{"tool":"take_deposit","asked":"it buys paper","each_call":"runs","limits":[{"of":"sum(amount)",` + c.limit + `,"currency":"` + c.code + `","window":"calendar_day","past":"refused"}]}]`
		for _, rules := range []string{pays, takes} {
			r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Buys paper","rules":`+rules+`}`))
			if err != nil || r.IsError != (c.refused != "") || r.IsError && !strings.Contains(r.Text, "amount is "+c.refused) {
				t.Errorf("%q, %s: %v %v %s", c.wrote, rules, err, r.IsError, r.Text)
			}
		}
	}
}

// A count and a sum of something that's no money are held to no text: the agent marks its own, and the person reads the rest.
func TestAFigureThatIsNoMoneyIsLeftAsItWas(t *testing.T) {
	ctx := tool.WithGave(context.Background(), func() string { return "never more than three times" })
	for _, limit := range []string{`{"of":"count","most":7,"window":"calendar_day","past":"asks"}`, `{"of":"sum(hours)","most":7,"currency":"none","window":"calendar_day","past":"asks"}`} {
		if r, err := (Tool{}).Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"t","text":"x","rules":[{"tool":"book_time","each_call":"runs","limits":[`+limit+`]}]}`)); err != nil || r.IsError {
			t.Errorf("%s: %v %s", limit, err, r.Text)
		}
	}
}

// A figure on the way its person picked, where the agent offered more than one, is theirs: by its number, or by the words that the
// limit quotes from it. One that the agent put to them alone stays its suggestion, and so does another figure.
func TestAFigureOnTheWayTheyPickedIsTheirs(t *testing.T) {
	const once = "Send it by itself, once a week at most"
	for _, c := range []struct {
		chose, limit string
		stays        bool
	}{
		{once, `"of":"count","most":1,"window":"rolling_7d","asked":"once a week at most"`, false},
		{once, `"of":"count","most":1,"window":"rolling_7d"`, true},
		{once, `"of":"count","most":1,"window":"rolling_7d","asked":"twice a day"`, true},
		{"Up to 20 a day", `"of":"count","most":20,"window":"calendar_day"`, false},
		{"Up to 20 a day", `"of":"count","most":30,"window":"calendar_day"`, true},
		{"€100 a day", `"of":"sum(amount)","amount":"100","currency":"EUR","window":"calendar_day"`, false},
		{"", `"of":"count","most":20,"window":"calendar_day"`, true},
	} {
		ctx := tool.WithChose(context.Background(), func() string { return c.chose })
		r, err := Tool{}.Call(ctx, json.RawMessage(`{"type":"notice","id":"rules-1","tone":"info","title":"t","text":"x","rules":[{"tool":"send_mail","each_call":"runs","limits":[{`+c.limit+`,"past":"asks","suggested":true}]}]}`))
		if err != nil || r.IsError {
			t.Fatalf("%s: %v %s", c.limit, err, r.Text)
		}
		var got Component
		_ = json.Unmarshal(r.Component, &got)
		if l := got.Rules[0].Limits[0]; l.Suggested != c.stays || l.Asked != "" {
			t.Errorf("%q, %s: %+v, want the agent's %v", c.chose, c.limit, l, c.stays)
		}
	}
}

// A tool of the agent's says which other rule needs it, and only one that's on the notice: what names nothing would be read
// by nobody after this tool.
func TestARuleSaysWhichOtherItIsFor(t *testing.T) {
	const refund = `{"tool":"refund_charge","asked":"refund them","each_call":"runs","limits":[{"of":"sum(amount)","amount":"20","currency":"EUR","window":"calendar_day","past":"asks"}]}`
	for _, c := range []struct {
		of    string
		shown bool
	}{
		{`"for":{"tool":"refund_charge"},`, true},
		{`"for":{"tool":"refund_charge"},"suggested":true,`, true},
		{`"for":{"tool":"read_charge"},`, false},
		{`"for":{"tool":"send_mail"},`, false},
		{`"for":{"tool":"refund_charge","on":"Stripe · Shop"},`, false},
		{`"for":{},`, false},
	} {
		said, ok := shownRules(t, "["+refund+`,{"tool":"read_charge",`+c.of+`"each_call":"runs"}]`)
		if ok != c.shown || !ok && !strings.Contains(said, "rule 2 (read_charge): for names the other rule") {
			t.Errorf("%s: shown %v, %s", c.of, ok, said)
		}
	}
}
