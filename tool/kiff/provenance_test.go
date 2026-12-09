package kiff_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// metaGateway answers its first busy calls busy, then the page, and keeps each tools/call's params as sent.
func metaGateway(t *testing.T, busy int) (*httptest.Server, *[]map[string]json.RawMessage) {
	t.Helper()
	var mu sync.Mutex
	var sent []map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var msg struct {
			ID     *int64                     `json:"id"`
			Method string                     `json:"method"`
			Params map[string]json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(req.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any = map[string]any{"capabilities": map[string]any{}}
		switch msg.Method {
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "browse_act_4vxj", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			mu.Lock()
			sent = append(sent, msg.Params)
			again := busy > 0
			busy--
			mu.Unlock()
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "typed"}},
				"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "sent": "yes"}}}
			if again {
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "busy"}}, "isError": true, "structuredContent": busyAnswer,
					"_meta": map[string]any{"dev.kiff/call": map[string]any{"state": "forwarded", "sent": "yes"}}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv, &sent
}

func callMarked(t *testing.T, srv *httptest.Server, marks map[string]string) {
	t.Helper()
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	ctx := tool.WithCall(run.WithRef(context.Background(), run.Ref{Session: "s1", Run: "run-a"}), "toolu_1")
	if marks != nil {
		ctx = tool.WithProvenance(ctx, marks)
	}
	if _, err := tools[0].Call(ctx, json.RawMessage(`{"url":"https://books.example/","steps":[{"fill":"q","value":"dune"}]}`)); err != nil {
		t.Fatal(err)
	}
}

// A browser act's marks go in the call's _meta (MetaProvenance), beside its arguments and never in them, on
// every send of the call: a send made again after a busy answer carries the same. A call with no marks has no
// _meta at all.
func TestABrowserActsMarkGoesInTheCallsMeta(t *testing.T) {
	unit := kiff.BusyUnit
	kiff.BusyUnit = time.Millisecond
	t.Cleanup(func() { kiff.BusyUnit = unit })

	srv, sent := metaGateway(t, 1)
	callMarked(t, srv, map[string]string{"q": "request"})
	if len(*sent) != 2 {
		t.Fatalf("%d sends, want the busy one and the one after", len(*sent))
	}
	for i, p := range *sent {
		var meta map[string]map[string]string
		if err := json.Unmarshal(p["_meta"], &meta); err != nil || meta[kiff.MetaProvenance]["q"] != "request" || len(meta[kiff.MetaProvenance]) != 1 {
			t.Fatalf("send %d: _meta %s (%v)", i, p["_meta"], err)
		}
		var args map[string]json.RawMessage
		if err := json.Unmarshal(p["arguments"], &args); err != nil || args["provenance"] != nil || args["_meta"] != nil {
			t.Fatalf("send %d: the mark went in the arguments: %s", i, p["arguments"])
		}
	}

	srv, sent = metaGateway(t, 0)
	callMarked(t, srv, nil)
	if len(*sent) != 1 || (*sent)[0]["_meta"] != nil {
		t.Fatalf("an unmarked call: %v", *sent)
	}
}
