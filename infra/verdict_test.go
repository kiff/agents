package infra

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A quality suite's step ends on eval-verdict.sh: passed or failed with its
// count of case runs, or not measured, which is red and annotated so the carry
// (eval-carry.sh, eval.Suites.Carry) never takes it as a pass. A run that
// exits 0 having run no case is not measured too: no evidence is no pass.
func TestAVerdictNeedsMeasuredEvidence(t *testing.T) {
	script, err := filepath.Abs("eval-verdict.sh")
	if err != nil {
		t.Fatal(err)
	}
	const step = "Waits, a slow tool's outcome as the vendor's event"
	for _, c := range []struct {
		args    []string
		code    int
		line    string
		measure bool // false: the "not measured" annotation, under the step's name
	}{
		{[]string{"measured", step, "0", "2"}, 0, step + ": passed, 2 case runs", true},
		{[]string{"measured", step, "1", "2"}, 1, step + ": failed, 2 case runs", true},
		{[]string{"measured", step, "3", ""}, 3, step + ": failed, no case ran", true},
		{[]string{"measured", step, "0", "0"}, 1, step + ": not measured, it ran no case", false},
		{[]string{"measured", step, "0", "null"}, 1, step + ": not measured, it ran no case", false},
		{[]string{"not-measured", step, "no E2E_CONNECT_KEY: planque's Eval connector isn't on"}, 1, step + ": not measured, no E2E_CONNECT_KEY: planque's Eval connector isn't on", false},
		{[]string{"not-measured", step, ""}, 2, "", true},
		{[]string{"passed", step}, 2, "", true},
	} {
		dir := t.TempDir()
		summary := filepath.Join(dir, "summary.md")
		cmd := exec.Command("bash", append([]string{script}, c.args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GITHUB_STEP_SUMMARY="+summary)
		out, err := cmd.Output()
		code := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != c.code {
			t.Errorf("%q: exit %d, want %d", c.args, code, c.code)
		}
		verdicts, _ := os.ReadFile(filepath.Join(dir, "verdicts.md"))
		if got := strings.TrimSpace(string(verdicts)); got != c.line {
			t.Errorf("%q: verdicts.md %q, want %q", c.args, got, c.line)
		}
		annotated := strings.Contains(string(out), "::error title=not measured::"+step+": ")
		if annotated == c.measure {
			t.Errorf("%q: not-measured annotation %v, want %v:\n%s", c.args, annotated, !c.measure, out)
		}
	}
}

// eval-carry.sh reads a not-measured step's name as the annotation's text
// before its first ": ", so no step the suites name has one in its name.
func TestNoSuiteStepNameHasAColon(t *testing.T) {
	b, err := os.ReadFile("../eval/suites.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Suites map[string]struct {
			Steps []string `json:"steps"`
		} `json:"suites"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, suite := range s.Suites {
		for _, step := range suite.Steps {
			n++
			if strings.Contains(step, ": ") {
				t.Errorf("step %q has \": \" in its name: eval-carry.sh would cut it short", step)
			}
		}
	}
	if n < 9 {
		t.Fatalf("read %d steps from suites.json", n)
	}
}
