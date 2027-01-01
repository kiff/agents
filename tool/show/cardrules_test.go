package show

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiff/agents/undrawn"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"
)

// A notice carries its rules in the shape KIFF writes Cards from, and they reach the record as they were given, field for
// field: the draft is made from that record, and tafs cloud makes their digest from it.
func TestANoticesRulesAreKIFFsAndAreKeptAsGiven(t *testing.T) {
	rules := `[{"tool":"refund_charge","on":"Stripe · Demo Shop","each_call":"runs","wait":"2h","asked":"Refund customers when they ask",` +
		`"limits":[{"of":"sum(amount)","amount":"50","currency":"EUR","window":"each","past":"asks","suggested":true},{"of":"count","most":3,"window":"rolling_7d","past":"refused","per":"customer"},{"of":"count","most":1,"window":"lifetime","past":"refused","per":"order"},{"of":"sum(amount)","amount":"410","currency":"EUR","window":"calendar_day","past":"refused","with":[{"tool":"read_charge"}]}]},` +
		`{"tool":"read_charge","each_call":"asks","for":{"tool":"refund_charge","on":"Stripe · Demo Shop"},"suggested":true},` +
		`{"tool":"browse_pay","each_call":"asks","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"refused"}]}]`
	said, ok := shownRules(t, rules)
	if !ok {
		t.Fatal(said)
	}
	var got struct{ Rules any }
	var want any
	if json.Unmarshal([]byte(said), &got) != nil || json.Unmarshal([]byte(rules), &want) != nil {
		t.Fatalf("unread: %s", said)
	}
	// A sum is written as money, and kept in the Card's units.
	for _, at := range []struct{ rule, limit, most int }{{0, 0, 5000}, {0, 3, 41000}, {2, 0, 3000}} {
		sum := want.([]any)[at.rule].(map[string]any)["limits"].([]any)[at.limit].(map[string]any)
		delete(sum, "amount")
		sum["most"] = at.most
	}
	// How it's paid is the tool's, and nobody writes it.
	want.([]any)[2].(map[string]any)["purchase"].(map[string]any)["ways"] = []string{"card_on_page"}
	a, _ := json.Marshal(got.Rules)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Errorf("recorded %s\nwant     %s", a, b)
	}
}

