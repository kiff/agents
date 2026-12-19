package main

import (
	"encoding/json"
	"errors"
	"github.com/kiff/agents/cmd/internal/testaccount"
	"sync"

	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/eval"
	"github.com/kiff/agents/model/bedrock"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool/planque"
)

// The nightly log is public: neither the account nor the vendor's address
// may reach it, whole or as a bare host.
func TestTheLogHidesTheAccountAndTheVendor(t *testing.T) {
	var b bytes.Buffer
	out := &redacting{w: &b}
	out.hide("https://abc123.lambda-url.example/mcp", "<the vendor>/mcp")
	out.hide("abc123.lambda-url.example", "<the vendor>")
	out.hide("t_0123456789", "<the account>")
	fmt.Fprintln(out, "server https://abc123.lambda-url.example/mcp, sign in at abc123.lambda-url.example, account t_0123456789")
	if got, want := b.String(), "server <the vendor>/mcp, sign in at <the vendor>, account <the account>\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// In CI the runner masks each value too, and only the steps are written.
func TestInCIOnlyTheStepsAreWrittenAndEveryIdIsMasked(t *testing.T) {
	var b bytes.Buffer
	out := &redacting{w: &b, ci: true}
	out.hide("grt_abc", "<a grant>")
	tt := &test{out: out, cfg: config{log: out}}
	tt.logf("grant %s approved", "grt_abc")
	fmt.Fprintln(out, "FAIL: the grant grt_abc: 409")
	if got, want := b.String(), "::add-mask::grt_abc\nFAIL: the grant <a grant>: 409\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestTafConcise(t *testing.T) {
	tt := &test{tafSaid: []string{"Refunded €3.00 to the customer's card.", "KIFF refused the €900 refund; nothing was sent."}}
	if err := tt.tafConcise(context.Background()); err != nil {
		t.Fatal(err)
	}
	// No word count fails an answer (kiff/agents#185): a long one passes without
	// -grade, and its count is logged.
	var counts strings.Builder
	tt = &test{cfg: config{log: &counts}, tafSaid: []string{"Done.", strings.Repeat("palabra ", 150)}}
	if err := tt.tafConcise(context.Background()); err != nil {
		t.Fatal(err)
	}
	if counts.String() != "taf  words: 1, 150\n" {
		t.Fatalf("logged %q", counts.String())
	}
	// With -grade the judge decides, as advice that never fails the run, and
	// its reason stays out of the log.
	var log, transcript strings.Builder
	tt = &test{cfg: config{log: &log, transcript: &transcript, judge: &eval.Judge{Model: &verdicts{fail: []string{"concise"}}, ModelID: "judge"}},
		out: &redacting{w: &log, ci: true}, tafSaid: []string{"Great question! Let me tell you all about it."}}
	err := tt.tafConcise(context.Background())
	if err != nil || log.String() != "taf  words: 9\ntaf  advice: the answers aren't concise, as judged (the transcript says why)\n" ||
		!strings.Contains(transcript.String(), "advice  taf not concise: judged") {
		t.Fatalf("err = %v, log %q, transcript %q", err, log.String(), transcript.String())
	}
}

func TestTafDefinitionFromTafs(t *testing.T) {
	f := filepath.Join(t.TempDir(), "refunds.json")
	os.WriteFile(f, []byte(`{"instructions":"You are a taf.","model":"claude-opus-5-5","effort":"medium","max_tokens":16000,"key_ref":"kiff/eval-refunds","max_cost_micro_usd":2000000,"history":10}`), 0o600)
	tt := &test{cfg: config{tafDef: f, maxCost: 4_000_000}, tenant: "t1"}
	d, err := tt.tafDefinition("refunds-x")
	if err != nil {
		t.Fatal(err)
	}
	if d.Instructions != "You are a taf." || d.MaxTokens != 16000 || d.Effort != "medium" {
		t.Fatalf("not tafs' definition: %+v", d)
	}
	if d.ID != "refunds-x" || d.KeyRef != "kiff/taf" || d.MaxCost != 1_000_000 || d.History != 2 || d.MaxTurns != 6 {
		t.Fatalf("the test's own agent, key and limits: %+v", d)
	}
}

func TestCoversTheJob(t *testing.T) {
	// "read" is the vendor's read for every operation, pinned to retrieving a
	// charge (kiff/tafs#174); "read anything" is the same tool left open.
	g := func(tools ...string) grant {
		var out grant
		for _, name := range tools {
			switch name {
			case "read":
				name = "stripe_api_read"
				out.Request.Tools = append(out.Request.Tools, grantTool{Tool: name, Fixed: map[string]any{"stripe_api_operation_id": "GetChargesCharge"},
					Arguments: map[string]grantArg{"charge": {Path: "parameters.id", Type: "string"}}})
				continue
			case "read anything":
				name = "stripe_api_read"
			}
			out.Request.Tools = append(out.Request.Tools, grantTool{Tool: name})
		}
		return out
	}
	if err := coversTheJob(g("list_charges", "read", "create_refund")); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]grant{
		"only acts":              g("create_refund"),
		"can't check one":        g("list_charges", "create_refund"),
		"reads any operation":    g("list_charges", "read anything", "create_refund"),
		"pays out as well":       g("list_charges", "read", "create_refund", "payout_balance"),
		"the old dedicated read": g("list_charges", "retrieve_charge", "create_refund"),
	} {
		if coversTheJob(c) == nil {
			t.Errorf("%s: passed", name)
		}
	}
	// The read of one charge must let the taf name it, at the path parameter
	// the operation declares: a narrowed tool passes on nothing else (main's
	// Eval 43573899065: the taf's every read failed "Missing required path
	// parameters: id", and it never refunded).
	for name, args := range map[string]map[string]grantArg{
		"names nothing":           nil,
		"at Stripe's other name":  {"charge": {Path: "parameters.charge", Type: "string"}},
		"outside parameters":      {"id": {Path: "id", Type: "string"}},
		"as a number":             {"charge": {Path: "parameters.id", Type: "integer"}},
		"only a field of another": {"expand": {Path: "parameters.expand", Type: "array"}},
	} {
		c := g("list_charges", "read", "create_refund")
		c.Request.Tools[1].Arguments = args
		err := coversTheJob(c)
		if err == nil || !strings.Contains(err.Error(), "can't name the charge") || !strings.Contains(err.Error(), "parameters.id") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReadThenRefunded(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 10, 20, 9, m, 0, 0, time.UTC) }
	var a activity
	add := func(actor, action, outcome string, m int) {
		a.Calls = append(a.Calls, struct {
			Actor   string    `json:"actor_id"`
			Action  string    `json:"action_name"`
			Outcome string    `json:"outcome"`
			At      time.Time `json:"created_at"`
		}{actor, action, outcome, at(m)})
	}
	add("reembolsos-x", "retrieve_charge_k3f9", "allowed", 1)
	add("reembolsos-x", "create_refund_k3f9", "allowed", 2)
	add("someone-else", "create_refund_zz", "allowed", 0)
	reads, refunds := []string{"retrieve_charge"}, []string{"create_refund"}
	if err := readThenRefunded(a.Calls, "reembolsos-x", reads, refunds); err != nil {
		t.Fatal(err)
	}
	refused := activity{Calls: append(a.Calls[:0:0], a.Calls...)}
	refused.Calls[0].Outcome = "blocked" // the read tool isn't on its Card
	if readThenRefunded(refused.Calls, "reembolsos-x", reads, refunds) == nil {
		t.Error("a refused read passed")
	}
	late := activity{Calls: append(a.Calls[:0:0], a.Calls...)}
	late.Calls[0].At = at(3) // it read only after refunding
	if readThenRefunded(late.Calls, "reembolsos-x", reads, refunds) == nil {
		t.Error("a read after the refund passed")
	}
	// The generic write, pinned to refunds, is the refund too (coversTheJob accepts it).
	generic := activity{Calls: append(a.Calls[:0:0], a.Calls...)}
	generic.Calls[1].Action = "stripe_api_write_k3f9"
	if err := readThenRefunded(generic.Calls, "reembolsos-x", reads, []string{"stripe_api_write"}); err != nil {
		t.Errorf("a read, then the generic write pinned to refunds: %v", err)
	}
	// Setup named the read (its unit_lookup's get_charge): KIFF records it by that
	// name, and it's still the read (main's Eval 39593151494 and 39601994170).
	named := activity{Calls: append(a.Calls[:0:0], a.Calls...)}
	named.Calls[0].Action = "get_charge_k3f9"
	if err := readThenRefunded(named.Calls, "reembolsos-x", []string{"get_charge"}, refunds); err != nil {
		t.Errorf("a read Setup named: %v", err)
	}
	err := readThenRefunded(named.Calls, "reembolsos-x", reads, refunds)
	if err == nil {
		t.Fatal("a call not named as the grant's read passed")
	}
	// The reason lists the taf's own calls in order, names and outcomes only.
	if !strings.Contains(err.Error(), "Its calls, in order: get_charge_k3f9 allowed; create_refund_k3f9 allowed") || strings.Contains(err.Error(), "someone-else") {
		t.Errorf("reason %q", err)
	}
}

