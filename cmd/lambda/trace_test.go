package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/registry/registrytest"
	"github.com/kiff/agents/server/reqlog"
)

// A run queued by a request carries that request's trace to the invocation
// that executes it, as a new span of the same trace; one queued with no
// trace sends none, and its executor starts a trace of its own.
func TestAQueuedRunCarriesItsRequestsTrace(t *testing.T) {
	inv := &invocations{status: 202}
	queue := background(inv, "agents-fn")
	ctx, sent := reqlog.Continue(context.Background(), "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	if err := queue(ctx, "t1", "run1"); err != nil {
		t.Fatal(err)
	}
	if err := queue(context.Background(), "t1", "run2"); err != nil {
		t.Fatal(err)
	}
	var withTrace, without runEvent
	if json.Unmarshal(inv.got[0].Payload, &withTrace) != nil || json.Unmarshal(inv.got[1].Payload, &without) != nil {
		t.Fatalf("payloads %s, %s", inv.got[0].Payload, inv.got[1].Payload)
	}
	if withTrace.Run.Trace != sent.Header() {
		t.Errorf("the run's event carries %q, want the request's trace %q", withTrace.Run.Trace, sent.Header())
	}
	if without.Run.Trace != "" {
		t.Errorf("a run queued with no trace sent %q", without.Run.Trace)
	}
	ctx2, got := reqlog.Continue(context.Background(), withTrace.Run.Trace)
	if got.ID != "4bf92f3577b34da6a3ce929d0e0e4736" || got.Parent != sent.Span || got.Span == sent.Span || traceID(ctx2) != got.ID {
		t.Errorf("the executor's trace is %+v, want the same trace under the queuing span %s", got, sent.Span)
	}
	if _, fresh := reqlog.Continue(context.Background(), without.Run.Trace); len(fresh.ID) != 32 || fresh.Parent != "" {
		t.Errorf("an event with no trace gave %+v, want a new trace", fresh)
	}
}

// The invocation that executes a queued run takes the trace its event carries,
// through handle itself: the run's line names that trace. An event with none
// still gets a trace of its own, never an empty one.
func TestARunEventsTraceReachesTheRunsLine(t *testing.T) {
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	for _, tc := range []struct {
		name, trace string
	}{
		{"with the queuing request's trace", "00-" + traceID + "-00f067aa0ba902b7-01"},
		{"with none", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &replies{next: []model.Reply{answer("Order 42 is refunded.")}}
			inv := &invocations{}
			f, _, agents, _ := newFunctionWith(t, m, inv)
			_ = agents.Put(ctx, registrytest.Definition("t1", "rae"))
			var lines bytes.Buffer
			f.log = slog.New(slog.NewJSONHandler(&lines, nil))
			if status, body := startRun(t, f, "rae", `{"input":"Refund order 42.","background":true}`); status != 202 {
				t.Fatalf("got %d %s", status, body)
			}
			var e runEvent
			if len(inv.got) != 1 || json.Unmarshal(inv.got[0].Payload, &e) != nil {
				t.Fatalf("invokes %d", len(inv.got))
			}
			e.Run.Trace = tc.trace
			payload, _ := json.Marshal(e)
			if _, err := f.handle(ctx, payload); err != nil {
				t.Fatal(err)
			}
			var got string
			for _, l := range strings.Split(strings.TrimSpace(lines.String()), "\n") {
				var line struct{ Msg, Run, Trace string }
				if json.Unmarshal([]byte(l), &line) == nil && line.Msg == "run" && line.Run == e.Run.ID {
					got = line.Trace
				}
			}
			switch {
			case tc.trace != "" && got != traceID:
				t.Errorf("the run's line names trace %q, want the event's %q", got, traceID)
			case tc.trace == "" && (len(got) != 32 || got == traceID):
				t.Errorf("a run event with no trace logged %q, want a new trace of its own", got)
			}
		})
	}
}