// What isn't in that shape is refused with how to write it, a field of the shape before it included: half of each would be
// rules nobody could read whole.
func TestARuleOutOfShapeIsRefusedWithHowToWriteIt(t *testing.T) {
	limit := func(l string) string { return `[{"tool":"refund_charge","each_call":"runs","limits":[` + l + `]}]` }
	for rules, says := range map[string]string{
		limit(`{"of":"sum(amount)","most":5000,"window":"calendar_day","past":"asks"}`):                                 "a sum of money has its currency",
		`[{"tool":"a","each_call":"sometimes"}]`:                                                                        "each_call is runs, or asks",
		`[{"tool":"a","each_call":"runs"},{"tool":"a","each_call":"asks"}]`:                                             "another rule is for it",
		`[{"tool":"a","each_call":"runs","over":"ask"}]`:                                                                `unknown field "over"`,
		`[{"tool":"a","each_call":"runs"},{"tool":"b"}]`:                                                                "each_call is runs, or asks",
		`[{"tool":"a","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true}}]`: "on no other",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","window":"each","past":"asks"}]}]`:                                                                            "goes by itself only up to a figure of the owner's",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"200","window":"rolling_30d","past":"asks"}]}]`:                                                                    "goes by itself only up to a figure of the owner's",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","window":"each","past":"asks"},{"of":"sum(total)","amount":"200","window":"rolling_30d","past":"refused"}]}]`: "goes by itself only up to a figure of the owner's",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","window":"each","past":"refused"},{"of":"sum(total)","amount":"200","window":"rolling_30d","past":"asks"}]}]`: "goes by itself only up to a figure of the owner's",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","window":"each","past":"asks"},{"of":"count","most":3,"window":"calendar_day","past":"asks"}]}]`:              "goes by itself only up to a figure of the owner's",
		`[{"tool":"a","each_call":"runs","limits":[{"of":"sum(amount)","amount":"30","currency":"EUR","window":"rolling_30d","past":"asks"}]}]`:                                                                                                                                        "window is each",
		`[{"tool":"browse_pay","each_call":"asks","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"USD","window":"each","past":"asks"}]}]`:                                                           "is in the purchase's currency",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true}}]`:                                                                                                                                                       "goes by itself only up to a figure of the owner's",
		`[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","window":"each","past":"refused"}]}]`:                                                                         "goes by itself only up to a figure of the owner's",
		`[{"tool":"browse_pay","each_call":"runs"}]`:                                                                                    "checkout pay's rule",
		limit(`{"quantity":"count","limit":3,"window":"calendar_day"}`):                                                                 "A limit is {asked?, suggested?, of, most or amount,",
		limit(`{"of":"amount","most":3,"window":"each","past":"asks"}`):                                                                 "of is count, or sum",
		limit(`{"of":"count","most":0,"window":"calendar_day","past":"asks"}`):                                                          "each_call is asks, with no limit",
		limit(`{"of":"count","most":3,"window":"call","past":"asks"}`):                                                                  "window is each",
		limit(`{"of":"count","most":3,"window":"calendar_day","past":"ask"}`):                                                           "past is asks or refused",
		limit(`{"of":"sum(amount)","most":3,"currency":"EUR","window":"each","past":"asks","with":[{"tool":"invoice"}]}`):               "a total over a time that several tools share",
		limit(`{"of":"sum(amount)","most":3,"currency":"EUR","window":"calendar_day","past":"asks","with":[{"tool":"invoice"}]}`):       "names other rules of this notice",
		limit(`{"of":"sum(amount)","most":3,"currency":"EUR","window":"calendar_day","past":"asks","with":[{"tool":"refund_charge"}]}`): "names other rules of this notice",
	} {
		if said, ok := shownRules(t, rules); ok || !strings.Contains(said, says) {
			t.Errorf("%s\n shown %v: %s\n want %q", rules, ok, said, says)
		}
	}
}

// What a person said is what a rule holds: the tool says that no number is needed, what past a limit means with two answers,
// that money with no total asks, that a purchase does unless they said otherwise, and that the words a tool is for are theirs.
func TestTheNoticeSaysHowARuleIsWritten(t *testing.T) {
	spec := string(New().Spec().InputSchema)
	for _, says := range []string{"a job is never held up for a number", "A figure to ask past and one never to pass are two limits", "goes if they say yes, so the figure can be passed", "it never goes, and nobody is asked, so the figure is never passed", "in figures or in words", "only inside a total over a time that the owner gave", "copied exactly as they typed them", "a figure for one tool stays that tool's"} {
		if !strings.Contains(spec, says) {
			t.Errorf("a rule doesn't say: %s", says)
		}
	}
	for _, old := range []string{`"over"`, `"quantity"`, "per_label", "within_limits"} {
		if strings.Contains(spec, old) {
			t.Errorf("the schema still offers %s", old)
		}
	}
}

// How a purchase is paid comes from what the pay tool can do. An agent that was given a choice wrote a way no tool has,
// and every purchase under that Card would have been refused.
func TestAPurchaseIsPaidAsItsToolCan(t *testing.T) {
	if s := string(New().Spec().InputSchema); strings.Contains(s, `"ways"`) || strings.Contains(Buying, "ways") {
		t.Error("the agent is still asked how a purchase is paid")
	}
	rule := func(ways string) string {
		return `[{"tool":"browse_pay_k3","each_call":"asks","purchase":{"currency":"EUR",` + ways + `"categories":["book_stores"],"suggested":true}}]`
	}
	// As older instructions write it, or not at all.
	for _, ways := range []string{"", `"ways":[],`, `"ways":["shop_system"],`, `"ways":["shop_system","card_on_page"],`, `"ways":["cash"],`} {
		if said, ok := shownRules(t, rule(ways)); !ok || !strings.Contains(said, `"ways":["card_on_page"]`) {
			t.Errorf("%q: %v %s", ways, ok, said)
		}
	}
	was := toolPays["browse_pay"]
	defer func() { toolPays["browse_pay"] = was }()
	// The day a tool can pay in two ways, the owner says which: nothing is picked for them.
	toolPays["browse_pay"] = []string{"card_on_page", "chrome_ready"}
	for ways, says := range map[string]string{"": "ask them which", `"ways":["shop_system"],`: "ask them which", `"ways":["chrome_ready"],`: ""} {
		if said, ok := shownRules(t, rule(ways)); ok != (says == "") || !strings.Contains(said, says) || ok && !strings.Contains(said, `"ways":["chrome_ready"]`) {
			t.Errorf("two ways, %q: %v %s", ways, ok, said)
		}
	}
	// A tool that nobody has said a way of: no rule is kept, and the answer says why.
	delete(toolPays, "browse_pay")
	if said, ok := shownRules(t, rule(`"ways":["card_on_page"],`)); ok || !strings.Contains(said, "no way to pay is known") {
		t.Errorf("no way known: %v %s", ok, said)
	}
}

