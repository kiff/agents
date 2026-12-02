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
		err := CheckSetupKey(context.Background(), srv.URL, "k", "t1", srv.Client())
		srv.Close()
		if c.ok != (err == nil) || err != nil && !strings.Contains(err.Error(), "expected red until Setup's key is minted again") {
			t.Errorf("%s %v: %v", c.agent, c.roles, err)
		}
	}
}
