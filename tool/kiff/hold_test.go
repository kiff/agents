package kiff_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// holdGateway is a gateway that declares holds when holds is set, lists
// its tool with class (none when ""), and holds a call made with KIFF-Hold.
// It records each tools/call's KIFF-Hold headers, "-" when absent.
func holdGateway(t *testing.T, holds bool, class string) (*httptest.Server, *[][]string) {
	t.Helper()
	var mu sync.Mutex
	var seen [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch msg.Method {
		case "initialize":
			caps := map[string]any{}
			if holds {
				caps["experimental"] = map[string]any{kiff.HoldCapability: true}
			}
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": caps}
		case "tools/list":
			meta := map[string]any{}
			if class != "" {
				meta[kiff.MetaClass] = class
			}
			result = map[string]any{"tools": []any{map[string]any{"name": "chat_post_k3f9", "inputSchema": map[string]any{"type": "object"}, "_meta": meta}}}
		case "tools/call":
			h := r.Header.Values(kiff.HoldHeader)
			if len(h) == 0 {
				h = []string{"-"}
			}
			mu.Lock()
			seen = append(seen, h)
			mu.Unlock()
			if h[0] == "-" {
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"ok":true}`}}}
			} else {
				result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Held."}}, "isError": true,
					"_meta": map[string]any{kiff.MetaKey: map[string]any{"state": "held", "operation_id": "op-1", "exception_id": "exc_1"}}}
			}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// A call the run marks for a hold asks KIFF for one, once, with the one
// value, and comes back held; an ordinary call carries no such header.
func TestAHeldCallAsksKIFFForAHold(t *testing.T) {
	srv, seen := holdGateway(t, true, "irreversible")
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got, err := tools[0].Call(run.WithHold(context.Background()), json.RawMessage(`{"text":"Done!"}`))
	if err != nil || !got.Held() || got.Hold == nil || got.Hold.Exception != "exc_1" {
		t.Fatalf("held call = %+v, %v", got, err)
	}
	plain, err := tools[0].Call(context.Background(), json.RawMessage(`{"text":"Hi"}`))
	if err != nil || plain.Held() {
		t.Fatalf("ordinary call = %+v, %v", plain, err)
	}
	if len(*seen) != 2 || len((*seen)[0]) != 1 || (*seen)[0][0] != kiff.HoldOwner || (*seen)[1][0] != "-" {
		t.Fatalf("headers %v", *seen)
	}
}

// A gateway that hasn't said it holds a call when asked would send it: the
// call isn't sent, and the error says so (tool.ErrNotSent).
func TestAHeldCallSendsNothingToAGatewayWithoutHolds(t *testing.T) {
	srv, seen := holdGateway(t, false, "irreversible")
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = tools[0].Call(run.WithHold(context.Background()), json.RawMessage(`{}`))
	if !errors.Is(err, kiff.ErrNoHolds) || !errors.Is(err, tool.ErrNotSent) || len(*seen) != 0 {
		t.Fatalf("err %v, calls %v: want the call refused locally and nothing sent", err, *seen)
	}
}

// A tool's class is KIFF's, from tools/list's _meta, and none when KIFF
// lists none: the run then keeps its calls (fails closed).
func TestAToolsClassIsWhatKIFFLists(t *testing.T) {
	for _, class := range []string{"irreversible", "write", ""} {
		srv, _ := holdGateway(t, true, class)
		tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := tool.ClassOf(tools[0]); got != class {
			t.Errorf("class %q, want %q", got, class)
		}
	}
}

// What a tool's calls do is KIFF's too, from tools/list's _meta. A listing
// that can't be read, or that says nothing, is a fact nobody knows, and never
// a tool that does nothing.
func TestWhatAToolDoesIsWhatKIFFLists(t *testing.T) {
	for raw, want := range map[string][]tool.Fact{
		``: nil,
		`[{"fact":"lets_in","by":["folder_id"]}]`: {{Fact: "lets_in", By: []string{"folder_id"}}},
		`[{"fact":"takes_out"}]`:                  {{Fact: "takes_out"}},
		`[]`:                                      {{}},
		`null`:                                    {{}},
		`"plain"`:                                 {{}},
		`[{"fact":7}]`:                            {{}},
	} {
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
			result := map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
			if msg.Method == "tools/list" {
				meta := map[string]any{kiff.MetaClass: "irreversible"}
				if raw != "" {
					meta[kiff.MetaDoes] = json.RawMessage(raw)
				}
				result = map[string]any{"tools": []any{map[string]any{"name": "app_call_k3f9", "inputSchema": map[string]any{"type": "object"}, "_meta": meta}}}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		}))
		tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
		srv.Close()
		if err != nil || len(tools) != 1 {
			t.Fatalf("%s: %v, %v", raw, tools, err)
		}
		if got := tool.DoesOf(tools[0]); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", raw, got, want)
		}
	}
}
