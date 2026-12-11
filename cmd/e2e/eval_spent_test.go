package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