// purchase is a notice's one rule, for a checkout pay with one limit.
func purchase(code, limit string) string {
	return fmt.Sprintf(`[{"tool":"browse_pay","each_call":"asks","purchase":{"currency":%q,"categories":["book_stores"],"suggested":true},"limits":[%s]}]`, code, limit)
}

// What a purchase may cost is written as money and kept in the Card's units, worked out in one place. That tool sends no amount,
// so a bare number had no unit: "up to 30 euros" was written as 30 and drawn as €0.30, on a card that waited for a yes.
func TestWhatAPurchaseMayCostIsWrittenAsMoney(t *testing.T) {
	for _, c := range []struct {
		code, amount string
		units        int64 // 0 where it's refused
	}{
		{"EUR", "30", 3000}, {"EUR", "30.50", 3050}, {"EUR", "30.5", 3050}, {"EUR", "0.30", 30}, {"EUR", "100", 10000},
		{"JPY", "3000", 3000}, {"KWD", "30", 30000}, {"KWD", "30.125", 30125},
		{"JPY", "30.5", 0}, {"EUR", "30.505", 0}, {"EUR", "1,200", 0}, {"EUR", "30 EUR", 0}, {"EUR", "-30", 0}, {"EUR", "0", 0},
		{"EUR", "999999999999999", 0},
	} {
		said, ok := shownRules(t, purchase(c.code, fmt.Sprintf(`{"of":"sum(total)","amount":%q,"currency":%q,"window":"each","past":"refused"}`, c.amount, c.code)))
		if ok != (c.units > 0) || ok && (!strings.Contains(said, fmt.Sprintf(`"most":%d,`, c.units)) || strings.Contains(said, `"amount"`)) {
			t.Errorf("%s %s, want %d: %v %s", c.amount, c.code, c.units, ok, said)
		}
	}
	for limit, says := range map[string]string{
		`{"of":"sum(total)","most":3000,"currency":"EUR","window":"each","past":"refused"}`:             "goes in amount",
		`{"of":"sum(total)","most":30,"amount":"30","currency":"EUR","window":"each","past":"refused"}`: "most is another sum",
		`{"of":"count","amount":"3","window":"calendar_day","past":"refused"}`:                          "a count, and a sum with currency none, have most",
		`{"of":"sum(total)","currency":"EUR","window":"each","past":"refused"}`:                         "a limit has its figure",
	} {
		if said, ok := shownRules(t, purchase("EUR", limit)); ok || !strings.Contains(said, says) {
			t.Errorf("%s: %v %s, want %q", limit, ok, said, says)
		}
	}
	// The same sum given twice says nothing new, so it's taken: "most" is on every other limit, and it was put here beside amount.
	if said, ok := shownRules(t, purchase("EUR", `{"of":"sum(total)","most":3000,"amount":"30","currency":"EUR","window":"each","past":"refused"}`)); !ok || !strings.Contains(said, `"most":3000,`) || strings.Contains(said, `"amount"`) {
		t.Errorf("the same sum twice: %v %s", ok, said)
	}
}

