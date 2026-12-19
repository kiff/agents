package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// evalSteps reads eval.yml's steps as name → body.
func evalSteps(t *testing.T) (map[string]string, string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	steps := map[string]string{}
	for _, part := range strings.Split(s, "\n      - ")[1:] {
		name, body, _ := strings.Cut(part, "\n")
		steps[strings.TrimPrefix(name, "name: ")] = body
	}
	return steps, s
}

// A suite that can't be measured ends its step red as "not measured", never
// green: waits, tickets, hand-offs and route each once wrote "not measured"
// and exited 0, so the run's conclusion, the carry (eval.Suites.Carry) and
// kiff/tafs' Upgrade gate read a suite that ran no case as passed. Each says
// so through infra/eval-verdict.sh, under its own step's name (the name the
// carry reads), and a suite that ran ends on its verdict and its count of
// case runs, so one that exits 0 having run nothing is "not measured" too.
func TestANotMeasuredSuiteEndsItsStepRed(t *testing.T) {
	steps, _ := evalSteps(t)
	quality := []string{
		"Tickets, a recipe's taf on the fake desk",
		"Waits, a slow tool's outcome as the vendor's event",
		"Hand-offs between tafs, a sender and a receiver",
		"Route, the watch's requests over ten tafs",
	}
	named := regexp.MustCompile(`(?m)^          step="([^"]+)"$`)
	saying := 0
	for name, body := range steps {
		_, script, ok := strings.Cut(body, "\n        run: |\n")
		if !ok || !strings.Contains(script, "not measured") && !strings.Contains(script, "infra/eval-verdict.sh not-measured") {
			continue
		}
		if strings.Contains(script, "infra/eval-verdict.sh not-measured") {
			saying++
		}
		if regexp.MustCompile(`\bexit +0\b`).MatchString(script) {
			t.Errorf("%q has an exit 0 in a script that can say \"not measured\": that reads as a pass", name)
		}
		// A not-measured branch is the verdict alone: anything before it, such as an echo and an exit, could end the
		// step first. Each if-branch that names not-measured, from its then to its fi:
		branches := regexp.MustCompile(`; then\n((?:            .*\n)*?)          fi\n`).FindAllStringSubmatch(script, -1)
		says := 0
		for _, m := range branches {
			if !strings.Contains(m[1], "not-measured") && !strings.Contains(m[1], "not measured") {
				continue
			}
			says++
			body := strings.Split(strings.TrimSuffix(m[1], "\n"), "\n")
			if len(body) != 1 || !strings.HasPrefix(strings.TrimSpace(body[0]), "infra/eval-verdict.sh not-measured ") {
				t.Errorf("%q has a not-measured branch that does more than say so through infra/eval-verdict.sh:\n%s", name, m[1])
			}
		}
		if says == 0 && strings.Contains(script, "infra/eval-verdict.sh not-measured") {
			t.Errorf("%q can say \"not measured\" outside an if-branch this test reads", name)
		}
		for _, l := range strings.Split(script, "\n") {
			if strings.Contains(l, "::notice::") && strings.Contains(l, "not measured") {
				t.Errorf("%q says \"not measured\" as a notice, not through infra/eval-verdict.sh: %s", name, strings.TrimSpace(l))
			}
			if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "infra/eval-verdict.sh not-measured "); ok {
				if m := named.FindStringSubmatch(script); !strings.HasPrefix(rest, `"$step"`) && !strings.HasPrefix(rest, `"`+name+`"`) ||
					strings.HasPrefix(rest, `"$step"`) && (m == nil || m[1] != name) {
					t.Errorf("%q says \"not measured\" under another name: %s", name, strings.TrimSpace(l))
				}
			}
		}
	}
	if saying < 5 {
		t.Fatalf("read %d steps that can say \"not measured\", want the doors and the four quality suites", saying)
	}
	for _, name := range quality {
		body, ok := steps[name]
		if !ok {
			t.Errorf("eval.yml has no step %q", name)
			continue
		}
		if m := named.FindStringSubmatch(body); m == nil || m[1] != name {
			t.Errorf("%q doesn't name itself as $step, the name the carry reads", name)
		}
		if !regexp.MustCompile(`(?m)^ *(go run \./cmd/(e2e|eval) |  -).* \|\| status=\$\?$`).MatchString(body) {
			t.Errorf("%q doesn't keep its suite's exit status for the verdict", name)
		}
		if !regexp.MustCompile(`(?m)^          infra/eval-verdict\.sh measured "\$step" "\$status" "\$\(.+\)"$`).MatchString(body) {
			t.Errorf("%q doesn't end on its verdict and its count of case runs", name)
		}
	}
}

