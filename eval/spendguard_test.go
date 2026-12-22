package eval

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// runScript is a step's `run: |` script as written, its indentation dropped.
func runScript(t *testing.T, block string) string {
	t.Helper()
	_, script, ok := strings.Cut(block, "        run: |\n")
	if !ok {
		t.Fatalf("no run: | in\n%s", block)
	}
	var out []string
	for _, l := range strings.Split(script, "\n") {
		if l != "" && !strings.HasPrefix(l, "          ") {
			break
		}
		out = append(out, strings.TrimPrefix(l, "          "))
	}
	return strings.Join(out, "\n")
}

// A dispatch names its suites (all included) or its cases: nothing by
// default, and the first step refuses a dispatch with neither, before
// anything is spent. An empty suites once meant all, so a bare dispatch from
// the form ran every suite. The step's own script runs here, with a go on
// PATH that stands for cmd/evalsuites.
func TestADispatchNamesItsSuitesOrItsCases(t *testing.T) {
	w := evalWorkflow(t)
	inputs, _, _ := strings.Cut(w, "\npermissions:")
	_, suitesInput, _ := strings.Cut(inputs, "\n      suites:\n")
	suitesInput, _, _ = strings.Cut(suitesInput, "\n      repeat:")
	if !strings.Contains(suitesInput, "        default: \"\"") {
		t.Errorf("the suites input doesn't default to nothing:\n%s", suitesInput)
	}
	block, ok := stepBlocks(w)["The suites to run"]
	if !ok {
		t.Fatal("no step \"The suites to run\"")
	}
	if !strings.Contains(block, "          CASES: ${{ inputs.cases }}\n") {
		t.Error("the suites step doesn't read the cases")
	}
	// It's the first step after the setup actions: nothing before it runs a script.
	if i, j := strings.Index(w, "      - name: The suites to run\n"), strings.Index(w, "        run: "); j < i {
		t.Error("a step runs before the suites are checked")
	}
	script := runScript(t, block)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/usr/bin/env bash\necho ,all,\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, asked, cases string
		refused            bool
	}{
		{"neither", "", "", true},
		{"blanks and commas", " , ", "  ", true},
		{"all, named", "all", "", false},
		{"some suites", "connect, setup", "", false},
		{"cases alone", "", "desk", false},
	} {
		cmd := exec.Command("bash", "-e", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "ASKED="+c.asked, "CASES="+c.cases,
			"GITHUB_OUTPUT="+filepath.Join(dir, "out"), "GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary"))
		out, err := cmd.CombinedOutput()
		if refused := err != nil; refused != c.refused {
			t.Errorf("%s: refused %v, want %v\n%s", c.name, refused, c.refused, out)
		}
		if c.refused && !strings.Contains(string(out), "::error::Not started: name the suites (all, or some) or the cases.") {
			t.Errorf("%s: it doesn't say why:\n%s", c.name, out)
		}
	}
}

