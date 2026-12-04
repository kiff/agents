package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/kiff/agents/server"
)

// Invariant: what a taf runs under is answered only to the service, only for the tenant's own agent, and only as KIFF read it
// Category: security
// Attack: a person's call, a caller other than tafs cloud's role, another tenant or an unknown agent reads a taf's Card terms; or a failed read reaches tafs
// cloud as "no Card", so an install is judged against nothing
// Refused: GET /agents/{id}/cards answers as=service only (400 otherwise), 404 to any role but tafs cloud's, the same
// 404 for another tenant's or an unknown agent without asking KIFF, an error for a failed read, and 404 with no reader
func TestInForceIsReadAsTheServiceForTheTenantsOwnAgent(t *testing.T) {
	f := newRunFixture(t)
	f.putAgent("t1", "replies")
	var asked []string
	answer := server.InForce{
		Cards: []server.InForceCard{{ID: "m1", Revision: 3, Grants: json.RawMessage(`[{"action":"gmail_send_ab12"}]`), Aggregates: json.RawMessage(`[]`), Limits: json.RawMessage(`[]`), OnExceed: "owner"}},
		Tools: []server.ListedTool{{Name: "gmail_send_ab12"}, {Name: "gmail_read_ab12", ReadOnly: true, VendorTool: "gmail_read"}},
	}
	var fail error
	role := tafsCloud
	f.server.KeyWriters = []string{tafsCloud}
	f.server.Auth = func(r *http.Request) (server.Caller, error) {
		if t := r.Header.Get("X-Test-Tenant"); t != "" {
			return server.Caller{Tenant: t, Role: role}, nil
		}
		return server.Caller{}, errors.New("no tenant header")
	}
	f.server.InForce = func(_ context.Context, tenant, agent string) (server.InForce, error) {
		asked = append(asked, tenant+"/"+agent)
		return answer, fail
	}

	code, body := f.do("t1", "GET", "/agents/replies/cards?as=service", nil)
	f.want(200, code, body, "the taf's Cards")
	got, _ := json.Marshal(body)
	want := `{"cards":[{"aggregates":[],"grants":[{"action":"gmail_send_ab12"}],"id":"m1","limits":[],"on_exceed":"owner","revision":3}],` +
		`"tools":[{"name":"gmail_send_ab12","read_only":false},{"name":"gmail_read_ab12","read_only":true,"vendor_tool":"gmail_read"}]}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if len(asked) != 1 || asked[0] != "t1/replies" {
		t.Fatalf("KIFF asked %v", asked)
	}

	// Not as the service: refused before anything is read.
	code, body = f.do("t1", "GET", "/agents/replies/cards", nil)
	f.want(400, code, body, "no as=service")
	code, body = f.do("t1", "GET", "/agents/replies/cards?requester=member:u1", nil)
	f.want(400, code, body, "a person")
	// Any role but tafs cloud's (a run's, another service's, none): 404,
	// and KIFF isn't asked.
	for _, r := range []string{"", "arn:aws:sts::000000000000:assumed-role/agents-run/"} {
		role = r
		code, body = f.do("t1", "GET", "/agents/replies/cards?as=service", nil)
		f.want(404, code, body, "role "+r)
	}
	role = tafsCloud
	// Another tenant's, or no such agent: 404, and KIFF isn't asked.
	code, body = f.do("t2", "GET", "/agents/replies/cards?as=service", nil)
	f.want(404, code, body, "another tenant")
	code, body = f.do("t1", "GET", "/agents/nobody/cards?as=service", nil)
	f.want(404, code, body, "no such agent")
	if len(asked) != 1 {
		t.Fatalf("KIFF asked %v", asked)
	}

	// A failed read is an error, never an empty list.
	fail = errors.New("kiff: cards: 503 Service Unavailable")
	if code, body = f.do("t1", "GET", "/agents/replies/cards?as=service", nil); code < 500 {
		t.Fatalf("a failed read answered %d %v", code, body)
	}

	f.server.InForce = nil
	code, body = f.do("t1", "GET", "/agents/replies/cards?as=service", nil)
	f.want(404, code, body, "no reader")
}
