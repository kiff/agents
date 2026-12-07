package infra

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// eval-carry.sh finds a not-measured step by the annotation's title, so it
// reads the title eval-verdict.sh writes. Each job's read can fail the carry
// on its own: a command substitution doesn't inherit -e, and in a pipeline
// only the loop's last read would count.
func TestTheCarryReadsWhatTheVerdictWrites(t *testing.T) {
	verdict, err := os.ReadFile("eval-verdict.sh")
	if err != nil {
		t.Fatal(err)
	}
	carry, err := os.ReadFile("eval-carry.sh")
	if err != nil {
		t.Fatal(err)
	}
	wrote := regexp.MustCompile(`::error title=([^:]+)::\$step: `).FindStringSubmatch(string(verdict))
	read := regexp.MustCompile(`select\(\.title == "([^"]+)"\) \| \.message \| split\(": "\)\[0\]`).FindStringSubmatch(string(carry))
	if wrote == nil || read == nil || wrote[1] != read[1] {
		t.Fatalf("eval-verdict.sh writes the title %v, eval-carry.sh reads %v", wrote, read)
	}
	loop := regexp.MustCompile(`(?s)not_measured=\$\(for job in (\S+); do\n(.*?)\n  done \|`).FindStringSubmatch(string(carry))
	if loop == nil {
		t.Fatal("eval-carry.sh has no loop over the jobs' annotations")
	}
	if strings.Contains(loop[1], "$(") {
		t.Errorf("the jobs are listed inside the loop's header, %s: a list that can't be read is an empty one", loop[1])
	}
	if !strings.HasSuffix(strings.TrimSpace(loop[2]), "|| exit 1") {
		t.Errorf("a job's annotations that can't be read don't fail the carry:\n%s", loop[2])
	}
}