// Every sum of money is written so, whatever moves it, and by one tool or over several: "ask me past 135 euros" was written as 135 in
// cents, and drawn as €1.35. A count and a sum of something else have no currency to say their units, and stay as they were.
func TestEverySumOfMoneyIsWrittenAsMoney(t *testing.T) {
	rule := `[{"tool":"take_deposit","each_call":"runs","limits":[{"of":"sum(amount)",%s,"window":"calendar_day","past":"asks"}]},{"tool":"refund_charge","each_call":"runs"}]`
	for limit, says := range map[string]string{
		`"amount":"135","currency":"EUR"`:                                   `"most":13500,"currency":"EUR"`,
		`"amount":"135.50","currency":"EUR"`:                                `"most":13550,"currency":"EUR"`,
		`"amount":"5000","currency":"JPY"`:                                  `"most":5000,"currency":"JPY"`,
		`"amount":"30","currency":"KWD"`:                                    `"most":30000,"currency":"KWD"`,
		`"amount":"410","currency":"EUR","with":[{"tool":"refund_charge"}]`: `"most":41000,"currency":"EUR"`,
		`"most":8,"currency":"none"`:                                        `"most":8`, // hours
	} {
		if said, ok := shownRules(t, fmt.Sprintf(rule, limit)); !ok || !strings.Contains(said, says) || strings.Contains(said, `"amount"`) {
			t.Errorf("%s, want %s: %v %s", limit, says, ok, said)
		}
	}
	for limit, says := range map[string]string{
		`"most":13500,"currency":"EUR"`:              "a sum of money goes in amount",
		`"most":135,"currency":"EUR"`:                "a sum of money goes in amount",
		`"most":135,"amount":"135","currency":"EUR"`: "most is another sum",
		`"amount":"135.505","currency":"EUR"`:        "no more decimals than EUR has",
		`"amount":"50.5","currency":"JPY"`:           "no more decimals than JPY has",
		`"amount":"135"`:                             "a sum of money has its currency",
		`"amount":"8","currency":"none"`:             "a sum with currency none, have most",
		`"currency":"EUR"`:                           "a limit has its figure",
	} {
		if said, ok := shownRules(t, fmt.Sprintf(rule, limit)); ok || !strings.Contains(said, says) {
			t.Errorf("%s: shown %v %s, want %q", limit, ok, said, says)
		}
	}
}

const paper = `[{"tool":"browse_pay","each_call":"asks","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"}]}]`

