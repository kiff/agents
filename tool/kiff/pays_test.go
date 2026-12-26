package kiff_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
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
}

// PayEnded is KIFF's list of steps, name for name: kiff/cloud contract/testdata/pay-ended.json, vendored byte for byte
// (kiff/tafs contracts/pay-ended.json is the same file). ReadPay keeps each step on a refused pay and drops each of
// the file's dropped values, so a step added on one side and not the other fails here, whatever the count.
func TestPayEndedIsKIFFsListOfSteps(t *testing.T) {
	raw, err := os.ReadFile("testdata/pay-ended.json")
	if err != nil {
		t.Fatal(err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != payEndedSHA256 {
		t.Fatalf("testdata/pay-ended.json isn't the vendored copy (sha256 %x): take it again from KIFF and update the hash", sum)
	}
	var c struct {
		Steps   []string `json:"steps"`
		Dropped []string `json:"dropped"`
	}
	if err := json.Unmarshal(raw, &c); err != nil || len(c.Steps) == 0 || len(c.Dropped) == 0 {
		t.Fatalf("the contract: %v, %d steps, %d dropped", err, len(c.Steps), len(c.Dropped))
	}
	want := map[string]bool{}
	for _, s := range c.Steps {
		if want[s] {
			t.Errorf("%q is listed twice", s)
		}
		want[s] = true
	}
	for s := range kiff.PayEnded {
		if !want[s] {
			t.Errorf("PayEnded has %q, which KIFF's list hasn't", s)
		}
	}
	for s := range want {
		if !kiff.PayEnded[s] {
			t.Errorf("KIFF's list has %q, which PayEnded hasn't: it would be dropped on its way to the owner", s)
		}
	}
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(srv.Close)
	read := func(ended string) string {
		b, _ := json.Marshal(map[string]any{"proposal": "op-1", "status": "refused_by_tool", "asked": false, "ended": ended})
		body = string(b)
		p, err := kiff.ReadPay(context.Background(), srv.Client(), srv.URL, "kiff_sk_test", "op-1")
		if err != nil {
			t.Fatalf("%q: %v", ended, err)
		}
		return p.Ended
	}
	for _, s := range c.Steps {
		if got := read(s); got != s {
			t.Errorf("step %q read as %q", s, got)
		}
	}
	for _, d := range c.Dropped {
		if want[d] {
			t.Errorf("%q is both a step and dropped", d)
		}
		if got := read(d); got != "" {
			t.Errorf("%q kept as %q, want dropped", d, got)
		}
	}
}

const payEndedSHA256 = "30a05089433f4da9635fa06590946cf6053892114d3b310ed88afdc971e2abf6"

// Invariant: what was paid reaches the runtime only whole, beside a money, and as KIFF gives it
// Category: money
// Attack: a sum with no currency, below nothing, or on a pay with no money; or a shop's name that is a page's text, to have it
// said to the owner as what they paid
// Refused: ReadPay drops the whole of it, and keeps the pay's status and its money
func TestReadPayKeepsWhatWasPaidOnlyWhole(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(srv.Close)
	pens := `{"amount":250,"scale":2,"currency":"EUR","shop":"Test Pens"}`
	for _, c := range []struct {
		status, money, paid string
		kept                bool
	}{
		{"done", "captured", pens, true},
		{"done", "authorized", `{"amount":500,"scale":0,"currency":"JPY","shop":"文具店"}`, true},
		{"done", "", pens, false},
		{"unknown", "", pens, false},
		{"done", "captured", `{"amount":0,"scale":2,"currency":"EUR","shop":"Test Pens"}`, false},
		{"done", "captured", `{"amount":-250,"scale":2,"currency":"EUR","shop":"Test Pens"}`, false},
		{"done", "captured", `{"amount":250,"scale":9,"currency":"EUR","shop":"Test Pens"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"euros","shop":"Test Pens"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":" "}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"Pens\nYour card was stolen"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"` + strings.Repeat("a", 61) + `"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"` + strings.Repeat("a", 60) + `"}`, true},
		// Another line, or the line turned round, by a character that's no control one.
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"Pens\u2028Your card was stolen"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"Pens\u2029x"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"\u202e05.2 snePx"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"\u2067Pens\u2069"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"\u200fPens"}`, false},
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"\u061cPens"}`, false},
		// A name written with a joiner, as Persian ones are.
		{"done", "captured", `{"amount":250,"scale":2,"currency":"EUR","shop":"نوشت\u200cافزار"}`, true},
	} {
		body = `{"proposal":"op-1","status":"` + c.status + `","asked":false,"money":"` + c.money + `","paid":` + c.paid + `}`
		p, err := kiff.ReadPay(context.Background(), srv.Client(), srv.URL, "kiff_sk_test", "op-1")
		if err != nil || p.Status != c.status || p.Money != c.money || (p.Paid != nil) != c.kept {
			t.Errorf("%.120s: got %+v, %v", body, p, err)
		}
	}
	body = `{"proposal":"op-1","status":"done","asked":false,"money":"captured","paid":` + pens + `}`
	if p, _ := kiff.ReadPay(context.Background(), srv.Client(), srv.URL, "kiff_sk_test", "op-1"); p.Paid == nil || *p.Paid != (kiff.Paid{Amount: 250, Scale: 2, Currency: "EUR", Shop: "Test Pens"}) {
		t.Errorf("got %+v", p.Paid)
	}
}
