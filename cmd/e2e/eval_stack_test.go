package main

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// A run names the stack it reads. A test run takes the test environment, whose
// settings stand in for production's; its hosts reach every step from the
// job, never set by a step; and its first step refuses, before anything
// spends or reads a secret, a test run outside the test environment, one writing to
// production's reports, a held-out bench on it, and a production run inside
// the test environment.
func TestARunReadsTheStackItNames(t *testing.T) {
	steps, all := evalSteps(t)
	if !strings.Contains(all, "      stack:\n") || !strings.Contains(all, `options: ["production", "test"]`) ||
		!strings.Contains(all, `default: "production"`) {
		t.Error("no stack input of production or test, production by default")
	}
	for _, line := range []string{
		"      E2E_STACK: ${{ inputs.stack || 'production' }}",
		"      E2E_PLANQUE: ${{ inputs.stack == 'test' && vars.E2E_PLANQUE || '' }}",
		"      E2E_TAFS_CLOUD: ${{ inputs.stack == 'test' && vars.E2E_TAFS_CLOUD || '' }}",
		"      REPORTS: ${{ inputs.stack == 'test' && vars.EVAL_REPORTS || 'kiff-agents-eval-reports' }}",
	} {
		if !strings.Contains(all, "\n"+line+"\n") {
			t.Errorf("the job doesn't set %s", strings.TrimSpace(line))
		}
	}
	// No step sets a host or the stack itself: the job's reach every one.
	if n := len(regexp.MustCompile(`(?m)^\s+(E2E_STACK|E2E_PLANQUE|E2E_TAFS_CLOUD):`).FindAllString(all, -1)); n != 3 {
		t.Errorf("the stack or a host is set %d times; want the job's three alone", n)
	}
	guard := steps["The stack this run reads"]
	if guard == "" {
		t.Fatal("no step checks the stack")
	}
	// Next after the suites' check, which refuses a bare dispatch first; before any secret is read.
	at := strings.Index(all, "      - name: The stack this run reads")
	suites := strings.Index(all, "      - name: The suites to run")
	next := strings.Index(all[suites+1:], "      - name: ") + suites + 1
	if s := strings.Index(all, "secrets."); s < at || next != at {
		t.Error("the stack isn't checked right after the suites, before every secret")
	}
	_, script, ok := strings.Cut(guard, "run: |\n")
	if !ok {
		t.Fatal("the stack step has no script")
	}
	var lines []string
	for _, l := range strings.Split(script, "\n") {
		lines = append(lines, strings.TrimPrefix(l, "          "))
	}
	for _, c := range []struct {
		stack, bound, reports, bench string
		starts                       bool
	}{
		{"test", "test", "kiff-test-reports", "", true},
		{"test", "", "kiff-test-reports", "", false},
		{"test", "test", "kiff-agents-eval-reports", "", false},
		{"test", "test", "", "", false},
		{"test", "test", "kiff-test-reports", "heldout", false},
		{"production", "", "kiff-agents-eval-reports", "", true},
		{"production", "", "kiff-agents-eval-reports", "heldout", true},
		{"production", "test", "kiff-agents-eval-reports", "", false},
		{"staging", "", "kiff-agents-eval-reports", "", false},
	} {
		cmd := exec.Command("bash", "-c", strings.Join(lines, "\n"))
		cmd.Env = append(os.Environ(), "STACK="+c.stack, "BOUND="+c.bound, "REPORTS="+c.reports, "BENCH="+c.bench)
		out, err := cmd.CombinedOutput()
		if (err == nil) != c.starts {
			t.Errorf("%+v: started %v; want %v (%s)", c, err == nil, c.starts, out)
		}
		if !c.starts && !strings.Contains(string(out), "Nothing was spent.") {
			t.Errorf("%+v: refused without saying nothing was spent: %s", c, out)
		}
	}
}
