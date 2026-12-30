package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The judge's kept sign-ins are asked for on the test stack alone, as the judge, by catalog entry: anything else asks nothing.
func TestAKeptSignInIsAskedAsTheJudgeOnTheTestStackAlone(t *testing.T) {
	judge := map[string]string{"E2E_STACK": "test", judgeAgentEnv: "agt_judge", judgeKeyEnv: "k"}
	for name, c := range map[string]struct {
		env     map[string]string
		entries string
		says    string
	}{
		"another stack":  {map[string]string{judgeAgentEnv: "agt_judge", judgeKeyEnv: "k"}, "connector:composio:gmail", "test stack alone"},
		"no judge's key": {map[string]string{"E2E_STACK": "test", judgeAgentEnv: "agt_judge"}, "connector:composio:gmail", "asks as the judge"},
		"not an entry":   {judge, "gmail", "takes catalog entries"},
		"a path in it":   {judge, "connector:composio:gmail/../x", "takes catalog entries"},
		"no toolkit":     {judge, "connector:gmail", "takes catalog entries"},
		"three parts":    {judge, "connector:composio:gmail:x", "takes catalog entries"},
		"nothing to ask": {judge, " , ", "needs one entry or more"},
	} {
		env := func(k string) string { return c.env[k] }
		err := runKeptRequest(context.Background(), c.entries, false, env, &redacting{})
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A managed app's connection is named by the entry it was asked by, and nothing else is.
func TestAKeptSignInIsKnownByItsEntry(t *testing.T) {
	var g testaccount.Grant
	g.Request.Connector.Provider, g.Request.Connector.Toolkit = "composio", "outlook"
	if got := keptGrantEntry(g); got != "connector:composio:outlook" || !keptEntry(got) {
		t.Fatalf("named %q", got)
	}
	if got := keptGrantEntry(testaccount.Grant{}); got != "" {
		t.Fatalf("a connection with no app named %q", got)
	}
}

// A connection planque made is never named in the log, which may be public: a read-back that fails prints the entry, and
// its id only as the runner's mark for it.
func TestAKeptRequestsConnectionIsNeverNamedInTheLog(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const id = "grt_judgeKept9x7"
	planque := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/accounts/tnt/catalog/connector:composio:gmail/grants":
			// As planque reads a request: a field it doesn't know is refused, naming it.
			var ask struct {
				Agent string `json:"agent"`
			}
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&ask); err != nil || ask.Agent != "agt_judge" {
				http.Error(w, fmt.Sprintf(`{"error":"the body must be a JSON object with the documented fields: %v"}`, err), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			// As planque answers a catalog grant: wrapped, beside whether it needs a key.
			_ = json.NewEncoder(w).Encode(map[string]any{"grant": map[string]any{"id": id, "status": "pending_approval"}, "needs_key": false})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/tnt/grants":
			// Not listed yet: the read-back fails, naming what it looked for.
			_ = json.NewEncoder(w).Encode(map[string]any{"grants": []any{}})
		default:
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
		}
	}))
	defer planque.Close()
	phone := testaccount.NewPhone(key, planque.URL, "tnt", planque.Client())
	asks := &client{Base: planque.URL, HTTP: planque.Client(), Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer k") }}
	var log strings.Builder
	out := &redacting{w: &log}
	_, err := askKept(context.Background(), asks, phone, "connector:composio:gmail", "agt_judge", out)
	if err == nil {
		t.Fatal("a read-back that found nothing was taken")
	}
	fmt.Fprintln(out, "FAIL:", err)
	if strings.Contains(log.String(), id) || !strings.Contains(log.String(), "<the connection>") {
		t.Fatalf("the log: %s", log.String())
	}
}

// A dry run asks for nothing: it says which apps it would ask for, and which the judge holds already. A run that isn't dry
// asks for each app the judge doesn't hold, and for none it does, in any case.
func TestAKeptRequestsDryRunAsksForNothing(t *testing.T) {
	apps := []string{"connector:composio:gmail", "connector:composio:Outlook"}
	held := map[string]string{"connector:composio:outlook": "pending_approval"}
	var asked []string
	ask := func(entry string) (string, error) { asked = append(asked, entry); return "pending_approval", nil }
	var log strings.Builder
	if err := askEach(apps, held, true, ask, &log); err != nil || len(asked) != 0 {
		t.Fatalf("a dry run asked for %v: %v", asked, err)
	}
	if !strings.Contains(log.String(), "connector:composio:gmail: would be asked") || !strings.Contains(log.String(), "connector:composio:Outlook: the judge holds it already") {
		t.Fatalf("a dry run said: %s", log.String())
	}
	if err := askEach(apps, held, false, ask, &log); err != nil || len(asked) != 1 || asked[0] != apps[0] {
		t.Fatalf("a run asked for %v: %v", asked, err)
	}
}

// planque answers a catalog grant wrapped, {grant, needs_key}, as Coach reads it: the ask reads the connection's id from it, and
// reads it back by that id, for the judge's agent. A flat answer, as a reviewed entry may give, is read too.
func TestAKeptSignInIsReadBackFromPlanquesAnswer(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	const id = "grt_judgeKept4q2"
	for name, made := range map[string]map[string]any{
		"wrapped": {"grant": map[string]any{"id": id, "status": "pending_approval"}, "needs_key": false},
		"flat":    {"id": id, "status": "pending_approval"},
	} {
		planque := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/accounts/tnt/catalog/connector:composio:outlook/grants":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(made)
			case r.Method == http.MethodGet && r.URL.Path == "/v1/accounts/tnt/grants":
				_ = json.NewEncoder(w).Encode(map[string]any{"grants": []any{map[string]any{"id": id, "status": "pending_approval",
					"request": map[string]any{"agent": "agt_judge"}}}})
			default:
				http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			}
		}))
		phone := testaccount.NewPhone(key, planque.URL, "tnt", planque.Client())
		asks := &client{Base: planque.URL, HTTP: planque.Client(), Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer k") }}
		var log strings.Builder
		status, err := askKept(context.Background(), asks, phone, "connector:composio:outlook", "agt_judge", &redacting{w: &log})
		planque.Close()
		if err != nil || status != "pending_approval" {
			t.Errorf("%s: %q %v", name, status, err)
		}
	}
}
