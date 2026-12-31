package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// keptReadsPlanque is planque for the judge's kept connections: one Outlook connection, listed, whose catalog lists a read,
// a send, and a tool nobody named; it records what tools were set, and answers a grant's read-back with its state.
type keptReadsPlanque struct {
	mu  sync.Mutex
	set []string
	had []string // the tools the connection holds already, by their vendor's name
}

func (p *keptReadsPlanque) server(t *testing.T) *httptest.Server {
	const id = "grt_judgeOutlook4q2"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/tnt/grants/"+id+"/catalog":
			if r.Header.Get("Authorization") != "Bearer k" {
				http.Error(w, `{"error":"the judge's own key reads its catalog"}`, http.StatusForbidden)
				return
			}
			// As planque answers an app's catalog: a page at a time, the read the plans use on the second, and one tool the
			// sign-in can't run listed apart.
			if r.URL.Query().Get("cursor") == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{"grant": id, "next_cursor": "p2", "tools": []map[string]any{
					{"name": "outlook_send_email", "slug": "OUTLOOK_SEND_EMAIL", "title": "Send an email"},
					{"name": "outlook_get_profile", "slug": "OUTLOOK_GET_PROFILE", "title": "Get the profile", "read_only": true},
				}, "unusable": []map[string]any{{"name": "outlook_list_contacts", "slug": "OUTLOOK_LIST_CONTACTS", "title": "List contacts", "why": "this sign-in didn't give contacts"}}})
				return
			}
			if r.URL.Query().Get("cursor") != "p2" {
				http.Error(w, `{"error":"no such page"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"grant": id, "tools": []map[string]any{
				{"name": "outlook_list_messages", "slug": "OUTLOOK_LIST_MESSAGES", "title": "List messages", "read_only": true},
			}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/accounts/tnt/grants/"+id+"/tools":
			// As planque reads a request: a field it doesn't know is refused.
			var req struct {
				Tools []struct {
					Tool  string `json:"tool"`
					Title string `json:"title"`
				} `json:"tools"`
			}
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				http.Error(w, `{"error":"the body must be a JSON object with the documented fields"}`, http.StatusBadRequest)
				return
			}
			p.mu.Lock()
			for _, tr := range req.Tools {
				p.set = append(p.set, tr.Tool+"|"+tr.Title)
			}
			p.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "status": "pending"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/tnt/grants":
			status := "listed"
			p.mu.Lock()
			if len(p.set) > 0 {
				status = "pending"
			}
			p.mu.Unlock()
			var tools []map[string]any
			for _, tl := range p.had {
				tools = append(tools, map[string]any{"tool": tl, "name": tl + "_k"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"grants": []map[string]any{{"id": id, "status": status,
				"request": map[string]any{"agent": "agt_judge", "tools": tools, "connector": map[string]any{"provider": "composio", "toolkit": "outlook", "title": "Outlook"}}}}})
		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
}

func keptReadsRun(t *testing.T, p *keptReadsPlanque, names []string, dry bool) (string, error) {
	t.Helper()
	srv := p.server(t)
	t.Cleanup(srv.Close)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	phone := testaccount.NewPhone(key, srv.URL, "tnt", srv.Client())
	gs, err := phone.Grants(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	asks := &client{Base: srv.URL, HTTP: srv.Client(), Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer k") }}
	var log strings.Builder
	err = setKeptReads(context.Background(), asks, phone, keptOf(gs, "agt_judge"), []string{"connector:composio:outlook"}, names, dry, &redacting{w: &log})
	return log.String(), err
}

// The judge's read is set on its own connection, by the app's own name for it, with the catalog's title; nothing else the
// catalog lists is set, and the connection is read back waiting for the phone's yes. The log never names the connection.
func TestTheJudgesReadIsSetOnItsKeptConnection(t *testing.T) {
	p := &keptReadsPlanque{}
	log, err := keptReadsRun(t, p, []string{"OUTLOOK_LIST_MESSAGES"}, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if strings.Join(p.set, ",") != "OUTLOOK_LIST_MESSAGES|List messages" {
		t.Fatalf("set: %v", p.set)
	}
	if !strings.Contains(log, "OUTLOOK_LIST_MESSAGES set, read back as pending") || strings.Contains(log, "grt_judgeOutlook4q2") {
		t.Fatalf("the log: %s", log)
	}
}

// A tool its catalog doesn't say only reads is never set for the judge, even named beside a read: the read is set, the
// other is said, and the run fails, so nobody takes it for set.
func TestTheJudgeIsNeverGivenAToolThatDoesMoreThanRead(t *testing.T) {
	p := &keptReadsPlanque{}
	log, err := keptReadsRun(t, p, []string{"OUTLOOK_SEND_EMAIL", "OUTLOOK_LIST_MESSAGES"}, false)
	if err == nil {
		t.Fatalf("a send named for the judge passed: %s", log)
	}
	if strings.Join(p.set, ",") != "OUTLOOK_LIST_MESSAGES|List messages" {
		t.Fatalf("set: %v", p.set)
	}
	if !strings.Contains(log, "OUTLOOK_SEND_EMAIL: "+errNotARead.Error()) {
		t.Fatalf("the log: %s", log)
	}
}

// A tool no kept connection lists is named, and the run fails; a dry run says what it would set, and sets nothing.
func TestAJudgesReadNoAppListsIsNamedAndADryRunSetsNothing(t *testing.T) {
	p := &keptReadsPlanque{}
	log, err := keptReadsRun(t, p, []string{"GOOGLECALENDAR_EVENTS_LIST"}, false)
	if err == nil || len(p.set) != 0 || !strings.Contains(log, "GOOGLECALENDAR_EVENTS_LIST: no kept connection's catalog lists it") {
		t.Fatalf("%v, set %v: %s", err, p.set, log)
	}
	p = &keptReadsPlanque{}
	log, err = keptReadsRun(t, p, []string{"OUTLOOK_LIST_MESSAGES", "OUTLOOK_GET_PROFILE"}, true)
	if err != nil || len(p.set) != 0 || !strings.Contains(log, "would set OUTLOOK_LIST_MESSAGES, OUTLOOK_GET_PROFILE (a dry run: nothing set)") {
		t.Fatalf("%v, set %v: %s", err, p.set, log)
	}
}

// The tools named are read once each, in order, whatever the spaces and commas.
func TestTheJudgesToolsAreReadOnceEach(t *testing.T) {
	if got := strings.Join(keptToolNames(" A, B,,A ,C "), "|"); got != "A|B|C" {
		t.Fatalf("got %q", got)
	}
}

// A tool on the catalog's second page is found and set: the catalog is read to its end.
func TestTheJudgesReadIsFoundOnAnyPageOfItsCatalog(t *testing.T) {
	p := &keptReadsPlanque{}
	log, err := keptReadsRun(t, p, []string{"OUTLOOK_GET_PROFILE", "OUTLOOK_LIST_MESSAGES"}, false)
	if err != nil || strings.Join(p.set, ",") != "OUTLOOK_GET_PROFILE|Get the profile,OUTLOOK_LIST_MESSAGES|List messages" {
		t.Fatalf("%v, set %v: %s", err, p.set, log)
	}
}

// A read the connection holds already is said and left, and passes: a second run after a first one isn't a failure.
// A tool the sign-in can't run is said with planque's why, never as one no catalog lists.
func TestAJudgesReadSetAlreadyPassesAndOneItsSignInCantRunSaysWhy(t *testing.T) {
	p := &keptReadsPlanque{had: []string{"outlook_list_messages"}}
	log, err := keptReadsRun(t, p, []string{"OUTLOOK_LIST_MESSAGES"}, false)
	if err != nil || len(p.set) != 0 || !strings.Contains(log, "OUTLOOK_LIST_MESSAGES: set already, so it's left as it is") {
		t.Fatalf("%v, set %v: %s", err, p.set, log)
	}
	p = &keptReadsPlanque{}
	log, err = keptReadsRun(t, p, []string{"OUTLOOK_LIST_CONTACTS"}, false)
	if err == nil || len(p.set) != 0 || !strings.Contains(log, "OUTLOOK_LIST_CONTACTS: listed, and this sign-in can't run it: this sign-in didn't give contacts") ||
		strings.Contains(log, "no kept connection's catalog lists it") {
		t.Fatalf("%v, set %v: %s", err, p.set, log)
	}
}
