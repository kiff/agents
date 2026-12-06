package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// A run's start is recorded on its first turn step by step, in order, and
// logged once with times only: no id, no input (the latency
// hunt). The steps add up to the start.
func TestARunsStartIsRecordedStepByStep(t *testing.T) {
	ctx := context.Background()
	rn := newRunner(&replies{answer("Refunded order 42.")}, tool.Result{Text: "refunded re_1"})
	var logged bytes.Buffer
	rn.Log = slog.New(slog.NewJSONHandler(&logged, nil))
	r, err := rn.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "Refund order 42."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rn.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	_, events, err := rn.Sessions.Read(ctx, "t1", r.Session)
	if err != nil {
		t.Fatal(err)
	}
	var u session.UsageBody
	for _, e := range events {
		if e.Kind == session.Usage {
			if err := json.Unmarshal(e.Body, &u); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if u.Timing == nil {
		t.Fatal("the first turn has no timing")
	}
	var names []string
	var sum int64
	for _, sp := range u.Timing.Start {
		names = append(names, sp.Name)
		sum += sp.MS
	}
	want := []string{"before", "run", "claim", "switching", "halted", "access", "definition", "key", "connect", "tools and skills", "build", "session", "history", "recording", "preface"}
	if !slices.Equal(names, want) {
		t.Fatalf("the start's steps %q, want %q", names, want)
	}
	if sum > u.Timing.StartMS+1 {
		t.Fatalf("the steps add up to %d ms, the start took %d", sum, u.Timing.StartMS)
	}
	// Two lines: the start, then the end (logEnd), neither naming an id or the input.
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"msg":"run started"`) || !strings.Contains(lines[0], `"connect_ms":`) ||
		!strings.Contains(lines[0], `"tools_and_skills_ms":`) || !strings.Contains(lines[0], `"start_ms":`) ||
		!strings.Contains(lines[1], `"msg":"run ended"`) || !strings.Contains(lines[1], `"status":"COMPLETED"`) {
		t.Fatalf("logged %q", logged.String())
	}
	for _, line := range lines {
		for _, private := range []string{r.ID, r.Session, "Refund order", "Refunded", `"t1"`, "rae"} {
			if strings.Contains(line, private) {
				t.Fatalf("the log line names %q: %s", private, line)
			}
		}
	}
}

// A run executed again once it has ended (a redelivery, or the sweep picking it
// up) is refused by its claim and logs no second end: each run's end is
// counted once.
func TestARunsEndIsLoggedOnce(t *testing.T) {
	ctx := context.Background()
	rn := newRunner(&replies{answer("Refunded order 42.")}, tool.Result{Text: "refunded re_1"})
	var logged bytes.Buffer
	rn.Log = slog.New(slog.NewJSONHandler(&logged, nil))
	r, err := rn.Start(ctx, server.Start{Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Input: "Refund order 42."})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rn.Execute(ctx, "t1", r.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := rn.Execute(ctx, "t1", r.ID, nil); err == nil {
		t.Fatal("executing an ended run again: no error")
	}
	if n := strings.Count(logged.String(), `"msg":"run ended"`); n != 1 {
		t.Fatalf("%d run ended lines, want 1: %s", n, logged.String())
	}
}
