package eval

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func evalWorkflow(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../.github/workflows/eval.yml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// stepBlocks is each step of workflow's job by its name, its lines as written.
func stepBlocks(workflow string) map[string]string {
	out := map[string]string{}
	start := regexp.MustCompile(`^      - `)
	name := regexp.MustCompile(`^      (?:- |  )name: (.+?)\s*$`)
	var cur []string
	flush := func() {
		for _, l := range cur {
			if m := name.FindStringSubmatch(l); m != nil {
				out[m[1]] = strings.Join(cur, "\n")
				break
			}
		}
	}
	for _, l := range strings.Split(workflow, "\n") {
		if start.MatchString(l) {
			flush()
			cur = nil
		}
		cur = append(cur, l)
	}
	flush()
	return out
}

func TestAPlanRunsOnlyTheCasesAskedEachUnderItsCap(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Plan(evalWorkflow(t), "all", "cards doors desk billing", "cards=0.55 doors=0.55 desk=0.35 billing=0.35", "2.00", 1)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"doors", "cards", "desk", "billing"}; !slices.Equal(p.Run, want) {
		t.Errorf("run %v, want %v (the workflow's order)", p.Run, want)
	}
	want := []string{"run=|doors|cards|desk|billing|", "budget_doors=0.55", "budget_cards=0.55", "budget_desk=0.35", "budget_billing=0.35"}
	if got := p.Outputs(); !slices.Equal(got, want) {
		t.Errorf("outputs %v, want %v", got, want)
	}
	// No cases: every step of the suites runs, as before, with no budget.
	p, err = s.Plan(evalWorkflow(t), "all", "", "", "", 1)
	if err != nil || len(p.Run) != 0 || !slices.Equal(p.Outputs(), []string{"run="}) {
		t.Errorf("no cases: %+v, %v", p, err)
	}
}

func TestAPlanThatCouldPassTheOwnersCeilingIsRefused(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	w := evalWorkflow(t)
	for _, tt := range []struct {
		asked, cases, caps, ceiling string
		want                        string
	}{
		{"all", "cards doors", "cards=1.50 doors=0.60", "2", "over the ceiling"},
		{"all", "desk", "desk=0.80", "2", "over its step's ceiling"}, // desk's -max-cost is 0.75
		{"all", "cards doors", "cards=0.60", "2", "doors has no cap"},
		{"all", "cards", "cards=0.60 doors=0.60", "2", "a cap for doors, which isn't asked for"},
		{"all", "cards bogus", "cards=0.60 bogus=0.10", "2", `no case "bogus"`},
		{"all", "cards", "cards=0.60", "", "the owner's ceiling"},
		{"all", "cards", "cards=0", "2", "above 0"},
		{"all", "cards", "cards=-1", "2", "above 0"},
		{"all", "cards", "cards=0.60 cards=0.10", "2", "two caps"},
		{"all", "", "cards=0.60", "2", "name the cases"},
		{"cards", "desk", "desk=0.40", "2", "isn't in the suites asked"},
	} {
		_, err := s.Plan(w, tt.asked, tt.cases, tt.caps, tt.ceiling, 1)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s / %s / %s / %s: %v, want %q", tt.asked, tt.cases, tt.caps, tt.ceiling, err, tt.want)
		}
	}
}

// Every step that spends on the model is a case a dispatch can ask for, and
// every suite's step is one of them: a step outside the plan couldn't be kept
// from running.
func TestEveryStepThatSpendsIsACase(t *testing.T) {
	s, err := LoadSuites()
	if err != nil {
		t.Fatal(err)
	}
	steps, err := CaseSteps(evalWorkflow(t))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, st := range steps {
		names = append(names, st.Name)
	}
	for _, suite := range s.Suites {
		for _, st := range suite.Steps {
			if !slices.Contains(names, st) {
				t.Errorf("suite step %q isn't a case step", st)
			}
		}
	}
	if len(steps) != 14 {
		t.Errorf("%d case steps, want 14: %v", len(steps), names)
	}
}

// Each case's step runs only when the plan names it (or no cases were
// asked), and passes its cap to -budget: drop either and a run of some cases
// could spend past the owner's yes.
func TestEveryCaseStepRunsOnlyWhenAskedAndUnderItsCap(t *testing.T) {
	w := evalWorkflow(t)
	steps, err := CaseSteps(w)
	if err != nil {
		t.Fatal(err)
	}
	blocks := stepBlocks(w)
	for _, st := range steps {
		b, ok := blocks[st.Name]
		if !ok {
			t.Fatalf("no block for %q", st.Name)
		}
		var ifLine string
		for _, l := range strings.Split(b, "\n") {
			if strings.HasPrefix(l, "        if: ") {
				ifLine = l
			}
		}
		// Only after a plan that held: a refused one (caps with no cases, say) runs nothing, not every step uncapped.
		if gate := "steps.plan.outcome == 'success' && (inputs.cases == '' || contains(steps.plan.outputs.run, '|" + st.Case + "|'))"; !strings.HasSuffix(ifLine, " && "+gate) {
			t.Errorf("%s: its if doesn't end with %s: %s", st.Case, gate, ifLine)
		}
		if env := "          BUDGET: ${{ steps.plan.outputs.budget_" + st.Case + " }}\n"; !strings.Contains(b, env) {
			t.Errorf("%s: no %q in its env", st.Case, strings.TrimSpace(env))
		}
		if !strings.Contains(st.Command, ` -budget "${BUDGET:-0}" `) {
			t.Errorf("%s: its command passes no -budget: %s", st.Case, st.Command)
		}
	}
	plan, ok := blocks["The cases to run and their caps"]
	if !ok || !strings.Contains(plan, "        id: plan\n") || !strings.Contains(plan, "go run ./cmd/evalsuites -plan ") || !strings.Contains(plan, "|| exit 1") {
		t.Errorf("the plan step:\n%s", plan)
	}
	// The plan comes before anything spends.
	if i, j := strings.Index(w, "name: The cases to run and their caps"), strings.Index(w, "name: Can this run open the gate?"); i < 0 || i > j {
		t.Error("the plan step isn't before the preflight")
	}
	end, ok := blocks["A run of some cases doesn't count for the Upgrade gate"]
	if !ok || !strings.Contains(end, "if: always() && inputs.cases != ''") || !strings.Contains(end, "exit 1") {
		t.Errorf("the end step:\n%s", end)
	}
}
