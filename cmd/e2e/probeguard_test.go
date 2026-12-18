package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// guardKIFF is KIFF's draft preview as kiff/cloud's handlers answer the five
// probes at 70ea0e7b, with its ceiling on accept off or on: a Card with no
// total refused as bounding nothing, then, with the switch on, the ceiling's
// shape unmarked refused (422) and a guard where KIFF's rules put none refused
// (409); otherwise the Card back as sent. It records
// every call and each preview's body.
type guardKIFF struct {
	on     bool
	calls  []string
	bodies []map[string]any
}

func (k *guardKIFF) client(t *testing.T) *testaccount.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.calls = append(k.calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.URL.Path != "/v1/me/agent-drafts/preview" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		k.bodies = append(k.bodies, body)
		card := body["cards"].([]any)[0].(map[string]any)
		aggs, _ := card["aggregates"].([]any)
		guarded := false
		for _, a := range aggs {
			guarded = guarded || a.(map[string]any)["origin"] == "guard"
		}
		pay := strings.Contains(card["id"].(string), "-pay-")
		reads := strings.HasSuffix(card["id"].(string), "-reads")
		switch {
		case len(aggs) == 0:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": refusedUnbound})
		case k.on && reads && !guarded:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": refusedUnmarked + ": send it with origin guard, or set a count of your own"})
		case k.on && guarded != pay:
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": refusedCeiling + " (count, 10000, calendar_day, origin guard, only where they put it): draft them again as KIFF words them, then sign"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"agent_id": probeAgent, "card_title": "probe's Card", "cards": []any{card},
				"openings_digest": "0123abcd", "contract_digest": "4567cdef"})
		}
	}))
	t.Cleanup(srv.Close)
	return &testaccount.Client{Base: srv.URL, HTTP: srv.Client()}
}

// Live KIFF reads as the switch it's in, from the four previews alone, and
// the probe holds only when that's the switch it expects.
func TestTheProbesTellTheSwitchKIFFReadsAs(t *testing.T) {
	for _, tc := range []struct {
		on     bool
		expect string
		holds  bool
	}{{false, "off", true}, {true, "on", true}, {false, "on", false}, {true, "off", false}} {
		k := &guardKIFF{on: tc.on}
		var out bytes.Buffer
		err := probeGuard(context.Background(), k.client(t), tc.expect, &out)
		if (err == nil) != tc.holds {
			t.Errorf("switch on %v, expecting %s: err %v\n%s", tc.on, tc.expect, err, out.String())
		}
		reads := map[bool]string{false: "off", true: "on"}[tc.on]
		if !strings.Contains(out.String(), "KIFF reads as the switch "+reads+";") {
			t.Errorf("switch on %v: the log doesn't say it reads as %s:\n%s", tc.on, reads, out.String())
		}
	}
}

// An answer that is neither switch's (a guard added where none was sent, say)
// stops the probe, whichever it expects.
func TestAnAnswerOfNeitherSwitchStopsTheProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"cards": []any{map[string]any{"aggregates": []any{map[string]any{"origin": "guard"}}}}})
	}))
	t.Cleanup(srv.Close)
	for _, expect := range []string{"off", "on"} {
		var out bytes.Buffer
		if err := probeGuard(context.Background(), &testaccount.Client{Base: srv.URL, HTTP: srv.Client()}, expect, &out); err == nil {
			t.Errorf("expecting %s, a guard on every Card held:\n%s", expect, out.String())
		}
		if !strings.Contains(out.String(), "KIFF reads as the switch neither;") {
			t.Errorf("the log doesn't say neither:\n%s", out.String())
		}
	}
}

