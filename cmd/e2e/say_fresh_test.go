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

// A fresh Coach's try ends each Card in force whose subject is Coach's agent, found by its own Cards (coach-…), and no
// other: not coach-reads, not one already ended, not another taf's, and not one another agent holds with Coach beside it.
// Coach holding other Cards and no coach-reads ends them all; Coach holding none ends nothing and starts from there, as a
// new account's Coach; two agents holding Coach's Cards end nothing. Each ending is on the try's record, as the person's act.
func TestAFreshCoachsTryEndsCoachsOtherCards(t *testing.T) {
	theirs := []map[string]any{
		{"id": "setup-reads-g1", "subject": "ag_other", "subjects": []any{"ag_other", "ag_coach"}, "active": true},
		{"id": "refunds", "subject": "ag_taf", "active": true},
	}
	coachs := []map[string]any{
		{"id": "coach-taf-task", "subject": "ag_coach", "active": true},
		{"id": "coach-run-stop", "subject": "ag_coach", "active": false},
		{"id": "coach-checks", "subject": "ag_coach", "subjects": []any{"ag_coach"}, "active": true},
	}
	reads := map[string]any{"id": "coach-reads", "subject": "ag_coach", "active": true}
	for _, c := range []struct {
		name  string
		cards []map[string]any
		ended []string
		said  string
		err   error
	}{
		{"with coach-reads", append(append(slices.Clone(theirs), coachs...), reads), []string{"coach-taf-task", "coach-checks"},
			"a fresh Coach: 2 of its Cards ended, coach-reads kept", nil},
		{"with no coach-reads", append(slices.Clone(theirs), coachs...), []string{"coach-taf-task", "coach-checks"},
			"a fresh Coach: 2 of its Cards ended; it held no coach-reads", nil},
		{"with none of Coach's", append(slices.Clone(theirs), map[string]any{"id": "coach-taf-task", "subject": "ag_coach", "active": false}), nil,
			"a fresh Coach: it holds no Card in force, as a new account's Coach before its first job, so nothing was ended", nil},
		{"with two Coaches", append(append(slices.Clone(theirs), coachs...), map[string]any{"id": "coach-reads", "subject": "ag_coach2", "active": true}), nil, "", errTwoCoaches},
	} {
		var ended []string
		kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/me/mandates":
				_ = json.NewEncoder(w).Encode(map[string]any{"mandates": c.cards})
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/revoke"):
				ended = append(ended, strings.Split(r.URL.Path, "/")[4])
				_, _ = w.Write([]byte(`{}`))
			default:
				http.NotFound(w, r)
			}
		}))
		var out bytes.Buffer
		rec := &sayRecord{w: &out, host: "cloud.test", kiff: hostOf(kiff.URL), now: time.Now}
		e, err := endCoachsCards(context.Background(), &client{Base: kiff.URL, HTTP: rec.recording(http.DefaultClient)}, coachReads)
		kiff.Close()
		if c.err != nil {
			if !errors.Is(err, c.err) || len(ended) > 0 {
				t.Errorf("%s: %v, ended %v", c.name, err, ended)
			}
			continue
		}
		if err != nil || e.ended != len(c.ended) || !slices.Equal(ended, c.ended) || e.said(coachReads) != c.said {
			t.Errorf("%s: ended %d, %v, said %q: %v", c.name, e.ended, ended, e.said(coachReads), err)
			continue
		}
		var acts []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if line == "" {
				continue
			}
			var a recordedAct
			if err := json.Unmarshal([]byte(line), &a); err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			acts = append(acts, a.To+" "+a.Act+" "+a.Of)
		}
		var want []string
		for _, id := range c.ended {
			want = append(want, "kiff end "+id)
		}
		if !slices.Equal(acts, want) {
			t.Errorf("%s: the record holds %v", c.name, acts)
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
