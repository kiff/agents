package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiff/agents/eval/bench"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func builtFixture(agent string) builtAsk {
	return builtAsk{Method: http.MethodPost, Path: "/v1/me/agent-drafts", Body: map[string]any{
		"agent_id": agent, "label": "Refunds",
		"cards": []any{map[string]any{"subject": agent, "on_exceed": "owner"}, map[string]any{"subject": agent, "on_exceed": "refuse"}},
	}}
}

// The bench checks a built set as the owner's app does before it signs: KIFF's draft route alone, a draft's keys
// alone, the card's agent at the top and on every Card.
func TestABuiltSetIsCheckedAsTheAppChecksIt(t *testing.T) {
	if err := builtChecked(builtFixture("refunds-x"), "refunds-x"); err != nil {
		t.Fatalf("a built set the app signs: %v", err)
	}
	withDigest := builtFixture("refunds-x")
	withDigest.Body["openings_digest"] = "sha256:abc"
	if err := builtChecked(withDigest, "refunds-x"); err != nil {
		t.Errorf("a built set with KIFF's openings digest, as tafs cloud signs it: %v", err)
	}
	for name, mutate := range map[string]func(*builtAsk){
		"another route":         func(a *builtAsk) { a.Path = "/v1/me/agent-drafts/x/confirm" },
		"another agent on top":  func(a *builtAsk) { a.Body["agent_id"] = "other" },
		"another agent's Card":  func(a *builtAsk) { a.Body["cards"].([]any)[1].(map[string]any)["subject"] = "other" },
		"a key a draft doesn't": func(a *builtAsk) { a.Body["revises"] = "card-1" },
		"no Card":               func(a *builtAsk) { a.Body["cards"] = []any{} },
	} {
		ask := builtFixture("refunds-x")
		mutate(&ask)
		if builtChecked(ask, "refunds-x") == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

// A built set is created only once KIFF's own preview words it whole; an unworded preview creates
// nothing.
func TestABuiltSetIsConfirmedOnlyOnKIFFsWords(t *testing.T) {
	for _, c := range []struct {
		name    string
		preview string
		created bool
	}{
		{"worded", `{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":["b"]}]}`, true},
		{"no title", `{"cards":[{"lines":["a"]},{"lines":["b"]}]}`, false},
		{"a Card unworded", `{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":[]}]}`, false},
	} {
		var calls []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.Method+" "+r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/me/agent-drafts/preview":
				_, _ = w.Write([]byte(c.preview))
			case "/v1/me/agent-drafts":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["agent_id"] != "refunds-x" {
					http.Error(w, "not the built body", http.StatusBadRequest)
					return
				}
				_, _ = w.Write([]byte(`{"id":"drf_1","version":"v1","status":"draft"}`))
			default:
				_, _ = w.Write([]byte(`{"status":"confirmed"}`))
			}
		}))
		created, err := createBuilt(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, builtFixture("refunds-x"), "refunds-x")
		srv.Close()
		if c.created {
			if id, _ := created["id"].(string); err != nil || id != "drf_1" || strings.Join(calls, ",") != "POST /v1/me/agent-drafts/preview,POST /v1/me/agent-drafts" {
				t.Errorf("%s: %v %v %v", c.name, created, err, calls)
			}
		} else if err == nil || len(calls) != 1 {
			t.Errorf("%s: created anyway: %v %v", c.name, err, calls)
		}
	}
}

// A check that answers the built step hands the bench the built set; one that answers Coach's step hands none, and
// the bench confirms Coach's draft as before.
func TestACheckThatAnswersTheBuiltSetHandsItOver(t *testing.T) {
	built, err := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true, "step": "built_cards",
		"request": map[string]any{"id": "draft", "method": "POST", "path": "/v1/me/agent-drafts", "body": map[string]any{"agent_id": "refunds-x"}}})
	if err != nil || built.Built == nil || built.Built.Path != "/v1/me/agent-drafts" || built.Built.Body["agent_id"] != "refunds-x" {
		t.Fatalf("the built step: %+v %v", built, err)
	}
	coach, err := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true, "step": "tools_and_cards"})
	if err != nil || coach.Built != nil {
		t.Errorf("Coach's step handed a built set: %+v %v", coach, err)
	}
	refused, _ := checkedFrom(map[string]any{"outcome": "answered", "answer": "failed: no", "checked_on_read": true, "step": "built_cards",
		"request": map[string]any{"path": "/v1/me/agent-drafts"}})
	if refused.Built != nil {
		t.Error("a refusal handed a built set")
	}
	if slices.Contains(appCan, "built_cards") || !slices.Contains(appCanBuilt, "built_cards") || !slices.Contains(appCanBuilt, "built_combined") {
		t.Errorf("the built set is offered without a grant the app would offer it on: %v / %v", appCan, appCanBuilt)
	}
}

// Every check says the step it took, ok or refused, so a refusal over the built set is told from one over Coach's
// draft (bench 50608351050's task 06 couldn't be).
func TestEveryCheckSaysItsStep(t *testing.T) {
	refused, err := checkedFrom(map[string]any{"outcome": "answered", "answer": "failed: no", "code": "rules_ask_unheld",
		"checked_on_read": true, "step": "built_cards"})
	if err != nil || checkLine(refused) != "check: step built_cards, refused rules_ask_unheld" {
		t.Errorf("a refusal: %q %v", checkLine(refused), err)
	}
	ok, _ := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true, "step": "tools_and_cards"})
	if checkLine(ok) != "check: step tools_and_cards, ok" {
		t.Errorf("an ok: %q", checkLine(ok))
	}
	old, _ := checkedFrom(map[string]any{"outcome": "ok", "version": "v1", "checked_on_read": true})
	if checkLine(old) != "check: step not said, ok" {
		t.Errorf("no step: %q", checkLine(old))
	}
}

