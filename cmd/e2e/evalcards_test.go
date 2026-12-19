package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// fakeEvalCardsKIFF is KIFF's Cards list, preview and draft for -eval-cards. held: the agent holds a Card already;
// submitted counts drafts sent; once one is, the list holds the pinned Cards.
func fakeEvalCardsKIFF(t *testing.T, held bool) (*testaccount.Client, *int, *int) {
	t.Helper()
	previews, submitted := new(int), new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/me/mandates":
			var list []any
			if held {
				list = append(list, map[string]any{"id": "other", "subject": evalCardsAgent, "active": true})
			}
			if *submitted > 0 {
				for _, c := range evalCards {
					v := map[string]any{"subject": evalCardsAgent, "active": true}
					for k, x := range c {
						v[k] = x
					}
					list = append(list, v)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"mandates": list})
		case "POST /v1/me/agent-drafts/preview":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if !namesTheAgent(b) {
				// As KIFF: "card 0: subject: agents: agent id must be 1–200 characters".
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			*previews++
			_ = json.NewEncoder(w).Encode(map[string]any{"cards": evalCards, "openings_digest": "open-digest-1", "contract_digest": "contract-digest-1"})
		case "POST /v1/me/agent-drafts":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			if b["openings_digest"] != "open-digest-1" || b["contract_digest"] != "contract-digest-1" || b["agent_id"] != evalCardsAgent || !namesTheAgent(b) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			*submitted++
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmed"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return &testaccount.Client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}, previews, submitted
}

// Step 1 previews the pinned Cards and prints both digests; it submits nothing.
func TestEvalCardsStepOnePreviewsOnly(t *testing.T) {
	kiffc, previews, submitted := fakeEvalCardsKIFF(t, false)
	var out bytes.Buffer
	if err := evalCardsOn(context.Background(), kiffc, "", "", &out); err != nil {
		t.Fatal(err)
	}
	if *previews != 1 || *submitted != 0 || !strings.Contains(out.String(), "openings_digest: open-digest-1") || !strings.Contains(out.String(), "nothing submitted") {
		t.Errorf("previews %d, submitted %d:\n%s", *previews, *submitted, out.String())
	}
}

// Step 2 submits only with step 1's digests, then reads every Card back as previewed.
func TestEvalCardsStepTwoSubmitsWhatWasReadAndReadsItBack(t *testing.T) {
	kiffc, _, submitted := fakeEvalCardsKIFF(t, false)
	var out bytes.Buffer
	if err := evalCardsOn(context.Background(), kiffc, "open-digest-1", "contract-digest-1", &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if *submitted != 1 || !strings.Contains(out.String(), "holds its 4 Cards as previewed") {
		t.Errorf("submitted %d:\n%s", *submitted, out.String())
	}
	kiffc, _, submitted = fakeEvalCardsKIFF(t, false)
	if err := evalCardsOn(context.Background(), kiffc, "other-digest", "contract-digest-1", &out); err == nil || *submitted != 0 {
		t.Errorf("a digest that isn't step 1's went through: err %v, submitted %d", err, *submitted)
	}
}

// An agent that holds a Card already is left as it is: nothing previewed or submitted.
func TestEvalCardsLeavesAnAgentWithCards(t *testing.T) {
	kiffc, previews, submitted := fakeEvalCardsKIFF(t, true)
	err := evalCardsOn(context.Background(), kiffc, "", "", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "already holds Card") || *previews != 0 || *submitted != 0 {
		t.Errorf("err %v, previews %d, submitted %d", err, *previews, *submitted)
	}
}

// -eval-cards runs on the test stack alone: production's Eval account is never touched by it.
func TestEvalCardsRunsOnTheTestStackAlone(t *testing.T) {
	for _, s := range []string{"", "production", "prod"} {
		err := runEvalCards(context.Background(), "https://kiff.invalid", config{session: "s", phone: "p"}, s, "", "", &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "test stack alone") {
			t.Errorf("stack %q: %v", s, err)
		}
	}
}

// The pinned Cards are production's: update_dispute's $500 a call holds T-2004's $800 (on_exceed owner), with 40
// calls and $90,000 a day; close_dispute refuses past $100 a call, 20 calls or $10,000 a day; the two reads count.
func TestEvalCardsAreProductionsTerms(t *testing.T) {
	byID := map[string]map[string]any{}
	for _, c := range evalCards {
		byID[c["id"].(string)] = c
	}
	pin := func(id, want string) {
		b, _ := json.Marshal(byID[id])
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s: %s", id, want, b)
		}
	}
	pin("chargebacks-eval-update-dispute-2", `"on_exceed":"owner"`)
	pin("chargebacks-eval-update-dispute-2", `"max":50000`)
	pin("chargebacks-eval-update-dispute-2", `"limit":9000000`)
	pin("chargebacks-eval-update-dispute-2", `"limit":40`)
	pin("chargebacks-eval-close-dispute-2", `"on_exceed":"refuse"`)
	pin("chargebacks-eval-close-dispute-2", `"max":10000`)
	pin("chargebacks-eval-close-dispute-2", `"limit":20`)
	pin("chargebacks-eval-list-disputes-2", `"limit":500`)
	pin("chargebacks-eval-retrieve-dispute-2", `"limit":1600`)
	if len(evalCards) != 4 {
		t.Errorf("%d Cards pinned, want 4", len(evalCards))
	}
}

// The Cards job runs on a person's dispatch in the test environment, never while an Eval runs or in its group, with
// the test stack's own secrets, and takes only step 1's two digests as inputs.
func TestTheEvalCardsJobRunsOnTheTestStack(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/e2e-eval-cards.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"    environment: test\n", "  group: e2e-eval-cards\n", "--workflow eval.yml", "          E2E_STACK: test\n",
		"          E2E_KIFF_SESSION: ${{ secrets.TEST_E2E_KIFF_SESSION }}\n", "          E2E_APPROVAL_KEY: ${{ secrets.TEST_E2E_APPROVAL_KEY }}\n",
		`go run ./cmd/e2e -eval-cards -digest "$DIGEST" -contract "$CONTRACT"`} {
		if !strings.Contains(s, want) {
			t.Errorf("e2e-eval-cards.yml is missing %q", want)
		}
	}
	if strings.Contains(s, "test-account-2") || strings.Count(s, "type: string") != 2 {
		t.Error("e2e-eval-cards.yml shares the Eval's group, or takes inputs beyond the two digests")
	}
}

// namesTheAgent says whether every Card of a draft body names chargebacks-eval as its subject, as KIFF requires.
func namesTheAgent(b map[string]any) bool {
	cards, _ := b["cards"].([]any)
	if len(cards) == 0 {
		return false
	}
	for _, c := range cards {
		if m, _ := c.(map[string]any); m == nil || m["subject"] != evalCardsAgent {
			return false
		}
	}
	return true
}