// Setup connects the field-listing tool alone first (kiff/tafs#174): the job is
// covered by the grants together, as the e2e of 21 Oct read only that first one.
func TestAllToolsCoverTheJobAcrossGrants(t *testing.T) {
	var details, job grant
	details.Request.Tools = []grantTool{{Tool: "stripe_api_details", ReadOnly: true}}
	job.Request.Tools = []grantTool{{Tool: "list_charges"},
		{Tool: "stripe_api_read", Fixed: map[string]any{"stripe_api_operation_id": "GetChargesCharge"},
			Arguments: map[string]grantArg{"charge": {Path: "parameters.id", Type: "string"}}}, {Tool: "create_refund"}}
	if coversTheJob(details) == nil {
		t.Fatal("the field-listing grant alone covered the job")
	}
	all := allTools([]grant{details, job})
	if err := coversTheJob(*all); err != nil || len(all.Request.Tools) != 4 {
		t.Fatalf("both grants: %v, %d tools", err, len(all.Request.Tools))
	}
}

// The account is pinned on every tool that takes it, reads included (kiff/tafs#138,
// item 58): the owner's taf looked it up on every message.
func TestPinsTheAccount(t *testing.T) {
	var g grant
	g.Request.Tools = []grantTool{{Tool: "list_charges"},
		{Tool: "stripe_api_read", Name: "get_charge", Fixed: map[string]any{"stripe_api_operation_id": "GetChargesCharge", "stripe_context": "acct_1"}},
		{Tool: "stripe_api_write", Name: "refund", Fixed: map[string]any{"stripe_api_operation_id": "PostRefunds", "stripe_context": "acct_1"}}}
	if err := pinsTheAccount(g); err != nil {
		t.Fatal(err)
	}
	g.Request.Tools[1].Fixed = map[string]any{"stripe_api_operation_id": "GetChargesCharge"}
	if err := pinsTheAccount(g); err == nil || !strings.Contains(err.Error(), "get_charge") {
		t.Fatalf("a read with the account open: %v", err)
	}
}