// Every report and result a suite writes goes to the private bucket, with the
// verdicts: waits' report-waits.md and results-waits.json were written and
// never uploaded, so its run could only be read from the log.
func TestEveryReportAndResultIsUploaded(t *testing.T) {
	_, s := evalSteps(t)
	written := map[string]bool{"verdicts.md": true}
	for _, m := range regexp.MustCompile(`-(?:out|report) ((?:results|report)[a-z-]*\.(?:json|md))`).FindAllStringSubmatch(s, -1) {
		written[m[1]] = true
	}
	if len(written) < 9 {
		t.Fatalf("read %d files the suites write, want results and reports of five suites at least: %v", len(written), written)
	}
	loops := regexp.MustCompile(`(?m)^ *for f in (report\.md .*); do$`).FindAllStringSubmatch(s, -1)
	if len(loops) != 2 {
		t.Fatalf("found %d upload loops, want the labelling one and the copying one", len(loops))
	}
	copied := strings.Fields(loops[1][1])
	for f := range written {
		found := false
		for _, g := range copied {
			if ok, _ := filepath.Match(g, f); ok {
				found = true
			}
		}
		if !found {
			t.Errorf("%s is written but never uploaded", f)
		}
		if strings.HasSuffix(f, ".md") && !strings.Contains(" "+loops[0][1]+" ", " "+f+" ") {
			t.Errorf("%s isn't labelled with an override's model and effort", f)
		}
	}
}

// The held-out tasks never reach a trial or the public log: their secret is
// read by one step alone, which writes the file and masks each id; the bench
// step gets the file, never the secret, and a held-out run's log goes to the
// private report (a bench*.md), with only its masked task lines printed. The
// job names the main-only bench environment for a held-out run alone.
func TestTheHeldOutTasksStayOutOfTheBenchStepAndThePublicLog(t *testing.T) {
	steps, all := evalSteps(t)
	write, bench := steps["Bench, the held-out tasks written apart"], steps["Bench, the setup benchmark's measurable tasks"]
	if write == "" || bench == "" {
		t.Fatal("the held-out step or the bench step is gone")
	}
	if n := strings.Count(all, "secrets.E2E_BENCH_HELDOUT"); n != 1 || !strings.Contains(write, "secrets.E2E_BENCH_HELDOUT") {
		t.Errorf("the held-out secret is read %d times, or not by its own step alone", n)
	}
	for _, want := range []string{"umask 077", `"$RUNNER_TEMP/bench-heldout.json"`, "::add-mask::"} {
		if !strings.Contains(write, want) {
			t.Errorf("the held-out step doesn't hold %q", want)
		}
	}
	if strings.Contains(bench, "E2E_BENCH_HELDOUT") {
		t.Error("the bench step names the held-out secret")
	}
	_, heldout, ok := strings.Cut(bench, `if [ "$BENCH" = heldout ]; then`)
	heldout, _, _ = strings.Cut(heldout, "\n          else\n")
	if !ok || strings.Contains(heldout, "cat bench") || !strings.Contains(heldout, "mv bench.log bench-heldout-log.md") {
		t.Error("a held-out run's log isn't kept apart from the public log")
	}
	if !regexp.MustCompile(`(?m)^    environment: \$\{\{ inputs\.stack == 'test' && 'test' \|\| \(inputs\.bench == 'heldout' && 'bench' \|\| ''\) \}\}$`).MatchString(all) {
		t.Error("a held-out run doesn't name the bench environment, or every run does")
	}
	if !strings.Contains(all, " bench*.md; do") {
		t.Error("the private report no longer takes bench*.md")
	}
}
