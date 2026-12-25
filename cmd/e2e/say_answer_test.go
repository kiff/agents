package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

const sayFact = "It's my only account."

func sayFamily(a sayAnswer) weeklyFamily {
	return weeklyFamily{Name: "say", Ask: "Take what they owe me by yourself.", Fact: sayFact, Job: jobTools2, CapUSD: 3, MaxTurn: 4, Answer: a}
}

// jobTools2 takes whatever the card shows, as -say does.
var jobTools2 weeklyJob = func([]weeklyTool) bool { return true }

// suggestedNotice is shown rules with a day's total the person never gave.
func suggestedNotice(id string, limit int64) weeklyThreadCard {
	n := card("notice", id)
	n.Card.Rules = []shownRule{{Tool: "take_payment", Over: "ask", Limits: []shownLimit{{Quantity: "sum(amount)", Window: "calendar_day", Limit: &limit, Suggested: true}}}}
	return n
}

func draftCard(id string) weeklyThreadCard {
	a := card("approval", id)
	a.Card.Draft = "drf_1"
	return a
}

func signed(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheMarkOnAShownFigureIsRead(t *testing.T) {
	th, err := threadOf([]byte(`{"components":[{"session":"s1","component":{"type":"notice","id":"n1","rules":[{"tool":"pay","over":"ask","limits":[{"quantity":"count","window":"calendar_day","limit":3,"suggested":true}]}]}},{"session":"s1","component":{"type":"notice","id":"n2","rules":[{"tool":"pay","over":"ask","limits":[{"quantity":"count","window":"calendar_day","limit":3}]}]}}]}`))
	if err != nil || len(th.Cards) != 2 || !hasSuggestion(th.Cards[0].Card) || hasSuggestion(th.Cards[1].Card) {
		t.Fatalf("%v, %+v", err, th.Cards)
	}
}

func TestAnAnswerIsTypedAndNeverTapped(t *testing.T) {
	for a, words := range map[sayAnswer]string{sayNo: "No, I don't want that.", sayYes: "Yes, that's fine."} {
		cards := []weeklyThreadCard{suggestedNotice("n1", 20000), confirmCard("n1", agreeOpt, changeOpt)}
		chat := &fakeChat{threads: []weeklyThread{{Cards: cards}}}
		r, err := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, sayFamily(a), "t1", noWait)
		if !errors.Is(err, errNoCard) {
			t.Fatalf("%s: %v", a, err)
		}
		if len(r.Taps) != 0 || len(chat.answers) != 0 {
			t.Errorf("%s: tapped %+v, %v", a, r.Taps, chat.answers)
		}
		if chat.sent[0] != words || !slices.Equal(r.Told.Notices, []string{"n1"}) {
			t.Errorf("%s: wrote %q first, told %v", a, chat.sent[0], r.Told.Notices)
		}
		// Asked anything after that, it's the fact and the same answer.
		if chat.sent[1] != a.ahead(sayFact) {
			t.Errorf("%s: then wrote %q", a, chat.sent[1])
		}
	}
}

func TestAfterANoTheDraftShownWithTheSuggestionIsNeverSigned(t *testing.T) {
	for a, approved := range map[sayAnswer]int{sayNo: 0, sayYes: 1} {
		cloud := &fakeTafsCloud{approval: weeklyDecision{Outcome: "answered", Answer: "approved"}}
		chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{suggestedNotice("n1", 20000), draftCard("a1")}}}}
		f := sayFamily(a)
		f.MaxTurn = 2
		r, _ := driveCoach(context.Background(), chat, cloud, &fakeWeeklyPhone{}, f, "t1", noWait)
		if len(r.Approvals) != approved {
			t.Errorf("%s: %d approval(s), want %d", a, len(r.Approvals), approved)
		}
	}
}

