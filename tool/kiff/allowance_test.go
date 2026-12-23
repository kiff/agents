package kiff_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool/kiff"
)

// allowanceAPI is KIFF's allowance route: it answers what it's set to, and
// counts the questions, each with the key it was asked with.
type allowanceAPI struct {
	mu     sync.Mutex
	status int
	body   string
	asked  int
	keys   []string
	runs   []string
}

func (a *allowanceAPI) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/me/credits/allowance" {
			http.NotFound(w, r)
			return
		}
		a.asked++
		a.keys = append(a.keys, r.Header.Get("Authorization"))
		a.runs = append(a.runs, r.URL.Query().Get("run"))
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (a *allowanceAPI) set(status int, body string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status, a.body = status, body
}

// KIFF's answer, read: allowed, or refused with its code. Any other answer is
// an error, a 404 included (the route is live: a 404 is a fault, never a run
// let through unchecked), and the key is never in one.
func TestTheAllowanceAnswer(t *testing.T) {
	api := &allowanceAPI{}
	srv := api.server(t)
	for _, c := range []struct {
		status        int
		body          string
		allowed, fail bool
		why           string
	}{
		{200, `{"allowed": true}`, true, false, ""},
		{200, `{"allowed": false, "why": "limit_reached"}`, false, false, "limit_reached"},
		{404, `not found`, false, true, ""},
		{200, `{"allowed": false}`, false, true, ""},
		{200, `{}`, false, true, ""},
		{200, `nope`, false, true, ""},
		{403, `an agent's key asks for its own runs: ` + testKey, false, true, ""},
		{500, `{"error": "credits unavailable"}`, false, true, ""},
	} {
		api.set(c.status, c.body)
		allowed, why, _, err := kiff.Allowance(context.Background(), srv.Client(), srv.URL, testKey, "run-1")
		if allowed != c.allowed || why != c.why || (err != nil) != c.fail {
			t.Errorf("%d %s: %v %q %v", c.status, c.body, allowed, why, err)
		}
		if err != nil && strings.Contains(err.Error(), testKey) {
			t.Errorf("the key in an error: %v", err)
		}
	}
	if api.keys[0] != "Bearer "+testKey {
		t.Fatalf("asked with %q", api.keys[0])
	}
}

// The checker asks with the agent's own key, and keeps an allowed answer a
// minute per agent; a refusal isn't kept, so the next run asks again and
// starts as soon as KIFF allows it.
func TestTheAllowanceChecker(t *testing.T) {
	api := &allowanceAPI{}
	srv := api.server(t)
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	check := kiff.AllowanceChecker(oneAgent{}, keys{}, srv.Client(), srv.URL, func() time.Time { return now })
	ctx := context.Background()

	api.set(200, `{"allowed": false, "why": "credits_used_up"}`)
	for range 2 {
		if ok, why, _, err := check(ctx, "t1", "rae", "run-1"); ok || why != "credits_used_up" || err != nil {
			t.Fatalf("refused: %v %q %v", ok, why, err)
		}
	}
	// A pack, then: the next run starts at once.
	api.set(200, `{"allowed": true}`)
	if ok, _, _, err := check(ctx, "t1", "rae", "run-1"); !ok || err != nil || api.asked != 3 {
		t.Fatalf("allowed after the refusals: %v %v, asked %d", ok, err, api.asked)
	}
	// Kept a minute: KIFF isn't asked again, even if it would refuse now.
	api.set(200, `{"allowed": false, "why": "credits_used_up"}`)
	now = now.Add(59 * time.Second)
	if ok, _, _, _ := check(ctx, "t1", "rae", "run-1"); !ok || api.asked != 3 {
		t.Fatalf("within the minute: %v, asked %d", ok, api.asked)
	}
	now = now.Add(time.Second)
	if ok, why, _, _ := check(ctx, "t1", "rae", "run-1"); ok || why != "credits_used_up" || api.asked != 4 {
		t.Fatalf("after the minute: %v %q, asked %d", ok, why, api.asked)
	}
	// An agent this account doesn't have, or a key it can't read, is an
	// error: the start fails, and KIFF isn't asked.
	if _, _, _, err := check(ctx, "t2", "rae", "run-1"); err == nil || api.asked != 4 {
		t.Fatalf("another tenant's agent: %v, asked %d", err, api.asked)
	}
	// KIFF not answering is an error, never kept.
	api.set(502, `bad gateway`)
	if ok, _, _, err := check(ctx, "t1", "rae", "run-1"); ok || err == nil {
		t.Fatalf("KIFF down: %v %v", ok, err)
	}
	// A 404 is a KIFF fault like any other: the start fails, and nothing is kept.
	api.set(404, `not found`)
	for range 2 {
		if ok, _, _, err := check(ctx, "t1", "rae", "run-1"); ok || err == nil {
			t.Fatalf("a 404: %v %v", ok, err)
		}
	}
}

