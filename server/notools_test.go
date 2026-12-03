package server_test

import (
	"testing"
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