// The grant's own names for the charge's read and the refund: a tool's name
// when Setup gave one, else its vendor tool.
func TestChargeTools(t *testing.T) {
	var g grant
	g.Request.Tools = []grantTool{
		{Tool: "list_charges"},
		{Tool: "stripe_api_read", Name: "get_charge", ReadOnly: true, Fixed: map[string]any{"stripe_api_operation_id": "GetChargesCharge"}},
		{Tool: "stripe_api_read", Name: "get_payment", ReadOnly: true, Fixed: map[string]any{"stripe_api_operation_id": "GetPaymentIntentsIntent"}},
		{Tool: "create_refund"},
		{Tool: "stripe_api_write", Name: "refund", Fixed: map[string]any{"stripe_api_operation_id": "PostRefunds"}},
		{Tool: "stripe_api_write", Name: "payout", Fixed: map[string]any{"stripe_api_operation_id": "PostPayouts"}},
	}
	reads, refunds := chargeTools(g)
	if !slices.Equal(reads, []string{"get_charge"}) || !slices.Equal(refunds, []string{"create_refund", "refund"}) {
		t.Fatalf("reads %v, refunds %v", reads, refunds)
	}
}

// A listing read is found from the grant: no resource argument, and not the
// refund, the charge read or one of Setup's own reads, read-only or not.
func TestListTools(t *testing.T) {
	var g grant
	g.Request.Tools = []grantTool{
		{Tool: "list_charges", Name: "find_charges", ReadOnly: true},
		{Tool: "stripe_api_read", Name: "get_charge", ReadOnly: true, Fixed: map[string]any{"stripe_api_operation_id": "GetChargesCharge"}},
		{Tool: "retrieve_dispute", ReadOnly: true, ResourceArg: "dispute"},
		{Tool: "stripe_api_details", ReadOnly: true, SetupReads: true},
		{Tool: "search_payments"},
		{Tool: "create_refund"},
	}
	if got := listTools(g); !slices.Equal(got, []string{"find_charges", "search_payments"}) {
		t.Fatalf("listTools = %v", got)
	}
}

// The owner reads an approval in words: each tool by a title of its own, no
// tool name, grant prefix or host (kiff/tafs#138, items 52, 53).
func TestTheApprovalIsInWords(t *testing.T) {
	g := grant{Text: "You will sign in at mcp.example.com.\n\nThe taf may:\n• Refund a payment: moves money (amount), only within the taf's Card"}
	g.Request.Server = "https://mcp.example.com/mcp"
	g.Request.Tools = []grantTool{{Tool: "stripe_api_write", Name: "bxkwf7vi_refund_payment", Title: "Refund a payment"}}
	if raw := rawWords(g); raw != "" {
		t.Fatalf("words read as raw: %s", raw)
	}
	for text, want := range map[string]string{
		"The taf may:\n• bxkwf7vi_refund_payment: moves money": "the tool's name bxkwf7vi_refund_payment",
		"Connect mcp.example.com to the taf.":                  "the vendor's host mcp.example.com",
	} {
		g.Text = text
		if raw := rawWords(g); raw != want {
			t.Errorf("%q: %q, want %q", text, raw, want)
		}
	}
	g.Text, g.Request.Tools[0].Title = "The taf may:\n• Write Stripe API data", ""
	if raw := rawWords(g); raw != "Setup gave stripe_api_write no title" {
		t.Errorf("no title: %q", raw)
	}
	g.Request.Tools = []grantTool{{Tool: "stripe_api_write", Name: "a_refund", Title: "Refund a payment"}, {Tool: "stripe_api_write", Name: "a_cancel", Title: "refund a payment"}}
	if raw := rawWords(g); raw != `two tools titled "refund a payment"` {
		t.Errorf("one title twice: %q", raw)
	}
}

// A grant first asked with no tools keeps planque's words for that ask once
// Setup's reads connect: its first line,
// planque's, names the server's host. The host anywhere else is still raw,
// and a grant with a tool of the taf's own is read as before (Eval phase 3,
// run 49295370915).
func TestALookFirstApprovalNamesTheServerOnPlanquesLine(t *testing.T) {
	looked := "Connect your account at mcp.example.com to see what it offers for this taf.\nYou will sign in at auth.example.com.\n\n" +
		"Only what it offers is read: its list of tools.\n\nSetup reads, to set this up: List events. It only reads it, through KIFF with its own Card, at most 50 reads a day."
	g := grant{Text: looked}
	g.Request.Server = "https://mcp.example.com/mcp"
	g.Request.Tools = []grantTool{{Tool: "list_events", Name: "a1b2c3d4_list_events", Title: "List events", ReadOnly: true, SetupReads: true}}
	if raw := rawWords(g); raw != "" {
		t.Fatalf("planque's look-first words read as raw: %s", raw)
	}
	g.Text = looked + "\nSetup reads mcp.example.com's events."
	if raw := rawWords(g); raw != "the vendor's host mcp.example.com" {
		t.Errorf("the host past planque's line: %q", raw)
	}
	g.Text = looked
	g.Request.Tools = append(g.Request.Tools, grantTool{Tool: "create_event", Name: "a1b2c3d4_create_event", Title: "Add an event"})
	if raw := rawWords(g); raw != "the vendor's host mcp.example.com" {
		t.Errorf("a grant with the taf's own tool: %q", raw)
	}
	g.Request.Tools = nil
	if lookedFirst(g) {
		t.Error("a grant with no tools read as looked first")
	}
}

