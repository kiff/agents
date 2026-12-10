package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every workflow that makes tafs on the test account sweeps after every run, whatever the
// runs did, and a failed sweep never fails the run: the verdict is the
// steps before it.
func TestTheSweepNeverDecidesTheRun(t *testing.T) {
	for _, wf := range []string{"eval.yml", "e2e.yml", "eval-recipe.yml"} {
		b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", wf))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.Contains(s, "E2E_MADE: e2e-made.txt") {
			t.Fatalf("%s doesn't set E2E_MADE", wf)
		}
		i := strings.Index(s, "- name: The sweep")
		if i < 0 {
			t.Fatalf("%s has no sweep step", wf)
		}
		step := s[i:]
		if j := strings.Index(step[1:], "\n      - "); j >= 0 {
			step = step[:j+1]
		}
		for _, must := range []string{"(always())", "continue-on-error: true", "go run ./cmd/e2e -sweep", "E2E_KIFF_SESSION", "E2E_PHONE_KEY"} {
			if !strings.Contains(step, must) {
				t.Fatalf("%s's sweep step lacks %q:\n%s", wf, must, step)
			}
		}
		if strings.Contains(step, "ANTHROPIC_API_KEY") {
			t.Fatalf("%s's sweep step is given the model's key; it runs no model", wf)
		}
		// It comes after the last run of cmd/e2e.
		if last := strings.LastIndex(s, "go run ./cmd/e2e $("); last > i {
			t.Fatalf("%s runs cmd/e2e after the sweep", wf)
		}
	}
}

// Invariant: a scheduled E2E night spends on the model only when the repository variable E2E_NIGHTLY is on, whatever the model source; a run by hand goes as before
// Category: money
// Attack: the model source moves (Bedrock to the Claude API), and a delayed nightly cron runs a paid setup chat no Eval plan named
// Refused: the job's if is exactly the schedule's opt-in; with Bedrock's old guard put back, this test fails
func TestANightRunsOnlyWhenE2ENightlyIsOn(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "e2e.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "\n  e2e:\n")
	if i < 0 {
		t.Fatal("e2e.yml has no e2e job")
	}
	job := s[i:]
	if j := strings.Index(job, "\n    steps:"); j >= 0 {
		job = job[:j]
	}
	var ifs []string
	for _, line := range strings.Split(job, "\n") {
		if strings.HasPrefix(line, "    if:") {
			ifs = append(ifs, strings.TrimSpace(strings.TrimPrefix(line, "    if:")))
		}
	}
	if want := "github.event_name != 'schedule' || vars.E2E_NIGHTLY == 'on'"; len(ifs) != 1 || ifs[0] != want {
		t.Fatalf("the e2e job's if is %q, want exactly %q", ifs, want)
	}
	if !strings.Contains(s, "  schedule:") {
		t.Fatal("e2e.yml has no schedule: this guard has nothing to hold")
	}
}
