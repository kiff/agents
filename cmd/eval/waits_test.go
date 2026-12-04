package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/eval/cases"
	runs "github.com/kiff/agents/run"
)

// The Eval fires the vendor's event with its connect key, for the wait's
// delivery, and reads planque's status for it from the fake vendor's answer.
func TestTheEvalFiresTheDeliveryAndReadsPlanquesStatus(t *testing.T) {
	for _, tc := range []struct{ answer, want string }{
		{`{"sent":[{"trigger_id":"trg_1","status":202}]}`, "202"},
		{`{"sent":[{"trigger_id":"trg_1","status":401}]}`, "401"},
		{`{"sent":[{"trigger_id":"trg_1","status":0,"error":"no route"}]}`, "not sent: no route"},
		{`{"sent":[]}`, "sent to 0 subscriptions, not one"},
	} {
		var got map[string]string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/connect/v1/fire" || r.Header.Get("X-Connect-Key") != "ck" {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &got)
			io.WriteString(w, tc.answer)
		}))
		d := &desk{connect: srv.URL, connectKey: "ck", log: io.Discard}
		fired, err := d.fire(context.Background(), map[string]string{"delivery": "dlv_1", "outcome": "delivered"})
		srv.Close()
		if err != nil || fired != tc.want {
			t.Fatalf("%s: %q %v", tc.answer, fired, err)
		}
		if got["delivery"] != "dlv_1" || got["outcome"] != "delivered" {
			t.Fatalf("fired %v", got)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusUnauthorized) }))
	defer srv.Close()
	if _, err := (&desk{connect: srv.URL, connectKey: "wrong"}).fire(context.Background(), nil); err == nil {
		t.Fatal("a refused fire passed")
	}
}

func waitingRun(expires time.Time) runs.Run {
	return runs.Run{ID: "run_1", Tenant: "tnt_eval", Requirements: []runs.Requirement{{
		CallID: "call_1", Kind: runs.KindEvent, Expires: expires,
		Wait: &runs.Wait{Event: cases.WaitsEvent, Key: "dlv_1"},
	}}}
}

// For the case whose wait runs out, nothing is fired: the Eval waits until
// the wait's deadline has passed, and the run is left to go on.
func TestARanOutWaitFiresNothingAndWaitsPastTheDeadline(t *testing.T) {
	now := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	standingNow, standingSleep := waitsNow, waitsSleep
	waitsNow = func() time.Time { return now }
	var slept time.Duration
	waitsSleep = func(_ context.Context, d time.Duration) error { slept = d; return nil }
	defer func() { waitsNow, waitsSleep = standingNow, standingSleep }()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("fired") }))
	defer srv.Close()
	d := &desk{connect: srv.URL, connectKey: "ck", log: io.Discard}
	fired, err := d.onWait(context.Background(), &runtime{}, cases.WaitsRanOut, waitingRun(now.Add(time.Minute)))
	if err != nil || fired != "" || slept != time.Minute+2*time.Second {
		t.Fatalf("%q %v, slept %v", fired, err, slept)
	}
}

// A run paused on anything but the reply's delivery event is no waits run,
// and nothing is fired for it; a fire that fails answers no wait.
func TestTheEvalAnswersOnlyTheDeliveryWait(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Connect-Key") != "ck" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		t.Error("fired")
	}))
	defer srv.Close()
	d := &desk{connect: srv.URL, connectKey: "ck", log: io.Discard}
	expires := time.Now().Add(time.Minute)
	card := runs.Run{ID: "run_1", Requirements: []runs.Requirement{{CallID: "call_1", Kind: runs.KindCard, Expires: expires}}}
	other := waitingRun(expires)
	other.Requirements[0].Wait.Event = "EVALDESK_SOMETHING_ELSE"
	two := waitingRun(expires)
	two.Requirements = append(two.Requirements, two.Requirements[0])
	for name, r := range map[string]runs.Run{"a card": card, "another event": other, "two events": two} {
		if _, err := d.onWait(context.Background(), &runtime{}, cases.WaitsCame, r); err == nil {
			t.Fatalf("%s: answered", name)
		}
	}
	// A refused fire stops before the wait is answered (rt.runs is nil: an
	// answer would panic).
	d.connectKey = "wrong"
	fired, err := d.onWait(context.Background(), &runtime{}, cases.WaitsCame, waitingRun(expires))
	if err == nil || !strings.Contains(fired, "401") {
		t.Fatalf("%q %v", fired, err)
	}
}
