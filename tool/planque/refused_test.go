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

// A managed app's sign-in used again takes its tools in a second request: refused there, they come back the same.
func TestARefusedReuseComesBackAsItWasSent(t *testing.T) {
	const tools = `[{"tool":"GMAIL_LIST","title":"Look at the mails","read_only":true}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"id":"grt_1","entry":"connector:composio:gmail"}`))
		case strings.HasSuffix(r.URL.Path, "/tools"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"GMAIL_LIST: no such tool","code":"tool_unknown"}`))
		default:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"grt_2","agent":"mails-k7q3x9xz"}`))
		}
	}))
	defer srv.Close()
	text, isErr := call(t, planque.New(srv.URL, "tnt_1", "k_setup", nil), `{"action":"request","reuse":"grt_1","agent":"mails-k7q3x9xz","tools":`+tools+`}`)
	if !isErr || !strings.Contains(text, "no such tool") || !strings.Contains(text, tools) {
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

	// A search may leave a guide out for want of room, so it names no chat. A connection brings its app's guide whole.
	for ask, want := range map[string]string{
		`{"action":"search","q":"email"}`:                                                  "",
		`{"action":"request","entry":"connector:composio:gmail","agent":"mails-k7q3x9xz"}`: "session=sess_bench_1",
	} {
		said, read := "", false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/guide"):
				said, read = r.URL.RawQuery, true
				_, _ = w.Write([]byte(`{"entry":"connector:composio:gmail","app":"gmail","guide":"Keep the thread id."}`))
			case strings.HasSuffix(r.URL.Path, "/grants"):
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"grant":{"id":"grt_1"}}`))
			default:
				_, _ = w.Write([]byte(`{"tools":[{"entry":"connector:composio:gmail","slug":"GMAIL_LIST"}]}`))
			}
		}))
		_, err := planque.New(srv.URL, "tnt_1", "k_setup", nil).Call(run.WithRef(context.Background(), run.Ref{Session: "sess_bench_1"}), json.RawMessage(ask))
		srv.Close()
		if err != nil || !read || said != want {
			t.Errorf("%s: read %v, said %q, %v; want %q", ask, read, said, err, want)
		}
	}
}

// The mark that planque asks for beside an app's guide has its field in the tool: with none, it was sent beside the request,
// and dropped in silence.
func TestTheGuidesMarkHasItsField(t *testing.T) {
	var in struct {
		Properties struct {
			API struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"api"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).Spec().InputSchema, &in); err != nil || in.Properties.API.Properties["guide"] == nil {
		t.Errorf("api has no guide: %v", err)
	}
}
