package kiff_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/registry"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// handGateway is KIFF's gateway with planque's two hand-over tools: browse_hand_result answers by the call's
// operation ID, as planque does once the gateway sends it, and a tool of another name that answers "waiting" too.
type handGateway struct {
	mu    sync.Mutex
	calls []map[string]any
}

func (g *handGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var msg struct {
		ID     *int64 `json:"id"`
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&msg)
	if msg.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if msg.Method == "initialize" {
		w.Header().Set("Mcp-Session-Id", "sess-1")
	}
	waiting := func(hand string) map[string]any {
		return map[string]any{"hand": hand, "state": "waiting", "next": "Wait for the person.", "note": ""}
	}
	sent := map[string]any{"state": "forwarded", "sent": "yes", "retry": "none"}
	result := map[string]any{}
	switch msg.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
	case "tools/list":
		result = map[string]any{"tools": []any{
			map[string]any{"name": "chrome_browse_hand_result", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true},
				"_meta": map[string]any{kiff.MetaVendorTool: kiff.HandResultTool}},
			map[string]any{"name": "chrome_browse_read", "inputSchema": map[string]any{"type": "object"}, "annotations": map[string]any{"readOnlyHint": true},
				"_meta": map[string]any{kiff.MetaVendorTool: "browse_read"}},
		}}
	case "tools/call":
		g.mu.Lock()
		g.calls = append(g.calls, msg.Params.Arguments)
		g.mu.Unlock()
		op, _ := msg.Params.Arguments["kiff_operation_id"].(string)
		var sc map[string]any
		text, isErr, call := "Still with the person.", false, sent
		switch op {
		case "op-h1", "op-other-tool":
			sc = waiting("hnd_1")
		case "op-h1.answered":
			sc, text = map[string]any{"hand": "hnd_1", "state": "done", "next": "Read the page again."}, "The person did the step."
		case "op-h2.answered":
			sc = waiting("hnd_2") // planque's answer and its note disagree
		case "op-bad-id":
			sc = waiting("hnd 1; drop")
		case "op-error":
			sc, isErr = waiting("hnd_1"), true
		case "op-held":
			sc, isErr, call = waiting("hnd_1"), true, map[string]any{"state": "held", "exception_id": "exc_kiff", "expires_at": "2026-12-09T22:00:00Z"}
		case "op-done":
			sc, text = map[string]any{"hand": "hnd_1", "state": "done"}, "Done."
		}
		result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "structuredContent": sc, "isError": isErr,
			"_meta": map[string]any{"dev.kiff/call": call}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
}

func handTools(t *testing.T) (*handGateway, agent.Agent) {
	t.Helper()
	g := &handGateway{}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g, agent.Agent{Tools: tools}
}

func named(a agent.Agent, name string) tool.Tool {
	for _, tl := range a.Tools {
		if tl.Spec().Name == name {
			return tl
		}
	}
	return nil
}

func handInput(op string) json.RawMessage {
	return json.RawMessage(`{"hand":"hnd_1","kiff_operation_id":"` + op + `"}`)
}

// planque's "waiting" pauses the run on the hand-over, as a held call does: its exception names the hand-over
// alone, the operation is the call's, and it waits at most HandWait.
func TestAWaitingHandOverPausesTheRun(t *testing.T) {
	_, a := handTools(t)
	before := time.Now().UTC()
	res, err := named(a, "chrome_browse_hand_result").Call(context.Background(), handInput("op-h1"))
	if err != nil || !res.Held() || res.Hold == nil {
		t.Fatalf("waiting: %+v, %v", res, err)
	}
	if res.Hold.Exception != "planque:hnd_1" || res.Hold.Operation != "op-h1" || res.Hold.Expires.Before(before.Add(kiff.HandWait)) ||
		res.Hold.Expires.After(time.Now().UTC().Add(kiff.HandWait)) {
		t.Fatalf("hold %+v", res.Hold)
	}
	if kiff.HandWait != 30*time.Minute {
		t.Fatalf("HandWait %v: planque keeps a hand-over open half an hour", kiff.HandWait)
	}
}

