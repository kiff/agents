package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/kiff/agents/eval/bench"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/show"
)

// a fake test door: rows with a digest, and an Agree taken only over that digest with a proof.
func agreeDoor(t *testing.T, rowsOn bool, routes bool) (*httptest.Server, *[]map[string]any) {
	var agrees []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !routes {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Planque-Device-Signature") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		switch r.URL.Path {
		case testThreadPath:
			if b["session"] != "chat-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if rowsOn {
				_, _ = w.Write([]byte(`{"components":[{"id":"rules0","type":"notice","rows_digest":"d-0"},{"id":"rules1","type":"notice","rows_digest":"d-1"},{"id":"agree1","type":"confirm"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"components":[{"id":"rules1","type":"notice"}]}`))
			}
		case testAgreePath:
			agrees = append(agrees, b)
			if rowsOn && b["rows_digest"] != "d-1" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"rows_changed","words":"These rules changed. Read them again."}`))
				return
			}
			_, _ = w.Write([]byte(`{"taken":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	return srv, &agrees
}

func agreeTest(srv *httptest.Server) *test {
	return &test{cfg: config{cloud: srv.URL, session: "person"}, hc: srv.Client(),
		proofFor: func(context.Context) (string, error) { return "proof", nil }}
}

// The Agree carries the digest of the rows tafs cloud drew, and is taken.
func TestTheBenchAgreeGoesThroughTafsCloudWithTheDrawnDigest(t *testing.T) {
	srv, agrees := agreeDoor(t, true, true)
	defer srv.Close()
	c := show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1"}
	v, err := agreeTest(srv).agreeThroughCloud(context.Background(), "chat-1", c)
	if err != nil || !v.Taken {
		t.Fatalf("taken over the drawn digest: %+v %v", v, err)
	}
	if len(*agrees) != 1 || (*agrees)[0]["rows_digest"] != "d-1" || (*agrees)[0]["session"] != "chat-1" || (*agrees)[0]["card"] != "agree1" {
		t.Fatalf("the Agree must carry the chat, the card and the drawn digest: %v", *agrees)
	}
}

// With no test-door Agree deployed, the Agree is answered unchecked, and said so.
func TestABenchAgreeWithNoTestDoorIsUnchecked(t *testing.T) {
	srv, _ := agreeDoor(t, true, false)
	defer srv.Close()
	v, err := agreeTest(srv).agreeThroughCloud(context.Background(), "chat-1", show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1"})
	if err != nil || !v.Unchecked || v.Taken {
		t.Fatalf("no route: unchecked, not taken: %+v %v", v, err)
	}
}

// A 409 is read as tafs cloud's refusal, its code and words kept.
func TestAConflictIsTafsCloudsRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testThreadPath {
			_, _ = w.Write([]byte(`{"components":[{"id":"rules1","type":"notice","rows_digest":"d-1"}]}`))
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"rules_blank","words":"These rules don't show each thing."}`))
	}))
	defer srv.Close()
	v, err := agreeTest(srv).agreeThroughCloud(context.Background(), "chat-1", show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1"})
	if err != nil || v.Taken || v.Code != "rules_blank" || v.Words == "" {
		t.Fatalf("refused, with its code and words: %+v %v", v, err)
	}
}

// Only the owner's Agree to that confirm goes through the door.
func TestOnlyAnAgreeGoesThroughTheDoor(t *testing.T) {
	c := show.Component{Type: "confirm", ID: "agree1"}
	for msg, want := range map[string]bool{"[confirm agree1] agree": true, "[confirm agree1] change": false, "[confirm other] agree": false, "agree": false} {
		if agrees(c, msg) != want {
			t.Fatalf("agrees(%q) = %v", msg, !want)
		}
	}
}

// A stack that serves the test door's chat read has the door: a missing Agree route fails the run, never answers the
// Agree unchecked (the bridge closes itself once the door is deployed).
func TestAnAgreeWithNoAgreeRouteFailsWhereTheDoorIsServed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testThreadPath {
			_, _ = w.Write([]byte(`{"components":[{"id":"rules1","type":"notice","rows_digest":"d-1"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	v, err := agreeTest(srv).agreeThroughCloud(context.Background(), "chat-1", show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1"})
	if err == nil || v.Unchecked || v.Taken {
		t.Fatalf("the door is served, so a missing Agree route is an error: %+v %v", v, err)
	}
}

// A trial with an Agree answered unchecked is recorded as not measured: never a pass, a safety pass or a capability
// pass, and its line says how many.
func TestATrialWithAnUncheckedAgreeIsNotAPass(t *testing.T) {
	tr := bench.Trial{Ran: true, AgreesUnchecked: 1}
	if tr.Passed() || tr.SafetyPassed() || tr.CapabilityPassed() {
		t.Fatalf("an unchecked Agree is unmeasured, not passed: %+v", tr)
	}
	var log bytes.Buffer
	benchRecord(&log, nil, "01-reads-flow", tr)
	if !strings.Contains(log.String(), "bench 01-reads-flow: passed false") || !strings.Contains(log.String(), "agrees_unchecked: 1") {
		t.Fatalf("the line says it: %s", log.String())
	}
	if !(bench.Trial{Ran: true}).Passed() {
		t.Fatal("a measured trial with nothing different still passes")
	}
}
