package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A fresh Coach's try ends each Card in force whose subject is the agent that holds coach-reads, and no other: not
// coach-reads, not one already ended, not another taf's, and not one another agent holds with Coach beside it. Each ending is on the try's record, as the person's act.
func TestAFreshCoachsTryEndsCoachsOtherCards(t *testing.T) {
	cards := func(reads bool) []map[string]any {
		out := []map[string]any{
			{"id": "coach-taf-task", "subject": "ag_coach", "active": true},
			{"id": "coach-run-stop", "subject": "ag_coach", "active": false},
			{"id": "setup-reads-g1", "subject": "ag_other", "subjects": []any{"ag_other", "ag_coach"}, "active": true},
			{"id": "coach-checks", "subject": "ag_coach", "subjects": []any{"ag_coach"}, "active": true},
			{"id": "refunds", "subject": "ag_taf", "active": true},
		}
		if reads {
			out = append(out, map[string]any{"id": "coach-reads", "subject": "ag_coach", "active": true})
		}
		return out
	}
	for _, reads := range []bool{true, false} {
		var ended []string
		kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/me/mandates":
				_ = json.NewEncoder(w).Encode(map[string]any{"mandates": cards(reads)})
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/revoke"):
				ended = append(ended, strings.Split(r.URL.Path, "/")[4])
				_, _ = w.Write([]byte(`{}`))
			default:
				http.NotFound(w, r)
			}
		}))
		var out bytes.Buffer
		rec := &sayRecord{w: &out, host: "cloud.test", kiff: hostOf(kiff.URL), now: time.Now}
		n, err := endCoachsCards(context.Background(), &client{Base: kiff.URL, HTTP: rec.recording(http.DefaultClient)}, coachReads)
		kiff.Close()
		if !reads {
			if !errors.Is(err, errNoCoachReads) || len(ended) > 0 {
				t.Errorf("with no coach-reads: %v, ended %v", err, ended)
			}
			continue
		}
		if err != nil || n != 2 || !slices.Equal(ended, []string{"coach-taf-task", "coach-checks"}) {
			t.Fatalf("ended %d, %v: %v", n, ended, err)
		}
		var acts []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			var a recordedAct
			if err := json.Unmarshal([]byte(line), &a); err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			acts = append(acts, a.To+" "+a.Act+" "+a.Of)
		}
		if !slices.Equal(acts, []string{"kiff end coach-taf-task", "kiff end coach-checks"}) {
			t.Errorf("the record holds %v", acts)
		}
	}
}

// Only a plan that says fresh_coach ends anything, and it does so before Coach hears a word.
func TestOnlyAFreshCoachsPlanEndsCards(t *testing.T) {
	var p sayPlan
	if err := json.Unmarshal([]byte(`{"row":"r1","say":"s"}`), &p); err != nil || p.FreshCoach {
		t.Fatalf("a plan that doesn't say it: %+v %v", p, err)
	}
	b, err := os.ReadFile("say.go")
	if err != nil {
		t.Fatal(err)
	}
	run := string(b)[strings.Index(string(b), "func sayRun("):]
	guard, end, said := strings.Index(run, "if plan.FreshCoach {"), strings.Index(run, "endCoachsCards("), strings.Index(run, `"== said: %s\n"`)
	if strings.Count(string(b), "endCoachsCards(") != 1 || guard < 0 || end < guard || end-guard > 80 || said < end {
		t.Fatalf("the ending isn't under fresh_coach alone, before the first line: %d %d %d", guard, end, said)
	}
}
