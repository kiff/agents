package kiff_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/kiff"
)

// kiffCards is a fake KIFF answering an agent's key: its Cards' list and each Card's statement, as set.
func kiffCards(t *testing.T, list string, statements map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/me/mandates" {
			_, _ = w.Write([]byte(list))
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/me/mandates/"), "/statement")
		s, ok := statements[id]
		if !ok {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(s))
	}))
	t.Cleanup(srv.Close)
	return srv, &asked
}

// Invariant: what a taf runs under is read from KIFF with its own key, only its Cards in force, each at the revision KIFF keeps
// Category: security
// Attack: a read that guesses (a failed list, a Card with no grants, a statement with no revision, a revoked Card counted)
// lets tafs cloud judge an install the owner didn't sign against Cards that aren't the ones in force, or leaks the key
// Refused: ReadCards answers only KIFF's list, its active Cards at their highest revision, with KIFF's terms as they
// came; anything else is an error with the key scrubbed, never a shorter list
func TestReadCardsReadsOnlyTheAgentsCardsInForce(t *testing.T) {
	list := `{"mandates":[
		{"id":"m1","active":true,"grants":[{"action":"qonto_list_transactions_ab12"}],"aggregates":[{"quantity":"count","limit":0}],"limits":[{"quantity":"count","limit":0}],"on_exceed":"owner"},
		{"id":"m2","active":false,"grants":[{"action":"browse_pay"}]},
		{"id":"m3","active":true,"grants":[],"aggregates":null,"on_exceed":"refuse"}]}`
	srv, asked := kiffCards(t, list, map[string]string{
		"m1": `{"revisions":[{"revision":1},{"revision":3},{"revision":2}]}`,
		"m3": `{"revisions":[{"revision":1}]}`,
	})
	cards, err := kiff.ReadCards(context.Background(), srv.Client(), srv.URL+"/", testKey)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(cards)
	want := `[{"id":"m1","revision":3,"grants":[{"action":"qonto_list_transactions_ab12"}],"aggregates":[{"quantity":"count","limit":0}],"limits":[{"quantity":"count","limit":0}],"on_exceed":"owner"},` +
		`{"id":"m3","revision":1,"grants":[],"aggregates":[],"limits":[],"on_exceed":"refuse"}]`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	// The list with its count lines' room now, and no statement for the revoked Card.
	if strings.Join(*asked, " ") != "/v1/me/mandates?include=use /v1/me/mandates/m1/statement /v1/me/mandates/m3/statement" {
		t.Fatalf("asked %v", *asked)
	}

	// None in force is an empty list, not an error: the rule then finds nothing holds.
	srv, _ = kiffCards(t, `{"mandates":[]}`, nil)
	if cards, err := kiff.ReadCards(context.Background(), srv.Client(), srv.URL, testKey); err != nil || cards == nil || len(cards) != 0 {
		t.Fatalf("none in force: %v, %v", cards, err)
	}

	for _, c := range []struct {
		name, list string
		statements map[string]string
	}{
		{"not KIFF's list", `{"cards":[]}`, nil},
		{"not JSON", `<html>`, nil},
		{"a Card in force with no grants", `{"mandates":[{"id":"m1","active":true}]}`, map[string]string{"m1": `{"revisions":[{"revision":1}]}`}},
		{"a Card in force with no id", `{"mandates":[{"active":true,"grants":[]}]}`, nil},
		{"no statement", `{"mandates":[{"id":"m1","active":true,"grants":[]}]}`, nil},
		{"no revision", `{"mandates":[{"id":"m1","active":true,"grants":[]}]}`, map[string]string{"m1": `{"revisions":[]}`}},
	} {
		srv, _ := kiffCards(t, c.list, c.statements)
		if cards, err := kiff.ReadCards(context.Background(), srv.Client(), srv.URL, testKey); err == nil {
			t.Errorf("%s: read %v", c.name, cards)
		}
	}

	// A refusal that echoes the key never carries it into the error.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad key "+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), http.StatusForbidden)
	}))
	t.Cleanup(echo.Close)
	_, err = kiff.ReadCards(context.Background(), echo.Client(), echo.URL, testKey)
	if err == nil || strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), "403") {
		t.Fatalf("got %v", err)
	}
}

// Invariant: the tools a taf runs with are the ones KIFF's gateway lists to its own key, read only only when the gateway says
// Category: security
// Attack: a tool the gateway doesn't mark read only is passed on as a read, so a write looks held when it isn't
// Refused: ListedTools reads tools/list as the agent and marks a tool read only only on readOnlyHint, and names its vendor
// tool only from KIFF's dev.kiff/vendor_tool (a name that isn't a string, or under any other key, is none)
func TestListedToolsAreTheGatewaysListToTheAgent(t *testing.T) {
	srv, _ := gateway(t, false)
	tools, err := kiff.ListedTools(context.Background(), srv.Client(), srv.URL, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools[0] != (kiff.ListedTool{Name: "stripe_get_charge", ReadOnly: true, VendorTool: "get_charge"}) || tools[1] != (kiff.ListedTool{Name: "stripe_refund"}) {
		t.Fatalf("got %+v", tools)
	}
	if _, err := kiff.ListedTools(context.Background(), srv.Client(), srv.URL, "another_key"); err == nil {
		t.Fatal("a key the gateway refuses listed tools")
	}
}