// A desk task alone in its leg runs with -desk, by the task's own app, never its name: bench 50608351050's 22 ran
// alone and stopped on "add -desk". A leg of several tasks keeps its command as it was.
func TestALoneDeskTaskRunsWithTheDesk(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/eval.yml")
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	for _, want := range []string{
		`case "$leg" in *,*) ;; *) jq -e --arg id "$leg" '.tasks[] | select(.id == $id) | .app == "desk"' eval/bench/tasks/tasks.json > /dev/null && alone=(-desk) ;; esac`,
		`./e2e-bench "${common[@]}" "${alone[@]}" -keep-earlier -bench "$leg"`,
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("eval.yml lacks %s", want)
		}
	}
	tasks, err := bench.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range tasks {
		if tk.ID == "22-desk-wait" && tk.App != "desk" {
			t.Errorf("22's app is %q: the leg's -desk reads it", tk.App)
		}
	}
}

// A built set KIFF took as confirmed at once is recorded as any confirmed draft is (bench 50613035915: confirming it a
// second time answered 409): the draft, its agent for the sweep, and its Cards.
func TestABuiltSetKIFFConfirmedAtOnceIsKeptNotConfirmedAgain(t *testing.T) {
	var log strings.Builder
	tt := &test{out: &redacting{w: &strings.Builder{}}, cfg: config{log: &log}}
	tt.keepConfirmed("drf_1", map[string]any{"id": "drf_1", "status": "confirmed", "agent_id": "refunds-x", "card_ids": []any{"c-1", "c-2"}})
	if !slices.Contains(tt.draftIDs, "drf_1") || !slices.Contains(tt.tafAgents, "refunds-x") || len(tt.cardIDs) != 2 {
		t.Errorf("kept: drafts %v agents %v cards %v", tt.draftIDs, tt.tafAgents, tt.cardIDs)
	}
}

// approve's path for a built set, through a fake KIFF: a create KIFF answers confirmed makes no /confirm and keeps the
// draft, its agent and Cards; one it answers as a draft is confirmed exactly once.
func TestApproveConfirmsABuiltSetOnceAtMost(t *testing.T) {
	for _, status := range []string{"confirmed", "draft"} {
		var confirms int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/v1/me/agent-drafts/preview":
				_, _ = w.Write([]byte(`{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":["b"]}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/v1/me/agent-drafts":
				_, _ = w.Write([]byte(`{"id":"drf_1","version":"v1","status":"` + status + `","agent_id":"refunds-x","card_ids":["c-1","c-2"],"claim_secret":"kiff_claim_NEVERSHOWN","sealed_claim":"k1.NEVERSHOWN"}`))
			case strings.HasSuffix(r.URL.Path, "/confirm"):
				confirms++
				_, _ = w.Write([]byte(`{"status":"confirmed","agent_id":"refunds-x","card_ids":["c-1","c-2"]}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		var log, out strings.Builder
		tt := &test{out: &redacting{w: &out}, cfg: config{log: &log}, kiff: &client{Base: srv.URL, HTTP: srv.Client()}}
		_, err := tt.confirmBuiltSet(context.Background(), builtFixture("refunds-x"), "refunds-x")
		// The claim KIFF answered is dropped at once: nothing the bench keeps, logs or writes holds it, and the
		// draft is listed for cleanup's discard.
		if kept := fmt.Sprint(tt.draftIDs, tt.tafAgents, tt.cardIDs, tt.builtDrafts); strings.Contains(log.String()+out.String()+kept, "NEVERSHOWN") {
			t.Errorf("%s: the claim reached the log, the output or the run's records", status)
		}
		if !slices.Equal(tt.builtDrafts, []string{"drf_1"}) {
			t.Errorf("%s: built drafts for cleanup %v", status, tt.builtDrafts)
		}
		srv.Close()
		want := map[string]int{"confirmed": 0, "draft": 1}[status]
		if err != nil || confirms != want || !slices.Contains(tt.draftIDs, "drf_1") || !slices.Contains(tt.tafAgents, "refunds-x") || len(tt.cardIDs) != 2 {
			t.Errorf("%s: err %v, confirms %d (want %d), drafts %v, agents %v, cards %v", status, err, confirms, want, tt.draftIDs, tt.tafAgents, tt.cardIDs)
		}
	}
}

// createBuilt's answer never holds what mints the draft's key: KIFF's clear claim and its seal are dropped before the
// answer is returned, so nothing that reads it can keep one.
func TestABuiltCreateDropsItsClaim(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/me/agent-drafts/preview" {
			_, _ = w.Write([]byte(`{"card_title":"Refunds","cards":[{"lines":["a"]},{"lines":["b"]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"drf_1","version":"v1","status":"confirmed","claim_secret":"kiff_claim_x","sealed_claim":"k1.x"}`))
	}))
	defer srv.Close()
	created, err := createBuilt(context.Background(), &client{Base: srv.URL, HTTP: srv.Client()}, builtFixture("refunds-x"), "refunds-x")
	if err != nil || created["claim_secret"] != nil || created["sealed_claim"] != nil || created["id"] != "drf_1" {
		t.Errorf("created %v %v", created, err)
	}
}
