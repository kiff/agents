package server_test

import (
	"testing"

	"github.com/kiff/agents/session"
)

// Invariant: no_tools is only a service turn in an existing session, and only a flag
// Category: money
// Attack: a person's message, a new session, a page or a limit rides on no_tools to change what a run may do, or a list
// in its place hands the turn one tool
// Refused: no_tools needs a session_id and an input, as=service, and no aside, attachments, only or chat; anything but
// true or false is refused, and nothing starts
func TestNoToolsIsOnlyAServiceTurnInAnExistingSession(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	f.session("t1", "s-pay", "payouts")
	ana := map[string]any{"kind": "member", "id": "ana"}
	for name, c := range map[string]struct {
		query string
		body  map[string]any
	}{
		"no session":       {"?as=service", map[string]any{"input": "done", "no_tools": true}},
		"no input":         {"?as=service", map[string]any{"input": "", "no_tools": true, "session_id": "s-pay"}},
		"a person's":       {"", map[string]any{"input": "done", "no_tools": true, "session_id": "s-pay", "requester": ana}},
		"with a page":      {"?as=service", map[string]any{"input": "done", "no_tools": true, "session_id": "s-pay", "aside": "a page", "aside_tools": []string{}}},
		"with a limit":     {"?as=service", map[string]any{"input": "done", "no_tools": true, "only": map[string]any{"tools": []string{"x"}}}},
		"a list, not true": {"?as=service", map[string]any{"input": "done", "no_tools": []string{"browse_pay"}, "session_id": "s-pay"}},
		"live chat":        {"?as=service", map[string]any{"input": "done", "no_tools": true, "chat": "live"}},
	} {
		c.body["background"] = true
		code, out := f.do("t1", "POST", "/agents/payouts/runs"+c.query, c.body)
		f.want(400, code, out, name)
	}
	code, out := f.do("t1", "POST", "/agents/payouts/runs?as=service", map[string]any{"input": "KIFF's word on the payment: done.", "no_tools": true, "session_id": "s-pay", "background": true})
	f.want(202, code, out, "a service turn in an existing session")
}

// Invariant: the service says a turn in a person's chat only offered no tool
// Category: money
// Attack: the service continues a person's chat with a turn that has tools, acting there on what the person never sent
// Refused: a service turn in a session a person owns is not found, unless it is no_tools; another agent's session
// is not found either way
func TestNoToolsMaySayALineInAPersonsChatAndNothingElse(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	f.putAgent("t1", "other")
	if err := f.store.Create(ctx, session.Session{ID: "s-ana", Tenant: "t1", Agent: "payouts", Kind: session.KindChat, Started: now, Updated: now, Owner: "member:ana"}); err != nil {
		t.Fatal(err)
	}
	code, out := f.do("t1", "POST", "/agents/payouts/runs?as=service", map[string]any{"input": "Buy it again.", "session_id": "s-ana", "background": true})
	f.want(404, code, out, "a service turn with tools in a person's chat")
	code, out = f.do("t1", "POST", "/agents/other/runs?as=service", map[string]any{"input": "done", "no_tools": true, "session_id": "s-ana", "background": true})
	f.want(404, code, out, "another agent's chat")
	code, out = f.do("t1", "POST", "/agents/payouts/runs?as=service", map[string]any{"input": "KIFF's word on the payment: done.", "no_tools": true, "session_id": "s-ana", "background": true})
	f.want(202, code, out, "a line in the person's chat, offered no tool")
	st := f.runner.starts[len(f.runner.starts)-1]
	if !st.NoTools || st.Session != "s-ana" || st.Requester.Key() != "" {
		t.Fatalf("the turn: no_tools %v, session %q, requester %q; want true, s-ana, the service", st.NoTools, st.Session, st.Requester.Key())
	}
}
