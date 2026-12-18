package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A version's trial asks tafs cloud's Try checks first, with the test
// person's session, as the owner's app does: tafs cloud's yes lets it run, its
// 409 stops the stage naming tafs cloud's code, and a route that doesn't
// answer stops it too, never a trial tafs cloud didn't check.
func TestATrialAsksTafsCloudsTryFirst(t *testing.T) {
	var asked []map[string]any
	answer := func(w http.ResponseWriter) {}
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/test/try" || r.Header.Get("Authorization") != "Bearer person-session" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		answer(w)
	}))
	defer cloud.Close()
	tt := &test{tenant: "t1", hc: cloud.Client(), cfg: config{log: io.Discard, cloud: cloud.URL, session: "person-session"}}
	ctx := context.Background()

	answer = func(w http.ResponseWriter) { _ = json.NewEncoder(w).Encode(map[string]any{"draft": "d_1"}) }
	if err := tt.tryChecked(ctx, "taf_1", 2, "d_1"); err != nil {
		t.Fatalf("tafs cloud's yes: %v", err)
	}
	if len(asked) != 1 || asked[0]["taf"] != "taf_1" || asked[0]["n"] != float64(2) || asked[0]["draft"] != "d_1" {
		t.Fatalf("asked tafs cloud: %v", asked)
	}

	answer = func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "money_write_closed", "message": "the version closes a money write the live Card opens"})
	}
	err := tt.tryChecked(ctx, "taf_1", 2, "d_1")
	if err == nil || !strings.Contains(err.Error(), "refused version 2 (money_write_closed)") || !strings.Contains(err.Error(), "closes a money write") {
		t.Fatalf("tafs cloud's 409: %v", err)
	}

	answer = func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) }
	if err := tt.tryChecked(ctx, "taf_1", 2, "d_1"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("not a test account: %v", err)
	}
	tt.cfg.session = "someone-else"
	if err := tt.tryChecked(ctx, "taf_1", 2, "d_1"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("the route not answering: %v", err)
	}
}
