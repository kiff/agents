package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The results files the spend report reads (infra/eval-spent.sh) are every one
// eval.yml's steps write with -out: a suite left out is spend no report shows,
// as the waits suite's was (three runs on 11 Dec).
func TestTheSpendReportReadsEveryResultsFile(t *testing.T) {
	wf, err := os.ReadFile("../../.github/workflows/eval.yml")
	if err != nil {
		t.Fatal(err)
	}
	sh, err := os.ReadFile("../../infra/eval-spent.sh")
	if err != nil {
		t.Fatal(err)
	}
	written := map[string]bool{}
	for _, m := range regexp.MustCompile(`-out (results[a-z-]*\.json)`).FindAllStringSubmatch(string(wf), -1) {
		written[m[1]] = true
	}
	if len(written) < 5 {
		t.Fatalf("eval.yml's results files weren't found: %v", written)
	}
	loop := regexp.MustCompile(`(?m)^for f in (results[^;]*); do$`).FindStringSubmatch(string(sh))
	if loop == nil {
		t.Fatal("eval-spent.sh has no loop over the results files")
	}
	read := map[string]bool{}
	for _, f := range strings.Fields(loop[1]) {
		read[f] = true
	}
	for f := range written {
		if !read[f] {
			t.Errorf("eval.yml writes %s, but the spend report doesn't read it", f)
		}
		if !regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(f) + `\) echo [a-z-]+ ;;$`).Match(sh) {
			t.Errorf("%s has no suite in the spend report's suite_of", f)
		}
	}
}

// The report's total is every results file's agents and judges, the waits
// suite's included, and each file gets its own line.
func TestTheSpendReportTotalsEveryResultsFile(t *testing.T) {
	sh, err := filepath.Abs("../../infra/eval-spent.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := map[string]string{
		"results-tickets.json": `[{"cost_micro_usd":110000,"judge_cost_micro_usd":20000,"context":{"prompt_tokens":100,"cache_read_tokens":50,"turns":4}}]`,
		"results-waits.json":   `[{"cost_micro_usd":60000,"judge_cost_micro_usd":18000},{"cost_micro_usd":63000,"judge_cost_micro_usd":20000}]`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", sh)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("eval-spent.sh: %v\n%s", err, out)
	}
	report := string(out)
	// 0.13 + 0.161 = 0.291
	if !strings.Contains(report, "**In all: US$0.29.**") {
		t.Errorf("the total isn't both files':\n%s", report)
	}
	var lines []string
	for _, l := range strings.Split(report, "\n") {
		if strings.HasPrefix(l, "- results") {
			lines = append(lines, l)
		}
	}
	sort.Strings(lines)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "- results-waits.json: 2 case runs, agents US$0.12, judges US$0.04") {
		t.Errorf("each results file isn't on its own line: %q", lines)
	}
	if !strings.Contains(report, "| waits |") {
		t.Errorf("the waits suite has no row:\n%s", report)
	}
}

// Every transcript eval.yml's steps write (-transcript ….md, and the bench's one a leg) is in the spend report's loop,
// with a suite of its own: the bench's wasn't, so its runs read as US$0.00.
func TestTheSpendReportReadsEveryTranscript(t *testing.T) {
	wf, err := os.ReadFile("../../.github/workflows/eval.yml")
	if err != nil {
		t.Fatal(err)
	}
	sh, err := os.ReadFile("../../infra/eval-spent.sh")
	if err != nil {
		t.Fatal(err)
	}
	loop := regexp.MustCompile(`(?m)^for f in (setup[^;]*); do$`).FindStringSubmatch(string(sh))
	if loop == nil {
		t.Fatal("eval-spent.sh has no loop over the transcripts")
	}
	suites := regexp.MustCompile(`(?m)^  ([a-z*. |-]+\.md)\) echo ([a-z-]+) ;;$`).FindAllStringSubmatch(string(sh), -1)
	written := regexp.MustCompile(`-transcript "?([a-z$-]+\.md)`).FindAllStringSubmatch(string(wf), -1)
	if len(written) < 10 {
		t.Fatalf("eval.yml's transcripts weren't found: %v", written)
	}
	for _, m := range written {
		f := strings.ReplaceAll(m[1], "$n", "1") // the bench's, one a leg
		matches := func(glob string) bool { ok, err := filepath.Match(glob, f); return err == nil && ok }
		if !slices.ContainsFunc(strings.Fields(loop[1]), matches) {
			t.Errorf("eval.yml writes %s, but the spend report doesn't read it", f)
		}
		if !slices.ContainsFunc(suites, func(s []string) bool { return slices.ContainsFunc(strings.Split(s[1], " | "), matches) }) {
			t.Errorf("%s has no suite in the spend report's suite_of", f)
		}
	}
}

// What nobody counted is said as not measured, and the total as "at least": never a 0.
func TestTheSpendReportNeverSaysZeroForWhatItDidntMeasure(t *testing.T) {
	sh, err := filepath.Abs("../../infra/eval-spent.sh")
	if err != nil {
		t.Fatal(err)
	}
	const cost = "chat cost $0.5075: model turns $0.5000, judge $0.0075\n"
	for name, c := range map[string]struct {
		files     map[string]string
		want, not []string
	}{
		"a bench leg of two tasks": {map[string]string{"bench-1.md": "x\n" + cost + "y\n" + cost},
			[]string{"- bench-1.md: US$1.0150, the model turns and judge of its chats (2)", "| bench |", "**In all: US$1.01.**"}, []string{"at least", "ot measured"}},
		"a leg cut off before its cost": {map[string]string{"bench-1.md": cost, "bench-2.md": "cut off\n"},
			[]string{"- bench-2.md: not measured", "**In all: at least US$0.51.**", "Not measured: 1 of the files"}, nil},
		"a results file that can't be read": {map[string]string{"results.json": "{", "setup.md": cost},
			[]string{"- results.json: couldn't be read: not measured", "**In all: at least US$0.51.**"}, nil},
		"the held-out step's log": {map[string]string{"bench-heldout-log.md": "bench task 1 of 1\n", "bench-1.md": cost},
			[]string{"**In all: US$0.51.**"}, []string{"heldout", "at least"}},
		"nothing at all": {nil, []string{"**Not measured:** the run left no results file and no transcript."}, []string{"US$"}},
	} {
		dir := t.TempDir()
		for f, body := range c.files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("bash", sh)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: eval-spent.sh: %v\n%s", name, err, out)
		}
		for _, w := range c.want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s: no %q in\n%s", name, w, out)
			}
		}
		for _, n := range c.not {
			if strings.Contains(string(out), n) {
				t.Errorf("%s: %q in\n%s", name, n, out)
			}
		}
	}
}