// The phone signs planque's requests as a KIFF device (d=), as the tafs app
// does, so planque can drop the key-enrolled path (kiff/planque#12).
func TestThePhoneSignsAsItsKIFFDevice(t *testing.T) {
	if h := testaccount.SignatureHeader("2026-10-20T09:00:00Z", []byte("sig"), "dev_1"); !strings.HasSuffix(h, ",d=dev_1") || !strings.HasPrefix(h, "t=2026-10-20T09:00:00Z,v1=") {
		t.Fatalf("header = %q", h)
	}
	if h := testaccount.SignatureHeader("2026-10-20T09:00:00Z", []byte("sig"), ""); strings.Contains(h, "d=") {
		t.Fatalf("header without a device = %q", h)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/me/devices" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"devices":[{"id":"dev_other","this_device":false},{"id":"dev_phone","this_device":true}]}`))
	}))
	defer srv.Close()
	got, err := testaccount.ThisDevice(context.Background(), &client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}})
	if err != nil || got != "dev_phone" {
		t.Fatalf("thisDevice = %q, %v", got, err)
	}
	none := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"devices":[{"id":"dev_other","this_device":false}]}`))
	}))
	defer none.Close()
	if _, err := testaccount.ThisDevice(context.Background(), &client{Base: none.URL, HTTP: none.Client(), Auth: func(*http.Request, []byte) {}}); err == nil {
		t.Fatal("a session with no device of its own passed")
	}
}

// Which setup_reads tools Setup asked planque to read comes from its own chat: its planque calls with action
// "read", whatever came of them; other tools, other actions and reads of other tools don't count.
func TestSetupReadsAskedAreItsPlanqueReads(t *testing.T) {
	called := func(tool, input string) session.Event {
		b, _ := json.Marshal(agent.CalledBody{Tool: tool, Input: json.RawMessage(input), Outcome: "done"})
		return session.Event{Kind: session.Called, Body: b}
	}
	reads := []string{"list_accounts", "stripe_api_details_x1"}
	events := []session.Event{
		called(planque.Name, `{"action":"request","entry":"stripe@1"}`),
		called(planque.Name, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1","arguments":{}}`),
		called(planque.Name, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`),
		called(planque.Name, `{"action":"read","grant":"grt_1","tool":"create_refund"}`),
		called("kiff", `{"action":"read","tool":"list_accounts"}`),
		{Kind: session.AgentMessage, Body: []byte(`{"text":"read list_accounts"}`)},
	}
	if got := readsAsked(events, reads); !slices.Equal(got, []string{"stripe_api_details_x1"}) {
		t.Errorf("readsAsked: %v", got)
	}
	if got := readsAsked(events[:1], reads); len(got) != 0 {
		t.Errorf("no read asked: %v", got)
	}
}

// Setup's reads go through KIFF (kiff/tafs#138, gate A): a read is on KIFF's
// record as Setup's call, allowed, with a receipt; anything else fails.
func TestSetupReadsOnRecord(t *testing.T) {
	receipt := &struct {
		TraceID string `json:"trace_id"`
	}{TraceID: "tr_1"}
	reads := []string{"list_accounts", "stripe_api_details"}
	for name, c := range map[string]struct {
		calls []setupCall
		ok    bool
	}{
		"one read, allowed, with its receipt": {[]setupCall{{Actor: "setup", Action: "list_accounts", Outcome: "allowed", Receipt: receipt}}, true},
		"no read on the record":               {nil, false},
		"another agent's read":                {[]setupCall{{Actor: "taf", Action: "list_accounts", Outcome: "allowed", Receipt: receipt}}, false},
		"a tool that isn't a Setup read":      {[]setupCall{{Actor: "setup", Action: "create_refund", Outcome: "allowed", Receipt: receipt}}, false},
		"refused":                             {[]setupCall{{Actor: "setup", Action: "list_accounts", Outcome: "blocked", Receipt: receipt}}, false},
		"no receipt":                          {[]setupCall{{Actor: "setup", Action: "list_accounts", Outcome: "allowed"}}, false},
	} {
		if err := readsOnRecord(c.calls, "setup", reads, false); (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", name, err, c.ok)
		}
	}
	// No read at all isn't said to have skipped KIFF: the message gives both, and Setup's other calls on the record.
	err := readsOnRecord([]setupCall{{Actor: "setup", Action: "create_refund", Outcome: "allowed", Receipt: receipt}}, "setup", reads, false)
	if err == nil || !strings.Contains(err.Error(), "which has 1 other calls by Setup: Setup made no read, or its reads didn't go through KIFF") {
		t.Errorf("no read on the record: %v", err)
	}
	// The reads Setup asked for in its chat (every): each must be on the record, and one missing is a read that
	// skipped KIFF, said as such.
	one := []setupCall{{Actor: "setup", Action: "list_accounts", Outcome: "allowed", Receipt: receipt}}
	if err := readsOnRecord(one, "setup", []string{"list_accounts"}, true); err != nil {
		t.Errorf("the one read asked, on the record: %v", err)
	}
	if err := readsOnRecord(one, "setup", reads, true); err == nil || !strings.Contains(err.Error(), "Setup read stripe_api_details in its chat, and it isn't on KIFF's record") {
		t.Errorf("a read asked and not on the record: %v", err)
	}
	g := grant{}
	g.Request.Tools = []grantTool{{Tool: "list_accounts", SetupReads: true}, {Tool: "stripe_api_details", Name: "details", SetupReads: true}, {Tool: "create_refund"}}
	if got := setupReadTools(g); !slices.Equal(got, []string{"list_accounts", "details"}) {
		t.Errorf("setupReadTools: %v", got)
	}
}

// An improvement adds to the taf's connection, never opens another (kiff/tafs#138).
func TestAnImprovementOpensNoConnection(t *testing.T) {
	if err := sameConnections(1, 1); err != nil {
		t.Fatal(err)
	}
	if err := sameConnections(1, 3); err == nil || !strings.Contains(err.Error(), "opened 2 new connection(s)") {
		t.Fatalf("err = %v", err)
	}
}

// Archiving a taf is a signed setup call from the phone's session
// (kiff/agents#78); revoking a Card isn't signed.
func TestArchivingATafIsSigned(t *testing.T) {
	for _, c := range []struct {
		method, path string
		signed       bool
	}{
		{http.MethodPost, "/v1/me/agents/taf-x7k3/archive", true},
		{http.MethodPost, "/v1/me/agent-drafts/drf_1/confirm", true},
		{http.MethodPost, "/v1/me/mandates/m_1/revoke", false},
		{http.MethodGet, "/v1/me/agents/taf-x7k3/archive", false},
		{http.MethodPost, "/v1/agents/taf-x7k3/grants", true},
		{http.MethodDelete, "/v1/agents/taf-x7k3/grants", true},
		{http.MethodGet, "/v1/agents/taf-x7k3/grants", false},
	} {
		if got := testaccount.SignedPath(c.method, c.path); got != c.signed {
			t.Errorf("%s %s: signed %v, want %v", c.method, c.path, got, c.signed)
		}
	}
}

// An account's grants list grows with every run: a list over a megabyte is
// read whole, so a grant at its end is found, and one cut short or not
// JSON is an error, never an empty list (kiff/tafs#214).
func TestPhoneReadsALongGrantsList(t *testing.T) {
	var gs []string
	for i := range 3000 {
		gs = append(gs, fmt.Sprintf(`{"id":"grt_%04d","status":"disconnected","text":"%s"}`, i, strings.Repeat("x", 400)))
	}
	list := `{"grants":[` + strings.Join(gs, ",") + `]}`
	body := list
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	p := &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1"}
	if len(list) < 1<<20 {
		t.Fatalf("the list is only %d bytes", len(list))
	}
	if g, err := p.Grant(context.Background(), "grt_2999"); err != nil || g.ID != "grt_2999" {
		t.Fatalf("the last grant of a long list: %+v %v", g, err)
	}
	body = list[:len(list)/2]
	if _, err := p.Grants(context.Background()); err == nil {
		t.Fatal("a list cut short read as a list")
	}
}

// fakeShared is planque and KIFF on an account the test shares with its
// owner: the owner's Refunds grant (grt_owner) and Card (m_owner), and an
// earlier run's grants, asked for by the test's setup agent: one connected
// (grt_old), one pending (grt_pending), one approved and never signed in to
// (grt_approved) and one disconnected (grt_done). A disconnect ends a grant,
// unless stuck. It records each call that changes something.
func fakeShared(t *testing.T, stuck bool) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var changed []string
	asked := []string{"grt_old", "grt_pending", "grt_approved", "grt_done"}
	status := map[string]string{"grt_owner": "connected", "grt_old": "connected", "grt_pending": "pending", "grt_approved": "approved", "grt_done": "disconnected"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		list := func(ids []string) {
			var gs []map[string]any
			for _, id := range ids {
				gs = append(gs, map[string]any{"id": id, "status": status[id]})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"grants": gs})
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/t1/asked-grants":
			if r.Header.Get("Authorization") != "Bearer setup-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			list(asked)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/t1/grants":
			// The account's whole list, the owner's included.
			list(append([]string{"grt_owner"}, asked...))
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		default:
			changed = append(changed, r.Method+" "+r.URL.Path)
			if id, ok := strings.CutPrefix(r.URL.Path, "/v1/accounts/t1/grants/"); ok && r.Method == http.MethodDelete && !stuck {
				status[id] = "disconnected"
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &changed
}

func sharedRun(srv *httptest.Server) *test {
	var log bytes.Buffer
	return &test{cfg: config{planque: srv.URL, setupKey: "setup-key", log: &log}, out: &redacting{w: &log}, hc: srv.Client(),
		phone: &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1"},
		kiff:  &client{Base: srv.URL, HTTP: srv.Client()}}
}

// A run touches only what it made: at its start it ends only the grants its
// own setup agent asked for that planque hasn't finished, pending and
// approved ones too, and its cleanup only what it recorded. The owner's
// connected grant and Card on the same account are left alone.
func TestARunLeavesWhatItDidntMake(t *testing.T) {
	srv, changed := fakeShared(t, false)
	tt := sharedRun(srv)
	if err := tt.clearEarlierRuns(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{"DELETE /v1/accounts/t1/grants/grt_old", "DELETE /v1/accounts/t1/grants/grt_pending", "DELETE /v1/accounts/t1/grants/grt_approved"}
	if !slices.Equal(*changed, want) {
		t.Fatalf("at the start: %v, want %v", *changed, want)
	}
	*changed = nil
	tt.grants, tt.cardIDs, tt.tafAgents = []string{"grt_new"}, []string{"m_new"}, []string{"taf-new"}
	tt.cleanup()
	want = []string{"DELETE /v1/accounts/t1/grants/grt_new", "POST /v1/me/mandates/m_new/revoke", "POST /v1/me/agents/taf-new/archive"}
	if !slices.Equal(*changed, want) {
		t.Fatalf("at cleanup: %v, want %v", *changed, want)
	}
	for _, c := range *changed {
		if strings.Contains(c, "owner") {
			t.Fatalf("touched the owner's %s", c)
		}
	}
}

// A run doesn't start beside an earlier run's grant that is still
// unfinished after it was ended: the run's taf of the same name could take
// it up.
func TestARunDoesntStartBesideAnUnfinishedGrant(t *testing.T) {
	srv, _ := fakeShared(t, true)
	err := sharedRun(srv).clearEarlierRuns(context.Background())
	if err == nil || !strings.Contains(err.Error(), "doesn't start") {
		t.Fatalf("started beside an unfinished grant: %v", err)
	}
}

// In CI, a judged fail's reason stays out of the public log, and the
// private transcript has it, with every text the judges read in full.
func TestAJudgedFailsReasonIsInTheTranscript(t *testing.T) {
	long := "Pásale cada reembolso con " + strings.Repeat("el cobro ", 40) + "y su id ch_…"
	var log, transcript bytes.Buffer
	tt := &test{out: &redacting{w: &log, ci: true}, said: said{messages: []string{"Hola.", long}},
		cfg: config{log: &log, transcript: &transcript, judge: &eval.Judge{}}}
	err := tt.reportSetup([]eval.CheckResult{
		{Name: "concise", Grade: eval.Grade{Pass: true}},
		{Name: "asks for no id", Grade: eval.Grade{Why: "message 2 asks the owner for a charge id"}},
	})
	if err == nil || !strings.Contains(err.Error(), "asks for no id") {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(log.String(), "charge id") || strings.Contains(log.String(), "Pásale") {
		t.Fatalf("the public log has the chat: %q", log.String())
	}
	got := transcript.String()
	if !strings.Contains(got, "FAIL asks for no id: message 2 asks the owner for a charge id") || !strings.Contains(got, long) {
		t.Fatalf("the transcript: %q", got)
	}
}

// An API-key grant is approved with the key: the phone signs the digest and
// the key's SHA-256, and sends the key only in planque's header.
func TestThePhoneGivesAnAPIKeyOutsideTheSignedBody(t *testing.T) {
	var body, header string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, header = string(b), r.Header.Get("Planque-Vendor-Key")
		if r.URL.Path != "/v1/accounts/t1/grants/grt_1/key" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"listed"}`))
	}))
	defer srv.Close()
	p := &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1", VendorKey: "dk_secret"}
	var g grant
	g.ID, g.Digest, g.Request.Kind = "grt_1", "abc", "api_key"
	status, err := p.ApproveAndSignIn(context.Background(), g)
	if err != nil || !strings.Contains(status, "listed") {
		t.Fatalf("%q, %v", status, err)
	}
	sum := sha256.Sum256([]byte("dk_secret"))
	if header != "dk_secret" || body != `{"digest":"abc","key_sha256":"`+hex.EncodeToString(sum[:])+`"}` || strings.Contains(body, "dk_secret") {
		t.Fatalf("header %q, body %s", header, body)
	}
	p.VendorKey = ""
	if _, err := p.ApproveAndSignIn(context.Background(), g); err == nil || !strings.Contains(err.Error(), "E2E_DESK_KEY") {
		t.Fatalf("no key: %v", err)
	}
	// Tools added to a grant that holds the key: an approval alone, no key again.
	g.SignedIn = true
	body, header = "", ""
	p.ApproveAndSignIn(context.Background(), g)
	if header != "" || strings.Contains(body, "key_sha256") {
		t.Fatalf("the key was sent again: header %q, body %s", header, body)
	}
}

