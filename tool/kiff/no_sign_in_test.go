package kiff_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// A tool KIFF's gateway lists as on a server that asks no sign-in says so (tool.NoSignIn), by KIFF's _meta alone: true is the
// only word that counts, so a string, or no mark, is a tool like any other.
func TestAToolOnAServerWithNoSignInIsToldByKIFFsListing(t *testing.T) {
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
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
		case "tools/list":
			tools := []any{}
			for name, meta := range map[string]any{"ask_question": true, "ask_twice": "true", "list_pages": nil} {
				m := map[string]any{}
				if meta != nil {
					m[kiff.MetaNoSignIn] = meta
				}
				tools = append(tools, map[string]any{"name": name, "inputSchema": map[string]any{"type": "object"}, "_meta": m})
			}
			result = map[string]any{"tools": tools}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	tools, err := kiff.New(srv.URL, testKey, srv.Client()).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range tools {
		got[tl.Spec().Name] = tool.NoSignIn(tl)
	}
	if len(got) != 3 || !got["ask_question"] || got["ask_twice"] || got["list_pages"] {
		t.Fatalf("no sign-in by tool: %v; want ask_question alone", got)
	}
}
