package kiff_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/kiff"
)

// Invariant: a taf's pay is read from KIFF with the agent's own key, as KIFF's case says it, and nothing else
// Category: money
// Attack: a read that guesses (a 404 or a 500 taken as sending, a body for another call, money on a pay not done)
// tells the owner a payment went through, or leaks the key in an error
// Refused: ReadPay answers only a 200 for that proposal with KIFF's values, ErrNoPay for a 404, and an error with
// the key scrubbed otherwise
func TestReadPayReadsOnlyKIFFsAnswerForThatPay(t *testing.T) {
	const key = "kiff_sk_live_secretsecret"
	var status int
	var body, path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	read := func(s int, b string) (kiff.Pay, error) {
		status, body = s, b
		return kiff.ReadPay(context.Background(), srv.Client(), srv.URL+"/", key, "op-1")
	}

	p, err := read(200, `{"proposal":"op-1","status":"done","asked":false,"money":"captured"}`)
	if err != nil || p != (kiff.Pay{Proposal: "op-1", Status: "done", Money: "captured"}) {
		t.Fatalf("got %+v, %v", p, err)
	}
	if path != "/v1/me/pays/op-1" || auth != "Bearer "+key {
		t.Fatalf("asked %s with %q", path, auth)
	}
	for _, ok := range []string{
		`{"proposal":"op-1","status":"sending","asked":false}`,
		`{"proposal":"op-1","status":"unknown","asked":true}`,
		`{"proposal":"op-1","status":"refused_by_tool","asked":false}`,
		`{"proposal":"op-1","status":"done","asked":false,"money":"authorized"}`,
		`{"proposal":"op-1","status":"done","asked":false}`,
		`{"proposal":"op-1","status":"done","asked":false,"money":"differs"}`,
	} {
		if _, err := read(200, ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if _, err := read(404, `{"error":"no such pay"}`); !errors.Is(err, kiff.ErrNoPay) {
		t.Fatalf("a 404 reads %v", err)
	}
	for _, c := range []struct {
		status int
		body   string
	}{
		{500, "boom " + key},
		{401, ""},
		{200, `{"proposal":"op-2","status":"done","asked":false}`},
		{200, `{"proposal":"op-1","status":"bought","asked":false}`},
		{200, `{"proposal":"op-1","status":"done","asked":false,"money":"refunded"}`},
		{200, `{"proposal":"op-1","status":"sending","asked":false,"money":"captured"}`},
		{200, `not json`},
	} {
		p, err := read(c.status, c.body)
		if err == nil || errors.Is(err, kiff.ErrNoPay) || p != (kiff.Pay{}) {
			t.Errorf("%d %s: got %+v, %v", c.status, c.body, p, err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%d: the key is in the error: %v", c.status, err)
		}
	}
}

// Invariant: why a pay bought nothing reaches the runtime only as a step on the list, and only on a refused pay
// Category: injection
// Attack: KIFF's answer (or whatever answers as KIFF) carries page text, a long string, a newline or a step on a pay
// that wasn't refused, to have it said to the owner
// Refused: ReadPay keeps a listed step on refused_by_tool and drops anything else to "", with the pay's status as KIFF gave it
func TestReadPayKeepsOnlyAListedStepOnARefusedPay(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(srv.Close)
	for _, c := range []struct{ body, status, ended string }{
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false,"ended":"checkout_changed"}`, "refused_by_tool", "checkout_changed"},
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false,"ended":"card_unread"}`, "refused_by_tool", "card_unread"},
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false}`, "refused_by_tool", ""},
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false,"ended":"Declined: 4242 4242 4242 4242"}`, "refused_by_tool", ""},
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false,"ended":"fill\n"}`, "refused_by_tool", ""},
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false,"ended":"` + strings.Repeat("a", 10<<10) + `"}`, "refused_by_tool", ""},
		{`{"proposal":"op-1","status":"refused_by_tool","asked":false,"ended":"issuer_check"}`, "refused_by_tool", ""},
		{`{"proposal":"op-1","status":"done","asked":false,"money":"captured","ended":"checkout_changed"}`, "done", ""},
		{`{"proposal":"op-1","status":"unknown","asked":true,"ended":"fill"}`, "unknown", ""},
		{`{"proposal":"op-1","status":"sending","asked":false,"ended":"fill"}`, "sending", ""},
	} {
		body = c.body
		p, err := kiff.ReadPay(context.Background(), srv.Client(), srv.URL, "kiff_sk_test", "op-1")
		if err != nil || p.Status != c.status || p.Ended != c.ended {
			t.Errorf("%.80s: got %+v, %v", c.body, p, err)
		}
	}
	if len(kiff.PayEnded) != 27 {
		t.Fatalf("the list has %d steps, KIFF's has 27", len(kiff.PayEnded))
	}
}
