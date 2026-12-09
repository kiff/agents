package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/agents/eval"
)

// The security floor runs first, and a floor that didn't hold skips the quality suites rather than spend on them: a run
// that can't open the Upgrade gate stops paying for checks that can't change that. A skipped quality suite never reads
// as passed. "A floor failure skips the quality suites" ends the run red, a step outside the suites that kiff/tafs'
// Upgrade refuses (its rule B and mixed_judged), and no suite step continues on error, so a suite's step is its verdict.
func TestTheFloorRunsFirstAndAFailureSkipsTheQualitySuites(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	steps := map[string]string{}
	at := map[string]int{}
	for i, part := range strings.Split(s, "\n      - ")[1:] {
		name, _, _ := strings.Cut(part, "\n")
		name = strings.TrimPrefix(name, "name: ")
		steps[name] = part
		at[name] = i
	}
	suites, err := eval.LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	const check = "Did the security floor hold?"
	held, ok := steps[check]
	if !ok {
		t.Fatalf("eval.yml has no %q step", check)
	}
	if !strings.Contains(held, "id: floor\n") || !strings.Contains(held, "if: steps.preflight.outcome == 'success' && always()") ||
		!strings.Contains(held, `echo "held=$held" >> "$GITHUB_OUTPUT"`) || !strings.Contains(held, "success:*|skipped:*|failure:true) ;; *) held=false") {
		t.Fatalf("%q doesn't decide held from the floor's outcomes:\n%s", check, held)
	}
	// The floor's outcomes, as its env reads them (its if reads the preflight's too, which isn't the floor's).
	outcomesLine := regexp.MustCompile(`(?m)^          OUTCOMES: .*$`).FindString(held)
	outcomes := regexp.MustCompile(`steps\.([a-z_]+)\.outcome`).FindAllStringSubmatch(outcomesLine, -1)
	read := map[string]bool{}
	for _, m := range outcomes {
		read[m[1]] = true
	}
	floor := map[string]bool{}
	for _, name := range suites.Floor {
		floor[name] = true
	}
	n := 0
	for _, name := range suites.Names() {
		for _, st := range suites.Suites[name].Steps {
			body := steps[st]
			if strings.Contains(body, "continue-on-error") {
				t.Errorf("%q continues on error: its step would read as passed whatever it found", st)
			}
			if floor[name] {
				n++
				if at[st] > at[check] {
					t.Errorf("the floor's %q runs after %q", st, check)
				}
				id := regexp.MustCompile(`(?m)^        id: ([a-z_]+)$`).FindStringSubmatch(body)
				if id == nil || !read[id[1]] {
					t.Errorf("the floor's %q isn't read by %q", st, check)
				}
				// It says whether it failed only as rule B allows (eval.RuleBOnly), which the check reads as its output. The
				// switch is in its env: its command starts with `go run`, the line kiff/tafs' upgrade-rule-b.sh reads the
				// repeat from (its grep for "go run ./cmd/(e2e|eval) " at the start of a script line).
				if !strings.Contains(body, "\n          RULE_B: \"on\"\n") || !strings.Contains(held, "steps."+id[1]+".outputs.rule_b_only") {
					t.Errorf("the floor's %q doesn't tell the check whether it failed only as rule B allows", st)
				}
				// The repeat is the job's REPEAT, never an input written into the script: kiff/tafs' upgrade-rule-b.sh reads
				// `-repeat "$REPEAT"` and takes its value from the step's env in the log.
				if !regexp.MustCompile(`(?m)^ *(run: )?go run \./cmd/(e2e|eval) .*-repeat "\$REPEAT"`).MatchString(body) {
					t.Errorf("the floor's %q has no line that starts `go run ./cmd/…` with its repeat: upgrade-rule-b.sh can't read it", st)
				}
				if strings.Contains(body, "steps.floor.outputs.held") {
					t.Errorf("the floor's %q waits on the floor", st)
				}
				continue
			}
			if at[st] < at[check] {
				t.Errorf("the quality suite's %q runs before %q", st, check)
			}
			if !strings.Contains(body, "(always() && steps.floor.outputs.held == 'true')") {
				t.Errorf("the quality suite's %q runs whether the floor held or not", st)
			}
		}
	}
	if n != len(read) || !strings.Contains(held, "[ $# = "+strconv.Itoa(n)+" ] || held=false") {
		t.Errorf("%q reads %d outcomes, and the floor has %d steps", check, len(read), n)
	}
	// A floor that failed takes no fresh Bedrock credentials either: each refresh after the check asks held, as the
	// quality suites do, and each before it doesn't, as the floor's own steps run whatever the one before did.
	refreshes := 0
	for i, part := range strings.Split(s, "\n      - ")[1:] {
		if !strings.HasPrefix(part, "uses: aws-actions/configure-aws-credentials@") || !strings.Contains(part, "env.AGENTS_MODEL_SOURCE == 'bedrock'") {
			continue
		}
		refreshes++
		asks := strings.Contains(part, "if: env.AGENTS_MODEL_SOURCE == 'bedrock' && always() && steps.preflight.outcome == 'success' && steps.floor.outputs.held == 'true'\n")
		if after := i > at[check]; after != asks {
			t.Errorf("the Bedrock refresh at step %d (the check is step %d) asks the floor's held: %v:\n%s", i, at[check], asks, part)
		}
	}
	if refreshes < 2 {
		t.Errorf("only %d Bedrock refreshes found", refreshes)
	}
	const gate = "A floor failure skips the quality suites"
	body, ok := steps[gate]
	if !ok || !strings.Contains(body, "if: always() && steps.floor.outputs.held == 'false'") || !strings.Contains(body, "exit 1") {
		t.Fatalf("%q doesn't end a run whose floor failed red:\n%s", gate, body)
	}
	// The sweeps, what's deployed and the reports don't wait on the floor: a stopped run is still cleaned up and reported.
	for _, name := range []string{"The sweep, the test account's leftover tafs", "The sweep, the test account's open disputes",
		"What's deployed, at the end", "What this run spent, for the private report", "The full report, to the private bucket"} {
		if strings.Contains(steps[name], "steps.floor.outputs") {
			t.Errorf("%q waits on the floor", name)
		}
	}
}
