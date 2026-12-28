package agent

import (
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// A call that was set aside is told from one that failed by its own words, once its turn is read back: it was never made, so it
// counts as no failure of its tool, and the record says it as it did at first.
func TestWhatWasSetAsideReadsBackAsUnmade(t *testing.T) {
	for _, c := range []struct {
		words   string
		isError bool
		want    string
	}{
		{KeptText, false, OutcomeKept},
		// A run that was waiting when these words changed still has the ones from before.
		{"Kept, not sent yet: it goes when the run ends, and only if every call of the run went through; if one didn't, it waits for the owner's approval instead. Don't say it was sent, posted or done.", false, OutcomeKept},
		{OneAtATime, true, OutcomeNotMade},
		{AfterPageBudget, true, OutcomeNotMade},
		{AfterRefusedRead, true, OutcomeStopped},
		{AfterTwoFailures, true, OutcomeStopped},
		{AfterToolFailures, true, OutcomeStopped},
		{AfterTwoRefusals, true, OutcomeStopped},
		{"The server answered 500.", true, OutcomeFailed},
		{"moved 2", false, OutcomeDone},
	} {
		if got := outcome(keptResult(model.Block{CallID: "c1", Result: c.words, IsError: c.isError}), ""); got != c.want {
			t.Errorf("%.40q reads back as %q, want %q", c.words, got, c.want)
		}
	}
}

// A call kept for the run's end says so by its state, whatever its words are by the time it's read back: nothing is told as done for
// it, and nothing it would have sent is claimed.
func TestAKeptCallIsKnownByItsState(t *testing.T) {
	b := resultBlock(*keptBack(model.Block{CallID: "c1", Tool: "send_mail"}))
	b.Result = "Words of another day."
	if got := outcome(keptResult(b), ""); b.State != tool.StateKept || got != OutcomeKept {
		t.Errorf("state %q reads back as %q", b.State, got)
	}
	msgs := []model.Message{
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "send_mail"}}},
		{Role: model.User, Blocks: []model.Block{b}},
	}
	if done := (Agent{}).doneIn(msgs); len(done) != 0 {
		t.Errorf("done: %v", done)
	}
}