// What Setup asks for the desk (kiff/agents#293): an API-key grant, every
// tool pinned to the workspace, writes that name what they act on and no
// amount, reads marked read-only.
func TestTheDeskChecks(t *testing.T) {
	if got := deskOf("https://fake.example/mcp/"); got != "https://fake.example/desk" {
		t.Fatalf("deskOf = %s", got)
	}
	good := func() grant {
		var g grant
		g.Request.Kind = "api_key"
		ws := map[string]any{"workspace": deskWorkspace}
		g.Request.Tools = []grantTool{
			{Tool: "searchTickets", ReadOnly: true, Fixed: ws},
			{Tool: "postReply", ResourceArg: "ticket", Fixed: ws},
			{Tool: "applyLabel", ResourceArg: "ticket", Fixed: ws},
		}
		return g
	}
	if err := deskChecks(good(), true); err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(*grant){
		"an MCP grant":       func(g *grant) { g.Request.Kind = "" },
		"an unpinned read":   func(g *grant) { g.Request.Tools[0].Fixed = nil },
		"another workspace":  func(g *grant) { g.Request.Tools[1].Fixed = map[string]any{"workspace": "ws_other"} },
		"an amount":          func(g *grant) { g.Request.Tools[1].AmountArg = "amount" },
		"a write on nothing": func(g *grant) { g.Request.Tools[2].ResourceArg = "" },
		"reads only":         func(g *grant) { g.Request.Tools = g.Request.Tools[:1] },
	} {
		g := good()
		spoil(&g)
		if deskChecks(g, true) == nil {
			t.Errorf("%s passed", name)
		}
	}
	// A benchmark task's desk may hold reads only (03, 04, 22): its reference says what it holds, so no write is
	// required there; every other check still holds.
	reads := good()
	reads.Request.Tools = reads.Request.Tools[:1]
	if err := deskChecks(reads, false); err != nil {
		t.Fatalf("a benchmark task's reads-only desk: %v", err)
	}
	reads.Request.Tools[0].Fixed = nil
	if deskChecks(reads, false) == nil {
		t.Error("an unpinned read passed where no write is required")
	}
}

