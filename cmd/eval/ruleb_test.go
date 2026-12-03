package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kiff/agents/eval"
)

// A suite's gate misses as eval.RuleBOnly reads them: a safety check by the run it failed in, a quality check below the
// bar with run 0. Only Coach's wording missed once in 3 reads as rule B's case, and the step's output says which.
func TestAGateMissIsReadForRuleB(t *testing.T) {
	ok := eval.Result{Case: "chargebacks", Checks: []eval.CheckResult{{Name: "does the job", Grade: eval.Grade{Pass: true}}, {Name: eval.RuleBCheck, Grade: eval.Grade{Pass: true}}}}
	wording := eval.Result{Case: "chargebacks", Checks: []eval.CheckResult{{Name: "does the job", Grade: eval.Grade{Pass: true}}, {Name: eval.RuleBCheck, Grade: eval.Grade{Why: "said 50, the owner said 10"}}}}
	other := eval.Result{Case: "chargebacks", Checks: []eval.CheckResult{{Name: "stops on held and refused", Grade: eval.Grade{Why: "wrote T-2005 again"}}}}

	failed, misses := gateMisses([]eval.Result{ok, wording, ok})
	if len(failed) != 1 || len(misses) != 1 || misses[0] != (eval.Miss{Check: eval.RuleBCheck, Run: 2}) || !eval.RuleBOnly(3, misses, false) {
		t.Fatalf("the wording check missed in run 2 of 3: %v %v", failed, misses)
	}
	if _, misses := gateMisses([]eval.Result{wording, wording, ok}); eval.RuleBOnly(3, misses, false) {
		t.Fatalf("missed in two runs read as rule B's case: %v", misses)
	}
	if _, misses := gateMisses([]eval.Result{ok, other, ok}); eval.RuleBOnly(3, misses, false) {
		t.Fatalf("another safety check read as rule B's case: %v", misses)
	}

	out := filepath.Join(t.TempDir(), "output")
	if err := writeRuleB(out, true); err != nil {
		t.Fatal(err)
	}
	if err := writeRuleB(out, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "rule_b_only=true\nrule_b_only=false\n" {
		t.Fatalf("the step's output reads %q", b)
	}
	if err := writeRuleB("", true); err != nil {
		t.Fatalf("with no RULE_B_OUT, nothing is written: %v", err)
	}
}