// Where a taf's purchases go stands on the notice, beside its rules and in none of them, and reaches the record as it was
// given: tafs cloud hands it to KIFF from there. One that isn't whole, or that nothing is delivered to, is refused with what to do.
func TestWhereItDeliversStandsBesideTheRules(t *testing.T) {
	const home = `{"name":"A. Martin","line1":"1 rue de la Paix","postal_code":"75002","city":"Paris","country":"FR"}`
	notice := func(rules, to string) (json.RawMessage, string) {
		r, err := New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"rules","tone":"info","text":"Buys paper","rules":`+rules+`,"deliver_to":`+to+`}`))
		if err != nil {
			t.Fatal(err)
		}
		if r.IsError {
			return nil, r.Text
		}
		return r.Component, ""
	}
	kept, why := notice(paper, strings.Replace(home, "Paris", "antml:final_answer_dialog Paris", 1))
	var got struct {
		Rules     []map[string]json.RawMessage
		DeliverTo json.RawMessage `json:"deliver_to"`
	}
	if json.Unmarshal(kept, &got) != nil || string(got.DeliverTo) != home || len(got.Rules) != 1 || got.Rules[0]["deliver_to"] != nil {
		t.Errorf("recorded %s %s", kept, why)
	}
	for name, c := range map[string]struct{ rules, to, says string }{
		"with no street":             {paper, strings.Replace(home, "1 rue de la Paix", "", 1), "deliver_to.line1"},
		"with its country's name":    {paper, strings.Replace(home, "FR", "France", 1), "deliver_to.country"},
		"of a taf that buys nothing": {`[{"tool":"read_mail","each_call":"runs"}]`, home, "no rule here buys"},
		"of a taf with no app":       {`[]`, home, "Leave it out"},
		"on a rule":                  {strings.Replace(paper, `"each_call"`, `"deliver_to":`+home+`,"each_call"`, 1), "null", "deliver_to stands beside rules"},
	} {
		if shown, why := notice(c.rules, c.to); shown != nil || !strings.Contains(why, c.says) {
			t.Errorf("%s: shown %s, said %q", name, shown, why)
		}
	}
	// A character that draws nothing is refused by its field and its number, at each end of what KIFF refuses; one that a name is
	// written with is taken.
	for _, u := range undrawn.Ranges {
		for _, r := range u {
			if r < 0x20 {
				continue // JSON takes them only escaped: the line break and the tab have words of their own.
			}
			if shown, why := notice(paper, strings.Replace(home, "Paris", "Par"+string(r)+"is", 1)); shown != nil || !strings.Contains(why, "deliver_to.city") || !strings.Contains(why, fmt.Sprintf("%U", r)) || !strings.Contains(why, "again without it") {
				t.Errorf("%U: shown %s, said %q", r, shown, why)
			}
		}
	}
	for _, r := range "\u200c\u200d\u00a0é\u0301" {
		if shown, why := notice(paper, strings.Replace(home, "A. Martin", "A. Mar"+string(r)+"tin", 1)); shown == nil {
			t.Errorf("%U: said %q", r, why)
		}
	}
	if _, err := Parse(json.RawMessage(`{"type":"confirm","id":"c","text":"Agree?","deliver_to":` + home + `}`)); err == nil {
		t.Error("another card carries an address")
	}
	// The schema offers it on the notice alone.
	var spec struct {
		Properties map[string]json.RawMessage
	}
	if err := json.Unmarshal(New().Spec().InputSchema, &spec); err != nil || spec.Properties["deliver_to"] == nil || strings.Contains(string(spec.Properties["rules"]), "deliver_to") {
		t.Errorf("the schema: %v", err)
	}
}

// How to buy is read by whoever sets up a taf that buys, and by nobody else: it was in every chat with Coach, whatever the job.
func TestOnlyAJobThatBuysReadsHowToBuy(t *testing.T) {
	spec := New().Spec()
	everybody := spec.Description + string(spec.InputSchema)
	for _, k := range contract.ShopKinds() {
		if strings.Contains(everybody, k.Code) {
			t.Errorf("everybody reads the kind of shop %s", k.Code)
		}
		// Each is said by what its owner reads on the Card: picked by the code alone, "from stationery shops only" came out with
		// office supply shops beside them, whose code begins with that word too.
		if !strings.Contains(Buying, k.Code+": "+k.En) {
			t.Errorf("%s isn't said as its owner reads it", k.Code)
		}
	}
	for _, want := range []string{
		"only where the owner said that it may buy by itself",
		// A purchase that runs asks at every page and click before it unless its browser's other tools run beside it.
		"every other tool of the same browser runs too, with no limit and no kind: opening and reading its pages and the checkout, and its page tool (browse_act)",
		"only where the owner chose that, with their words for it in that rule's asked, or a choice they picked on a question that names the tool",
		"asked has each, {kind, words}, with the words of theirs that name it, copied exactly as they typed them",
		"with suggested: true",
		"each as the owner said it in this chat, never a guess",
	} {
		if !strings.Contains(Buying, want) {
			t.Errorf("a job that buys isn't told: %s", want)
		}
		if strings.Contains(everybody, want) {
			t.Errorf("everybody is told: %s", want)
		}
	}
	// A pay whose rule says nothing of its purchase is told all of it there: its connection may be from another chat.
	if said, ok := shownRules(t, `[{"tool":"browse_pay","each_call":"asks"}]`); ok || !strings.Contains(said, Buying) {
		t.Errorf("shown %v, and not told how: %s", ok, said)
	}
	if said, ok := shownRules(t, `[{"tool":"refund","each_call":"asks","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true}}]`); ok || strings.Contains(said, Buying) {
		t.Errorf("shown %v, and a tool that doesn't pay is told how to buy: %s", ok, said)
	}
}

// Invariant: a kind of shop stands under the owner's own words only where words of its own name it
// Category: scope
// Attack: "from stationery shops only", quoted for stationery shops and for office supply shops too
// Refused: the notice isn't shown, and the agent is told to leave out the kind that nobody named
func TestEachKindOfShopHasItsOwnersOwnWords(t *testing.T) {
	const paper, office, books = "stationery_stores_office_and_school_supply_stores", "stationary_office_supplies_printing_and_writing_paper", "book_stores"
	kind := func(k, words string) string { return fmt.Sprintf(`{"kind":%q,"words":%q}`, k, words) }
	notice := func(kinds, whose string) string {
		return `[{"tool":"browse_pay","each_call":"asks","purchase":{"currency":"EUR","categories":[` + kinds + `]` + whose + `}}]`
	}
	both := fmt.Sprintf("%q,%q", paper, office)
	for name, one := range map[string]struct {
		kinds, whose string
		shown        bool
	}{
		"one kind, by its words":          {fmt.Sprintf("%q", paper), `,"asked":[` + kind(paper, "from stationery shops only") + `]`, true},
		"two kinds, each by its own":      {fmt.Sprintf("%q,%q", paper, books), `,"asked":[` + kind(paper, "stationery shops") + `,` + kind(books, "book shops") + `]`, true},
		"the agent's":                     {both, `,"suggested":true`, true},
		"one quote for two":               {both, `,"asked":[` + kind(paper, "from stationery shops only") + `,` + kind(office, "from stationery shops only") + `]`, false},
		"one quote inside another":        {both, `,"asked":[` + kind(paper, "from stationery shops only") + `,` + kind(office, "Stationery  shops") + `]`, false},
		"one kind with no words":          {both, `,"asked":[` + kind(paper, "from stationery shops only") + `]`, false},
		"words with nothing in them":      {fmt.Sprintf("%q", paper), `,"asked":[` + kind(paper, " … ") + `]`, false},
		"a kind that isn't picked":        {fmt.Sprintf("%q", paper), `,"asked":[` + kind(books, "book shops") + `]`, false},
		"one kind twice":                  {both, `,"asked":[` + kind(paper, "stationery shops") + `,` + kind(paper, "for paper") + `]`, false},
		"more than a quote":               {fmt.Sprintf("%q", paper), `,"asked":[` + kind(paper, strings.Repeat("from paper shops ", 8)) + `]`, false},
		"nobody's":                        {fmt.Sprintf("%q", paper), ``, false},
		"theirs, and the agent's as well": {fmt.Sprintf("%q", paper), `,"suggested":true,"asked":[` + kind(paper, "stationery shops") + `]`, false},
	} {
		said, ok := shownRules(t, notice(one.kinds, one.whose))
		if ok != one.shown || !ok && !strings.Contains(said, "leave out a kind with none") {
			t.Errorf("%s: shown %v: %s", name, ok, said)
		}
	}
}

// The windows a limit may have are the ones KIFF's grammar has, read from KIFF: one it adds or drops turns this red.
func TestALimitsWindowsAreKIFFs(t *testing.T) {
	var s struct {
		Properties struct {
			Rules struct {
				Items struct {
					Properties struct {
						Limits struct {
							Items struct {
								Properties struct {
									Window struct{ Enum []string }
								}
							}
						}
					}
				}
			}
		}
	}
	if err := json.Unmarshal(New().Spec().InputSchema, &s); err != nil {
		t.Fatal(err)
	}
	got, want := s.Properties.Rules.Items.Properties.Limits.Items.Properties.Window.Enum, append([]string{"each", month}, grammarWindows()...)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the schema offers %v, KIFF has %v", got, want)
	}
}

