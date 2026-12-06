package main

import (
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	runs "github.com/kiff/agents/run"
)

func TestACapStopIsNamedWithoutWhatItSpent(t *testing.T) {
	r := runs.Run{ID: "r1", Status: runs.Completed, Stop: string(agent.CostCap), Cost: 1234567}
	note := capStop(r)
	if !strings.Contains(note, "stopped at its cost cap") || !strings.Contains(note, "r1") {
		t.Fatalf("capStop = %q, want the run and its cap named", note)
	}
	if strings.Contains(note, "1.23") || strings.Contains(note, "1234567") || strings.Contains(note, "US$") {
		t.Fatalf("capStop = %q prints what the run spent", note)
	}
	for _, stop := range []agent.Stop{agent.Answered, agent.TurnCap, ""} {
		if got := capStop(runs.Run{ID: "r2", Stop: string(stop)}); got != "" {
			t.Fatalf("capStop(%q) = %q, want nothing", stop, got)
		}
	}
}