// Judge, live: where it doesn't run (a branch or a pull request, once the
// judge is on Bedrock), its notice is a job of its own and live is skipped,
// never green with no judge run. The two jobs' conditions are each other's
// opposite, so exactly one runs.
func TestASkippedJudgeNeverReadsGreen(t *testing.T) {
	b, err := os.ReadFile("../.github/workflows/judge-live.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	_, jobs, ok := strings.Cut(s, "\njobs:\n")
	if !ok {
		t.Fatal("no jobs")
	}
	job := func(id string) string {
		_, body, ok := strings.Cut(jobs, "\n  "+id+":\n")
		if !ok {
			t.Fatalf("no job %s", id)
		}
		if i := strings.Index(body, "\n  "); i >= 0 {
			for _, l := range strings.Split(body[i+1:], "\n") {
				if len(l) > 2 && l[2] != ' ' && l[2] != '#' {
					body = body[:strings.Index(body, l)]
					break
				}
			}
		}
		return body
	}
	live, elsewhere := job("live"), job("elsewhere")
	if !strings.Contains(live, "    if: vars.EVAL_MODEL_SOURCE != 'bedrock' || github.ref == 'refs/heads/main'\n") {
		t.Errorf("live isn't skipped where it doesn't run:\n%s", live)
	}
	if !strings.Contains(elsewhere, "    if: vars.EVAL_MODEL_SOURCE == 'bedrock' && github.ref != 'refs/heads/main'\n") ||
		!strings.Contains(elsewhere, "    name: live runs on main (Bedrock)\n") || !strings.Contains(elsewhere, "::notice title=live runs on main (Bedrock)::") {
		t.Errorf("the notice isn't a job of its own:\n%s", elsewhere)
	}
	if strings.Contains(live, "elsewhere") || strings.Contains(live, "::notice") {
		t.Errorf("live still says where it doesn't run, and so can end green with no judge run:\n%s", live)
	}
	if strings.Contains(elsewhere, "go test") || strings.Contains(elsewhere, "configure-aws-credentials") || strings.Contains(elsewhere, "secrets.") {
		t.Errorf("the notice job runs or reaches the judge:\n%s", elsewhere)
	}
	if !strings.Contains(live, "go test -count=1 -v -run '^TestTheRecordJudgeKeepsALimitToItsToolAndKind$' ./cmd/e2e/") {
		t.Errorf("live doesn't run the judge:\n%s", live)
	}
}

// A run of some suites as a plan: every case step of them, each at its
// step's ceiling, and the ceiling their sum, which Plan takes as it stands.
// With every turn of a capped step on its cap, the judges' included, that
// ceiling is the most the run can spend.
func TestARunOfSomeSuitesIsWrittenAsAPlanWithCaps(t *testing.T) {
	w := evalWorkflow(t)
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	steps, err := CaseSteps(w)
	if err != nil {
		t.Fatal(err)
	}
	for _, asked := range [][]string{s.Names(), {"cards", "doors"}, {"waits"}} {
		cases, caps, ceiling, err := s.Capped(w, asked, 1)
		if err != nil {
			t.Fatalf("%v: %v", asked, err)
		}
		agents, err := s.Ceiling(w, asked, 1)
		if err != nil {
			t.Fatal(err)
		}
		// The same steps at the same caps: Ceiling's sum, now the judges' too.
		if ceiling != agents {
			t.Errorf("%v: the plan's ceiling %d isn't the suites' %d", asked, ceiling, agents)
		}
		want := 0
		for _, name := range asked {
			want += len(s.Suites[name].Steps)
		}
		if n := len(strings.Fields(cases)); n != want {
			t.Errorf("%v: %d cases, the suites have %d steps: %s", asked, n, want, cases)
		}
		p, err := s.Plan(w, strings.Join(asked, ","), cases, caps, strconv.FormatFloat(float64(ceiling)/1e6, 'f', -1, 64), 1)
		if err != nil {
			t.Fatalf("%v: Plan refuses its own plan: %v", asked, err)
		}
		for _, c := range p.Run {
			for _, st := range steps {
				if st.Case == c {
					if most, _ := stepCeiling(st.Command, 1); p.Budget[c] != most {
						t.Errorf("%s: capped at %d, its step's ceiling is %d", c, p.Budget[c], most)
					}
				}
			}
		}
	}
	// A suite it doesn't know, and a step under no case, write no plan.
	if _, _, _, err := s.Capped(w, []string{"nope"}, 1); err == nil {
		t.Error("an unknown suite was planned")
	}
	broken := strings.Replace(w, "        id: floor_doors\n", "", 1)
	if broken == w {
		t.Fatal("the doors' id changed: update this test")
	}
	if _, _, _, err := s.Capped(broken, []string{"doors"}, 1); err == nil {
		t.Error("a step with no case id was planned")
	}
	// A suite's step whose command CaseSteps doesn't know as one that spends (here, the doors' without -run) has no case to cap.
	noCase := strings.Replace(w, "go run ./cmd/eval -run -budget", "go run ./cmd/eval -budget", 1)
	if noCase == w {
		t.Fatal("the doors' command changed: update this test")
	}
	if _, _, _, err := s.Capped(noCase, []string{"doors"}, 1); err == nil || !strings.Contains(err.Error(), "runs under no case") {
		t.Errorf("a suite's step under no case was planned: %v", err)
	}
}

// Every step that runs whatever the steps before it did (always()) and can
// spend asks the preflight's outcome, never its refused output, which a
// skipped or errored preflight leaves empty: the steps a later change adds
// included. A step that can spend runs a model (cmd/e2e, cmd/eval), takes AWS
// credentials (an action), or reads a secret other than the run's own token.
// The rest, such as the end steps that say why a run is red, may run on a
// refused run, and do.
func TestEveryAlwaysStepThatCanSpendAsksThePreflightHeld(t *testing.T) {
	w := evalWorkflow(t)
	pre := strings.Index(w, "      - name: Can this run open the gate?\n")
	if pre < 0 {
		t.Fatal("no preflight")
	}
	spends := func(part string) bool {
		if strings.Contains(part, "go run ./cmd/e2e") || strings.Contains(part, "go run ./cmd/eval ") || strings.HasPrefix(part, "uses: ") {
			return true
		}
		rest := strings.ReplaceAll(part, "${{ github.token }}", "")
		return strings.Contains(rest, "secrets.")
	}
	n := 0
	for _, part := range strings.Split(w[pre:], "\n      - ")[1:] {
		var ifLine string
		for _, l := range strings.Split(part, "\n") {
			if strings.HasPrefix(l, "        if: ") {
				ifLine = l
			}
		}
		if !strings.Contains(ifLine, "always()") || !spends(part) {
			continue
		}
		n++
		name, _, _ := strings.Cut(part, "\n")
		if !strings.Contains(ifLine, "steps.preflight.outcome == 'success'") || strings.Contains(ifLine, "steps.preflight.outputs.refused") {
			t.Errorf("%s: can spend whatever the preflight did: %s", name, strings.TrimSpace(ifLine))
		}
	}
	if n < 14 {
		t.Errorf("only %d always() steps that can spend found after the preflight", n)
	}
}