// Only browse_hand_result's "waiting", for a hand-over named as planque names it, on a call that went, pauses:
// never another tool's, a malformed hand-over, an error, a done answer, or a trial.
func TestOnlyAWaitingHandOverPauses(t *testing.T) {
	_, a := handTools(t)
	for _, c := range []struct{ tool, op string }{
		{"chrome_browse_read", "op-other-tool"},
		{"chrome_browse_hand_result", "op-bad-id"},
		{"chrome_browse_hand_result", "op-error"},
		{"chrome_browse_hand_result", "op-done"},
	} {
		res, err := named(a, c.tool).Call(context.Background(), handInput(c.op))
		if err != nil || res.Held() || res.Hold != nil {
			t.Errorf("%s %s: %+v, %v; want no pause", c.tool, c.op, res, err)
		}
	}
	trial := run.WithTrial(context.Background(), run.Trial{Run: "trial-1"})
	if res, _ := named(a, "chrome_browse_hand_result").Call(trial, handInput("op-h1")); res.Held() || res.Hold != nil {
		t.Errorf("a trial paused: %+v", res)
	}
	// KIFF holding the read itself is KIFF's hold, by KIFF's exception.
	res, err := named(a, "chrome_browse_hand_result").Call(context.Background(), handInput("op-held"))
	if err != nil || res.Hold == nil || res.Hold.Exception != "exc_kiff" {
		t.Errorf("KIFF's hold: %+v, %v", res, err)
	}
}

func handReq(answer string) run.Requirement {
	return run.Requirement{CallID: "c1", Tool: "chrome_browse_hand_result", Input: handInput("op-h1"), Operation: "op-h1",
		Exception: "planque:hnd_1", Answer: answer, Answered: time.Now()}
}

// Answered done or skipped, or said unknown (a step sent whose end planque can't tell), the hand-over is read from
// planque again as an operation of its own (KIFF gives the paused call's "waiting" back for its own operation), and
// the model gets planque's answer: never that it expired, nor that nothing was done.
func TestADoneHandOverIsReadAgainAsANewOperation(t *testing.T) {
	for _, answer := range []string{"planque:done", "planque:skipped", "planque:unknown"} {
		g, a := handTools(t)
		got, err := kiff.Collect(context.Background(), a, []run.Requirement{handReq(answer)})
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %+v, %v", answer, got, err)
		}
		if got[0].Text != "The person did the step." || got[0].Held() || got[0].Hold != nil || got[0].CallID != "c1" {
			t.Fatalf("%s collected %+v", answer, got[0])
		}
		if len(g.calls) != 1 || g.calls[0]["kiff_operation_id"] != "op-h1.answered" || g.calls[0]["hand"] != "hnd_1" {
			t.Fatalf("%s: read with %v", answer, g.calls)
		}
	}
}

// What planque says of a step that was done is held to the size of any other answer.
func TestAHandOversAnswerIsHeldToTheSizeOfAnAnswer(t *testing.T) {
	_, a := handTools(t)
	a.MaxToolResult = 12
	got, err := kiff.Collect(context.Background(), a, []run.Requirement{handReq("planque:done")})
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0].Text, "The person d") || strings.Contains(got[0].Text, "did the step.") {
		t.Fatalf("%+v, %v", got, err)
	}
}

// HandWait passed with no note (one lost on its way): planque is read once, and has the person's answer, or says
// it expired.
func TestAHandOverWithNoNoteIsReadOnceAtItsEnd(t *testing.T) {
	g, a := handTools(t)
	q := handReq("")
	q.Answered, q.Expires = time.Time{}, time.Now().Add(-time.Second)
	got, err := kiff.Collect(context.Background(), a, []run.Requirement{q})
	if err != nil || len(got) != 1 || got[0].Text != "The person did the step." || got[0].Held() {
		t.Fatalf("%+v, %v", got, err)
	}
	if len(g.calls) != 1 || g.calls[0]["kiff_operation_id"] != "op-h1.answered" {
		t.Fatalf("read with %v", g.calls)
	}
}

