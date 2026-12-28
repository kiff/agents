package kiff_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/kiff"
)

// unwaitedGateway is a gateway that says whether it opens no card for a call
// that nobody waits for, refuses each call with reasons, and keeps the header
// each message came with, by its method.
func unwaitedGateway(t *testing.T, honours bool, reasons any) (*httptest.Server, map[string][]string) {
	t.Helper()
	seen := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		seen[msg.Method] = append(seen[msg.Method], r.Header.Get("KIFF-Nobody-Waits"))
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"experimental": map[string]any{"dev.kiff/nobody-waits": honours}}}
		if msg.Method == "tools/call" {
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Not made."}}, "isError": true,
				"_meta": map[string]any{kiff.MetaKey: map[string]any{"state": "refused", "reasons": reasons}}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

// KIFF is told that nobody waits for a call only by the runtime's mark, on the
// call alone, and only where it said it opens no card for one. The call's
// own arguments never say it.
func TestKIFFIsToldThatNobodyWaits(t *testing.T) {
	for _, c := range []struct {
		name            string
		honours, marked bool
		header, code    string
	}{
		{"a check's read", true, true, "1", tool.NotMadeAsksFirst},
		{"a run's own read", true, false, "", ""},
		{"a gateway that doesn't know it", false, true, "", tool.NotMadeAsksFirst},
	} {
		srv, seen := unwaitedGateway(t, c.honours, []string{"asks_first"})
		callCtx := context.Background()
		if c.marked {
			callCtx = run.WithNobodyWaiting(callCtx)
		}
		got, err := kiff.New(srv.URL, testKey, srv.Client()).Call(callCtx, "mail_list", json.RawMessage(`{"KIFF-Nobody-Waits":"1","nobody_waits":true}`))
		if err != nil || got.State != tool.StateRefused || got.NotMade != c.code {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
		if h := seen["tools/call"]; len(h) != 1 || h[0] != c.header || seen["initialize"][0] != "" {
			t.Errorf("%s: headers %v, want %q on the call alone", c.name, seen, c.header)
		}
	}
}

// Reasons of another shape, or more than one, are no code, and never fail the
// call.
func TestReasonsThatArentOneCodeAreNone(t *testing.T) {
	for _, reasons := range []any{nil, "asks_first", []string{}, []string{"asks_first", "count_spent"}, map[string]any{"a": 1}} {
		srv, _ := unwaitedGateway(t, true, reasons)
		got, err := kiff.New(srv.URL, testKey, srv.Client()).Call(run.WithNobodyWaiting(context.Background()), "mail_list", nil)
		if err != nil || got.State != tool.StateRefused || got.NotMade != "" {
			t.Errorf("%v: %+v, %v", reasons, got, err)
		}
	}
}
