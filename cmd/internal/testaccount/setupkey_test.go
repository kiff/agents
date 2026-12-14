package testaccount

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Setup's key passes only as agent setup with Setup's role; the old key under another id, or a taf's role, says the
// run is expected red and how to mint the key again.
func TestCheckSetupKey(t *testing.T) {
	for _, c := range []struct {
		agent string
		roles []string
		ok    bool
	}{
		{"setup", []string{"setup_reader"}, true},
		{"e2e-setup", []string{"gateway_agent"}, false},
		{"e2e-setup", nil, false},
		{"setup", []string{"gateway_agent"}, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/me" || r.Header.Get("Authorization") != "Bearer k" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"agent_id": c.agent, "roles": c.roles})
		}))
		err := CheckSetupKey(context.Background(), srv.URL, "k", "t1", nil, srv.Client())
		srv.Close()
		if c.ok != (err == nil) || err != nil && !strings.Contains(err.Error(), "expected red until Setup's key is minted again") {
			t.Errorf("%s %v: %v", c.agent, c.roles, err)
		}
	}
}

// Where the account's agent setup stands, from the phone's session: no agent, one with no Cards, or one KIFF would
// refuse a draft for because it holds Cards (as its own holder or one of several). A key that isn't Setup's says it.
func TestSetupStanding(t *testing.T) {
	for _, c := range []struct {
		agents, mandates string
		want             string
		refused          bool
	}{
		{`[{"id":"e2e-setup"}]`, `[]`, `has no agent "setup"`, false},
		{`[{"id":"setup"}]`, `[{"subject":"rae"}]`, `holds no Cards`, false},
		{`[{"id":"setup"}]`, `[{"subject":"setup"},{"subject":"x","subjects":["x","setup"]},{"subject":"rae"}]`, `holds 2 Cards ((no id), not in force; (no id), not in force): KIFF refuses`, true},
		{`[{"id":"setup"}]`, `[{"id":"setup-reads-grt_9f3e","subject":"setup","revoked_at":"2026-12-13T15:00:00Z"},{"id":"setup-reads-ab","subject":"setup","active":true}]`,
			`holds 2 Cards (setup-reads-…9f3e, revoked 2026-12-13T15:00:00Z; setup-reads-ab, in force): KIFF refuses a draft with no tools for it (409), revoked Cards counted too`, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/me":
				_, _ = w.Write([]byte(`{"agent_id":"e2e-setup","roles":["gateway_agent"]}`))
			case "/v1/me/agents":
				_, _ = w.Write([]byte(`{"agents":` + c.agents + `}`))
			case "/v1/me/mandates":
				_, _ = w.Write([]byte(`{"mandates":` + c.mandates + `}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		phone := &Client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}
		if got, refused := SetupStanding(context.Background(), phone); !strings.Contains(got, c.want) || refused != c.refused {
			t.Errorf("%s %s: %q refused %v, want %q refused %v", c.agents, c.mandates, got, refused, c.want, c.refused)
		}
		err := CheckSetupKey(context.Background(), srv.URL, "k", "t1", phone, srv.Client())
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("the key check doesn't say where setup stands: %v", err)
		}
	}
}
