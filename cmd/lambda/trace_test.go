package main

import (
	"context"
	"encoding/json"
	"testing"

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
