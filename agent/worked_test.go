package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
	"github.com/kiff/agents/tool/workout"
)

const twoInvoices = `{"do":"sum","figures":[{"what":"Ana's rent","amount":"48000","currency":"JPY"},{"what":"Paper","amount":"12500","currency":"JPY"}]}`

// What the agent's own tool worked out is kept with the run, without a name, and goes with the run's deletion. No other tool's
// word for it is kept.
func TestWhatWasWorkedOutIsTheRunsAndGoesWithIt(t *testing.T) {
	other := &fakeTool{name: "lookup", access: tool.Read, result: tool.Result{Text: "ok", Worked: json.RawMessage(`{"do":"sum","from":"lookup"}`)}}
	m := &script{replies: []model.Reply{use("c1", "lookup", `{}`), use("c2", workout.Name, twoInvoices), say("60500 yen.")}}
	store, r := start(t, session.KindRun)
	if _, _, err := agent.Run(context.Background(), newAgent(m, other, workout.New()), r, nil, "What do they come to?", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.End(context.Background()); err != nil {
		t.Fatal(err)
	}
	id := r.Session().ID
	_, events, err := store.Read(context.Background(), "t1", id)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, e := range events {
		if e.Kind == session.WorkedOut {
			kept = append(kept, string(e.Body))
		}
		if strings.Contains(string(e.Body), "Ana's rent") {
			t.Errorf("a %s event keeps what a figure is of after the run: %s", e.Kind, e.Body)
		}
	}
	if len(kept) != 1 || !strings.Contains(kept[0], `"amount":"48000"`) || !strings.Contains(kept[0], `"amount":"60500"`) {
		t.Fatalf("kept %v, want the one row", kept)
	}
	if err := store.Delete(context.Background(), "t1", id); err != nil {
		t.Fatal(err)
	}
	if _, left, err := store.Read(context.Background(), "t1", id); err == nil || len(left) != 0 {
		t.Fatalf("after the deletion: %d events, %v", len(left), err)
	}
}

// Invariant: a limit is its person's own only by a figure they gave
// Category: money
// Attack: the agent works out a total, then shows it as the day's limit
// Refused: it stays marked as the agent's idea, and the same figure typed by the person doesn't
func TestATotalWorkedOutIsNoLimitItsPersonGave(t *testing.T) {
	for typed, idea := range map[string]bool{"Take their deposits.": true, "Take their deposits, 60500 yen a day.": false} {
		m := &script{replies: []model.Reply{
			use("c1", workout.Name, twoInvoices),
			use("c2", "show", `{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Takes deposits","rules":[{"tool":"take_deposit","each_call":"runs","limits":[`+
				`{"of":"sum(amount)","amount":"60500","currency":"JPY","window":"calendar_day","past":"asks","suggested":true}]}]}`),
			say("Shown."),
		}}
		store, r := start(t, session.KindChat)
		if _, _, err := agent.Run(context.Background(), newAgent(m, show.New(), workout.New()), r, nil, typed, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.End(context.Background()); err != nil {
			t.Fatal(err)
		}
		_, events, err := store.Read(context.Background(), "t1", r.Session().ID)
		if err != nil {
			t.Fatal(err)
		}
		shown := 0
		for _, e := range events {
			if e.Kind == session.Component {
				shown++
				if got := strings.Contains(string(e.Body), `"suggested":true`); got != idea {
					t.Errorf("%q: the limit reads as the agent's idea: %v, want %v", typed, got, idea)
				}
			}
		}
		if shown != 1 {
			t.Fatalf("%q: %d cards shown", typed, shown)
		}
	}
}

// Invariant: a sum of money reaches the rules a person reads as they said it, whichever way the agent wrote it
// Category: money
// Attack: "135 euros" is written as 135 of the currency's smallest unit, or in cents where money is asked for; a figure of the agent's is unmarked
// Refused: neither is shown, and the agent is told how it's written; as it was said, it's 13500 units, from the message to the card
func TestASumGoesFromTheSentenceToTheCard(t *testing.T) {
	const sentence = "Take the deposits. Ask me past 135 euros in a day."
	card := func(t *testing.T, history []model.Message, says, limit string) (body, told string) {
		t.Helper()
		m := &script{replies: []model.Reply{
			use("c1", "show", `{"type":"notice","id":"rules-1","tone":"info","title":"What it may do","text":"Takes deposits","rules":[{"tool":"take_deposit","asked":"Take the deposits","each_call":"runs","limits":[`+limit+`]}]}`),
			say("Shown."),
		}}
		store, r := start(t, session.KindChat)
		if _, _, err := agent.Run(context.Background(), newAgent(m, show.New()), r, history, says, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.End(context.Background()); err != nil {
			t.Fatal(err)
		}
		_, events, err := store.Read(context.Background(), "t1", r.Session().ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if e.Kind == session.Component {
				body = string(e.Body)
			}
			told += string(e.Body)
		}
		return body, told
	}
	for amount, says := range map[string]string{`"amount":"135"`: "", `"amount":"1.35"`: "amount is 1.35 EUR", `"amount":"13500"`: "amount is 13500.00 EUR", `"most":135`: "goes in amount", `"most":13500`: "goes in amount"} {
		body, told := card(t, nil, sentence, `{"of":"sum(amount)",`+amount+`,"currency":"EUR","window":"calendar_day","past":"asks","asked":"past 135 euros in a day"}`)
		if (body != "") != (says == "") || says == "" && !strings.Contains(body, `"most":13500,"currency":"EUR"`) || !strings.Contains(told, says) {
			t.Errorf("%s: shown %q", amount, body)
		}
	}
	// A way they picked among the agent's is theirs in the same chat, and the figure on it isn't the agent's idea.
	history := []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Take the deposits."}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, Tool: show.Name, CallID: "q", Input: json.RawMessage(`{"type":"questions","id":"q","text":"How much?","questions":[{"id":"day","text":"A day?","options":[{"value":"a","label":"100 euros a day"},{"value":"b","label":"Ask me each time"}]}]}`)}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "q", Tool: show.Name, Result: `{"answer":{"day":{"value":"a"}},"words":"100 euros a day"}`}}}}
	if body, told := card(t, history, "Go on.", `{"of":"sum(amount)","amount":"100","currency":"EUR","window":"calendar_day","past":"asks","suggested":true}`); body == "" || strings.Contains(body, `"suggested":true`) {
		t.Errorf("a way they picked: %q %s", body, told)
	}
}
