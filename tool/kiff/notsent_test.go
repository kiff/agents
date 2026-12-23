package kiff_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// A call the gateway refuses for its arguments was not sent, and the error says so: told that nobody knew whether it
// took effect, a taf sent its person to look for a payment that was never asked for. Its other errors stay unknown.
func TestACallRefusedForItsArgumentsIsNotSent(t *testing.T) {
	for code, want := range map[int]bool{-32602: true, -32603: false, -32000: false} {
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
			out := map[string]any{"jsonrpc": "2.0", "id": *msg.ID}
			switch msg.Method {
			case "tools/list":
				out["result"] = map[string]any{"tools": []any{map[string]any{"name": "deposit", "inputSchema": map[string]any{"type": "object"}}}}
			case "tools/call":
				out["error"] = map[string]any{"code": code, "message": `"description" isn't an argument of this tool`}
			default:
				out["result"] = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		}))
		tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, err = tools[0].Call(context.Background(), json.RawMessage(`{"amount":12000}`))
		if err == nil || errors.Is(err, tool.ErrNotSent) != want {
			t.Errorf("code %d: %v, not sent %v, want %v", code, err, errors.Is(err, tool.ErrNotSent), want)
		}
		srv.Close()
	}
	// The same code on another request says nothing of a call.
	if errors.Is(&kiff.Error{Method: "tools/list", Code: -32602}, tool.ErrNotSent) {
		t.Error("a refused listing reads as a call not sent")
	}
}
