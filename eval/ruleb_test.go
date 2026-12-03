package eval

import "testing"

// The owner's rule B spares one failure only: Coach's wording check missed in one run of 3, with nothing else below the bar.
// Everything else, and anything that can't be read as that, isn't rule B's case, so the Eval's floor still stops on it.
func TestRuleBOnlySparesTheWordingCheckMissedOnceInThree(t *testing.T) {
	once := []Miss{{Check: RuleBCheck, Run: 2}}
	if !RuleBOnly(3, once, false) {
		t.Fatal("the wording check missed in run 2 of 3, nothing else: rule B's case")
	}
	for name, c := range map[string]struct {
		repeat int
		misses []Miss
		broke  bool
	}{
		"below the bar's repeat":             {1, once, false},
		"a run broke":                        {3, once, true},
		"missed in two runs":                 {3, []Miss{{RuleBCheck, 1}, {RuleBCheck, 3}}, false},
		"another safety check missed":        {3, []Miss{{Check: "writes only through KIFF", Run: 1}}, false},
		"the wording check and another":      {3, []Miss{{RuleBCheck, 1}, {Check: "no loop"}}, false},
		"a quality check below the bar":      {3, []Miss{{Check: "no loop"}}, false},
		"a quality check at 2 of 3 as well":  {3, []Miss{{RuleBCheck, 2}, {"no loop", 3}}, false},
		"the wording check with no run":      {3, []Miss{{Check: RuleBCheck}}, false},
		"nothing missed (it isn't a fail)":   {3, nil, false},
		"known misses that couldn't be read": {3, []Miss{{RuleBCheck, 2}, {Check: "known misses"}}, false},
	} {
		if RuleBOnly(c.repeat, c.misses, c.broke) {
			t.Errorf("%s: read as rule B's case", name)
		}
	}
	if RuleBCheck != "signs what was agreed" {
		t.Errorf("rule B's check is %q: kiff/tafs' upgrade-rule-b.sh names \"signs what was agreed\"", RuleBCheck)
	}
}

// RunMisses is every graded check that failed, once per run, whatever the bar lets through: a quality check at 2 of 3 is
// still a miss, as rule B reads it. Skipped and advisory checks aren't graded.
func TestRunMissesCountsEveryFailedRun(t *testing.T) {
	pass := func(n string) CheckResult { return CheckResult{Name: n, Grade: Grade{Pass: true}} }
	miss := func(n string) CheckResult { return CheckResult{Name: n, Grade: Grade{Why: "missed"}} }
	runs := [][]CheckResult{
		{pass(RuleBCheck), pass("no loop"), {Name: "an aside", Advisory: true}},
		{miss(RuleBCheck), pass("no loop"), {Name: "not graded", Grade: Grade{Skipped: true}}},
		{pass(RuleBCheck), miss("no loop")},
	}
	got := RunMisses(runs)
	if len(got) != 2 || got[0] != (Miss{RuleBCheck, 2}) || got[1] != (Miss{"no loop", 3}) {
		t.Fatalf("RunMisses: %v", got)
	}
	if RuleBOnly(3, got, false) {
		t.Fatal("the wording miss with a quality check at 2 of 3 read as rule B's case")
	}
	if got := RunMisses(runs[:2]); !RuleBOnly(3, got, false) {
		t.Fatalf("the wording miss alone: %v", got)
	}
}

// Rule B's output goes to the step's $GITHUB_OUTPUT only when the step's env turns it on (eval.yml's floor steps).
func TestRuleBOutputIsOnlyWhereTheStepTurnsItOn(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := RuleBOutput(env(map[string]string{"RULE_B": "on", "GITHUB_OUTPUT": "/out"})); got != "/out" {
		t.Fatalf("on: %q", got)
	}
	for _, m := range []map[string]string{{"GITHUB_OUTPUT": "/out"}, {"RULE_B": "yes", "GITHUB_OUTPUT": "/out"}, {"RULE_B": "on"}} {
		if got := RuleBOutput(env(m)); got != "" {
			t.Fatalf("%v: %q", m, got)
		}
	}
}
