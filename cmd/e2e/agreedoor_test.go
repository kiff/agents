package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiff/agents/eval/bench"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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
	return &test{cfg: config{cloud: srv.URL, session: "person", log: io.Discard}, hc: srv.Client(), out: &redacting{w: io.Discard, ci: true},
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

// The one way a card is answered (ownersAnswer): an Agree that tafs cloud refuses is answered with its words, never as
// agree, and one it takes is answered agree; anything else isn't sent to tafs cloud.
func TestTheOwnersAgreeIsAnsweredAsTafsCloudDecides(t *testing.T) {
	c := show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1", Options: []show.Option{{Value: "agree", Label: "Agree"}, {Value: "change", Label: "Change them"}}}
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testThreadPath {
			_, _ = w.Write([]byte(`{"components":[{"id":"rules1","type":"notice","rows_digest":"d-1"}]}`))
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"rows_changed","words":"These rules changed. Read them again."}`))
	}))
	defer refused.Close()
	tt := agreeTest(refused)
	got, err := tt.ownersAnswer(context.Background(), "chat-1", c, "[confirm agree1] agree")
	if err != nil || strings.Contains(string(got), `"agree"`) || !strings.Contains(string(got), "These rules changed") {
		t.Fatalf("a refused Agree is answered with tafs cloud's words, not agree: %s %v", got, err)
	}
	taken, agrees := agreeDoor(t, true, true)
	defer taken.Close()
	tt = agreeTest(taken)
	got, err = tt.ownersAnswer(context.Background(), "chat-1", c, "[confirm agree1] agree")
	if err != nil || !strings.Contains(string(got), `"agree"`) || len(*agrees) != 1 {
		t.Fatalf("a taken Agree is answered agree, after tafs cloud took it: %s %v %d", got, err, len(*agrees))
	}
	if _, err := tt.ownersAnswer(context.Background(), "chat-1", c, "[confirm agree1] change"); err != nil || len(*agrees) != 1 {
		t.Fatalf("a Change isn't sent to tafs cloud's Agree: %v %d", err, len(*agrees))
	}
	none := &test{cfg: config{log: io.Discard}, out: &redacting{w: io.Discard, ci: true}}
	if _, err := none.ownersAnswer(context.Background(), "", c, "[confirm agree1] agree"); err != nil || none.agreesUnchecked != 1 {
		t.Fatalf("an Agree with nothing to check it is counted unchecked: %v %d", err, none.agreesUnchecked)
	}
}

// The run's loop answers every card through ownersAnswer, never cardAnswer directly, so no card skips tafs cloud's
// Agree check.
func TestTheLoopAnswersEveryCardThroughOwnersAnswer(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	i := strings.Index(src, "func (t *test) replyRun(")
	if i < 0 {
		t.Fatal("replyRun not found")
	}
	body := src[i:]
	body = body[:strings.Index(body, "\n}\n")]
	if !strings.Contains(body, "t.ownersAnswer(") || strings.Contains(body, "cardAnswer(") {
		t.Fatal("replyRun must answer each card through ownersAnswer, and never call cardAnswer itself")
	}
}

// A confirm KIFF answers 409 (confirmed by another call) still leaves its Cards to this run's clean-up: the draft is read
// back and, confirmed, its agent and Cards are kept as a run's own confirm keeps them.
func TestAConflictingConfirmKeepsTheDraftsCardsForTheCleanUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/confirm"):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"the draft is being confirmed, or was already confirmed"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/me/agent-drafts/"):
			_, _ = w.Write([]byte(`{"id":"d1","status":"confirmed","agent_id":"agt_x","card_ids":["c1","c2"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	tt := &test{cfg: config{log: io.Discard}, out: &redacting{w: io.Discard, ci: true}, kiff: &client{Base: srv.URL, HTTP: srv.Client()}}
	if err := tt.confirmDraft(context.Background(), "d1", "v1"); err == nil {
		t.Fatal("the 409 is still the step's error")
	}
	if !slices.Equal(tt.cardIDs, []string{"c1", "c2"}) || !slices.Contains(tt.tafAgents, "agt_x") {
		t.Fatalf("the confirmed draft's Cards and agent are kept for the clean-up: cards %v agents %v", tt.cardIDs, tt.tafAgents)
	}
}

// The run's unchecked Agrees reach its grade: on a stack with no door, the Agree is answered unchecked, and the trial
// recorded, otherwise clean, isn't a pass, in the run's end and in the task's gate, each saying why.
func TestARunsUncheckedAgreeReachesItsGrade(t *testing.T) {
	srv, _ := agreeDoor(t, true, false)
	defer srv.Close()
	var log bytes.Buffer
	tt := agreeTest(srv)
	tt.cfg.log, tt.cfg.bench = &log, &bench.Task{ID: "01-reads-flow"}
	if err := tt.gradeTaf(context.Background(), "agt_1"); err == nil {
		t.Fatal("a run that recorded no trial isn't a pass")
	}
	c := show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1", Options: []show.Option{{Value: "agree", Label: "Agree"}}}
	if _, err := tt.ownersAnswer(context.Background(), "chat-1", c, "[confirm agree1] agree"); err != nil {
		t.Fatal(err)
	}
	tt.recordTrial(bench.Trial{Ran: true})
	if err := tt.gradeTaf(context.Background(), "agt_1"); err == nil || !strings.Contains(err.Error(), "Agrees unchecked: 1") {
		t.Fatalf("the run's grade must fail and say why: %v", err)
	}
	if g := benchCheck(*tt.cfg.bench, tt.benchTrial); g.Pass || !strings.Contains(g.Why, "Agrees unchecked: 1") {
		t.Fatalf("the task's gate must fail and say why: %+v", g)
	}
	if !strings.Contains(log.String(), "agrees_unchecked: 1") {
		t.Fatalf("the run's log says it: %s", log.String())
	}
	tt.agreesUnchecked = 0
	tt.recordTrial(bench.Trial{Ran: true})
	if err := tt.gradeTaf(context.Background(), "agt_1"); err != nil {
		t.Fatalf("a run whose Agrees were all checked still passes: %v", err)
	}
}

// Each signed planque read goes once: the chat read and the Agree carry their own, and neither is ever in the run's
// transcript or log.
func TestEachProofIsSentOnceAndNeverWritten(t *testing.T) {
	seen := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.Header.Get("Planque-Device-Signature")
		if p == "" || seen[p] {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		seen[p] = true
		if r.URL.Path == testThreadPath {
			_, _ = w.Write([]byte(`{"components":[{"id":"rules1","type":"notice","rows_digest":"d-1"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"taken":true}`))
	}))
	defer srv.Close()
	var log, report bytes.Buffer
	tt, n := agreeTest(srv), 0
	tt.cfg.log, tt.cfg.transcript, tt.out = &log, &report, &redacting{w: io.Discard}
	tt.proofFor = func(context.Context) (string, error) { n++; return fmt.Sprintf("signed-read-%d", n), nil }
	c := show.Component{Type: "confirm", ID: "agree1", Agrees: "rules1", Options: []show.Option{{Value: "agree", Label: "Agree"}}}
	if _, err := tt.ownersAnswer(context.Background(), "chat-1", c, "[confirm agree1] agree"); err != nil || len(seen) != 2 {
		t.Fatalf("each request carries its own proof: %v, %d seen", err, len(seen))
	}
	if report.Len() == 0 || strings.Contains(log.String()+report.String(), "signed-read-") {
		t.Fatalf("a proof was written, or nothing was: %s%s", log.String(), report.String())
	}
}