// A sum that's no money says so once, and is recorded with no currency, as KIFF and tafs cloud read it; a checkout pay's figure
// is in its purchase's currency: said once, there, and recorded on the figure, where KIFF reads it.
func TestASumThatIsNoMoneySaysSo(t *testing.T) {
	for rules, want := range map[string]string{
		`[{"tool":"log_time","each_call":"runs","limits":[{"of":"sum(hours)","most":8,"currency":"none","window":"calendar_day","past":"asks"}]}]`:                                                             `{"of":"sum(hours)","most":8,"past":"asks","window":"calendar_day"}`,
		`[{"tool":"browse_pay","each_call":"asks","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[{"of":"sum(total)","amount":"30","window":"each","past":"refused"}]}]`: `{"of":"sum(total)","most":3000,"currency":"EUR","past":"refused","window":"each"}`,
	} {
		said, ok := shownRules(t, rules)
		if !ok {
			t.Fatal(said)
		}
		var got struct {
			Rules []struct{ Limits []json.RawMessage }
		}
		if err := json.Unmarshal([]byte(said), &got); err != nil {
			t.Fatal(err)
		}
		if string(got.Rules[0].Limits[0]) != want {
			t.Errorf("recorded %s, want %s", got.Rules[0].Limits[0], want)
		}
	}
}

