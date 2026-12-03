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
