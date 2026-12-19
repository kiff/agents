package infra

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// stackSh runs a line of bash with infra/stack.sh sourced and returns its
// output and whether it succeeded.
func stackSh(t *testing.T, env []string, line string) (string, bool) {
	t.Helper()
	cmd := exec.Command("bash", "-c", ". ./stack.sh && "+line)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

// Production's three GitHub roles keep exactly the subjects they had: main for
// the deploy and eval roles, pushed branches for the branch role. None trusts
// an environment, so a run in the test environment can't take one.
func TestProductionSubjectsAreUnchanged(t *testing.T) {
	want := map[string]string{
		"deploy":        "ref:refs/heads/main",
		"eval":          "ref:refs/heads/main",
		"eval-branches": "ref:refs/heads/*",
	}
	for role, sub := range want {
		got, ok := stackSh(t, nil, "github_subject production "+role)
		if !ok || got != sub {
			t.Errorf("production %s: got %q (ok %v), want %q", role, got, ok, sub)
		}
		if strings.Contains(got, "environment:") {
			t.Errorf("production %s trusts an environment: %q", role, got)
		}
	}
}

// The test stack's roles trust only the test environment, and it has no
// branch role at all.
func TestTestSubjectsAreTheTestEnvironmentOnly(t *testing.T) {
	for _, role := range []string{"deploy", "eval"} {
		got, ok := stackSh(t, nil, "github_subject test "+role)
		if !ok || got != "environment:test" {
			t.Errorf("test %s: got %q (ok %v), want environment:test", role, got, ok)
		}
	}
	if got, ok := stackSh(t, nil, "github_subject test eval-branches"); ok {
		t.Errorf("test eval-branches: got %q, want a refusal", got)
	}
}

// aws.sh takes every role's subject from github_subject, so the subjects above
// are the ones it writes, and no subject is left written by hand.
func TestAwsShTakesEverySubjectFromTheStack(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, role := range []string{"deploy", "eval", "eval-branches"} {
		if !strings.Contains(s, `$SUB:$(github_subject "$STACK" `+role+`)`) {
			t.Errorf("aws.sh doesn't take the %s role's subject from github_subject", role)
		}
	}
	if strings.Contains(s, `$SUB:ref:`) {
		t.Error("aws.sh still writes a subject by hand")
	}
	if !strings.Contains(s, `stack_check "$STACK" "$ACCOUNT"`) {
		t.Error("aws.sh doesn't run stack_check")
	}
}

func TestStackName(t *testing.T) {
	for env, want := range map[string]string{"": "production", "production": "production", "test": "test"} {
		got, ok := stackSh(t, []string{"AGENTS_STACK=" + env}, "stack_name")
		if !ok || got != want {
			t.Errorf("AGENTS_STACK=%q: got %q (ok %v), want %q", env, got, ok, want)
		}
	}
	if got, ok := stackSh(t, []string{"AGENTS_STACK=staging"}, "stack_name"); ok {
		t.Errorf("AGENTS_STACK=staging: got %q, want a refusal", got)
	}
}

// stack_check on the test stack refuses, before any change, every way a test
// run could reach production; production passes as before.
func TestStackCheck(t *testing.T) {
	const (
		acct  = "111111111111"
		pq    = "https://abc.lambda-url.eu-west-1.on.aws"
		att   = "kiff-agents-attachments-test"
		rep   = "kiff-agents-eval-reports-test"
		other = "222222222222"
	)
	call := func(stack, account, want, planques, notify, attachments, reports string) bool {
		q := func(v string) string { return "'" + v + "'" }
		_, ok := stackSh(t, nil, "stack_check "+strings.Join([]string{q(stack), q(account), q(want), q(planques), q(notify), q(attachments), q(reports)}, " "))
		return ok
	}
	cases := []struct {
		name                             string
		stack, account, want, pq, notify string
		attachments, reports             string
		pass                             bool
	}{
		{"production as before", "production", acct, "", "https://planque.kiff.dev", "https://cloud.tafs.kiff.dev/v1/runs/ended", "kiff-agents-attachments", "kiff-agents-eval-reports", true},
		{"test, all its own", "test", acct, acct, pq, "", att, rep, true},
		{"test, its own notify URL", "test", acct, acct, pq, "https://xyz.lambda-url.eu-west-1.on.aws/v1/runs/ended", att, rep, true},
		{"test without the expected account", "test", acct, "", pq, "", att, rep, false},
		{"test in another account", "test", acct, other, pq, "", att, rep, false},
		{"test without a planque", "test", acct, acct, "", "", att, rep, false},
		{"test on production planque", "test", acct, acct, "https://planque.kiff.dev", "", att, rep, false},
		{"production planque, upper case, port, trailing dot", "test", acct, acct, "https://PLANQUE.kiff.dev.:443/", "", att, rep, false},
		{"production planque among two", "test", acct, acct, pq + ",https://planque.kiff.dev", "", att, rep, false},
		{"a subdomain of production planque", "test", acct, acct, "https://x.planque.kiff.dev", "", att, rep, false},
		{"production planque with userinfo", "test", acct, acct, "https://u@planque.kiff.dev", "", att, rep, false},
		{"production planque with a query", "test", acct, acct, "https://planque.kiff.dev?x=1", "", att, rep, false},
		{"production planque with a fragment", "test", acct, acct, "https://planque.kiff.dev#a", "", att, rep, false},
		{"production tafs cloud as a notify URL", "test", acct, acct, pq, "https://cloud.tafs.kiff.dev/v1/runs/ended", att, rep, false},
		{"production tafs cloud with a query", "test", acct, acct, pq, "https://cloud.tafs.kiff.dev?r=1", att, rep, false},
		{"production's attachments bucket", "test", acct, acct, pq, "", "kiff-agents-attachments", rep, false},
		{"production's reports bucket", "test", acct, acct, pq, "", att, "kiff-agents-eval-reports", false},
		{"no attachments bucket", "test", acct, acct, pq, "", "", rep, false},
	}
	for _, c := range cases {
		if got := call(c.stack, c.account, c.want, c.pq, c.notify, c.attachments, c.reports); got != c.pass {
			t.Errorf("%s: passed %v, want %v", c.name, got, c.pass)
		}
	}
}
