package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/store/memory"
)

// tapWorld is the test tap's world: planque's grants, tafs cloud's test tap answering ask with sign, and KIFF's draft
// read, preview and create. calls keeps each call made; reported is the report's body and whether it was signed.
type tapWorld struct {
	mu       sync.Mutex
	ask      map[string]any
	calls    []string
	reported map[string]any
	signed   bool
	askSign  bool
}

func (w *tapWorld) test(t *testing.T, stackName string) *test {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	note := func(s string) { w.mu.Lock(); w.calls = append(w.calls, s); w.mu.Unlock() }
	planque := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(rw).Encode(map[string]any{"grants": []map[string]any{{"id": "grt_1", "status": "connected", "request": map[string]any{"agent": "refunds-x"}}}})
	}))
	cloud := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		note("cloud " + r.URL.Path)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		// As tafs cloud's test tap: the card is read from the conversation shown, and the ask is kept by its card.
		if body["component"] != tapCard.ID {
			http.Error(rw, `{"error":"no card of yours by that id"}`, http.StatusNotFound)
			return
		}
		if r.URL.Path == testTap {
			if events, _ := body["conversation"].([]any); len(events) == 0 {
				http.Error(rw, `{"error":"no card of yours by that id"}`, http.StatusNotFound)
				return
			}
			w.mu.Lock()
			w.askSign = r.Header.Get("KIFF-Device-Signature") != ""
			w.mu.Unlock()
			_ = json.NewEncoder(rw).Encode(map[string]any{"outcome": "sign", "ask": w.ask})
			return
		}
		w.mu.Lock()
		w.reported = body
		w.signed = strings.HasPrefix(r.Header.Get("KIFF-Device-Signature"), "t=")
		w.mu.Unlock()
		_ = json.NewEncoder(rw).Encode(map[string]any{"outcome": "answered", "answer": "approved: the Refunds Cards are in force"})
	}))
	kiff := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		note("kiff " + r.Method + " " + r.URL.Path)
		switch {
		case r.Method == http.MethodGet:
			_, _ = rw.Write([]byte(`{"id":"drf_coach","version":"v3","agent_id":"refunds-x","status":"draft"}`))
		case r.URL.Path == "/v1/me/agent-drafts/preview":
			_, _ = rw.Write([]byte(`{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":["b"]}]}`))
		default:
			_, _ = rw.Write([]byte(`{"id":"drf_built","version":"v1","status":"confirmed","agent_id":"refunds-x","card_ids":["c-1","c-2"],"claim_secret":"kiff_claim_x"}`))
		}
	}))
	t.Cleanup(planque.Close)
	t.Cleanup(cloud.Close)
	t.Cleanup(kiff.Close)
	// The card's chat, where it was shown: what the test tap reads the card from.
	ctx, now := context.Background(), time.Now()
	sessions := memory.New()
	if err := sessions.Create(ctx, session.Session{ID: "s1", Tenant: "tnt", Agent: "setup", Started: now, Updated: now}); err != nil {
		t.Fatal(err)
	}
	card, _ := json.Marshal(map[string]any{"id": tapCard.ID, "type": "approval", "grant": tapCard.Grant, "draft": tapCard.Draft})
	if err := sessions.Begin(ctx, "tnt", "s1", "r1", now); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Append(ctx, "tnt", "s1", "r1", []session.Event{{Session: "s1", Run: "r1", Seq: 1, Time: now, Kind: session.Component, Body: card}}); err != nil {
		t.Fatal(err)
	}
	out := &redacting{w: &strings.Builder{}}
	return &test{out: out, cfg: config{cloud: cloud.URL, planque: planque.URL, session: "session", log: out, stackName: stackName}, hc: cloud.Client(),
		pk: key, tenant: "tnt", phone: testaccount.NewPhone(key, planque.URL, "tnt", planque.Client()), kiff: &client{Base: kiff.URL, HTTP: kiff.Client()},
		sessions: sessions, cardSession: "s1"}
}

func builtTapAsk(body map[string]any, previewed int) map[string]any {
	preview := make([]any, previewed)
	for i := range preview {
		preview[i] = map[string]any{"lines": []any{"a line"}}
	}
	return map[string]any{"id": "ask_1", "step": "built_cards", "scheme": "kiff.request.v1", "message": "", "key": "critical",
		"request": map[string]any{"id": "draft", "method": "POST", "path": "/v1/me/agent-drafts", "body": body}, "preview": map[string]any{"cards": preview}}
}

var tapCard = component{ID: "card-1", Type: "approval", Grant: "grt_1", Draft: "drf_coach"}

