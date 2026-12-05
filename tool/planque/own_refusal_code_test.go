package planque

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/kiff/agents/tool"
)

// The planque tool's own refusals of how the agent asked carry the code that
// says so, as planque's own do: a request with no app or with two ways to ask,
// a tool the catalog has no name for, and a search that stopped short. Nothing
// reached planque, and the agent asks again.
func TestTheToolsOwnRefusalsOfTheRequestCarryACode(t *testing.T) {
	tl := New("http://planque.invalid", "tnt_1", "k_setup", nil)
	for _, in := range []string{
		`{"action":"request","name":"review-summaries","taf_name":"Review summaries"}`,
		`{"action":"request","agent":"a","server":"mcp.example.com","api":"vendor-key"}`,
	} {
		r, err := tl.Call(context.Background(), json.RawMessage(in))
		if err != nil || !r.IsError || r.Code != tool.CodeCoachRequest {
			t.Errorf("%s: %+v %v", in, r, err)
		}
	}

	unknown := catalogFixture(t, func(*http.Request) (int, string) {
		return 200, pageJSON([]map[string]any{{"name": "list_transactions", "read_only": true}}, "")
	})
	r, err := unknown.Call(context.Background(), json.RawMessage(`{"action":"catalog","grant":"grant-example","tool":"list_bank_accounts"}`))
	if err != nil || !r.IsError || r.Code != tool.CodeCoachRequest {
		t.Errorf("no tool named: %+v %v", r, err)
	}

	paged := catalogFixture(t, func(r *http.Request) (int, string) {
		var n int
		fmt.Sscanf(r.URL.Query().Get("cursor"), "%d", &n)
		next := fmt.Sprint(n + 1)
		if n == 20 {
			next = ""
		}
		return 200, pageJSON([]map[string]any{{"name": fmt.Sprintf("tool_%d", n)}}, next)
	})
	r, err = paged.Call(context.Background(), json.RawMessage(`{"action":"catalog","grant":"grant-example","tool":"tool_20"}`))
	if err != nil || !r.IsError || r.Code != tool.CodeCoachRequest {
		t.Errorf("incomplete search: %+v %v", r, err)
	}
	// A catalog read that found what it was asked carries no code.
	r, err = paged.Call(context.Background(), json.RawMessage(`{"action":"catalog","grant":"grant-example","tool":"tool_0"}`))
	if err != nil || r.IsError || r.Code != "" {
		t.Errorf("found: %+v %v", r, err)
	}
}