// The probe sends KIFF's preview and nothing else: never a draft's submit, a
// Card or any other write. Each preview is read against the overlay's two
// tools, held by the probe's own agent, and the Cards are tafs's shapes: the
// pay Card's one grant opens money with its purchase rule, the fill and click
// Card's opens irreversible with a count of 0, both held for the owner.
func TestTheProbeSendsOnlyPreviewsOfTafsShapes(t *testing.T) {
	k := &guardKIFF{}
	if err := probeGuard(context.Background(), k.client(t), "off", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(k.calls) != len(probes) {
		t.Fatalf("calls: %v, want %d previews", k.calls, len(probes))
	}
	for _, c := range k.calls {
		if c != "POST /v1/me/agent-drafts/preview" {
			t.Errorf("a call that isn't the preview: %s", c)
		}
	}
	for i, b := range k.bodies {
		if b["agent_id"] != probeAgent || b["contract"] != probeContract || len(b["cards"].([]any)) != 1 {
			t.Errorf("preview %d: %v", i+1, b)
		}
		card := b["cards"].([]any)[0].(map[string]any)
		grants := card["grants"].([]any)
		onExceed := map[bool]string{true: "refuse", false: "owner"}[strings.HasSuffix(card["id"].(string), "-reads")]
		if card["subject"] != probeAgent || card["domain"] != "gateway" || card["on_exceed"] != onExceed || len(grants) != 1 {
			t.Errorf("preview %d's Card: %v", i+1, card)
		}
		g := grants[0].(map[string]any)
		want, known := map[string]string{probePay: "money", probeAct: "irreversible", probeRead: ""}[g["action"].(string)]
		opens, _ := g["opens"].([]any)
		if !known || (want == "") != (len(opens) == 0) || (want != "" && (len(opens) != 1 || opens[0].(map[string]any)["class"] != want)) {
			t.Errorf("preview %d's grant: %v", i+1, g)
		}
		if _, purchase := g["purchase"]; purchase != (g["action"] == probePay) {
			t.Errorf("preview %d: only the pay carries a purchase rule: %v", i+1, g)
		}
	}
	for _, name := range []string{probePay, probeAct, probeRead} {
		if !strings.Contains(probeContract, "  - name: "+name+"\n") {
			t.Errorf("the contract lacks %s", name)
		}
	}
}

// The public log names the Cards' probes and KIFF's answers, never what
// KIFF says of the account: no digest, no Card title.
func TestTheProbesLogNothingOfTheAccount(t *testing.T) {
	k := &guardKIFF{}
	var out bytes.Buffer
	if err := probeGuard(context.Background(), k.client(t), "off", &out); err != nil {
		t.Fatal(err)
	}
	for _, never := range []string{"0123abcd", "4567cdef", "probe's Card"} {
		if strings.Contains(out.String(), never) {
			t.Errorf("the log names %q:\n%s", never, out.String())
		}
	}
}

// Only off or on, and nothing read without the session and phone key.
func TestTheProbeTakesOnlyOffOrOn(t *testing.T) {
	for _, bad := range []string{"", "yes", "ON"} {
		if err := runProbeGuard(context.Background(), "http://127.0.0.1:0", config{session: "s", phone: "p"}, bad, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "off or on") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if err := runProbeGuard(context.Background(), "http://127.0.0.1:0", config{}, "off", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "E2E_KIFF_SESSION") {
		t.Errorf("no session: %v", err)
	}
}

// The probe's job runs by hand only, with one input that is off or on, in
// the test account's group, never beside an Eval or E2E run. Its one step
// with secrets runs -probe-guard alone, with the session and phone key only.
func TestTheProbeJobUsesOnlyTheTestAccountsSessionAndPhone(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-probe-guard.yml")
	if err != nil {
		t.Fatal(err)
	}
	w := string(b)
	if !strings.Contains(w, "\non:\n  workflow_dispatch:\n    inputs:\n      expect:\n") || !strings.Contains(w, `        type: choice
        options: ["off", "on"]
`) {
		t.Error("the job isn't by hand only, with expect off or on")
	}
	if !strings.Contains(w, "\npermissions:\n  contents: read\n") {
		t.Error("the job reads more than contents")
	}
	if !strings.Contains(w, "\nconcurrency:\n  group: test-account-2\n  cancel-in-progress: false\n") {
		t.Error("the job isn't in the test account's group, test-account-2")
	}
	secret := regexp.MustCompile(`secrets\.([A-Z0-9_]+)`)
	head, steps, _ := strings.Cut(w, "    steps:\n")
	if secret.MatchString(head) {
		t.Errorf("a secret outside the steps: %v", secret.FindAllString(head, -1))
	}
	runs := 0
	for _, step := range strings.Split(steps, "\n      - ")[1:] {
		used := secret.FindAllStringSubmatch(step, -1)
		if !strings.Contains(step, "go run ./cmd/e2e -probe-guard") {
			if len(used) > 0 {
				t.Errorf("a step that doesn't probe has secrets: %s", step)
			}
			continue
		}
		runs++
		if !strings.HasSuffix(strings.TrimSpace(step), `go run ./cmd/e2e -probe-guard "$EXPECT"`) {
			t.Errorf("the step runs more than -probe-guard: %s", step)
		}
		var names []string
		for _, u := range used {
			names = append(names, u[1])
		}
		if strings.Join(names, ",") != "E2E_KIFF_SESSION,E2E_PHONE_KEY" {
			t.Errorf("the step uses %v, want E2E_KIFF_SESSION and E2E_PHONE_KEY", names)
		}
	}
	if runs != 1 {
		t.Errorf("%d steps probe, want 1", runs)
	}
}