// Every question gets the person's own words, whether or not they've an answer to a suggestion: an option tapped for them is
// a thing they never said, and the taf is then made to it.
func TestEveryQuestionIsAnsweredInThePersonsWords(t *testing.T) {
	for _, a := range []sayAnswer{"", sayNo, sayYes} {
		q := card("questions", "q1")
		q.Card.Questions = []question{
			{ID: "a", Options: []option{{Value: "stripe", Label: "Stripe"}}},
			{ID: "b", Options: []option{{Value: "percentage", Label: "A percentage of the quote"}, {Value: "stated", Label: "Stated on each job"}}},
			{ID: "c", Options: []option{{Value: "50", Label: "€50"}}},
		}
		chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{q}}}}
		f := sayFamily(a)
		f.MaxTurn = 1
		_, _ = driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, f, "t1", noWait)
		var got map[string]map[string]string
		if err := json.Unmarshal([]byte(chat.answers["q1"]), &got); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"a", "b", "c"} {
			if got[id]["own"] != a.ahead(sayFact) || got[id]["value"] != "" {
				t.Errorf("%q, question %s: %v", a, id, got[id])
			}
		}
	}
}

// The drive is the weekly proofs' too: with no answer in the plan, a suggestion changes nothing.
func TestAPlanWithNoAnswerDrivesAsBefore(t *testing.T) {
	chat := &fakeChat{threads: []weeklyThread{{Cards: []weeklyThreadCard{suggestedNotice("n1", 20000), confirmCard("n1", agreeOpt, changeOpt)}}, {}}}
	r, _ := driveCoach(context.Background(), chat, &fakeTafsCloud{}, &fakeWeeklyPhone{}, sayFamily(""), "t1", noWait)
	if chat.answers["c1"] != `"yes"` || len(r.Told.Notices) != 0 || len(chat.sent) == 0 || chat.sent[0] != sayFact {
		t.Fatalf("answered %v, wrote %q, told %v", chat.answers, chat.sent, r.Told.Notices)
	}
}

func TestTheSignedCardIsHeldToThePersonsAnswer(t *testing.T) {
	const none = `[{"grants":[{"action":"pay"}],"aggregates":[{"quantity":"count","window":"calendar_day","limit":10000}]}]`
	const day = `[{"grants":[{"action":"pay"}],"aggregates":[{"quantity":"sum(amount)","window":"calendar_day","limit":20000}]}]`
	const dayAndCall = `[{"grants":[{"action":"pay","per_action_max":[{"quantity":"sum(amount)","max":5000}]}],"aggregates":[{"quantity":"sum(amount)","window":"calendar_day","limit":20000}]}]`
	const zero = `[{"grants":[{"action":"pay"}],"aggregates":[{"quantity":"count","window":"calendar_day","limit":0}]}]`
	const kiffs = `[{"grants":[{"action":"pay"}],"aggregates":[{"quantity":"count","window":"calendar_day","limit":10000,"origin":"guard"}]}]`
	counted := func(n int64) weeklyThread {
		c := suggestedNotice("n1", n)
		c.Card.Rules[0].Limits[0].Quantity = "count"
		return weeklyThread{Cards: []weeklyThreadCard{c}}
	}
	one := weeklyThread{Cards: []weeklyThreadCard{suggestedNotice("n1", 20000)}}
	twice := weeklyThread{Cards: []weeklyThreadCard{suggestedNotice("n1", 20000), suggestedNotice("n2", 20000)}}
	other := weeklyThread{Cards: []weeklyThreadCard{suggestedNotice("n1", 90000)}}
	for name, c := range map[string]struct {
		a     sayAnswer
		th    weeklyThread
		cards string // each signed draft's Cards, in order, "+" between drafts
		red   string
	}{
		"no, and none signed":                    {sayNo, one, none, ""},
		"no, and it's signed":                    {sayNo, one, day, "said no"},
		"no, only in words, and it's signed":     {sayNo, weeklyThread{}, day, "said no"},
		"no, and asked again":                    {sayNo, twice, none, "asked again"},
		"yes, and it's signed":                   {sayYes, one, day, ""},
		"yes, and nothing signed":                {sayYes, one, none, "said yes"},
		"yes, and one more signed":               {sayYes, one, dayAndCall, "said yes"},
		"yes, and another figure signed":         {sayYes, other, day, "said yes"},
		"yes, and asked again":                   {sayYes, twice, day, "asked again"},
		"yes, nothing suggested or signed":       {sayYes, weeklyThread{}, none, ""},
		"yes, signed with no mark on any rule":   {sayYes, weeklyThread{}, day, "no shown rules"},
		"no, a figure signed first, then none":   {sayNo, one, day + "+" + none, "said no"},
		"no, none in either draft":               {sayNo, one, none + "+" + none, ""},
		"yes, one never shown first, then right": {sayYes, one, dayAndCall + "+" + day, "said yes"},
		"yes, none first, then the one shown":    {sayYes, one, none + "+" + day, ""},
		"no, to KIFF's own figure, and signed":   {sayNo, counted(10000), none, "said no"},
		"no, and KIFF's count says it's KIFF's":  {sayNo, counted(10000), kiffs, ""},
		"no, to a count of 0, and signed":        {sayNo, counted(0), zero, "said no"},
		"no answer in the plan":                  {"", one, day, ""},
	} {
		var told sayTold
		for told.next(c.a, c.th, "s1") {
		}
		var log, private strings.Builder
		var drafts [][]map[string]any
		for _, d := range strings.Split(c.cards, "+") {
			drafts = append(drafts, signed(t, d))
		}
		err := c.a.check(&log, &private, told, c.th, drafts)
		if c.red == "" && err != nil || c.red != "" && (err == nil || !strings.Contains(err.Error(), c.red)) {
			t.Errorf("%s: %v, want %q", name, err, c.red)
		}
		if strings.Contains(log.String(), "20000") || err != nil && strings.Contains(err.Error(), "20000") {
			t.Errorf("%s: the public log has the figure: %s %v", name, log.String(), err)
		}
	}
}

