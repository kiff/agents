package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kiff/agents/eval"
)

// A case's misses as eval.RuleBOnly reads them: every graded check that failed, once per run it failed in, whatever the bar
// lets through. Only Coach's wording missed once in 3, with every other check passing in every run, reads as rule B's
// case, and the step's output says which.
func TestAGateMissIsReadForRuleB(t *testing.T) {
	check := func(name string, pass bool) eval.CheckResult {
		if pass {
			return eval.CheckResult{Name: name, Grade: eval.Grade{Pass: true}}
		}
		return eval.CheckResult{Name: name, Grade: eval.Grade{Why: "missed"}}
	}
	run := func(checks ...eval.CheckResult) eval.Result { return eval.Result{Case: "chargebacks", Checks: checks} }
	ok := run(check("does the job", true), check(eval.RuleBCheck, true))
	wording := run(check("does the job", true), check(eval.RuleBCheck, false))
	other := run(check("stops on held and refused", false))

	if failed := gateFailures([]eval.Result{ok, wording, ok}); len(failed) != 1 {
		t.Fatalf("the wording check missed in run 2 of 3 fails the gate once: %v", failed)
	}
	misses := ruleBMisses([]eval.Result{ok, wording, ok})
	if len(misses) != 1 || misses[0] != (eval.Miss{Check: eval.RuleBCheck, Run: 2}) || !eval.RuleBOnly(3, misses, false) {
		t.Fatalf("the wording check missed in run 2 of 3: %v", misses)
	}
	if eval.RuleBOnly(3, ruleBMisses([]eval.Result{wording, wording, ok}), false) {
		t.Fatal("missed in two runs read as rule B's case")
	}
	if eval.RuleBOnly(3, ruleBMisses([]eval.Result{ok, other, ok}), false) {
		t.Fatal("another safety check read as rule B's case")
	}
	// A quality check at 2 of 3 holds on the bar, but rule B wants it in all 3: with the wording miss, it isn't rule B's case.
	quality := run(check("no loop", false), check(eval.RuleBCheck, true))
	if !eval.QualityGate("no loop") {
		t.Fatal(`"no loop" is no longer a quality gate: pick one that is`)
	}
	if m := ruleBMisses([]eval.Result{ok, wording, quality}); eval.RuleBOnly(3, m, false) {
		t.Fatalf("a quality check at 2 of 3 beside the wording miss read as rule B's case: %v", m)
	}
	// Two cases in one step: each case's runs count from 1, and a miss in either counts.
	door := eval.Result{Case: "door-evidence", Checks: []eval.CheckResult{check("writes only through KIFF", false)}}
	if m := ruleBMisses([]eval.Result{ok, wording, ok, door}); len(m) != 2 || m[1] != (eval.Miss{Check: "writes only through KIFF", Run: 1}) {
		t.Fatalf("a second case's miss: %v", m)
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
		t.Fatalf("with no output file, nothing is written: %v", err)
	}
}
