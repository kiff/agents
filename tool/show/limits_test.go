package show

import (
	"context"
	"encoding/json"
	"fmt"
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
		if said, ok := shownRules(t, `[{"tool":"send_mail","each_call":"runs","limits":[{"of":"count","past":"refused","window":"`+w+`","most":40}]}]`); !ok {
			t.Errorf("%s is refused: %s", w, said)
		}
	}
	if _, ok := shownRules(t, `[{"tool":"send_mail","each_call":"runs","limits":[{"of":"count","past":"refused","window":"calendar_month","most":40}]}]`); ok {
		t.Error("a window no Card holds was shown")
	}
}

// "Ask me past €50 a day, never past €200" is two figures over one day.
func TestOneFigureMayAskAndOneRefuseOverTheSameDay(t *testing.T) {
	const day = `{"of":"sum(amount)","currency":"EUR","window":"calendar_day","amount":%q,"past":%q}`
	if said, ok := shownRules(t, `[{"tool":"refund_charge","each_call":"runs","limits":[`+fmt.Sprintf(day, "50", "asks")+`,`+fmt.Sprintf(day, "200", "refused")+`]}]`); !ok {
		t.Errorf("an ask beside a refusal is refused: %s", said)
	}
}

// What the agent proposed is marked, on a tool and on a figure, and the mark reaches tafs cloud, which names it to the owner.
func TestWhatTheAgentProposedIsMarked(t *testing.T) {
	said, ok := shownRules(t, `[{"tool":"send_mail","each_call":"asks","suggested":true,"limits":[{"of":"count","window":"calendar_day","most":20,"past":"refused","suggested":true}]},{"tool":"add_row","each_call":"asks"}]`)
	if !ok {
		t.Fatal(said)
	}
	if n := strings.Count(said, `"suggested":true`); n != 2 {
		t.Errorf("%d marks reach tafs cloud, want the tool's and the figure's: %s", n, said)
	}
}
