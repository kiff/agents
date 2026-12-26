package server_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server"
)

// Invariant: tafs cloud reads KIFF's word on a pay only for a checkout pay the run itself made, with the agent's own key
// Category: money
// Attack: a caller names another run's, another agent's or another tenant's call, or a call that isn't a pay, to learn
// its outcome; or a failed read reaches the owner as a status
// Refused: GET /agents/{id}/runs/{run_id}/pays/{proposal} answers only a browse_pay in the run's done calls, the same 404
// for anything else and for KIFF's 404, and an error for a failed read
func TestPaysReadsOnlyTheRunsOwnPay(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	f.putAgent("t1", "other")
	rn := run.New("t1", "payouts", "s-pay", run.ByOwner, "x", now)
	rn.Status = run.Completed
	rn.Done = []run.Done{
		{CallID: "c1", Tool: "browse_pay_ab12", Invocation: "op-pay"},
		{CallID: "c2", Tool: "refund", Invocation: "op-refund"},
		{CallID: "c3", Tool: "browse_pay"},
	}
	f.session("t1", "s-pay", "payouts")
	if err := f.runs.Create(context.Background(), rn); err != nil {
		t.Fatal(err)
	}
	var asked []string
	answer := server.Pay{Proposal: "op-pay", Status: "done", Money: "captured"}
	var fail error
	f.server.Pays = func(_ context.Context, tenant, agent, proposal string) (server.Pay, error) {
		asked = append(asked, tenant+"/"+agent+"/"+proposal)
		return answer, fail
	}
	path := func(agent, id, proposal string) string {
		return "/agents/" + agent + "/runs/" + id + "/pays/" + proposal + "?as=service"
	}

	code, body := f.do("t1", "GET", path("payouts", rn.ID, "op-pay"), nil)
	f.want(200, code, body, "the run's pay")
	if body["proposal"] != "op-pay" || body["status"] != "done" || body["money"] != "captured" || body["asked"] != false || len(body) != 4 {
		t.Fatalf("got %v", body)
	}
	if len(asked) != 1 || asked[0] != "t1/payouts/op-pay" {
		t.Fatalf("KIFF asked %v", asked)
	}
	// What was paid goes on as KIFF gave it.
	answer = server.Pay{Proposal: "op-pay", Status: "done", Money: "captured", Paid: &server.Paid{Amount: 250, Scale: 2, Currency: "EUR", Shop: "Test Pens"}}
	code, body = f.do("t1", "GET", path("payouts", rn.ID, "op-pay"), nil)
	f.want(200, code, body, "the run's pay, with its sum")
	if paid, _ := body["paid"].(map[string]any); paid["amount"] != 250.0 || paid["scale"] != 2.0 || paid["currency"] != "EUR" || paid["shop"] != "Test Pens" {
		t.Fatalf("got %v", body)
	}
	asked = asked[:1]
	// A pay that bought nothing says the step it ended at, as KIFF's read gave it.
	answer = server.Pay{Proposal: "op-pay", Status: "refused_by_tool", Ended: "checkout_changed"}
	code, body = f.do("t1", "GET", path("payouts", rn.ID, "op-pay"), nil)
	f.want(200, code, body, "the run's pay, not bought")
	if body["status"] != "refused_by_tool" || body["ended"] != "checkout_changed" || len(body) != 4 {
		t.Fatalf("got %v", body)
	}
	asked = asked[:1]

	// Not the run's pay, not a pay, another agent's path, another tenant: the same 404, and KIFF isn't asked.
	for _, c := range []struct{ tenant, path string }{
		{"t1", path("payouts", rn.ID, "op-refund")},
		{"t1", path("payouts", rn.ID, "op-unknown")},
		{"t1", path("other", rn.ID, "op-pay")},
		{"t2", path("payouts", rn.ID, "op-pay")},
		{"t1", path("payouts", "no-such-run", "op-pay")},
	} {
		code, body := f.do(c.tenant, "GET", c.path, nil)
		f.want(404, code, body, c.tenant+" "+c.path)
	}
	if len(asked) != 1 {
		t.Fatalf("KIFF asked %v", asked)
	}

	// KIFF's 404 is the same 404; a failed read is an error, never a status.
	fail = server.ErrNoPay
	code, body = f.do("t1", "GET", path("payouts", rn.ID, "op-pay"), nil)
	f.want(404, code, body, "KIFF's 404")
	fail = errors.New("kiff: pay: 503 Service Unavailable")
	if code, body = f.do("t1", "GET", path("payouts", rn.ID, "op-pay"), nil); code < 500 {
		t.Fatalf("a failed read answered %d %v", code, body)
	}

	// With no reader, the route is a 404.
	f.server.Pays = nil
	code, body = f.do("t1", "GET", path("payouts", rn.ID, "op-pay"), nil)
	f.want(404, code, body, "no reader")
}
