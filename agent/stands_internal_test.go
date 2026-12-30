package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

var standNow = time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)

func standingCard(id string, answered bool) run.Requirement {
	q := run.Requirement{CallID: id, Tool: "show", Input: json.RawMessage(`{"type":"confirm","id":"` + id + `"}`), Kind: run.KindCard,
		Expires: standNow.Add(run.CardWait), Standing: standNow.Add(-time.Minute)}
	if answered {
		q.Answered, q.Result = standNow, json.RawMessage(`{"answer":"y"}`)
	}
	return q
}

// A card that stood from an earlier turn has its call's result already: answered since, its answer comes as an entry of
// its own after the turn's results, never a second result of its call; still standing, nothing new is said of it. A card
// whose call is in the paused turn's reply gets its result there, as always.
func TestACardThatStoodIsAnsweredAsAnEntryOfItsOwn(t *testing.T) {
	a := Agent{Now: func() time.Time { return standNow }}
	r := run.Run{ID: "r1", Paused: &run.Turn{Reply: model.Message{Role: model.Assistant, Blocks: []model.Block{
		{Kind: model.Text, Text: "Not yet: the card is still open."},
		{Kind: model.ToolUse, CallID: "c3", Tool: "show"},
	}}}, Requirements: []run.Requirement{standingCard("c1", true), standingCard("c2", false),
		{CallID: "c3", Tool: "show", Input: json.RawMessage(`{"type":"confirm","id":"c3"}`), Kind: run.KindCard, Expires: standNow.Add(run.CardWait), Answered: standNow, Result: json.RawMessage(`{"answer":"n"}`)}}}
	held := []ToolResultBody{
		{CallID: "c1", Tool: "show", Result: tool.Result{Text: "Approved, as they chose."}},
		{CallID: "c2", Tool: "show", Result: tool.Result{Text: "Not answered yet."}},
		{CallID: "c3", Tool: "show", Result: tool.Result{Text: "No, as they chose."}},
	}
	out, err := a.merge(r, held)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Kind != model.ToolResult || out[0].CallID != "c3" {
		t.Fatalf("the results: %+v", out)
	}
	if e := out[1]; e.Kind != model.Text || !strings.HasPrefix(e.Text, StoodAnswered) || !strings.Contains(e.Text, "c1") || !strings.Contains(e.Text, "Approved, as they chose.") {
		t.Errorf("the entry of the card that stood: %+v", e)
	}
	for _, b := range out {
		if strings.Contains(b.Text+b.Result, "Not answered yet.") {
			t.Errorf("a card still standing was said again: %+v", b)
		}
	}
}

// A turn taken for a message while cards stood, and ended with an answer, pauses again in that turn on the cards that
// still stand; a turn that paused on more waits for those too; any other end ends the run as it would have.
func TestAWokenTurnPausesAgainOnTheCardsThatStand(t *testing.T) {
	a := Agent{Now: func() time.Time { return standNow }}
	r := run.Run{ID: "r1", Requirements: []run.Requirement{standingCard("c1", false), standingCard("c2", true)}}
	reply := model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.Text, Text: "It isn't done yet: the card waits for you."}}}
	msgs := []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "is it done?"}}}, reply}
	ctx := context.Background()

	out, _, err := a.standStill(ctx, nil, r, msgs, Outcome{Stop: Answered}, nil)
	if err != nil || out.Stop != Paused || out.Turn == nil || len(out.Requirements) != 1 || out.Requirements[0].CallID != "c1" {
		t.Fatalf("an answered turn: %+v %v", out, err)
	}
	if b := out.Turn.Reply.Blocks; len(b) != 1 || b[0].Text != reply.Blocks[0].Text {
		t.Errorf("it paused in %+v", out.Turn.Reply)
	}

	newCard := run.Requirement{CallID: "c9", Tool: "show", Kind: run.KindCard}
	out, _, _ = a.standStill(ctx, nil, r, msgs, Outcome{Stop: Paused, Requirements: []run.Requirement{newCard}}, nil)
	if len(out.Requirements) != 2 || out.Requirements[0].CallID != "c9" || out.Requirements[1].CallID != "c1" {
		t.Errorf("a turn that paused on more: %+v", out.Requirements)
	}

	for _, stop := range []Stop{Cancelled, CostCap, TurnCap, Refused} {
		if out, _, _ := a.standStill(ctx, nil, r, msgs, Outcome{Stop: stop}, nil); out.Stop != stop || len(out.Requirements) != 0 {
			t.Errorf("%s: %+v", stop, out)
		}
	}
	if out, _, _ := a.standStill(ctx, nil, run.Run{}, msgs, Outcome{Stop: Answered}, nil); out.Stop != Answered {
		t.Errorf("a run with no card standing paused: %+v", out)
	}
}
