package main

import (
	"context"
	"testing"

	"github.com/kiff/agents/run"
)

type oneRun map[string]run.Run

func (o oneRun) Get(_ context.Context, _, id string) (run.Run, error) { return o[id], nil }

// Only a run no person's chat or door started gets the result tool: a
// member's, a door's or an agent's run answers where it was asked.
func TestTheResultToolIsForRunsNoOneAskedIn(t *testing.T) {
	runs := oneRun{
		"timetable": {ID: "timetable", Trigger: "schedule"},
		"member":    {ID: "member", Requester: run.Requester{Kind: run.ByMember, ID: "s1"}},
		"door":      {ID: "door", Requester: run.Requester{Kind: run.ByDoor, ID: "d1"}},
		"agent":     {ID: "agent", Requester: run.Requester{Kind: run.ByAgent, ID: "s1"}},
	}
	build := resultTool(runs, nil)
	for id, want := range map[string]bool{"timetable": true, "member": false, "door": false, "agent": false} {
		tl, err := build(context.Background(), "t1", "a1", id)
		if err != nil || (tl != nil) != want {
			t.Errorf("%s: tool %v, err %v, want a tool %v", id, tl != nil, err, want)
		}
	}
}
