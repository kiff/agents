package planque_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// An app connected first by its entry takes Setup's reads in its first
// request, approved with the sign-in; a server's request can't, and a
// malformed list never leaves the tool. Tools the owner declined are
// withdrawn from KIFF by their grant.
func TestSetupReadsWithTheSignInAndAWithdrawal(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/accounts/tnt_1/catalog/stripe@1/grants":
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"grant":{"id":"grt_5","status":"pending","text":"Connect Stripe…"},"needs_key":false}`))
		case r.URL.Path == "/v1/accounts/tnt_1/grants/grt_5/tools" && r.Method == http.MethodDelete:
			w.Write([]byte(`{"id":"grt_5","status":"connected","tools":["stripe_api_details_x"]}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no such route"}`))
		}
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)

	text, isErr := call(t, tl, `{"action":"request","entry":"stripe@1","agent":"refunds-a1","setup_reads":["stripe_api_details","list_accounts"]}`)
	if isErr || seen[0] != `POST /v1/accounts/tnt_1/catalog/stripe@1/grants {"agent":"refunds-a1","setup_reads":["stripe_api_details","list_accounts"]}` {
		t.Fatalf("request with setup reads: %s %v", text, seen)
	}
	for _, bad := range []string{
		`{"action":"request","server":"https://mcp.example","agent":"refunds-a1","tools":[{"tool":"list_charges","title":"List charges"}],"setup_reads":["stripe_api_details"]}`,
		`{"action":"request","reuse":"grt_1","agent":"refunds-a1","tools":[],"setup_reads":["stripe_api_details"]}`,
		`{"action":"request","entry":"stripe@1","agent":"refunds-a1","setup_reads":["a","a"]}`,
		`{"action":"request","entry":"stripe@1","agent":"refunds-a1","setup_reads":[" a"]}`,
		`{"action":"request","entry":"stripe@1","agent":"refunds-a1","setup_reads":["a","b","c","d","e","f","g","h","i","j","k"]}`,
	} {
		if text, isErr := call(t, tl, bad); !isErr {
			t.Errorf("not refused: %s → %s", bad, text)
		}
	}
	// The request, then its app's guide looked up: nothing refused reached planque.
	if len(seen) != 2 || !strings.HasSuffix(seen[1], "/catalog/stripe@1/guide ") {
		t.Fatalf("a refused ask reached planque: %v", seen)
	}
	// A server connected first takes them too, approved with the sign-in (the Eval's setup connects by server).
	// (This fake answers no grants route: what matters is what reached planque.)
	if text, _ := call(t, tl, `{"action":"request","server":"https://mcp.example","agent":"refunds-a1","setup_reads":["stripe_api_details","list_accounts"]}`); seen[len(seen)-1] != `POST /v1/accounts/tnt_1/grants {"agent":"refunds-a1","server":"https://mcp.example","setup_reads":["stripe_api_details","list_accounts"],"tools":[]}` {
		t.Fatalf("a server's setup_reads: %s %v", text, seen)
	}

	text, isErr = call(t, tl, `{"action":"withdraw","grant":"grt_5"}`)
	if isErr || !strings.Contains(text, `"status":"connected"`) || seen[len(seen)-1] != "DELETE /v1/accounts/tnt_1/grants/grt_5/tools " {
		t.Fatalf("withdraw: %s %v", text, seen)
	}
	if _, isErr := call(t, tl, `{"action":"withdraw"}`); !isErr {
		t.Fatal("a withdrawal with no grant wasn't refused")
	}
	if d := tl.Spec().Description; !strings.Contains(d, "Their no on that card ends what it asked for as well: status says what's left.") || strings.Contains(d, "Declined, withdraw") {
		t.Errorf("the description leaves a declined request for Coach to end: %s", d)
	}
}