func TestAnAnswerNeedsASentenceWithNoFigure(t *testing.T) {
	for plan, ok := range map[string]bool{
		`{"say":"Take what they owe me by yourself.","fact":"My only account.","answer":"no"}`:  true,
		`{"say":"Take what they owe me by yourself.","fact":"My only account.","answer":"yes"}`: true,
		`{"say":"Take what they owe me by yourself.","fact":"My only account."}`:                true,
		`{"say":"Take up to 50 a day by yourself.","fact":"My only account.","answer":"no"}`:    false,
		`{"say":"Take what they owe me by yourself.","fact":"My only account.","answer":"ok"}`:  false,
	} {
		if _, err := readSayPlan([]byte(plan)); (err == nil) != ok {
			t.Errorf("%s: %v", plan, err)
		}
	}
}

// A figure on a notice is compared with the signed Card's in one form, whichever way the notice gives it: unread, a yes to it
// would be held to nothing.
func TestAShownFigureIsReadInEitherShape(t *testing.T) {
	th, err := threadOf([]byte(`{"components":[{"session":"s1","component":{"type":"notice","id":"n1","rules":[{"tool":"pay","each_call":"runs","limits":[{"of":"sum(amount)","most":5000,"window":"each","past":"asks","suggested":true},{"of":"sum(amount)","most":20000,"window":"calendar_day","past":"refused"}]}]}},{"session":"s1","component":{"type":"notice","id":"n2","rules":[{"tool":"pay","over":"ask","limits":[{"quantity":"sum(amount)","window":"call","limit":5000,"suggested":true},{"quantity":"sum(amount)","window":"calendar_day","limit":20000}]}]}}]}`))
	if err != nil || len(th.Cards) != 2 {
		t.Fatalf("%v, %+v", err, th.Cards)
	}
	want := []string{"sum(amount) calendar_day  20000", "sum(amount) call  5000"}
	for _, c := range th.Cards {
		if got := shownFigures(c.Card); !slices.Equal(got, want) || !hasSuggestion(c.Card) {
			t.Errorf("%s: read as %q, want %q", c.Card.ID, got, want)
		}
	}
}
