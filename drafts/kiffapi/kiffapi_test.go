package kiffapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/drafts/kiffapi/kiffapitest"
)

// KIFF's claim takes the secret as its bearer and nothing else; its 409 and
// 410 are the draft's state, not failures.
func TestClaim(t *testing.T) {
	status := http.StatusOK
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		if r.Method != "POST" || r.URL.Path != "/v1/agent-drafts/drf_1/claim" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.Write([]byte(`{"agent_id":"agt_r","key_id":"k1","plaintext":"kiff_key_new","card_ids":["c1"]}`))
		} else {
			w.Write([]byte(`{"error":"the draft is being confirmed, or was already confirmed, claimed or discarded"}`))
		}
	}))
	defer srv.Close()
	c := kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))
	got, err := c.Claim(context.Background(), "drf_1", "kiff_claim_x")
	if err != nil || got.Key != "kiff_key_new" || got.AgentID != "agt_r" || auth != "Bearer kiff_claim_x" {
		t.Fatalf("claim: %+v %v (auth %q)", got, err, auth)
	}
	status = http.StatusConflict
	if _, err := c.Claim(context.Background(), "drf_1", "kiff_claim_x"); !errors.Is(err, drafts.ErrNotClaimable) {
		t.Fatalf("409: %v", err)
	}
	status = http.StatusGone
	if _, err := c.Claim(context.Background(), "drf_1", "kiff_claim_x"); !errors.Is(err, drafts.ErrExpired) {
		t.Fatalf("410: %v", err)
	}
}

// A draft is taken back with Setup's own key: KIFF's 204, also for one sent again, is done; its 409 is a yes that came
// first, and its 404 a draft that isn't this agent's to take back.
func TestDiscard(t *testing.T) {
	status := http.StatusNoContent
	var asked, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, auth = r.Method+" "+r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(status)
		if status != http.StatusNoContent {
			w.Write([]byte(`{"error":"no draft of this agent's to take back"}`))
		}
	}))
	defer srv.Close()
	c := kiffapi.New(srv.URL, kiffapitest.Client(t, kiffapitest.Setup))
	if err := c.Discard(context.Background(), "kiff_key_setup", "drf_1"); err != nil || asked != "DELETE /v1/me/agent-drafts/drf_1" || auth != "Bearer kiff_key_setup" {
		t.Fatalf("204: %v (asked %q, auth %q)", err, asked, auth)
	}
	status = http.StatusConflict
	if err := c.Discard(context.Background(), "kiff_key_setup", "drf_1"); !errors.Is(err, drafts.ErrAnsweredFirst) {
		t.Fatalf("409: %v", err)
	}
	status = http.StatusNotFound
	if err := c.Discard(context.Background(), "kiff_key_setup", "drf_1"); !errors.Is(err, drafts.ErrNotWithdrawn) {
		t.Fatalf("404: %v", err)
	}
	status = http.StatusInternalServerError
	if err := c.Discard(context.Background(), "kiff_key_setup", "drf_1"); err == nil || errors.Is(err, drafts.ErrAnsweredFirst) || errors.Is(err, drafts.ErrNotWithdrawn) {
		t.Fatalf("500 read as a state: %v", err)
	}
}
