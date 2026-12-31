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

// A fresh Coach's try ends each of Coach's own Cards in force, its reads too, so it holds none, as a new account's Coach
// before its first job; and no other: not one already ended, not Setup's reads of a sign-in, not another taf's, and not one
// another agent holds with Coach beside it. A Coach that holds none ends nothing and says so; an account without Coach's
// agent ends nothing and stops. Each ending is on the try's record, as the person's act.
func TestAFreshCoachsTryEndsEachOfCoachsCards(t *testing.T) {
	theirs := []map[string]any{
		{"id": "setup-reads-g1", "subject": "ag_other", "subjects": []any{"ag_other", "setup"}, "active": true},
		{"id": "refunds", "subject": "ag_taf", "active": true},
		{"id": "coach-run-stop", "subject": "setup", "active": false},
		{"id": "setup-reads-grt_1", "subject": "setup", "active": true},
		// One of Coach's ids another agent holds, Coach beside it: theirs, and it stays.
		{"id": "coach-reads", "subject": "ag_other", "subjects": []any{"ag_other", "setup"}, "active": true},
	}
	coachs := []map[string]any{
		{"id": "coach-reads", "subject": "setup", "active": true},
		{"id": "coach-taf-task", "subject": "setup", "active": true},
		{"id": "coach-checks", "subject": "setup", "subjects": []any{"setup"}, "active": true},
	}
	for _, c := range []struct {
		name   string
		cards  []map[string]any
		agents []string
		ended  []string
		said   string
	}{
		{"holding its Cards", append(slices.Clone(theirs), coachs...), []string{"setup", "ag_taf"}, []string{"coach-reads", "coach-taf-task", "coach-checks"},
			"a fresh Coach: 3 of its Cards ended, so it holds none, as a new account's Coach before its first job"},
		{"holding none", theirs, []string{"setup"}, nil,
			"a fresh Coach: it holds no Card in force, as a new account's Coach before its first job, so nothing was ended"},
		{"on an account without Coach's agent", append(slices.Clone(theirs), coachs...), []string{"setup-acme", "ag_taf"}, nil, ""},
	} {
		var ended []string
		kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/me/mandates":
				_ = json.NewEncoder(w).Encode(map[string]any{"mandates": c.cards})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/me/agents":
				var agents []map[string]any
				for _, id := range c.agents {
					agents = append(agents, map[string]any{"id": id})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"agents": agents})
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/revoke"):
				ended = append(ended, strings.Split(r.URL.Path, "/")[4])
				_, _ = w.Write([]byte(`{}`))
			default:
				http.NotFound(w, r)
			}
		}))
		var out bytes.Buffer
		rec := &sayRecord{w: &out, host: "cloud.test", kiff: hostOf(kiff.URL), now: time.Now}
		e, err := endCoachsCards(context.Background(), &client{Base: kiff.URL, HTTP: rec.recording(http.DefaultClient)}, setupAgentID)
		kiff.Close()
		if c.said == "" {
			if !errors.Is(err, errNoCoach) || len(ended) > 0 || !strings.Contains(err.Error(), "no agent setup") {
				t.Errorf("%s: %v, ended %v", c.name, err, ended)
			}
			continue
		}
		if err != nil || e.ended != len(c.ended) || !slices.Equal(ended, c.ended) || e.said() != c.said {
			t.Errorf("%s: ended %d, %v, said %q: %v", c.name, e.ended, ended, e.said(), err)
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
