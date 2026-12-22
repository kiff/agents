package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The check's answers as the harness reads them: ok with its version, a
// refusal to hand Coach, and anything else a failed step, never a confirm.
func TestTheChecksAnswersAreRead(t *testing.T) {
	for _, c := range []struct {
		body map[string]any
		ok   bool
		err  bool
	}{
		{map[string]any{"outcome": "ok", "version": "v3", "checked_on_read": false}, true, false},
		{map[string]any{"outcome": "ok", "checked_on_read": true}, false, true},
		{map[string]any{"outcome": "answered", "answer": "failed: no Card covers \"Read a charge\"", "code": "uncovered", "checked_on_read": true}, false, false},
		{map[string]any{"outcome": "answered", "answer": "approved", "checked_on_read": true}, false, true},
		// A tafs cloud that doesn't say checked_on_read: the harness won't guess.
		{map[string]any{"outcome": "ok", "version": "v3"}, false, true},
		{map[string]any{"outcome": "answered", "answer": "failed: no Card covers \"Read a charge\"", "code": "uncovered"}, false, true},
		{map[string]any{"outcome": "read_again", "code": "cards_unread"}, false, true},
		{map[string]any{"outcome": "sign"}, false, true},
		{map[string]any{}, false, true},
	} {
		got, err := checkedFrom(c.body)
		if (err != nil) != c.err || got.OK != c.ok {
			t.Errorf("%v: %+v, %v", c.body, got, err)
		}
		if !c.err && !c.ok && (got.Answer == "" || got.Code == "") {
			t.Errorf("%v: a refusal without its answer or code: %+v", c.body, got)
		}
	}
}

// The no-app check's answers as the harness reads them: as the grant's route
// reads them, but tafs cloud doesn't say checked_on_read there.
func TestTheNoAppChecksAnswersAreRead(t *testing.T) {
	for _, c := range []struct {
		body map[string]any
		ok   bool
		err  bool
	}{
		{map[string]any{"outcome": "ok", "version": "v3"}, true, false},
		{map[string]any{"outcome": "ok"}, false, true},
		{map[string]any{"outcome": "answered", "answer": "failed: this approval names a draft that isn't its card's own", "code": "other_draft"}, false, false},
		{map[string]any{"outcome": "answered", "answer": "already approved: the taf is set up with no app", "code": "already_approved"}, false, false},
		{map[string]any{"outcome": "answered", "answer": "approved"}, false, true},
		{map[string]any{"outcome": "read_again", "code": "out_of_date"}, false, true},
		{map[string]any{"outcome": "sign"}, false, true},
	} {
		got, err := outcomeFrom(c.body)
		if (err != nil) != c.err || got.OK != c.ok {
			t.Errorf("%v: %+v, %v", c.body, got, err)
		}
	}
}

// The check goes to tafs cloud for the grant, at the version read, with the owner's session, the phone's own signed
// read of its grants, and what the app can sign: the built set only for a grant whose digest the phone holds.
func TestADraftIsCheckedAsTheAppAsksIt(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var asked map[string]any
	var called, auth, proof string
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called, auth, proof = r.Method+" "+r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Planque-Device-Signature")
		asked = nil
		_ = json.NewDecoder(r.Body).Decode(&asked)
		_, _ = w.Write([]byte(`{"outcome":"ok","version":"v3","checked_on_read":true,"step":"cards"}`))
	}))
	defer cloud.Close()
	planque := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"grants":[{"id":"grt_1","status":"connected","digest":"d1","request":{"agent":"refunds-x"}},
			{"id":"grt_old","status":"connected","request":{"agent":"refunds-x"}}]}`))
	}))
	defer planque.Close()
	out := &redacting{w: &strings.Builder{}}
	tt := &test{out: out, cfg: config{cloud: cloud.URL, planque: planque.URL, session: "session", log: out}, hc: cloud.Client(),
		phone: testaccount.NewPhone(key, planque.URL, "tnt", planque.Client())}
	for grant, built := range map[string]bool{"grt_1": true, "grt_old": false} {
		c, err := tt.checkDraft(context.Background(), grant, "drf_1", "v3")
		if err != nil || !c.OK || c.Version != "v3" || !c.CheckedOnRead {
			t.Fatalf("%s: %+v %v", grant, c, err)
		}
		if called != "POST /v1/connect/grants/"+grant+"/check" || auth != "Bearer session" || !strings.Contains(proof, "v1=") {
			t.Errorf("%s: called %q, authorization %q, proof %q", grant, called, auth, proof)
		}
		if asked["draft"] != "drf_1" || asked["shown_draft"] != "v3" || len(asked) != 3 {
			t.Errorf("%s: asked %v", grant, asked)
		}
		can := fmt.Sprint(asked["can"])
		if !strings.Contains(can, "key_and_cards") || strings.Contains(can, "built_cards") != built {
			t.Errorf("%s: the app says it can sign %s, want the built set %v", grant, can, built)
		}
	}
}

// The setup agent's own grants are read with its key, and a refusal is an error, never an empty list.
func TestTheAskedGrantsAreReadWithTheSetupKey(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	status := 200
	planque := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer setup-key" || !strings.HasSuffix(r.URL.Path, "/asked-grants") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"grants":[{"id":"grt_1","status":"pending"}]}`))
	}))
	defer planque.Close()
	out := &redacting{w: &strings.Builder{}}
	tt := &test{out: out, cfg: config{planque: planque.URL, setupKey: "setup-key"}, hc: planque.Client(),
		phone: testaccount.NewPhone(key, planque.URL, "tnt", planque.Client())}
	phone := liveWeeklyPhone{t: tt}
	for grant, want := range map[string]bool{"grt_1": true, "grt_2": false} {
		if got, err := phone.Asked(context.Background(), grant); err != nil || got != want {
			t.Errorf("%s: asked %v %v, want %v", grant, got, err, want)
		}
	}
	status = http.StatusInternalServerError
	if _, err := phone.Asked(context.Background(), "grt_1"); err == nil {
		t.Error("a refused read said nothing was asked")
	}
}