// Bench run 50616479107: the built set was confirmed in KIFF, but nothing told tafs cloud, so Coach drafted again.
// Through tafs cloud's test-only tap, the harness asks, checks what it would sign, creates it in KIFF, reports KIFF's own
// draft id signed with the phone's key, and hands Coach tafs cloud's answer.
func TestABuiltSetIsTappedAndReportedThroughTafsCloudsTestRoute(t *testing.T) {
	// It replaces the card's own draft (drf_coach, at the v3 the owner was shown), as tafs cloud's built body says.
	w := &tapWorld{ask: builtTapAsk(withReplaces(map[string]any{"draft": "drf_coach", "version": "v3"}), 2)}
	tt := w.test(t, "test")
	answer, err := tt.tapBuilt(context.Background(), tapCard, "refunds-x")
	if err != nil || answer != "approved: the Refunds Cards are in force" {
		t.Fatalf("answer %q, err %v, calls %v", answer, err, w.calls)
	}
	if w.reported["result"] != "confirmed" || w.reported["draft"] != "drf_built" || w.reported["component"] != tapCard.ID || !w.signed || w.askSign {
		t.Errorf("report %v, signed %v, ask signed %v", w.reported, w.signed, w.askSign)
	}
	if !slices.Contains(w.calls, "cloud "+testTap+"/ask_1") || !slices.Contains(tt.builtDrafts, "drf_built") {
		t.Errorf("calls %v, built %v", w.calls, tt.builtDrafts)
	}
}

// What the app wouldn't sign is refused before anything reaches KIFF, and nothing is reported: a step that isn't a
// built set's, a key the app's check doesn't take, another agent's Card, and a preview that leaves a Card unworded.
func TestATapAskTheAppWouldntSignIsRefusedUnsigned(t *testing.T) {
	foreign := builtFixture("refunds-x").Body
	foreign["kinds"] = []any{"read"}
	other := builtFixture("refunds-x").Body
	other["cards"] = []any{map[string]any{"subject": "someones-taf", "on_exceed": "owner"}, map[string]any{"subject": "refunds-x", "on_exceed": "refuse"}}
	combined := builtTapAsk(builtFixture("refunds-x").Body, 2)
	combined["step"] = "key_and_cards"
	for name, ask := range map[string]map[string]any{
		"another step":            combined,
		"a foreign key":           builtTapAsk(foreign, 2),
		"another agent's Card":    builtTapAsk(other, 2),
		"a Card KIFF didn't word": builtTapAsk(builtFixture("refunds-x").Body, 1),
		"another draft replaced":  builtTapAsk(withReplaces(map[string]any{"draft": "drf_other", "version": "v3"}), 2),
		"another version":         builtTapAsk(withReplaces(map[string]any{"draft": "drf_coach", "version": "v2"}), 2),
		"a key inside replaces":   builtTapAsk(withReplaces(map[string]any{"draft": "drf_coach", "version": "v3", "agent": "x"}), 2),
		"a replaces not text":     builtTapAsk(withReplaces(map[string]any{"draft": "drf_coach", "version": 3}), 2),
	} {
		w := &tapWorld{ask: ask}
		tt := w.test(t, "test")
		if _, err := tt.tapBuilt(context.Background(), tapCard, "refunds-x"); err == nil {
			t.Errorf("%s: signed", name)
		}
		for _, c := range w.calls {
			if c == "kiff POST /v1/me/agent-drafts" || c == "cloud "+testTap+"/ask_1" {
				t.Errorf("%s: %s was called", name, c)
			}
		}
	}
}

// A run that isn't on the test stack asks and signs nothing: not the test tap, not KIFF.
func TestAProductionRunTapsNothing(t *testing.T) {
	for _, stackName := range []string{"", "production"} {
		w := &tapWorld{ask: builtTapAsk(builtFixture("refunds-x").Body, 2)}
		tt := w.test(t, stackName)
		if _, err := tt.tapBuilt(context.Background(), tapCard, "refunds-x"); err == nil || len(w.calls) > 0 {
			t.Errorf("stack %q: err %v, calls %v", stackName, err, w.calls)
		}
	}
}

// With no chat of the card's read here, the test tap has no card to read: nothing is asked or signed.
func TestATapWithNoCardChatAsksNothing(t *testing.T) {
	w := &tapWorld{ask: builtTapAsk(builtFixture("refunds-x").Body, 2)}
	tt := w.test(t, "test")
	tt.cardSession = ""
	if _, err := tt.tapBuilt(context.Background(), tapCard, "refunds-x"); err == nil || slices.ContainsFunc(w.calls, func(c string) bool { return strings.HasPrefix(c, "cloud ") }) {
		t.Errorf("err %v, calls %v", err, w.calls)
	}
}

// withReplaces is the built fixture's body replacing rp.
func withReplaces(rp map[string]any) map[string]any {
	b := builtFixture("refunds-x").Body
	b["replaces"] = rp
	return b
}

// A built set KIFF says replaced the asking agent's waiting draft settles that draft: the result naming it is taken
// as confirmed, and the taf's key is claimed by it.
func TestABuiltSetThatReplacedTheDraftSettlesIt(t *testing.T) {
	var log strings.Builder
	tt := &test{out: &redacting{w: &strings.Builder{}}, cfg: config{log: &log}}
	tt.keepConfirmed("drf_built", map[string]any{"id": "drf_built", "status": "confirmed", "agent_id": "refunds-x",
		"replaces": map[string]any{"draft": "drf_coach", "version": "v3"}})
	if !slices.Contains(tt.draftIDs, "drf_coach") || !slices.Contains(tt.draftIDs, "drf_built") {
		t.Errorf("drafts settled: %v", tt.draftIDs)
	}
}
