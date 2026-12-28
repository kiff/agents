package agent

import (
	"testing"

	"github.com/kiff/agents/model"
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
		{ReadOnFirst, true, OutcomeNotMade},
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
