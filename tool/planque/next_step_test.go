package planque_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// A job over two shops took a person five yeses (23 Dec): each app's tools were shown for approval before Coach had met
// the draft, whose one approval connects them all. So each answer says what follows it, from what planque says of the
// connection: its sign-in alone, then the draft. What a draft's approval can't carry is approved by itself, as before.
func TestAnAppsCardIsItsSignInAndItsToolsWaitForTheDraft(t *testing.T) {
	const job = `"job_connection":{"grant":"grt_1","digest":"d","app":"Shop","tools":["take_payment"]}`
	for name, c := range map[string]struct{ in, answer, next string }{
		"an app to sign in to": {`{"action":"request","entry":"connector:composio:shop","agent":"a1","taf_name":"T"}`,
			`{"grant":{"id":"grt_1","status":"pending","request":{"tools":[]}},"needs_key":false}`, planque.ToTheSignIn},
		"a vendor's own server": {`{"action":"request","server":"https://mcp.shop.example","agent":"a1","taf_name":"T"}`,
			`{"id":"grt_1","status":"pending","request":{"tools":[]}}`, planque.ToTheSignIn},
		"with what Coach reads while it sets up": {`{"action":"request","entry":"connector:composio:shop","agent":"a1","taf_name":"T"}`,
			`{"id":"grt_1","status":"pending","request":{"tools":[{"tool":"LIST_SHOPS","setup_reads":true}]}}`, planque.ToTheSignIn},
		"its tools set": {`{"action":"tools","grant":"grt_1","tools":[{"tool":"PAY","title":"Take a payment"}]}`,
			`{"id":"grt_1","status":"pending","signed_in":true,"declared":true,"request":{"tools":[{"tool":"PAY"}]},` + job + `}`, planque.ToTheDraft},
		"a sign-in the account has": {`{"action":"request","reuse":"grt_0","agent":"a1","taf_name":"T","tools":[{"tool":"PAY","title":"Take a payment"}]}`,
			`{"id":"grt_1","status":"pending","signed_in":true,"declared":true,"request":{"tools":[{"tool":"PAY"}]},` + job + `}`, planque.ToTheDraft},
		"a key": {`{"action":"request","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example","auth":{"in":"header","name":"K"}},"agent":"a1","taf_name":"T","tools":[{"tool":"PAY","title":"Take a payment"}]}`,
			`{"id":"grt_1","status":"pending","declared":true,"request":{"kind":"api_key","tools":[{"tool":"PAY"}]}}`, ""},
		"tools set that no draft can name": {`{"action":"tools","grant":"grt_1","tools":[{"tool":"PAY","title":"Take a payment"}]}`,
			`{"id":"grt_1","status":"pending","signed_in":true,"request":{"tools":[{"tool":"PAY"}]}}`, ""},
		"signed in": {`{"action":"status","grant":"grt_1"}`, `{"id":"grt_1","status":"listed","signed_in":true,"request":{"tools":[]}}`, planque.ToItsTools},
		"connected": {`{"action":"status","grant":"grt_1"}`, `{"id":"grt_1","status":"connected","signed_in":true,"request":{"tools":[{"tool":"PAY"}]}}`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(c.answer))
		}))
		text, isErr := call(t, planque.New(srv.URL, "tnt_1", "k_setup", nil), c.in)
		srv.Close()
		var got struct{ ID, Next string }
		if err := json.Unmarshal([]byte(text), &got); err != nil || isErr || got.ID != "grt_1" || got.Next != c.next {
			t.Errorf("%s: next %q, want %q (%s)", name, got.Next, c.next, text)
		}
	}
	// And an answer with no next is an approval's only while it's pending: a connected one waits for nobody.
	if d := planque.New("https://planque.example", "tnt_1", "k_setup", nil).Spec().Description; !strings.Contains(d, "A pending one with no next waits for the owner's approval") {
		t.Errorf("what an answer without next means isn't said of a pending one alone")
	}
}