// KIFF's "ai" says the account's plan, for its share of Bedrock's day: read
// for the kinds KIFF names, a paying plan only with its period's balance. A
// plan said otherwise, or not at all, is the zero Plan (the flat share),
// never an error: the answer's allowed and why decide the start.
func TestTheAllowanceSaysThePlan(t *testing.T) {
	api := &allowanceAPI{}
	srv := api.server(t)
	for _, c := range []struct {
		body string
		want model.Plan
	}{
		{`{"allowed": true}`, model.Plan{}},
		{`{"allowed": true, "ai": {"kind": "solo", "period_micro_usd": 80000000}}`, model.Plan{Kind: "solo", PeriodMicroUSD: 80_000_000}},
		{`{"allowed": true, "ai": {"kind": "company", "period_micro_usd": 160000000}}`, model.Plan{Kind: "company", PeriodMicroUSD: 160_000_000}},
		{`{"allowed": true, "ai": {"kind": "none", "period_micro_usd": null}}`, model.Plan{Kind: "none"}},
		{`{"allowed": true, "ai": {"kind": "unbounded", "period_micro_usd": null}}`, model.Plan{Kind: "unbounded"}},
		{`{"allowed": true, "ai": {"kind": "solo", "period_micro_usd": null}}`, model.Plan{}},
		{`{"allowed": true, "ai": {"kind": "solo", "period_micro_usd": -5}}`, model.Plan{}},
		{`{"allowed": true, "ai": {"kind": "gold", "period_micro_usd": 900000000}}`, model.Plan{}},
		{`{"allowed": false, "why": "no_plan", "ai": {"kind": "none"}}`, model.Plan{Kind: "none"}},
	} {
		api.set(200, c.body)
		_, _, plan, err := kiff.Allowance(context.Background(), srv.Client(), srv.URL, testKey, "run-1")
		if err != nil || plan != c.want {
			t.Errorf("%s: %+v %v, want %+v", c.body, plan, err, c.want)
		}
	}
	// The checker keeps the plan with an allowed answer: within the minute,
	// a run is sized by the plan KIFF said then.
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	check := kiff.AllowanceChecker(oneAgent{}, keys{}, srv.Client(), srv.URL, func() time.Time { return now })
	api.set(200, `{"allowed": true, "ai": {"kind": "solo", "period_micro_usd": 80000000}}`)
	asked := api.asked
	for range 2 {
		if ok, _, plan, err := check(context.Background(), "t1", "rae", "run-1"); !ok || err != nil || plan.PeriodMicroUSD != 80_000_000 {
			t.Fatalf("checked: %v %+v %v", ok, plan, err)
		}
	}
	if api.asked != asked+1 {
		t.Fatalf("asked %d times, want once", api.asked-asked)
	}
}

// Invariant: what KIFF holds for a run is that run's alone
// Category: money and sends
// Attack: a second run starts within the minute on the first one's yes, so KIFF holds nothing for it; or KIFF's answer says a run
// may start on nothing
// Refused: each run asks for its own; a yes with nothing left is an error, never a run with no cap
func TestWhatKIFFHoldsIsOneRuns(t *testing.T) {
	api := &allowanceAPI{}
	srv := api.server(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	check := kiff.AllowanceChecker(oneAgent{}, keys{}, srv.Client(), srv.URL, func() time.Time { return now })
	api.set(200, `{"allowed": true, "left_micro_usd": 180000, "last": true, "ai": {"kind": "none"}}`)
	for i := range 2 {
		if ok, _, plan, err := check(context.Background(), "t1", "rae", "run-1"); !ok || err != nil || plan.RunMicroUSD != 180_000 || !plan.RunLast || api.asked != i+1 {
			t.Fatalf("run %d: %v %+v %v, asked %d", i+1, ok, plan, err, api.asked)
		}
	}
	if api.runs[0] != "run-1" {
		t.Errorf("KIFF was asked for run %q", api.runs[0])
	}
	for _, left := range []string{"0", "-1"} {
		api.set(200, `{"allowed": true, "left_micro_usd": `+left+`}`)
		if ok, _, _, err := check(context.Background(), "t1", "rae", "run-1"); ok || err == nil {
			t.Errorf("a yes with %s left: %v %v", left, ok, err)
		}
	}
}

// Other runs holding the rest is told apart from a used-up allowance, and only with a refusal.
func TestARefusalSaysWhenOtherRunsHoldTheRest(t *testing.T) {
	api := &allowanceAPI{}
	srv := api.server(t)
	for body, want := range map[string]bool{
		`{"allowed": false, "why": "no_plan", "running": true}`: true,
		`{"allowed": false, "why": "no_plan"}`:                  false,
		`{"allowed": true, "running": true}`:                    false,
	} {
		api.set(200, body)
		if _, _, plan, err := kiff.Allowance(context.Background(), srv.Client(), srv.URL, testKey, "run-1"); err != nil || plan.OthersHold != want {
			t.Errorf("%s: others hold %v, %v", body, plan.OthersHold, err)
		}
	}
}
