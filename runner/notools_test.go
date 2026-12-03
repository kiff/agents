package runner_test

import (
	"errors"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

// Invariant: a service turn started with no_tools is offered no tool, and a call it makes anyway reaches nothing; the session's next run has its tools again
// Category: money
// Attack: the turn that hears a pay's outcome is handed the agent's tools, or its model calls browse_pay from memory, and a verdict starts another purchase
// Refused: the runner gives a NoTools run no tool at all, so the model request offers none and a call it names goes to no tool; the next run in the session is offered its tools
func TestANoToolsTurnCanCallNothing(t *testing.T) {
	f := newFixture(t, say("Sent."), use("c1", "browse_pay_ab12", `{"url":"https://shop.example/pay"}`), say("I can't pay from here."), say("Two."))
	paid := 0
	f.extra = append(f.extra, &gatewayTool{name: "browse_pay_ab12", result: tool.Result{Text: "paid"}, onCall: func() { paid++ }})
	r1 := f.start(server.Start{Input: "buy it"})
	if _, err := f.r.Execute(ctx, "t1", r1.ID, nil); err != nil {
		t.Fatal(err)
	}
	if !offered(f.model.requests()[0], "browse_pay_ab12") {
		t.Fatalf("the ordinary run wasn't offered its tools: %+v", f.model.requests()[0].Tools)
	}

	turn := f.start(server.Start{Session: r1.Session, Input: "KIFF's word on the payment: done.", NoTools: true})
	if !turn.NoTools {
		t.Fatal("the stored run lost no_tools")
	}
	got, err := f.r.Execute(ctx, "t1", turn.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range f.model.requests()[1:3] {
		if len(req.Tools) != 0 {
			t.Fatalf("a no-tools turn was offered %+v", req.Tools)
		}
	}
	if paid != 0 || len(got.Done) != 0 || got.Sent != 0 {
		t.Fatalf("a no-tools turn's call reached the gateway: paid %d, done %+v, sent %d", paid, got.Done, got.Sent)
	}
	if got.Status != run.Completed {
		t.Fatalf("the no-tools turn ended %s", got.Status)
	}

	// This run only: the session's next run is offered its tools again.
	next := f.start(server.Start{Session: r1.Session, Input: "how many?"})
	if _, err := f.r.Execute(ctx, "t1", next.ID, nil); err != nil {
		t.Fatal(err)
	}
	if !offered(f.model.requests()[3], "browse_pay_ab12") {
		t.Fatalf("the next run lost its tools: %+v", f.model.requests()[3].Tools)
	}
}

// Invariant: the service continues a person's chat only with a turn offered no tool
// Category: money
// Attack: a service run with tools goes on in a person's chat, acting there on what the person never sent
// Refused: the runner finds a person's session not found for the service unless the run is NoTools; another
// person's run in it is not found either way
func TestOnlyANoToolsServiceTurnGoesOnInAPersonsChat(t *testing.T) {
	f := newFixture(t, say("Sent."), say("Bought."))
	ana := run.Requester{Kind: run.ByMember, ID: "ana"}
	chat := f.start(server.Start{Input: "buy it", Requester: ana})
	if _, err := f.r.Execute(ctx, "t1", chat.ID, nil); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]server.Start{
		"the service, with tools": {Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: chat.Session, Input: "buy it again"},
		"another person":          {Tenant: "t1", Agent: "rae", Trigger: run.ByOwner, Session: chat.Session, Input: "hi", Requester: run.Requester{Kind: run.ByMember, ID: "bo"}, NoTools: true},
	} {
		if _, err := f.r.Start(ctx, s); !errors.Is(err, session.ErrNotFound) {
			t.Fatalf("%s: got %v, want session.ErrNotFound", name, err)
		}
	}
	turn := f.start(server.Start{Session: chat.Session, Input: "KIFF's word on the payment: done.", NoTools: true})
	if turn.Session != chat.Session || !turn.NoTools || turn.Requester.Key() != "" {
		t.Fatalf("the turn: %+v", turn)
	}
}