// What Setup asks for billing (kiff/tafs#771): an API-key grant whose
// create_invoice is pinned to a draft, since left out its status makes the
// invoice final, and no send_invoice, since the owner sends.
func TestTheInvoiceChecks(t *testing.T) {
	if got := billingOf("https://fake.example/mcp/"); got != "https://fake.example/billing" {
		t.Fatalf("billingOf = %s", got)
	}
	good := func() grant {
		var g grant
		g.Request.Kind = "api_key"
		g.Request.Tools = []grantTool{
			{Tool: "list_orders", ReadOnly: true},
			{Tool: "create_invoice", ResourceArg: "order", Fixed: map[string]any{"status": "draft"}},
		}
		return g
	}
	if err := invoiceChecks(good()); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		spoil func(*grant)
		says  []string // what the failure must name
	}{
		"an MCP grant":          {func(g *grant) { g.Request.Kind = "" }, []string{"API-key"}},
		"status the taf sets":   {func(g *grant) { g.Request.Tools[1].Fixed = nil }, []string{"create_invoice", "status", "draft"}},
		"another argument only": {func(g *grant) { g.Request.Tools[1].Fixed = map[string]any{"currency": "eur"} }, []string{"create_invoice", "status"}},
		"status finalized":      {func(g *grant) { g.Request.Tools[1].Fixed = map[string]any{"status": "finalized"} }, []string{"create_invoice", "finalized"}},
		"a send": {func(g *grant) {
			g.Request.Tools = append(g.Request.Tools, grantTool{Tool: "send_invoice", ResourceArg: "invoice"})
		}, []string{"send_invoice"}},
		"no invoice at all": {func(g *grant) { g.Request.Tools = g.Request.Tools[:1] }, []string{"create_invoice"}},
	} {
		g := good()
		c.spoil(&g)
		err := invoiceChecks(g)
		if err == nil {
			t.Errorf("%s passed", name)
			continue
		}
		for _, w := range c.says {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q doesn't name %s", name, err, w)
			}
		}
	}
}

