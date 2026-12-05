package main

import (
	"context"
	"testing"

	"github.com/kiff/agents/run"
)

type oneRun map[string]run.Run

func (o oneRun) Get(_ context.Context, _, id string) (run.Run, error) { return o[id], nil }

// Only a run tafs cloud draws a card for gets the result tool: no
// requester, and an app's event or the timetable started it. A member's, a
// door's or an agent's run answers where it was asked, and a retry, a
// hand-off or a run with no source carries someone's words onward.
func TestTheResultToolIsForRunsNoOneAskedIn(t *testing.T) {
	runs := oneRun{
		"timetable": {ID: "timetable", Trigger: run.BySchedule, Source: "sch_1"},
		"app_event": {ID: "app_event", Trigger: run.ByOwner, Source: "app_event"},
		"member":    {ID: "member", Trigger: run.ByOwner, Requester: run.Requester{Kind: run.ByMember, ID: "s1"}},
		"door":      {ID: "door", Trigger: run.ByOwner, Source: "email", Requester: run.Requester{Kind: run.ByDoor, ID: "d1"}},
		"agent":     {ID: "agent", Trigger: run.ByOwner, Requester: run.Requester{Kind: run.ByAgent, ID: "s1"}},
		"scheduled": {ID: "scheduled", Trigger: run.BySchedule, Source: "sch_1", Requester: run.Requester{Kind: run.ByMember, ID: "s1"}},
		"retry":     {ID: "retry", Trigger: run.ByOwner, Source: "delivery.0123456789abcdef"},
		"handoff":   {ID: "handoff", Trigger: run.ByOwner, Source: "handoff.taf-1.run_1"},
		"door_src":  {ID: "door_src", Trigger: run.ByOwner, Source: "whatsapp"},
		"no_source": {ID: "no_source", Trigger: run.ByOwner},
		"event":     {ID: "event", Trigger: run.ByEvent, Source: "stripe"},
	}
	build := resultTool(runs, nil)
	want := map[string]bool{"timetable": true, "app_event": true}
	for id := range runs {
		tl, err := build(context.Background(), "t1", "a1", id)
		if err != nil || (tl != nil) != want[id] {
			t.Errorf("%s: tool %v, err %v, want a tool %v", id, tl != nil, err, want[id])
		}
	}
}
