package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// kiff/tafs' Upgrade gate takes a run as a pass of the shipped definitions only when it ran this step, and reads the
// tafs commit it measured from the step's name: never from the run's title, which is made from dispatch inputs. So the
// step runs last, only when every step before it held (success(), never always()), and only on a run at the bar: a full
// run, or a run of some suites whose other suites carry a pass (the step before it), with no cases, no override,
// repeat 1, not not_for_the_gate, no deploy in the middle. Its name carries the measured commit, and it refuses one
// that isn't a full sha.
func TestOnlyARunAtTheBarCountsForTheUpgradeGate(t *testing.T) {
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

// The step's script, run: a full sha passes and writes the summary line; a short sha, one with a letter past f, and an
// empty one end it red and write nothing. Its text alone could keep the check's line behind a branch that skips it.
func TestTheCountsStepRefusesACommitThatIsntAFullSha(t *testing.T) {
	steps, _ := evalSteps(t)
	body := steps["Counts for the Upgrade gate, tafs ${{ steps.defs.outputs.ref }}"]
	_, script, ok := strings.Cut(body, "        run: |\n")
	if !ok {
		t.Fatalf("the Counts step has no run script:\n%s", body)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(script, "\n"), "\n") {
		lines = append(lines, strings.TrimPrefix(l, "          "))
	}
	for _, c := range []struct {
		ref  string
		pass bool
	}{
		{"4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f", true},
		{"4c5d6e7f8091", false},
		{"4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7g", false},
		{"4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f0", false},
		{"", false},
	} {
		summary := filepath.Join(t.TempDir(), "summary")
		cmd := exec.Command("bash", "-e", "-c", strings.Join(lines, "\n"))
		cmd.Env = append(os.Environ(), "TAFS_REF_MEASURED="+c.ref, "GITHUB_STEP_SUMMARY="+summary)
		err := cmd.Run()
		wrote, _ := os.ReadFile(summary)
		if c.pass != (err == nil) || c.pass != strings.Contains(string(wrote), "kiff/tafs@"+c.ref) {
			t.Errorf("%q: ran with %v, wrote %q", c.ref, err, wrote)
		}
	}
}
