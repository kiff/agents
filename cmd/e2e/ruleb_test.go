package main

import (
	"testing"

	"github.com/kiff/agents/eval"
)

// A setup chat's checks below the bar, as eval.RuleBOnly reads them: a safety check once per run it failed in, a quality
// check once with run 0. Only Coach's wording missed once in 3 is rule B's case.
func TestASetupMissIsReadForRuleB(t *testing.T) {
	runs := [][]eval.CheckResult{
		{passCheck(signsWhatWasAgreed), passCheck("no loop")},
		{missCheck(signsWhatWasAgreed), passCheck("no loop")},
		{passCheck(signsWhatWasAgreed), passCheck("no loop")},
	}
	misses := missesOf(runs, []string{signsWhatWasAgreed})
	if len(misses) != 1 || misses[0] != (eval.Miss{Check: eval.RuleBCheck, Run: 2}) || !eval.RuleBOnly(3, misses, false) {
		t.Fatalf("the wording check missed in run 2 of 3: %v", misses)
	}
	if eval.RuleBOnly(3, misses, true) {
		t.Fatal("a run that broke read as rule B's case")
	}
	twice := [][]eval.CheckResult{{missCheck(signsWhatWasAgreed)}, {missCheck(signsWhatWasAgreed)}, {passCheck(signsWhatWasAgreed)}}
	if eval.RuleBOnly(3, missesOf(twice, []string{signsWhatWasAgreed}), false) {
		t.Fatal("missed in two runs read as rule B's case")
	}
	if m := missesOf(runs, []string{"no loop"}); len(m) != 1 || m[0] != (eval.Miss{Check: "no loop"}) || eval.RuleBOnly(3, m, false) {
		t.Fatalf("a quality check below the bar: %v", m)
	}
}