// Expired by planque's note, withdrawn, or anything else: the model is told the hand-over expired, and planque
// isn't asked.
func TestAnExpiredHandOverIsNotReadAgain(t *testing.T) {
	for _, answer := range []string{"planque:expired", kiff.HandWithdrawn, "approved", "refused", "expired"} {
		g, a := handTools(t)
		q := handReq(answer)
		got, err := kiff.Collect(context.Background(), a, []run.Requirement{q})
		if err != nil || len(got) != 1 || got[0].Text != kiff.HandExpired || got[0].IsError || len(g.calls) != 0 {
			t.Fatalf("%q: %+v, %v, %d calls", answer, got, err, len(g.calls))
		}
		var said struct{ State string }
		if json.Unmarshal([]byte(got[0].Text), &said) != nil || said.State != "expired" {
			t.Fatalf("%q: told %q", answer, got[0].Text)
		}
	}
}

// planque still saying "waiting" when its note said done: the model reads it as planque said, and the run doesn't
// pause on it again.
func TestAHandOverStillWaitingAtCollectDoesNotPauseAgain(t *testing.T) {
	_, a := handTools(t)
	q := handReq("planque:done")
	q.Operation, q.Input = "op-h2", handInput("op-h2")
	got, err := kiff.Collect(context.Background(), a, []run.Requirement{q})
	if err != nil || len(got) != 1 || got[0].Held() || got[0].Hold != nil || got[0].State != "" {
		t.Fatalf("%+v, %v", got, err)
	}
}

// A cancel stops waiting for a hand-over at once, and KIFF isn't asked: it's no hold of KIFF's.
func TestWithdrawingAHandOverAsksNoOne(t *testing.T) {
	asked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked = true }))
	defer srv.Close()
	withdraw := kiff.Withdrawer(oneAgent{}, keys{}, srv.Client(), srv.URL)
	// t2's agent can't be read: a hand-over needs no agent, no key, no KIFF.
	got, err := withdraw(context.Background(), run.Run{Tenant: "t2", Agent: "rae", ID: "r1"}, run.HandException("hnd_1"))
	if err != nil || got != kiff.HandWithdrawn || asked {
		t.Fatalf("%q, %v, asked %v", got, err, asked)
	}
}

type gatewayAgent struct {
	registry.Agents
	url string
}

func (g gatewayAgent) Get(_ context.Context, tenant, id string) (registry.Definition, error) {
	if tenant != "t1" || id != "rae" {
		return registry.Definition{}, registry.ErrNotFound
	}
	return registry.Definition{Tenant: tenant, ID: id, KeyRef: "rae-key", Gateway: g.url}, nil
}

// KIFF is never asked for a hand-over's answer, and one it lists anyway isn't taken: planque's signed note alone
// answers it.
func TestKIFFsAnswersNeverAnswerAHandOver(t *testing.T) {
	var asked [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		result := map[string]any{}
		if msg.Method == "tools/call" {
			asked = append(asked, nil)
			result = map[string]any{"content": []any{}, "structuredContent": json.RawMessage(`{"calls":[
			  {"state":"held","answer":"approved","exception_id":"planque:hnd_1"},
			  {"state":"held","answer":"approved","exception_id":"exc_1"}]}`)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
	}))
	defer srv.Close()
	answers := kiff.Answerer(gatewayAgent{url: srv.URL}, keys{}, srv.Client())
	hand := run.Requirement{CallID: "c1", Exception: run.HandException("hnd_1")}
	got, err := answers(context.Background(), run.Run{Tenant: "t1", Agent: "rae", Requirements: []run.Requirement{hand}})
	if err != nil || len(got) != 0 || len(asked) != 0 {
		t.Fatalf("a hand-over alone: %v, %v, asked %d", got, err, len(asked))
	}
	got, err = answers(context.Background(), run.Run{Tenant: "t1", Agent: "rae", Requirements: []run.Requirement{hand, {CallID: "c2", Exception: "exc_1"}}})
	if err != nil || !reflect.DeepEqual(got, map[string]string{"exc_1": "approved"}) {
		t.Fatalf("with a held call: %v, %v", got, err)
	}
}
