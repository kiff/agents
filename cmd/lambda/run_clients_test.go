package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