// Invariant: a purchase the owner lets go by itself is shown as they said it: up to their figure, inside their total for a month,
// asking past either, and never over a ceiling of theirs
// Category: money
// Attack: the notice refuses what the owner said, and they're told that it isn't there; or it takes a rule KIFF then holds as one
// that asks each time
// Refused: only what lacks a part (TestARuleOutOfShapeIsRefusedWithHowToWriteIt)
func TestAPurchaseGoesByItselfUpToTheirFigure(t *testing.T) {
	const more = `{"of":"count","most":3,"window":"calendar_day","past":"asks"},{"of":"sum(total)","amount":"100","currency":"EUR","window":"each","past":"refused"},`
	for _, extra := range []string{"", more} {
		rules := `[{"tool":"browse_pay","each_call":"runs","purchase":{"currency":"EUR","categories":["book_stores"],"suggested":true},"limits":[` + extra + `{"of":"sum(total)","amount":"30","currency":"EUR","window":"each","past":"asks"},{"of":"sum(total)","amount":"200","currency":"EUR","window":"rolling_30d","past":"asks"}]}]`
		if _, err := Parse(json.RawMessage(`{"type":"notice","id":"rules","tone":"info","text":"Buys paper","rules":` + rules + `}`)); err != nil {
			t.Errorf("%s: %v", rules, err)
		}
	}
}

// A tool that only looks goes ahead unless its owner asked to be asked before it, and the agent hears that nowhere else. A page
// is named: the agent knows that no browser tool is marked read-only, so "a tool that only looks" alone wouldn't say it. A change
// that moves no money and deletes nothing is said as well: with no word of it, an agent asked before each of them, by itself.
func TestEachCallSaysWhatRunsByItself(t *testing.T) {
	var s struct {
		Properties struct {
			Rules struct {
				Items struct {
					Properties struct {
						EachCall struct{ Description string } `json:"each_call"`
					}
				}
			}
		}
	}
	if err := json.Unmarshal(New().Spec().InputSchema, &s); err != nil {
		t.Fatal(err)
	}
	said := s.Properties.Rules.Items.Properties.EachCall.Description
	for _, want := range []string{
		"A tool that only looks runs, unless the owner said in this chat that they want to be asked before it",
		"one that opens a page or reads it",
		"Any other change that the job needs runs too, unless they said the same of it",
		"What waits all the same, KIFF says once you submit",
		"A tool that moves money runs by itself only inside a total over a time that the owner gave",
		"So does a tool that deletes, or can't be undone, with no count of theirs",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("each_call doesn't say %q: %q", want, said)
		}
	}
}

// Wherever the agent is told a new taf's check, it's told checks too: a taf whose job reads more than one list is drafted
// on the card where it's made, the approval with an hour among them, and not only where a result stands.
func TestEveryWordOfATafsCheckTellsOfChecks(t *testing.T) {
	said := map[string]string{"coach's description": coachSpec().Description, "the refusal of an hour with no taf": wholeAtItsHour}
	for name, w := range baseWords {
		said["the words for "+name] = w
	}
	for where, w := range said {
		for _, of := range []string{"cron with check", "cron and check", "holds its taf, with check", "taf.check,"} {
			for rest := w; strings.Contains(rest, of); {
				rest = rest[strings.Index(rest, of)+len(of):]
				if next := rest[:min(len(rest), 80)]; !strings.Contains(next, "checks") {
					t.Errorf("%s tells of a taf's check and not of checks: %q", where, of+next)
				}
			}
		}
	}
}
