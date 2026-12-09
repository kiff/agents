package server_test

import (
	"strings"
	"testing"

	"github.com/kiff/agents/server"
)

// The person's words as tafs cloud masked them (said) reach the run only on a member's message: a door's
// message, a manager's or the service's starts as before, with no said. Past MaxSaid, nothing starts.
func TestOnlyAMembersMessageCarriesSaid(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	for name, c := range map[string]struct {
		requester map[string]any
		want      string
	}{
		"a member's message":  {map[string]any{"kind": "member", "id": "ana"}, "find [masked]"},
		"a door's message":    {map[string]any{"kind": "door", "id": "d1"}, ""},
		"a manager's message": {map[string]any{"kind": "manager", "id": "ana"}, ""},
		"the service's":       {nil, ""},
	} {
		body := map[string]any{"input": "find 482193", "said": "find [masked]", "background": true}
		if c.requester != nil {
			body["requester"] = c.requester
		}
		code, out := f.do("t1", "POST", "/agents/payouts/runs", body)
		f.want(202, code, out, name)
		f.runner.mu.Lock()
		got := f.runner.starts[len(f.runner.starts)-1].Said
		f.runner.mu.Unlock()
		if got != c.want {
			t.Fatalf("%s: said %q, want %q", name, got, c.want)
		}
	}
	code, out := f.do("t1", "POST", "/agents/payouts/runs", map[string]any{"input": "hi", "said": strings.Repeat("x", server.MaxSaid+1),
		"background": true, "requester": map[string]any{"kind": "member", "id": "ana"}})
	f.want(400, code, out, "said past the bound")
}
