package planque_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool/planque"
)

var updateSent = flag.Bool("update", false, "write testdata/sent-fields.json from what the connect tool sends")

// Table A, A5: every field the connect tool sends planque, per endpoint, is
// pinned here (testdata/sent-fields.json). planque's own test posts each
// endpoint's fields to its handler, which decodes strictly, so a field the
// tool sends and planque doesn't take turns one of the two red.
//
// The inputs use every optional field the tool's schema offers, so the list
// is what the tool can send, not one request's worth.
func TestA5WhatTheConnectToolSendsPlanqueIsPinned(t *testing.T) {
	srv, seen := fake(t, true)
	tl := planque.New(srv.URL+"/", "tnt_1", "k_setup", nil)
	unit := `"unit_lookup":{"tool":"read_charge","argument":"id","path":"currency"}`
	full := `{"tool":"stripe_api_write","name":"create_refund","title":"Refund a charge","amount_argument":"amount","amount_unit":"EUR","amount_scale":2,` +
		`"resource_argument":"charge",` + unit + `,"fixed_arguments":{"reason":"requested_by_customer"},"arguments":{"charge":{"in":"body"}}}`
	lookup := `{"tool":"read_charge","name":"read_charge","title":"Read a charge","read_only":true,"setup_reads":true,"resource_path":"id"}`
	byLookup := `{"tool":"pay","name":"pay","title":"Pay","amount_lookup":{"tool":"read_invoice","argument":"id","path":"total"},"amount_format":"decimal","amount_path":"total"}`
	for _, in := range []string{
		`{"action":"request","server":"https://mcp.example","name":"Refunds","taf_name":"Refunds","tools":[` + full + `,` + lookup + `]}`,
		`{"action":"request","server":"https://mcp.example","agent":"refunds-k7q3x9xz","tools":[` + byLookup + `]}`,
		`{"action":"request","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}},"agent":"support-k7q3x9xz","tools":[{"tool":"searchTickets","title":"Search tickets"}]}`,
		`{"action":"request","entry":"stripe","agent":"refunds-k7q3x9xz"}`,
		`{"action":"request","reuse":"grt_9","agent":"refunds-k7q3x9xz","tools":[` + lookup + `]}`,
		`{"action":"request","entry":"connector:composio:gmail","agent":"mail-k7q3x9xz","new_sign_in":true}`,
		`{"action":"request","entry":"browser@1","agent":"buyer-k7q3x9xz","browser":{"sites":["shop.example"],"currency":"EUR"},"tools":[{"tool":"browse_open","title":"Open a page"},{"tool":"browse_pay","title":"Pay"}]}`,
		`{"action":"request","entry":"browser@1","agent":"buyer-k7q3x9xz","browser":{"sites":["shop.example"],"driver":"extension","chrome_name":"Work"},"tools":[{"tool":"browse_read","title":"Read a page"}]}`,
		`{"action":"describe","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}}}`,
		`{"action":"tools","grant":"grt_1","tools":[` + full + `],"open_to":{"create_refund":"each customer"}}`,
		// The paths each one field travels on alone.
		`{"action":"describe","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}},"q":"refund a duplicate charge"}`,
		`{"action":"tools","grant":"grt_1","tools":[` + lookup + `],"profile":{"v":"kiff.profile.v1","fields":[]}}`,
		`{"action":"request","entry":"stripe","name":"Refunds","taf_name":"Refunds","uses":["create_refund"],"setup_reads":["list_charges"]}`,
		`{"action":"request","entry":"connector:composio:gmail","name":"Mail","taf_name":"Mail","uses":["send_email"],"setup_reads":["list_emails"],"new_sign_in":true}`,
		`{"action":"request","entry":"browser@1","name":"Buyer","taf_name":"Buyer","browser":{"sites":["shop.example"],"acts":{"shop.example":["sign_in","submit"]},"driver":"extension","chrome_name":"Work"},"tools":[{"tool":"browse_act","title":"Fill in and click"}]}`,
	} {
		call(t, tl, in)
	}
	// A new grant carries the chat that asked for it, from the runner, never the model.
	inChat := run.WithRef(context.Background(), run.Ref{Session: "sess_bench_1"})
	if _, err := tl.Call(inChat, json.RawMessage(`{"action":"request","server":"https://mcp.example","name":"Refunds","taf_name":"Refunds","tools":[`+lookup+`]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tl.Call(inChat, json.RawMessage(`{"action":"request","entry":"connector:composio:gmail","name":"Mail","taf_name":"Mail","new_sign_in":true}`)); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{
		// A server's connect-first request: no tools yet, the reads Setup will make.
		`{"action":"request","server":"https://mcp.example","name":"Refunds","taf_name":"Refunds","setup_reads":["list_charges"]}`,
		// A chat's session on a reviewed entry and on the browser's.
		`{"action":"request","entry":"stripe","name":"Refunds","taf_name":"Refunds"}`,
		`{"action":"request","entry":"browser@1","name":"Buyer","taf_name":"Buyer","browser":{"sites":["shop.example"],"currency":"EUR"},"tools":[{"tool":"browse_open","title":"Open a page"}]}`,
		// An app's operations, whose answer has its guide, and a request with the guide's mark.
		`{"action":"describe","api":{"url":"https://desk.example/openapi.json","auth":{"in":"header","name":"X-Desk-Key"}}}`,
		`{"action":"request","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"},"guide":"0a1b2c3d"},"agent":"support-k7q3x9xz","tools":[{"tool":"searchTickets","title":"Search tickets"}]}`,
	} {
		if _, err := tl.Call(inChat, json.RawMessage(in)); err != nil {
			t.Fatal(err)
		}
	}
	// Whose run it is goes with every request for a connection, and a new sign-in or key is theirs to ask for, whichever way.
	theirs := run.WithRequester(inChat, run.Requester{Kind: run.ByMember, ID: "ana"})
	for _, in := range []string{
		`{"action":"request","server":"https://mcp.example","name":"Refunds","taf_name":"Refunds","new_sign_in":true}`,
		`{"action":"request","api":{"url":"https://desk.example/openapi.json","base":"https://desk.example/v1","auth":{"in":"header","name":"X-Desk-Key"}},"agent":"support-k7q3x9xz","tools":[{"tool":"searchTickets","title":"Search tickets"}],"new_sign_in":true}`,
		`{"action":"request","entry":"stripe","name":"Refunds","taf_name":"Refunds","new_sign_in":true}`,
		`{"action":"request","reuse":"grt_9","agent":"refunds-k7q3x9xz","tools":[` + lookup + `]}`,
		`{"action":"request","entry":"browser@1","name":"Buyer","taf_name":"Buyer","browser":{"sites":["shop.example"],"currency":"EUR"},"tools":[{"tool":"browse_open","title":"Open a page"}]}`,
	} {
		if _, err := tl.Call(theirs, json.RawMessage(in)); err != nil {
			t.Fatal(err)
		}
		if last := (*seen)[len(*seen)-1]; !strings.Contains(last, `"person":"ana"`) {
			t.Errorf("whose it is isn't said: %s", last)
		}
	}
	// A run that's no member's says nobody, and the model can't name one.
	for _, q := range []run.Requester{{Kind: run.ByDoor, ID: "ana"}, {Kind: run.ByAgent, ID: "ana"}, {Kind: run.ByManager, ID: "ana"}} {
		if _, err := tl.Call(run.WithRequester(inChat, q), json.RawMessage(`{"action":"request","server":"https://mcp.example","name":"Refunds","taf_name":"Refunds","person":"ana"}`)); err != nil {
			t.Fatal(err)
		}
		if last := (*seen)[len(*seen)-1]; strings.Contains(last, `"person":`) || strings.Contains(last, `"ana"`) {
			t.Errorf("a run by a %s names a person: %s", q.Kind, last)
		}
	}
	got := sentFields(*seen)
	b, _ := json.MarshalIndent(got, "", " ")
	b = append(b, '\n')
	if *updateSent {
		if err := os.WriteFile("testdata/sent-fields.json", b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/sent-fields.json")
	if err != nil {
		t.Fatalf("no pinned list (go test -run A5 -update writes it): %v", err)
	}
	if string(want) != string(b) {
		t.Fatalf("the connect tool sends other fields than pinned (go test -run A5 -update, then planque's copy):\n%s", b)
	}
}

var (
	pathIDs = []struct {
		re   *regexp.Regexp
		with string
	}{
		{regexp.MustCompile(`/accounts/[^/]+`), "/accounts/{tenant}"},
		{regexp.MustCompile(`/grants/[^/]+`), "/grants/{id}"},
		// A provider's app (connector:…) is a request of its own, as is the browser's entry.
		{regexp.MustCompile(`/catalog/connector:[^/]+/grants`), "/catalog/{connector}/grants"},
		// The browser's entry is planque's own request, apart from every other entry's.
		{regexp.MustCompile(`/catalog/(?:[^b{/][^/]*|b[^r/][^/]*|br[^o/][^/]*)/grants`), "/catalog/{entry}/grants"},
	}
)

// sentFields is every JSON key path the tool sent in a request body, by its
// method and endpoint ("POST /v1/accounts/{tenant}/grants": ["agent",
// "tools[].unit_lookup.path", …]).
func sentFields(seen []string) map[string][]string {
	set := map[string]map[string]bool{}
	for _, line := range seen {
		parts := strings.SplitN(line, " ", 5) // METHOD PATH Bearer KEY BODY
		if len(parts) < 5 || parts[0] == "GET" || strings.TrimSpace(parts[4]) == "" {
			continue
		}
		path := parts[1]
		for _, p := range pathIDs {
			path = p.re.ReplaceAllString(path, p.with)
		}
		at := parts[0] + " " + path
		var body any
		if json.Unmarshal([]byte(parts[4]), &body) != nil {
			continue
		}
		if set[at] == nil {
			set[at] = map[string]bool{}
		}
		keyPaths(body, "", set[at])
	}
	out := map[string][]string{}
	for at, keys := range set {
		for k := range keys {
			out[at] = append(out[at], k)
		}
		sort.Strings(out[at])
	}
	return out
}

// keyPaths adds every key path under v, at prefix: an object's keys, a list's
// items as "[]". The keys of a free map (fixed_arguments, arguments, open_to: the
// operation's own; acts: a site's) aren't planque's, so only the map is named.
func keyPaths(v any, prefix string, into map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, sub := range x {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			into[p] = true
			if k == "fixed_arguments" || k == "arguments" || k == "acts" || k == "open_to" {
				continue
			}
			keyPaths(sub, p, into)
		}
	case []any:
		for _, sub := range x {
			keyPaths(sub, prefix+"[]", into)
		}
	}
}
