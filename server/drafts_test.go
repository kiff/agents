package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/server"
)

// claims answers a claim by draft id, and records who asked.
type claims struct{ asked []string }

func (c *claims) Claim(_ context.Context, tenant, draft, ref string) (string, bool, error) {
	c.asked = append(c.asked, tenant+" "+draft+" "+ref)
	switch draft {
	case "drf_ok":
		return "agt_refunds", false, nil
	case "drf_new":
		return "agt_new", true, nil
	case "drf_wait":
		return "", false, drafts.ErrNotClaimable
	case "drf_other":
		return "", false, drafts.ErrOtherRef
	case "drf_taken":
		return "", false, drafts.ErrTaken
	case "drf_old":
		return "", false, drafts.ErrExpired
	}
	return "", false, drafts.ErrNotFound
}

// Agent answers a draft's agent by id, on t1 only, as the drafts Store keeps each tenant's own.
func (c *claims) Agent(_ context.Context, tenant, draft string) (string, bool, error) {
	if tenant == "t1" && draft == "drf_ok" {
		return "agt_refunds", false, nil
	}
	if tenant == "t1" && draft == "drf_done" {
		return "agt_refunds", true, nil
	}
	return "", false, drafts.ErrNotFound
}

// The read route answers a draft's agent on the caller's tenant only, and claims nothing.
func TestDraftReadRoute(t *testing.T) {
	c := &claims{}
	s := &server.Server{Drafts: c, Auth: func(r *http.Request) (server.Caller, error) {
		if t := r.Header.Get("X-Test-Tenant"); t != "" {
			return server.Caller{Tenant: t}, nil
		}
		return server.Caller{}, errors.New("unverified")
	}}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	get := func(tenant, draft string) (int, string) {
		req, _ := http.NewRequest("GET", srv.URL+"/drafts/"+draft, nil)
		if tenant != "" {
			req.Header.Set("X-Test-Tenant", tenant)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if st, body := get("t1", "drf_ok"); st != 200 || body != `{"agent_id":"agt_refunds","claimed":false}`+"\n" && body != `{"agent_id":"agt_refunds","claimed":false}` {
		t.Fatalf("ok: %d %q", st, body)
	}
	if st, body := get("t1", "drf_done"); st != 200 || !strings.Contains(body, `"claimed":true`) {
		t.Fatalf("claimed: %d %s", st, body)
	}
	// Another tenant's draft, or none: not found, never another's agent.
	for _, tc := range [][2]string{{"t2", "drf_ok"}, {"t1", "drf_none"}} {
		if st, _ := get(tc[0], tc[1]); st != 404 {
			t.Errorf("%v: %d, want 404", tc, st)
		}
	}
	if st, _ := get("", "drf_ok"); st != 401 {
		t.Errorf("unverified: %d, want 401", st)
	}
	if len(c.asked) != 0 {
		t.Errorf("a read claimed: %v", c.asked)
	}
}

// The claim route takes the tenant from the verified caller, never the
// body, and answers each state with what to do.
func TestClaimRoute(t *testing.T) {
	c := &claims{}
	s := &server.Server{Drafts: c, Auth: func(r *http.Request) (server.Caller, error) {
		if t := r.Header.Get("X-Test-Tenant"); t != "" {
			return server.Caller{Tenant: t}, nil
		}
		return server.Caller{}, errors.New("unverified")
	}}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	post := func(tenant, draft, body string) (int, string) {
		req, _ := http.NewRequest("POST", srv.URL+"/drafts/"+draft+"/claim", strings.NewReader(body))
		if tenant != "" {
			req.Header.Set("X-Test-Tenant", tenant)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if st, body := post("t1", "drf_ok", `{"key_ref":"kiff/taf-1"}`); st != 200 || !strings.Contains(body, `"agent_id":"agt_refunds"`) {
		t.Fatalf("ok: %d %s", st, body)
	}
	if c.asked[0] != "t1 drf_ok kiff/taf-1" {
		t.Fatalf("asked %v", c.asked)
	}
	// Whether it waits for its person's Start is said only when it does.
	if _, body := post("t1", "drf_ok", `{"key_ref":"kiff/taf-1"}`); strings.Contains(body, "waits_for_start") {
		t.Fatalf("a taf that doesn't wait: %s", body)
	}
	if st, body := post("t1", "drf_new", `{"key_ref":"kiff/taf-2"}`); st != 200 || !strings.Contains(body, `"waits_for_start":true`) {
		t.Fatalf("a taf that waits: %d %s", st, body)
	}
	// Each refusal has its own code, which the caller switches on, and words.
	for draft, want := range map[string]struct {
		status int
		code   string
	}{"drf_wait": {409, "draft_not_ready"}, "drf_other": {409, "draft_claimed"}, "drf_taken": {409, "key_ref_taken"}, "drf_old": {409, "draft_expired"}, "drf_none": {404, "not_found"}} {
		st, body := post("t1", draft, `{"key_ref":"kiff/taf-1"}`)
		var e map[string]string
		_ = json.Unmarshal([]byte(body), &e)
		if st != want.status || e["error"] != want.code || e["message"] == "" {
			t.Errorf("%s: %d %s, want %d with code %s and words", draft, st, body, want.status, want.code)
		}
	}
	n := len(c.asked)
	for _, tc := range []struct{ tenant, body string }{{"", `{"key_ref":"kiff/taf-1"}`}, {"t1", `{"key_ref":""}`}, {"t1", `{"key_ref":"x","tenant":"t2"}`}} {
		if st, _ := post(tc.tenant, "drf_ok", tc.body); st != 401 && st != 400 {
			t.Errorf("%q %s: %d", tc.tenant, tc.body, st)
		}
	}
	if len(c.asked) != n {
		t.Fatalf("a refused request reached the claim: %v", c.asked[n:])
	}
}

// Without drafts configured, the route isn't served.
func TestNoClaimRouteWithoutDrafts(t *testing.T) {
	s := &server.Server{Auth: func(*http.Request) (server.Caller, error) { return server.Caller{Tenant: "t1"}, nil }}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/drafts/drf_ok/claim", "application/json", strings.NewReader(`{"key_ref":"k"}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 404 && resp.StatusCode != 405 {
		t.Fatalf("served without drafts: %d", resp.StatusCode)
	}
}

// lister lists t1's unclaimed drafts, as the drafts Store keeps each tenant's own.
type lister struct{ claims }

func (l *lister) Unclaimed(_ context.Context, tenant string) ([]drafts.Unclaimed, error) {
	if tenant != "t1" {
		return nil, nil
	}
	return []drafts.Unclaimed{
		{ID: "drf_0", AgentID: "agt_summary", Label: "Day summary", Requester: &drafts.Requester{Kind: "member", ID: "user_owner"}},
		{ID: "drf_1", AgentID: "agt_old"},
	}, nil
}

// The list route answers the caller's own unclaimed drafts, with no secret,
// for claimed=false only; without a store that lists, none (404).
func TestDraftListRoute(t *testing.T) {
	auth := func(r *http.Request) (server.Caller, error) {
		if t := r.Header.Get("X-Test-Tenant"); t != "" {
			return server.Caller{Tenant: t}, nil
		}
		return server.Caller{}, errors.New("unverified")
	}
	get := func(srv *httptest.Server, tenant, query string) (int, string) {
		req, _ := http.NewRequest("GET", srv.URL+"/drafts"+query, nil)
		if tenant != "" {
			req.Header.Set("X-Test-Tenant", tenant)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	srv := httptest.NewServer((&server.Server{Drafts: &lister{}, Auth: auth}).Handler())
	defer srv.Close()
	want := `{"drafts":[{"draft_id":"drf_0","agent_id":"agt_summary","name":"Day summary","requester":{"kind":"member","id":"user_owner"}},{"draft_id":"drf_1","agent_id":"agt_old"}]}`
	if st, body := get(srv, "t1", "?claimed=false"); st != 200 || body != want {
		t.Fatalf("t1: %d %s", st, body)
	}
	if st, body := get(srv, "t2", "?claimed=false"); st != 200 || body != `{"drafts":[]}` {
		t.Fatalf("t2: %d %s", st, body)
	}
	for _, q := range []string{"", "?claimed=true", "?claimed=no"} {
		if st, _ := get(srv, "t1", q); st != 400 {
			t.Errorf("%q: %d, want 400", q, st)
		}
	}
	if st, _ := get(srv, "", "?claimed=false"); st != 401 {
		t.Errorf("unverified: %d, want 401", st)
	}
	plain := httptest.NewServer((&server.Server{Drafts: &claims{}, Auth: auth}).Handler())
	defer plain.Close()
	if st, _ := get(plain, "t1", "?claimed=false"); st != 404 {
		t.Errorf("a store that can't list: %d, want 404", st)
	}
}
