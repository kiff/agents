package runner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/run"
)

// A card that stands is told to its call as still open, with how long ago it was shown, and approves nothing; an answer its
// person gave while the run answered their message is kept when the run pauses again, and one never given isn't made up.
func TestACardThatStandsIsToldOpenAndItsAnswerKept(t *testing.T) {
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	q := run.Requirement{CallID: "c1", Tool: "show", Kind: run.KindCard, Expires: now.Add(run.CardWait - 3*time.Minute), Standing: now.Add(-time.Minute)}
	res := StandsResult(q, now)
	if res.CallID != "c1" || !strings.HasPrefix(res.Result.Text, StandsOpen) || !strings.Contains(res.Result.Text, "3m0s ago") || res.Result.IsError {
		t.Fatalf("a standing card is told %+v", res)
	}
	stored := run.Run{Requirements: []run.Requirement{
		{CallID: "c1", Kind: run.KindCard, Standing: q.Standing, Answered: now, Answer: "approved", Result: json.RawMessage(`{"answer":"y"}`)},
		{CallID: "c2", Kind: run.KindCard, Standing: q.Standing},
	}}
	reqs := answeredMeanwhile(stored, []run.Requirement{q, {CallID: "c2", Kind: run.KindCard, Standing: q.Standing}, {CallID: "c3", Kind: run.KindCard}})
	if reqs[0].Answered.IsZero() || string(reqs[0].Result) != `{"answer":"y"}` || reqs[0].Answer != "approved" {
		t.Errorf("the answer given meanwhile wasn't kept: %+v", reqs[0])
	}
	if !reqs[1].Answered.IsZero() || !reqs[2].Answered.IsZero() {
		t.Errorf("an answer was made up: %+v", reqs[1:])
	}
}

// A run paused with nothing to wait for, a card of it having stood and been answered while it worked, goes on at once;
// one that still waits, or whose answers came the usual way, doesn't go on here.
func TestARunAnsweredWhileItWorkedGoesOn(t *testing.T) {
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	stood := now.Add(-time.Minute)
	answered := run.Requirement{CallID: "c1", Kind: run.KindCard, Standing: stood, Answered: now}
	for name, c := range map[string]struct {
		r    run.Run
		want bool
	}{
		"answered while it worked": {run.Run{Status: run.Paused, Requirements: []run.Requirement{answered}}, true},
		"one still stands":         {run.Run{Status: run.Paused, Requirements: []run.Requirement{answered, {CallID: "c2", Kind: run.KindCard, Standing: stood, Expires: now.Add(time.Hour)}}}, false},
		"run out while it worked":  {run.Run{Status: run.Paused, Requirements: []run.Requirement{{CallID: "c1", Kind: run.KindCard, Standing: stood, Expires: now.Add(-time.Second)}}}, true},
		"answered the usual way":   {run.Run{Status: run.Paused, Requirements: []run.Requirement{{CallID: "c1", Kind: run.KindCard, Answered: now}}}, false},
		"not paused":               {run.Run{Status: run.Completed, Requirements: []run.Requirement{answered}}, false},
		"waits for nothing":        {run.Run{Status: run.Paused}, false},
	} {
		if got := answeredWhileItWorked(c.r, now); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
