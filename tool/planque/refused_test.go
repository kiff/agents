package planque_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool/planque"
)

// refusing is a planque that answers every request with one refusal, and keeps the addresses it was asked at.
func refusing(t *testing.T, status int) (*planque.Tool, *[]string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		asked = append(asked, r.URL.RequestURI())
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"PostRefunds: amount_scale needs an amount_unit","code":"amount_unit"}`))
	}))
	t.Cleanup(srv.Close)
	return planque.New(srv.URL, "tnt_1", "k_setup", nil), &asked
}

// A request refused for what's in it comes back whole beside planque's words: only what's named there is put right.
func TestARefusedRequestComesBackAsItWasSent(t *testing.T) {
	const tools = `[{"tool":"PostRefunds","title":"Refund a payment","amount_argument":"amount","amount_scale":2},{"tool":"GetCharges","title":"Look at the payments","read_only":true}]`
	for _, ask := range []string{
		`{"action":"request","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}},"agent":"refunds-k7q3x9xz","tools":` + tools + `}`,
		`{"action":"tools","grant":"grt_1","tools":` + tools + `}`,
	} {
		tl, _ := refusing(t, http.StatusBadRequest)
		if text, isErr := call(t, tl, ask); !isErr || !strings.Contains(text, "amount_scale needs an amount_unit") || !strings.Contains(text, tools) {
			t.Errorf("the refusal reads %q", text)
		}
		// Refused for something else, nothing was said of the tools.
		tl, _ = refusing(t, http.StatusConflict)
		if text, isErr := call(t, tl, ask); !isErr || strings.Contains(text, tools) {
			t.Errorf("the refusal reads %q", text)
		}
	}
	// One that connects first has no tools to give back.
	tl, _ := refusing(t, http.StatusBadRequest)
	if text, _ := call(t, tl, `{"action":"request","server":"https://mcp.example","name":"Refunds","taf_name":"Refunds"}`); strings.Contains(text, "as you sent them") {
		t.Errorf("the refusal reads %q", text)
	}
}

// planque is told which chat a guide is for only where the chat gets it whole.
func TestAGuidesChatIsSaidWhereItsHandedOver(t *testing.T) {
	tl, asked := refusing(t, http.StatusNotFound)
	if _, err := tl.Call(run.WithRef(context.Background(), run.Ref{Session: "sess_bench_1"}), json.RawMessage(`{"action":"guide","entry":"stripe"}`)); err != nil {
		t.Fatal(err)
	}
	call(t, tl, `{"action":"guide","entry":"stripe"}`)
	if got := strings.Join(*asked, " "); got != "/v1/accounts/tnt_1/catalog/stripe/guide?session=sess_bench_1 /v1/accounts/tnt_1/catalog/stripe/guide" {
		t.Errorf("asked %s", got)
	}
}
