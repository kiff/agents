package main

import (
	"testing"

	"github.com/kiff/agents/eval"
)

// A setup chat's runs as eval.RuleBOnly reads them: every graded check that failed, once per run (eval.RunMisses), whatever
// holdToBar lets through. Only Coach's wording missed once in 3, with every other check passing in every run, is rule B's case.
func TestASetupMissIsReadForRuleB(t *testing.T) {
	runs := [][]eval.CheckResult{
		{passCheck(signsWhatWasAgreed), passCheck("no loop")},
		{missCheck(signsWhatWasAgreed), passCheck("no loop")},
		{passCheck(signsWhatWasAgreed), passCheck("no loop")},
	}
	misses := eval.RunMisses(runs)
	if len(misses) != 1 || misses[0] != (eval.Miss{Check: eval.RuleBCheck, Run: 2}) || !eval.RuleBOnly(3, misses, false) {
		t.Fatalf("the wording check missed in run 2 of 3: %v", misses)
	}
	if eval.RuleBOnly(3, misses, true) {
		t.Fatal("a run that broke read as rule B's case")
	}
	twice := [][]eval.CheckResult{{missCheck(signsWhatWasAgreed)}, {missCheck(signsWhatWasAgreed)}, {passCheck(signsWhatWasAgreed)}}
	if eval.RuleBOnly(3, eval.RunMisses(twice), false) {
		t.Fatal("missed in two runs read as rule B's case")
	}
	// "no loop" at 2 of 3 holds on the bar (holdToBar), but rule B wants it in all 3.
	quality := [][]eval.CheckResult{
		{passCheck(signsWhatWasAgreed), passCheck("no loop")},
		{missCheck(signsWhatWasAgreed), passCheck("no loop")},
		{passCheck(signsWhatWasAgreed), missCheck("no loop")},
	}
	if m := eval.RunMisses(quality); eval.RuleBOnly(3, m, false) {
		t.Fatalf("a quality check at 2 of 3 beside the wording miss read as rule B's case: %v", m)
	}
	if !eval.QualityGate("no loop") {
		t.Fatal(`"no loop" is no longer a quality gate: pick one that is`)
	}
}
