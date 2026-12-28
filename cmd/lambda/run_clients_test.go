package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/server/reqlog"
	"github.com/kiff/agents/tool"
)

// A run's own calls to our services carry the run's trace, as a span of it,
// through the clients the executor is built with: the gateway's session, the
// planque tool, its KIFF read-through, the your-step tool and the drafts
// client. A run with no trace sends none. No vendor is ever called here.
// Plant: any of them built with a client without reqlog.Onward.
func TestARunsCallsToOurServicesCarryItsTrace(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		if _, ok := seen[r.URL.Path]; !ok {
			seen[r.URL.Path] = r.Header.Get("traceparent")
		}
		mu.Unlock()
		http.Error(w, "no", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	calls := map[string]func(ctx context.Context){
		"the gateway's session": func(ctx context.Context) {
			_, _ = runSessions().Tools(ctx, srv.URL+"/gateway", "t1", "rae", "k")
		},
		"the planque tool": func(ctx context.Context) {
			_, _ = runPlanque(srv.URL+"/planque", srv.URL+"/gateway", "t1", "k").AgentHolds(ctx, "rae")
		},
		"its KIFF read-through": func(ctx context.Context) {
			_, _ = runGateway(srv.URL+"/readthrough", "k").Tools(ctx)
		},
		"the your-step tool": func(ctx context.Context) {
			ctx = tool.WithCall(run.WithRef(ctx, run.Ref{Session: "s1", Run: "run1"}), "call1")
			_, _ = runYourStep(srv.URL+"/api", "k").Call(ctx, json.RawMessage(`{"title":"Sign the form","why":"only you can"}`))
		},
		"the drafts client": func(ctx context.Context) {
			_, _ = runDrafts(srv.URL+"/drafts").Me(ctx, "k")
		},
	}
	for name, call := range calls {
		for _, traced := range []bool{true, false} {
			mu.Lock()
			seen = map[string]string{}
			mu.Unlock()
			ctx := context.Background()
			var span string
			if traced {
				var tr reqlog.Trace
				ctx, tr = reqlog.Continue(ctx, "00-"+id+"-00f067aa0ba902b7-01")
				span = tr.Span
			}
			call(ctx)
			mu.Lock()
			if len(seen) == 0 {
				t.Errorf("%s made no call", name)
			}
			for path, tp := range seen {
				switch {
				case traced && (!strings.HasPrefix(tp, "00-"+id+"-") || !strings.Contains(tp, span)):
					t.Errorf("%s (%s) sent traceparent %q, want the run's trace %s under its span %s", name, path, tp, id, span)
				case !traced && tp != "":
					t.Errorf("%s (%s) with no trace sent %q", name, path, tp)
				}
			}
			mu.Unlock()
		}
	}
}

// The test stack asks production's KIFF, so its calls say that they're the test stack's, with a trace or without one. Production's
// function, and one with no name, say nothing: a call that says nothing is counted as production's.
// Plant: runHTTP without Test, or a function of any name taken for the test stack's.
func TestOnlyTheTestStacksCallsSayWhoseTheyAre(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Values(reqlog.StackHeader)
	}))
	defer srv.Close()
	for fn, want := range map[string]string{testFunction: "test", "agents": "", "": "", "agents-test-kiffalerts": ""} {
		t.Setenv("AWS_LAMBDA_FUNCTION_NAME", fn)
		for _, traced := range []bool{true, false} {
			ctx := context.Background()
			if traced {
				ctx, _ = reqlog.Continue(ctx, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
			}
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := runHTTP(0).Do(r)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if s := strings.Join(got, ","); s != want {
				t.Errorf("function %q, traced %v: sent %q, want %q", fn, traced, s, want)
			}
			if r.Header.Get(reqlog.StackHeader) != "" {
				t.Errorf("function %q: the caller's own request was written on", fn)
			}
		}
	}
}

// The name the code knows is the one the deploy script gives.
func TestTheTestStacksFunctionHasTheNameItsScriptGives(t *testing.T) {
	out, err := exec.Command("bash", "-c", `. ../../infra/stack.sh && printf 'agents%s' "$(stack_suffix test)" && grep -c '^FN=agents\$S$' ../../infra/aws.sh`).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != testFunction+"1" {
		t.Fatalf("the script's name is %q (%v), the code's %q", out, err, testFunction)
	}
}
