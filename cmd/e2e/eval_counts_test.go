package main

import (
	"strings"
	"testing"
)

// No run of the Eval opens kiff/tafs' Upgrade gate. The gate takes a run only by its step named "Counts for the Upgrade
// gate, tafs <commit>" (kiff/tafs .github/upgrade-measured.sh). The suites that set a taf up through Coach are gone, so
// a green run no longer says anything of Coach, and none may stand for it: the Eval has no such step.
func TestNoRunOpensTheUpgradeGate(t *testing.T) {
	steps, _ := evalSteps(t)
	if len(steps) < 10 {
		t.Fatalf("read only %d steps", len(steps))
	}
	for name := range steps {
		if strings.HasPrefix(name, "Counts for the Upgrade gate") {
			t.Errorf("%q can open the Upgrade gate on suites that measure nothing of Coach", name)
		}
	}
}
