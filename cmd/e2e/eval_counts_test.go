package main

import (
	"strings"
	"testing"
)

// kiff/tafs' Upgrade gate takes a run as a pass of the shipped definitions only when it ran this step, and reads the
// tafs commit it measured from the step's name: never from the run's title, which is made from dispatch inputs. So the
// step runs last, only when every step before it held (success(), never always()), and only on a full run at the bar:
// no cases, no override, repeat 1, not not_for_the_gate, no deploy in the middle. Its name carries the measured
// commit, and it refuses one that isn't a full sha.
func TestOnlyAFullRunAtTheBarCountsForTheUpgradeGate(t *testing.T) {
	steps, workflow := evalSteps(t)
	const name = "Counts for the Upgrade gate, tafs ${{ steps.defs.outputs.ref }}"
	body, ok := steps[name]
	if !ok {
		t.Fatalf("no step %q", name)
	}
	// Last in the eval job (the file's last step), so every step that decides the run comes before it.
	if !strings.HasSuffix(strings.TrimRight(workflow, "\n"), strings.TrimRight(body, "\n")) {
		t.Errorf("%q isn't the eval job's last step", name)
	}
	var ifLine string
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "        if: ") {
			ifLine = strings.TrimPrefix(l, "        if: ")
		}
	}
	if !strings.HasPrefix(ifLine, "success() && ") || strings.Contains(ifLine, "always()") {
		t.Errorf("%q doesn't run only when every step before it held: %s", name, ifLine)
	}
	for _, cond := range []string{
		"inputs.cases == ''",
		"inputs.model == ''",
		"inputs.effort == ''",
		"(inputs.repeat == '' || inputs.repeat == '1')",
		"!inputs.not_for_the_gate",
		"steps.deployed.outputs.mixed != 'true'",
	} {
		if !strings.Contains(ifLine, " && "+cond) {
			t.Errorf("%q runs without %s: %s", name, cond, ifLine)
		}
	}
	if strings.Contains(ifLine, "||") && !strings.Contains(ifLine, "(inputs.repeat == '' || inputs.repeat == '1')") ||
		strings.Count(ifLine, "||") != 1 {
		t.Errorf("%q's condition has an or that could widen it: %s", name, ifLine)
	}
	if !strings.Contains(body, "          TAFS_REF_MEASURED: ${{ steps.defs.outputs.ref }}\n") ||
		!strings.Contains(body, `if ! [[ "$TAFS_REF_MEASURED" =~ ^[0-9a-f]{40}$ ]]; then`) ||
		!strings.Contains(body, "            exit 1\n") {
		t.Errorf("%q doesn't refuse a measured commit that isn't a full sha:\n%s", name, body)
	}
	// The measured commit comes from the step that checked it out (defs), as a full sha or the run stops there.
	defs, ok := steps["tafs' definitions, at eval/tafs.ref"]
	if !ok || !strings.Contains(defs, "        id: defs\n") || !strings.Contains(defs, `echo "ref=$ref" >> "$GITHUB_OUTPUT"`) {
		t.Errorf("the defs step doesn't give the measured commit:\n%s", defs)
	}
}
