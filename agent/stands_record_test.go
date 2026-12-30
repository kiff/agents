package agent_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
	"github.com/kiff/agents/tool"
)

var standAt = time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)

func shownCard(id, input string) run.Requirement {
	return run.Requirement{CallID: id, Tool: "show", Input: json.RawMessage(input), Kind: run.KindCard, Expires: standAt.Add(run.CardWait), Standing: standAt.Add(-time.Minute)}
}

// A card that stands is on the record as its call's result once, in the turn it was shown in, and with no answer until
// it has one; answered later, its answer is recorded once, with no second result for its call.
func TestACardThatStandsIsRecordedOnce(t *testing.T) {
	ctx := context.Background()
	store := memory.NewAt(func() time.Time { return standAt })
	recorder, err := session.NewRecorder(store, session.DefaultPolicy(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s, err := recorder.Open(ctx, "t1", "rae", session.KindChat)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := recorder.Start(ctx, s, "r1", standAt)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Now: func() time.Time { return standAt }}
	q := shownCard("c1", `{"type":"confirm","id":"which-app"}`)
	shownIn := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "show"}}}}
	later := &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.Text, Text: "Not yet."}}}}
	held := []agent.ToolResultBody{{CallID: "c1", Tool: "show", Result: tool.Result{Text: "Not answered yet."}}}
	// The woken turn, in the turn it was shown in; then a later go-on while it still stands; then once it's answered.
	steps := []run.Run{{Requirements: []run.Requirement{q}, Paused: shownIn}, {Requirements: []run.Requirement{q}, Paused: later}}
	answered := q
	answered.Answered, answered.Result = standAt, json.RawMessage(`{"answer":"y"}`)
	steps = append(steps, run.Run{Requirements: []run.Requirement{answered}, Paused: later})
	for _, r := range steps {
		if err := agent.RecordHeld(a, rec, r, held); err != nil {
			t.Fatal(err)
		}
	}
	if err := rec.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	_, events, err := store.Read(ctx, "t1", rec.Session().ID)
	if err != nil {
		t.Fatal(err)
	}
	var results, answers int
	for _, e := range events {
		switch e.Kind {
		case session.ToolResult:
			results++
		case session.Answered:
			answers++
			var b agent.AnsweredBody
			if json.Unmarshal(e.Body, &b) != nil || b.Unanswered {
				t.Errorf("recorded as unanswered: %s", e.Body)
			}
		}
	}
	if results != 1 || answers != 1 {
		t.Errorf("%d results and %d answers recorded; want one of each", results, answers)
	}
}
