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

// A connection another chat asked for, still waiting, says so to Coach: a piano teacher's taf was given the name and the
// connection an earlier chat had left (22 Dec). One the account has stays as listed, whoever asked: its sign-in is reused.
func TestAConnectionAnotherChatAskedForSaysSo(t *testing.T) {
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
	marked := func(ctx context.Context, in string) (ids []string, text string) {
		t.Helper()
		res, err := tl.Call(ctx, json.RawMessage(in))
		if err != nil || res.IsError {
			t.Fatal(err, res.Text)
		}
		var got struct {
			Grants []struct {
				ID        string           `json:"id"`
				Elsewhere string           `json:"asked_elsewhere"`
				Tools     []map[string]any `json:"tools"`
			} `json:"grants"`
		}
		if err := json.Unmarshal([]byte(res.Text), &got); err != nil || len(got.Grants) != 6 {
			t.Fatalf("%v: %s", err, res.Text)
		}
		for _, g := range got.Grants {
			if g.Elsewhere == planque.AskedElsewhere {
				ids = append(ids, g.ID)
			}
			if len(g.Tools) != 1 || g.Tools[0]["amount_scale"] != 2.0 {
				t.Errorf("%s lost what planque said of it: %s", g.ID, res.Text)
			}
		}
		return ids, res.Text
	}
	inChat := run.WithRef(context.Background(), run.Ref{Session: "ses_chat01", Run: "run_1"})
	if ids, _ := marked(inChat, `{"action":"grants"}`); strings.Join(ids, ",") != "g_wait,g_signed" {
		t.Errorf("said to be another chat's: %v", ids)
	}
	// With no chat named, and in a taf's own list, planque marks every grant as not asked here: that says nothing.
	if ids, text := marked(context.Background(), `{"action":"grants"}`); len(ids) != 0 || text != list {
		t.Errorf("no chat: %v", ids)
	}
	if ids, text := marked(inChat, `{"action":"grants","agent":"refunds-a1"}`); len(ids) != 0 || text != list {
		t.Errorf("a taf's own list: %v", ids)
	}
}
