package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// keptPlanque stands for planque on the test stack: it lists the account's connections as their views, each with the digest
// the phone makes of its request, approves one with a sign-in link, and confirms it with the code its link carried.
type keptPlanque struct {
	mu        sync.Mutex
	status    map[string]string // id → status
	agent     map[string]string // id → the agent it's for
	toolkit   map[string]string // id → its app
	approved  []string
	confirmed []string
	refuse    map[string]bool // ids whose yes planque refuses
	restart   map[string]bool // signed-in ids whose yes again planque answers with a new link, as when the words name no account
}

func (k *keptPlanque) view(id string) map[string]any {
	request := `{"agent":"` + k.agent[id] + `","connector":{"provider":"composio","toolkit":"` + k.toolkit[id] + `"}}`
	sum := sha256.Sum256([]byte(request))
	return map[string]any{"id": id, "status": k.status[id], "digest": hex.EncodeToString(sum[:]), "request": json.RawMessage(request)}
}

func (k *keptPlanque) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	const at = "/v1/accounts/tnt/grants"
	switch {
	case r.Method == http.MethodGet && r.URL.Path == at:
		var gs []any
		for _, id := range []string{"grt_out", "grt_gm", "grt_cal", "grt_other"} {
			if _, ok := k.status[id]; ok {
				gs = append(gs, k.view(id))
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"grants": gs})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, at+"/") && strings.HasSuffix(r.URL.Path, "/approve"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, at+"/"), "/approve")
		if k.refuse[id] {
			http.Error(w, `{"error":"not now"}`, http.StatusServiceUnavailable)
			return
		}
		k.approved = append(k.approved, id)
		if k.status[id] == "signed_in" && !k.restart[id] {
			// As planque's resumeConnectorSignIn answers the approving device's yes again over words naming the account.
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "signed_in", "account": "Test mailbox", "confirm": "code_" + id, "confirm_by": "2026-12-30T23:00:00Z"})
			return
		}
		k.status[id] = "approved"
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "approved", "sign_in_url": "https://vendor.example/oauth?state=s_" + id})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, at+"/") && strings.HasSuffix(r.URL.Path, "/confirm"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, at+"/"), "/confirm")
		var body struct {
			Confirm string `json:"confirm"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Confirm != "code_"+id {
			http.Error(w, `{"error":"the code isn't this sign-in's"}`, http.StatusBadRequest)
			return
		}
		k.confirmed = append(k.confirmed, id)
		k.status[id] = "connected"
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "connected"})
	default:
		http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
	}
}

func keptPhone(t *testing.T, k *keptPlanque) (*testaccount.Phone, []testaccount.Grant) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srv := httptest.NewServer(k)
	t.Cleanup(srv.Close)
	phone := testaccount.NewPhone(key, srv.URL, "tnt", srv.Client())
	gs, err := phone.Grants(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return phone, keptOf(gs, "agt_judge")
}

// The account's phone gives its yes to each of the judge's asks that waits, and each sign-in link goes to the sealed writer
// alone: never to the log, which names no link and no connection. One connected already, one not asked, and another agent's
// ask for the same app are never approved.
func TestTheJudgesAsksAreApprovedAsThePhoneAndTheirLinksSealed(t *testing.T) {
	k := &keptPlanque{
		status:  map[string]string{"grt_out": "pending", "grt_gm": "connected", "grt_other": "pending"},
		agent:   map[string]string{"grt_out": "agt_judge", "grt_gm": "agt_judge", "grt_other": "agt_taf"},
		toolkit: map[string]string{"grt_out": "outlook", "grt_gm": "gmail", "grt_other": "googlecalendar"},
	}
	phone, kept := keptPhone(t, k)
	var sealed, log strings.Builder
	out := &redacting{w: &log}
	apps := []string{"connector:composio:outlook", "connector:composio:gmail", "connector:composio:googlecalendar"}
	if err := approveKept(context.Background(), phone, kept, apps, &sealed, nil, out); err != nil {
		t.Fatal(err)
	}
	if want := "connector:composio:outlook\thttps://vendor.example/oauth?state=s_grt_out\n"; sealed.String() != want {
		t.Fatalf("sealed %q, want %q", sealed.String(), want)
	}
	if len(k.approved) != 1 || k.approved[0] != "grt_out" {
		t.Fatalf("approved %v", k.approved)
	}
	for _, said := range []string{"connector:composio:outlook: approved as the account's phone: its sign-in link is sealed",
		"connector:composio:gmail: connected, so nothing is approved", "connector:composio:googlecalendar: not asked for the judge yet"} {
		if !strings.Contains(log.String(), said) {
			t.Errorf("the log doesn't say %q: %s", said, log.String())
		}
	}
	for _, never := range []string{"vendor.example", "grt_", "s_grt"} {
		if strings.Contains(log.String(), never) {
			t.Errorf("the log holds %q: %s", never, log.String())
		}
	}
}

// A sign-in is confirmed as the phone only from the app's own sign-in link, on this account, for one of the judge's asks:
// its code is taken, and the connection read back as connected. Another agent's ask, another account, any other link and
// one carrying no code are refused, nothing is confirmed by them, and the log names no code or connection.
func TestASignInIsConfirmedOnlyForOneOfTheJudgesAsks(t *testing.T) {
	k := &keptPlanque{
		status:  map[string]string{"grt_out": "signed_in", "grt_other": "signed_in"},
		agent:   map[string]string{"grt_out": "agt_judge", "grt_other": "agt_taf"},
		toolkit: map[string]string{"grt_out": "outlook", "grt_other": "gmail"},
	}
	phone, kept := keptPhone(t, k)
	var log strings.Builder
	links := strings.Join([]string{
		"tafs://planque/signed-in?tenant=tnt&grant=grt_out&confirm=code_grt_out",
		"tafs://planque/signed-in?tenant=tnt&grant=grt_other&confirm=code_grt_other",
		"tafs://planque/signed-in?tenant=tnt_else&grant=grt_out&confirm=code_grt_out",
		"https://planque.example/signed-in?tenant=tnt&grant=grt_out&confirm=code_grt_out",
		"tafs://planque/signed-in?tenant=tnt&grant=grt_out",
	}, "\n")
	err := confirmKept(context.Background(), phone, "tnt", kept, links, &redacting{w: &log})
	if err == nil || !strings.Contains(err.Error(), "4 link(s) refused") {
		t.Fatalf("four links refused: %v", err)
	}
	if len(k.confirmed) != 1 || k.confirmed[0] != "grt_out" {
		t.Fatalf("confirmed %v", k.confirmed)
	}
	if !strings.Contains(log.String(), "connector:composio:outlook: confirmed as the account's phone: connected, read back as connected") {
		t.Errorf("the log: %s", log.String())
	}
	for _, never := range []string{"code_", "grt_", "tnt_else", "planque.example"} {
		if strings.Contains(log.String(), never) {
			t.Errorf("the log holds %q: %s", never, log.String())
		}
	}
}

// One app whose yes fails doesn't lose what was sealed before it, nor stop the apps after it: each ask approved has its link
// in no other place, and isn't approved again. The run fails at the end, naming how many weren't.
func TestAYesThatFailsKeepsTheLinksSealedAroundIt(t *testing.T) {
	k := &keptPlanque{
		status:  map[string]string{"grt_out": "pending", "grt_gm": "pending", "grt_cal": "pending"},
		agent:   map[string]string{"grt_out": "agt_judge", "grt_gm": "agt_judge", "grt_cal": "agt_judge"},
		toolkit: map[string]string{"grt_out": "outlook", "grt_gm": "gmail", "grt_cal": "googlecalendar"},
		refuse:  map[string]bool{"grt_gm": true},
	}
	phone, kept := keptPhone(t, k)
	var sealed, log strings.Builder
	apps := []string{"connector:composio:outlook", "connector:composio:gmail", "connector:composio:googlecalendar"}
	err := approveKept(context.Background(), phone, kept, apps, &sealed, nil, &redacting{w: &log})
	if err == nil || !strings.Contains(err.Error(), "1 app(s) not approved") {
		t.Fatalf("one refused: %v", err)
	}
	want := "connector:composio:outlook\thttps://vendor.example/oauth?state=s_grt_out\n" +
		"connector:composio:googlecalendar\thttps://vendor.example/oauth?state=s_grt_cal\n"
	if sealed.String() != want {
		t.Fatalf("sealed %q, want %q", sealed.String(), want)
	}
	if !strings.Contains(log.String(), "connector:composio:gmail: not approved as the account's phone") || strings.Contains(log.String(), "vendor.example") {
		t.Fatalf("the log: %s", log.String())
	}
}

// A sign-in that finished at the provider and never came back to the app is confirmed by the phone's yes again: planque keeps
// it and gives the code, and the run confirms and reads it back, with nothing sealed and no code or link in the log. Where
// planque starts it again instead, its new link is sealed, as an approve's is.
func TestASignInThatNeverCameBackIsConfirmedByThePhonesYesAgain(t *testing.T) {
	k := &keptPlanque{
		status:  map[string]string{"grt_out": "signed_in", "grt_gm": "signed_in"},
		agent:   map[string]string{"grt_out": "agt_judge", "grt_gm": "agt_judge"},
		toolkit: map[string]string{"grt_out": "outlook", "grt_gm": "gmail"},
		restart: map[string]bool{"grt_gm": true},
	}
	phone, kept := keptPhone(t, k)
	var sealed, log strings.Builder
	apps := []string{"connector:composio:outlook", "connector:composio:gmail"}
	if err := approveKept(context.Background(), phone, kept, apps, &sealed, nil, &redacting{w: &log}); err != nil {
		t.Fatal(err)
	}
	if len(k.confirmed) != 1 || k.confirmed[0] != "grt_out" || k.status["grt_out"] != "connected" {
		t.Fatalf("confirmed %v, status %q", k.confirmed, k.status["grt_out"])
	}
	if want := "connector:composio:gmail\thttps://vendor.example/oauth?state=s_grt_gm\n"; sealed.String() != want {
		t.Fatalf("sealed %q, want %q", sealed.String(), want)
	}
	for _, said := range []string{"connector:composio:outlook: signed in at the app; confirmed as the account's phone: connected, read back as connected",
		"connector:composio:gmail: its sign-in started again: a new link is sealed"} {
		if !strings.Contains(log.String(), said) {
			t.Errorf("the log doesn't say %q: %s", said, log.String())
		}
	}
	for _, never := range []string{"code_", "vendor.example", "grt_"} {
		if strings.Contains(log.String(), never) {
			t.Errorf("the log holds %q: %s", never, log.String())
		}
	}
}
