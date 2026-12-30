package planque_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool/planque"
)

// Every request that makes a grant carries the chat that asks for it, as the
// runner names it, so a chat's delete can end what it asked for (planque's
// session agents). Never a session the model writes: a "session" in its
// input is ignored, and with no run nothing is added.
func TestARequestCarriesTheRunnersSessionNeverTheModels(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL+"/", "tnt_1", "k_setup", nil)
	ctx := run.WithRef(context.Background(), run.Ref{Session: "ses_chat01", Run: "run_1"})
	sent := func(in string) map[string]any {
		t.Helper()
		if _, err := tl.Call(ctx, json.RawMessage(in)); err != nil {
			t.Fatal(err)
		}
		seenMu.Lock()
		last := (*seen)[len(*seen)-1]
		seenMu.Unlock()
		var body map[string]any
		if err := json.Unmarshal([]byte(last[strings.Index(last, "{"):]), &body); err != nil {
			t.Fatalf("%s: %v", last, err)
		}
		return body
	}
	tools := `"tools":[{"tool":"list_charges","title":"List charges","name":"list_charges","read_only":true}]`
	for name, in := range map[string]string{
		"by server": `{"action":"request","server":"https://mcp.stripe.com","agent":"refunds-a1",` + tools + `,"session":"ses_model"}`,
		"by entry":  `{"action":"request","entry":"connector:composio:quickbooks","agent":"invoices-a1","session":"ses_model"}`,
		"reuse":     `{"action":"request","reuse":"grt_old","agent":"refunds-a1","tools":[],"session":"ses_model"}`,
		"browser": `{"action":"request","entry":"` + planque.BrowserEntry + `","agent":"shop-a1","browser":{"sites":["shop.example"]},` +
			`"tools":[{"tool":"browse_open","title":"Open a page"}],"session":"ses_model"}`,
	} {
		if got := sent(in)["session"]; got != "ses_chat01" {
			t.Errorf("%s: session %v, want the runner's", name, got)
		}
	}

	// With no run, nothing is added; neither is a session planque wouldn't take.
	if _, err := tl.Call(context.Background(), json.RawMessage(`{"action":"request","entry":"connector:composio:quickbooks","agent":"invoices-a1"}`)); err != nil {
		t.Fatal(err)
	}
	seenMu.Lock()
	last := (*seen)[len(*seen)-1]
	seenMu.Unlock()
	if strings.Contains(last, `"session"`) {
		t.Errorf("a request with no run carries a session: %s", last)
	}
	odd := run.WithRef(context.Background(), run.Ref{Session: "not an id", Run: "run_2"})
	if _, err := tl.Call(odd, json.RawMessage(`{"action":"request","entry":"connector:composio:quickbooks","agent":"invoices-a1"}`)); err != nil {
		t.Fatal(err)
	}
	seenMu.Lock()
	last = (*seen)[len(*seen)-1]
	seenMu.Unlock()
	if strings.Contains(last, `"session"`) {
		t.Errorf("a session planque wouldn't take was sent: %s", last)
	}
}

// Listing the grants it asked for, Setup names the runner's chat, so planque marks each one this chat asked
// (asked_here). Never a session the model writes, and none with no run or one planque wouldn't take; a taf's own
// list (grants {agent}) is by its agent, as before.
func TestAskedGrantsNameTheRunnersChat(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"grants":[]}`))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	last := func(ctx context.Context, in string) string {
		t.Helper()
		if _, err := tl.Call(ctx, json.RawMessage(in)); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		return asked[len(asked)-1]
	}
	inChat := run.WithRef(context.Background(), run.Ref{Session: "ses_chat01", Run: "run_1"})
	if got := last(inChat, `{"action":"grants","session":"ses_model"}`); !strings.Contains(got, "/asked-grants?session=ses_chat01") {
		t.Errorf("in a chat: %s", got)
	}
	for name, ctx := range map[string]context.Context{
		"no run":                    context.Background(),
		"a session planque refuses": run.WithRef(context.Background(), run.Ref{Session: "not an id", Run: "run_2"}),
	} {
		if got := last(ctx, `{"action":"grants","session":"ses_model"}`); strings.Contains(got, "session=") {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := last(inChat, `{"action":"grants","agent":"refunds-a1"}`); strings.Contains(got, "session=") || !strings.Contains(got, "/agents/refunds-a1/grants") {
		t.Errorf("a taf's own list: %s", got)
	}
}

// A connection another chat asked for is listed in a new chat as planque gives it, its asked_here false the one fact of
// it, and nothing that tells Coach to raise it: each conversation starts new. Left out, it would be asked for, or signed
// in to, a second time. A piano teacher's taf was once given the name and connection an earlier chat had left.
func TestAConnectionAnotherChatAskedForIsListedAsPlanqueSaysIt(t *testing.T) {
	grant := func(id, status, here string) string {
		return `{"id":"` + id + `","agent":"a-` + id + `","agent_name":"Job deposits","vendor":"Stripe","status":"` + status + `","tools":[{"tool":"charge","amount_scale":2}]` + here + `}`
	}
	list := `{"grants":[` + strings.Join([]string{
		grant("g_here", "pending", `,"asked_here":true`), grant("g_wait", "pending", `,"asked_here":false`), grant("g_signed", "signed_in", `,"asked_here":false`),
		grant("g_has", "connected", `,"asked_here":false`), grant("g_listed", "listed", `,"asked_here":false`), grant("g_unmarked", "pending", ""),
	}, ",") + `]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(list))
	}))
	t.Cleanup(srv.Close)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	inChat := run.WithRef(context.Background(), run.Ref{Session: "ses_chat01", Run: "run_1"})
	if res, err := tl.Call(inChat, json.RawMessage(`{"action":"grants"}`)); err != nil || res.IsError || res.Text != list {
		t.Errorf("in a chat: listed as %s (%v)", res.Text, err)
	}
	// With no chat named, planque marks every grant as not asked here: that says nothing, so nothing of it goes on.
	for name, ctx := range map[string]context.Context{
		"no chat":                   context.Background(),
		"a session planque refuses": run.WithRef(context.Background(), run.Ref{Session: "not an id", Run: "run_2"}),
	} {
		for _, ask := range []string{`{"action":"grants"}`, `{"action":"grants","agent":"a-g_wait"}`} {
			res, err := tl.Call(ctx, json.RawMessage(ask))
			if err != nil || res.IsError || strings.Contains(res.Text, "asked_here") || strings.Count(res.Text, `"id":`) != 6 || !strings.Contains(res.Text, `"amount_scale":2`) {
				t.Errorf("%s, %s: listed as %s (%v)", name, ask, res.Text, err)
			}
		}
	}
	// A taf's own list, in a chat, keeps it as planque gives it.
	if res, err := tl.Call(inChat, json.RawMessage(`{"action":"grants","agent":"a-g_wait"}`)); err != nil || res.IsError || strings.Count(res.Text, `"asked_here":false`) != 4 {
		t.Errorf("a taf's own list in a chat: %s (%v)", res.Text, err)
	}
	// What the field is, the tool says once, as a fact.
	if d := tl.Spec().Description; !strings.Contains(d, "asked_here false where another chat of this person's asked for it") || strings.Contains(d, "ask whether they want to go on") {
		t.Errorf("the grants list's words: %s", d)
	}
}