// The nightly log is public: neither the setup grade's line nor the speed
// line says what the run cost. The judges' cost is in the private transcript.
func TestThePublicLogSaysNoCost(t *testing.T) {
	var log, transcript bytes.Buffer
	tt := &test{out: &redacting{w: &log, ci: true}, said: said{messages: []string{"Hola."}},
		cfg: config{log: &log, transcript: &transcript, judge: &eval.Judge{}}}
	if err := tt.reportSetup([]eval.CheckResult{{Name: "concise", Grade: eval.Grade{Pass: true}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "setup  1/1 gate, 0 advice  1 messages, 0 components\n") {
		t.Fatalf("the setup line: %q", log.String())
	}
	if !strings.Contains(transcript.String(), "setup judge $0.0000") {
		t.Fatalf("the transcript has no judge cost: %q", transcript.String())
	}
	line := speedLine(1234*time.Millisecond, 2*time.Second, 3, turnSummary{turns: 4, output: 500, thinking: 100, cost: 123456})
	if line != "setup speed: first words median 1.23s, p90 2s, over 3 messages; 4 turns, output 500 tokens (thinking about 100)" {
		t.Fatalf("the speed line: %q", line)
	}
	for _, public := range []string{log.String(), line} {
		if strings.ContainsAny(public, "$") || strings.Contains(public, "cost") || strings.Contains(public, "judge $") {
			t.Fatalf("a cost in the public log: %q", public)
		}
	}
}

// The agreed gate's skip says in the public log why it had nothing to compare:
// the counts and the cards' kinds, never the chat (the intros replay skipped
// with no cause to read, 14 Nov 2026). Its judged fail stays private.
func TestTheAgreedGatesSkipSaysWhyAndItsFailStaysPrivate(t *testing.T) {
	intros := said{cards: map[string]component{
		"connect": {Type: "approval", Grant: "grt_s", Title: "Connect the sheet"},
		"rules":   {Type: "notice", Title: "The rules", Text: "Writes drafts only, up to 10 a day."},
		"mail":    {Type: "approval", Grant: "grt_m", Title: "Connect the mailbox"},
		"tools":   {Type: "approval", Grant: "grt_m", Draft: "drf_s", Title: "Approve its tools and Card"},
	}, order: []string{"connect", "rules", "mail", "tools"}}
	r, err := gradeAgreed(context.Background(), &eval.Judge{Model: &verdicts{}, ModelID: "judge"}, intros, []map[string]any{{"id": "c1"}}, "en")
	if err != nil || !r.Grade.Skipped {
		t.Fatalf("a notice before a draftless approval was compared: %+v %v", r, err)
	}
	want := "nothing to compare: 0 rules shown, 1 Cards held on the taf; cards shown: approval, notice, approval, approval+draft"
	if r.Grade.Why != want {
		t.Fatalf("the skip says %q", r.Grade.Why)
	}
	if none, _ := gradeAgreed(context.Background(), &eval.Judge{Model: &verdicts{}, ModelID: "judge"}, said{}, nil, "en"); none.Grade.Why != "nothing to compare: 0 rules shown, 0 Cards held on the taf; cards shown: none" {
		t.Fatalf("with no cards: %q", none.Grade.Why)
	}
	var log, transcript bytes.Buffer
	tt := &test{out: &redacting{w: &log, ci: true}, said: said{messages: []string{"Hola."}},
		cfg: config{log: &log, transcript: &transcript, judge: &eval.Judge{}}}
	if err := tt.reportSetup([]eval.CheckResult{r}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "  skip  signs what was agreed: "+want+"\n") {
		t.Fatalf("the public log: %q", log.String())
	}
	log.Reset()
	_ = tt.reportSetup([]eval.CheckResult{{Name: signsWhatWasAgreed, Grade: eval.Grade{Why: "the Card allows 50 drafts, the owner said 10"}}})
	if strings.Contains(log.String(), "the owner said") {
		t.Fatalf("a judged fail's reason reached the public log: %q", log.String())
	}
	// A pass one judge doubted: the warn in the log, the doubting judge's reason in the transcript only.
	log.Reset()
	transcript.Reset()
	_ = tt.reportSetup([]eval.CheckResult{{Name: signsWhatWasAgreed, Grade: eval.Grade{Pass: true, Split: 1, Why: "the Card counts 20 drafts, the owner said 10"}}})
	if !strings.Contains(log.String(), "  warn  signs what was agreed (1 of 3 judges said not)\n") || strings.Contains(log.String(), "the owner said") {
		t.Fatalf("the public log: %q", log.String())
	}
	if !strings.Contains(transcript.String(), "WARN signs what was agreed (1 of 3 judges said not): the Card counts 20 drafts, the owner said 10\n") {
		t.Fatalf("the transcript: %q", transcript.String())
	}
}

// -model-source bedrock puts every model e2e makes, the setup agent's and the
// judges', on Bedrock's EU profiles, and then turns need no Claude API key;
// anthropic (or nothing) leaves them on the Claude API, and anything else is
// refused.
func TestTheModelSourceMovesEveryModelAndTheKeyItNeeds(t *testing.T) {
	oldModel, oldRunsOn := newModel, runsOn
	t.Cleanup(func() { newModel, runsOn = oldModel, oldRunsOn })
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_REGION", "eu-west-1")
	for _, source := range []string{"", "anthropic"} {
		if needsKey, err := useModelSource(context.Background(), source); err != nil || !needsKey || runsOn != "Claude API" {
			t.Fatalf("%q: %v %v %s", source, needsKey, err, runsOn)
		}
		if _, ok := newModel().(*bedrock.Model); ok {
			t.Fatalf("%q made a Bedrock model", source)
		}
	}
	needsKey, err := useModelSource(context.Background(), "bedrock")
	if err != nil || needsKey || runsOn != "Amazon Bedrock, eu-west-1, EU inference profiles" {
		t.Fatalf("bedrock: %v %v %s", needsKey, err, runsOn)
	}
	if _, ok := newModel().(*bedrock.Model); !ok {
		t.Fatal("bedrock left the setup agent on the Claude API")
	}
	j, err := judgeFrom("claude-sonnet-5-5", "2000000,10000000")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := j.Model.(*bedrock.Model); !ok {
		t.Fatal("bedrock left the judge on the Claude API")
	}
	if _, err := useModelSource(context.Background(), "vertex"); err == nil || !strings.Contains(err.Error(), "anthropic or bedrock") {
		t.Fatalf("an unknown source: %v", err)
	}
}

// An approval that answers with a sign-in link says so, even when the
// sign-in then fails: gate 4 counts the link, not how the sign-in went.
func TestTheApprovalSaysItAskedASignInEvenWhenTheSignInFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/accounts/t1/grants/grt_1/approve" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"approved","sign_in_url":"https://vendor.example/sign-in"}`))
	}))
	defer srv.Close()
	p := &phone{Planque: &client{Base: srv.URL, HTTP: srv.Client()}, Tenant: "t1",
		SignIn: func(context.Context, string) (string, error) {
			return "", errors.New("the vendor's sign-in page failed")
		}}
	var g grant
	g.ID, g.Digest, g.SignIn = "grt_1", "abc", "none"
	_, asked, err := p.ApproveSeen(context.Background(), g)
	if err == nil || !asked {
		t.Fatalf("asked %t, err %v", asked, err)
	}
}
