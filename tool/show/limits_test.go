package show

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func shownRules(t *testing.T, rules string) (string, bool) {
	t.Helper()
	r, err := New().Call(context.Background(), json.RawMessage(`{"type":"notice","id":"rules","tone":"info","title":"The rules","text":"The first rule\nThe second rule","rules":`+rules+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		return r.Text, false
	}
	return string(r.Component), true
}

// A limit is over any window a Card holds, for the whole tool as for each item: "€200 a week", "write to 40 people in
// all, then stop". A window no Card holds is refused.
func TestALimitIsOverAnyWindowOfACard(t *testing.T) {
	for _, w := range grammarWindows() {
		if said, ok := shownRules(t, `[{"tool":"send_mail","over":"refuse","limits":[{"quantity":"count","window":"`+w+`","limit":40}]}]`); !ok {
			t.Errorf("%s is refused: %s", w, said)
		}
	}
	if _, ok := shownRules(t, `[{"tool":"send_mail","over":"refuse","limits":[{"quantity":"count","window":"calendar_month","limit":40}]}]`); ok {
		t.Error("a window no Card holds was shown")
	}
}

// "Ask me past €50 a day, never past €200" is two figures over one day. Two that do the same past them are refused.
func TestOneFigureMayAskAndOneRefuseOverTheSameDay(t *testing.T) {
	day := func(limit, over string) string {
		return `{"quantity":"sum(amount)","window":"calendar_day","limit":` + limit + over + `}`
	}
	if said, ok := shownRules(t, `[{"tool":"refund_charge","over":"refuse","currency":"EUR","limits":[`+day("5000", `,"over":"ask"`)+`,`+day("20000", "")+`]}]`); !ok {
		t.Errorf("an ask beside a refusal is refused: %s", said)
	}
	if _, ok := shownRules(t, `[{"tool":"refund_charge","over":"refuse","currency":"EUR","limits":[`+day("5000", `,"over":"refuse"`)+`,`+day("20000", "")+`]}]`); ok {
		t.Error("two figures that both refuse over one day were shown")
	}
}

// What the agent proposed is marked, on a tool and on a figure, and the mark reaches tafs cloud, which names it to the owner.
func TestWhatTheAgentProposedIsMarked(t *testing.T) {
	said, ok := shownRules(t, `[{"tool":"send_mail","over":"ask","suggested":true,"limits":[{"quantity":"count","window":"calendar_day","limit":20,"suggested":true}]},{"tool":"add_row","over":"ask"}]`)
	if !ok {
		t.Fatal(said)
	}
	if n := strings.Count(said, `"suggested":true`); n != 2 {
		t.Errorf("%d marks reach tafs cloud, want the tool's and the figure's: %s", n, said)
	}
}

// With no limit there's nothing to be past, and tafs cloud reads "ask" as every call asks and "refuse" as it goes ahead: the
// words alone say neither, so the field does.
func TestARuleWithNoLimitsSaysWhatEachCallDoes(t *testing.T) {
	spec := string(New().Spec().InputSchema)
	for _, says := range []string{"A rule with no limits says with it what each call does instead", "ask for a call that asks the owner every time", "refuse for one that goes ahead without asking"} {
		if !strings.Contains(spec, says) {
			t.Errorf("a rule's over doesn't say: %s", says)
		}
	}
}
