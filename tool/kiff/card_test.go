package kiff_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kiff/agents/tool/kiff"
)

// What another agent's Cards let it do is KIFF's own answer, asked for by that agent's id; and a Card that KIFF couldn't read,
// or said nothing of, is an error, never a Card with nothing on it.
func TestCardsOfIsWhatKIFFSaysOfThatAgent(t *testing.T) {
	for name, c := range map[string]struct {
		result string
		want   string
	}{
		"its Cards":        {`{"content":[{"type":"text","text":"Agent agt_9's Cards.\n- GetCharges: runs."}]}`, "Agent agt_9's Cards.\n- GetCharges: runs."},
		"no such agent":    {`{"isError":true,"content":[{"type":"text","text":"There is no agent agt_9 on this account."}]}`, ""},
		"an empty answer":  {`{"content":[]}`, ""},
		"a line of spaces": {`{"content":[{"type":"text","text":" "}]}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var asked string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var msg struct {
					ID     *int64          `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&msg)
				if msg.ID == nil {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				result := json.RawMessage(`{}`)
				if msg.Method == "tools/call" {
					asked, result = string(msg.Params), json.RawMessage(c.result)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
			}))
			defer srv.Close()
			got, err := kiff.New(srv.URL, testKey, srv.Client()).CardsOf(context.Background(), "agt_9")
			if got != c.want || (err == nil) != (c.want != "") {
				t.Errorf("said %q, %v; want %q", got, err, c.want)
			}
			if asked != `{"arguments":{"agent":"agt_9"},"name":"kiff_card"}` {
				t.Errorf("asked %s", asked)
			}
		})
	}
}
